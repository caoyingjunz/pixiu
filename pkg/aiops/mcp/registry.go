/*
Copyright 2026 The Pixiu Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Package mcp implements the AIOps MCP tool bus: a tool registry with risk
// classification and authorization filtering, builtin read-only Kubernetes
// tools, an MCP server exposing StreamableHTTP/SSE transports, and an HTTP-only
// client for external MCP servers.
package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	apierrors "github.com/caoyingjunz/pixiu/api/server/errors"
	"github.com/caoyingjunz/pixiu/api/server/httputils"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
)

const (
	// DefaultTimeout bounds a single tool execution.
	DefaultTimeout = 30 * time.Second
	// MaxOutputRunes bounds the text returned by a tool execution.
	MaxOutputRunes = 4000

	SourceBuiltin  = "builtin"
	SourceExternal = "external"
)

// Risk classifies a tool by its side effects.
type Risk string

const (
	RiskRead  Risk = "read"
	RiskWrite Risk = "write"
)

func NormalizeRisk(value string) Risk {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case string(RiskWrite):
		return RiskWrite
	default:
		return RiskRead
	}
}

// Tool is a registered tool definition.
type Tool struct {
	Name        string
	Description string
	InputSchema map[string]any
	Risk        Risk
	Timeout     time.Duration
	Source      string
	ServerId    int64
	ServerName  string
	Enabled     bool
	Handler     func(ctx context.Context, args json.RawMessage) (any, error)
}

// Authorizer decides whether the current caller may see/execute a tool.
type Authorizer func(ctx context.Context, tool *Tool) error

// Registry holds all available tools (builtin and external) keyed by their
// exposed MCP tool name.
type Registry struct {
	mu        sync.RWMutex
	tools     map[string]*Tool
	authorize Authorizer
}

func NewRegistry() *Registry {
	return &Registry{
		tools:     make(map[string]*Tool),
		authorize: DefaultAuthorizer,
	}
}

func (r *Registry) SetAuthorizer(fn Authorizer) {
	if fn == nil {
		return
	}
	r.mu.Lock()
	r.authorize = fn
	r.mu.Unlock()
}

func (r *Registry) authorizer() Authorizer {
	r.mu.RLock()
	fn := r.authorize
	r.mu.RUnlock()
	if fn == nil {
		return DefaultAuthorizer
	}
	return fn
}

// Authorize checks whether the current caller may see or execute the tool.
func (r *Registry) Authorize(ctx context.Context, tool *Tool) error {
	return r.authorizer()(ctx, tool)
}

// Register adds a tool. Duplicate tool names are rejected.
func (r *Registry) Register(tool Tool) error {
	name := strings.TrimSpace(tool.Name)
	if name == "" {
		return fmt.Errorf("tool name is required")
	}
	if tool.Handler == nil {
		return fmt.Errorf("tool %q handler is required", name)
	}

	entry := tool
	entry.Name = name
	if entry.Risk == "" {
		entry.Risk = RiskRead
	} else {
		entry.Risk = NormalizeRisk(string(entry.Risk))
	}
	if entry.Timeout <= 0 {
		entry.Timeout = DefaultTimeout
	}
	if entry.Source == "" {
		entry.Source = SourceBuiltin
	}
	if entry.InputSchema == nil {
		entry.InputSchema = ObjectSchema(nil, nil)
	}
	entry.Enabled = true

	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.tools[name]; exists {
		return fmt.Errorf("tool %q already registered", name)
	}
	r.tools[name] = &entry
	return nil
}

// Unregister removes a tool by exposed name.
func (r *Registry) Unregister(name string) {
	r.mu.Lock()
	delete(r.tools, name)
	r.mu.Unlock()
}

// UnregisterByServer removes every tool belonging to an external MCP server.
func (r *Registry) UnregisterByServer(serverId int64) {
	if serverId == 0 {
		return
	}
	r.mu.Lock()
	for name, tool := range r.tools {
		if tool.ServerId == serverId {
			delete(r.tools, name)
		}
	}
	r.mu.Unlock()
}

func (r *Registry) Get(name string) (*Tool, bool) {
	r.mu.RLock()
	tool, ok := r.tools[name]
	r.mu.RUnlock()
	if !ok {
		return nil, false
	}
	copied := *tool
	return &copied, true
}

// All returns pointers to every registered tool sorted by name.
func (r *Registry) All() []*Tool {
	r.mu.RLock()
	items := make([]*Tool, 0, len(r.tools))
	for _, tool := range r.tools {
		copied := *tool
		items = append(items, &copied)
	}
	r.mu.RUnlock()
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	return items
}

// List returns all registered tools sorted by name.
func (r *Registry) List() []Tool {
	all := r.All()
	items := make([]Tool, 0, len(all))
	for _, tool := range all {
		items = append(items, *tool)
	}
	return items
}

// SchemasFor returns the tools visible to the given user. Read tools are
// available to any authenticated user; write tools are restricted to root and
// admin users.
func (r *Registry) SchemasFor(user *model.User) []Tool {
	if user == nil {
		return nil
	}
	all := r.List()
	items := make([]Tool, 0, len(all))
	for _, tool := range all {
		if !tool.Enabled {
			continue
		}
		if tool.Risk == RiskWrite && user.Role != model.RoleRoot && user.Role != model.RoleAdmin {
			continue
		}
		items = append(items, tool)
	}
	return items
}

// ExecuteResult is the unified JSON envelope returned by Execute.
type ExecuteResult struct {
	Success bool   `json:"success"`
	Output  string `json:"output,omitempty"`
	Error   string `json:"error,omitempty"`
}

// Execute authorizes, runs (with timeout) and truncates the output of a tool.
// The output is a JSON envelope of ExecuteResult. Unknown, disabled,
// unauthorized or timed-out executions return an error; handler failures are
// encoded as success=false in the returned envelope.
func (r *Registry) Execute(ctx context.Context, name string, rawArgs json.RawMessage) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	tool, ok := r.Get(name)
	if !ok {
		return "", fmt.Errorf("unknown tool: %s", name)
	}
	if !tool.Enabled {
		return "", fmt.Errorf("tool %s is disabled", name)
	}
	if err := r.authorizer()(ctx, tool); err != nil {
		return "", err
	}
	if len(rawArgs) == 0 {
		rawArgs = json.RawMessage(`{}`)
	}

	timeout := tool.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	type outcome struct {
		output any
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		output, err := tool.Handler(runCtx, rawArgs)
		done <- outcome{output: output, err: err}
	}()

	var res outcome
	select {
	case res = <-done:
	case <-runCtx.Done():
		return "", fmt.Errorf("tool %s execution timeout after %s", name, timeout)
	}

	if res.err != nil {
		return marshalExecuteResult(ExecuteResult{Success: false, Error: res.err.Error()}), nil
	}
	output := ""
	switch value := res.output.(type) {
	case nil:
	case string:
		output = value
	default:
		data, err := json.Marshal(value)
		if err != nil {
			return marshalExecuteResult(ExecuteResult{Success: false, Error: fmt.Sprintf("marshal tool output: %v", err)}), nil
		}
		output = string(data)
	}
	return marshalExecuteResult(ExecuteResult{Success: true, Output: TruncateOutput(output)}), nil
}

func marshalExecuteResult(result ExecuteResult) string {
	data, err := json.Marshal(result)
	if err != nil {
		return `{"success":false,"error":"marshal result failed"}`
	}
	return string(data)
}

// DefaultAuthorizer requires an authenticated caller and restricts write tools
// to root/admin users.
func DefaultAuthorizer(ctx context.Context, tool *Tool) error {
	user, err := httputils.GetUserFromContext(ctx)
	if err != nil {
		return fmt.Errorf("unauthenticated: %w", err)
	}
	if tool == nil {
		return fmt.Errorf("tool is nil")
	}
	if tool.Risk == RiskWrite && user.Role != model.RoleRoot && user.Role != model.RoleAdmin {
		return apierrors.ErrForbidden
	}
	return nil
}

// TruncateOutput trims surrounding whitespace and caps output at MaxOutputRunes
// runes (never splitting a multi-byte character).
func TruncateOutput(text string) string {
	text = strings.TrimSpace(text)
	runes := []rune(text)
	if len(runes) <= MaxOutputRunes {
		return text
	}
	return string(runes[:MaxOutputRunes])
}

// QualifiedName builds the external tool namespace mcp_<server>_<tool> with
// characters invalid in MCP tool names replaced by underscores.
func QualifiedName(serverName, toolName string) string {
	return fmt.Sprintf("mcp_%s_%s", sanitizeName(serverName), sanitizeName(toolName))
}

func sanitizeName(value string) string {
	value = strings.TrimSpace(value)
	var b strings.Builder
	for _, r := range value {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	if b.Len() == 0 {
		return "unnamed"
	}
	return b.String()
}

// ObjectSchema builds a JSON schema of type object with the given properties
// and required field list.
func ObjectSchema(properties map[string]interface{}, required []string) map[string]interface{} {
	if properties == nil {
		properties = map[string]interface{}{}
	}
	schema := map[string]interface{}{
		"type":       "object",
		"properties": properties,
	}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}
