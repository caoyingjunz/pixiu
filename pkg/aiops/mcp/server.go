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

package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"

	"github.com/gin-gonic/gin"
	mcpgo "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"

	"github.com/caoyingjunz/pixiu/api/server/httputils"
	"github.com/caoyingjunz/pixiu/pkg/types"
)

const (
	MCPServerName    = "pixiu-aiops"
	MCPServerVersion = "1.0.0"
	MCPBaseURL       = "/pixiu/mcp"
)

// Server exposes the tool registry over MCP using StreamableHTTP and SSE
// transports, both mounted behind gin.
type Server struct {
	registry   *Registry
	mcpServer  *mcpserver.MCPServer
	streamable *mcpserver.StreamableHTTPServer
	sse        *mcpserver.SSEServer
	refreshMu  sync.Mutex
}

func NewServer(reg *Registry) *Server {
	if reg == nil {
		reg = NewRegistry()
	}
	mcpSrv := mcpserver.NewMCPServer(MCPServerName, MCPServerVersion,
		mcpserver.WithToolCapabilities(false),
		mcpserver.WithToolFilter(func(ctx context.Context, tools []mcpgo.Tool) []mcpgo.Tool {
			if reg == nil {
				return tools
			}
			filtered := make([]mcpgo.Tool, 0, len(tools))
			for _, tool := range tools {
				entry, ok := reg.Get(tool.Name)
				if !ok {
					continue
				}
				if err := reg.Authorize(ctx, entry); err != nil {
					continue
				}
				filtered = append(filtered, tool)
			}
			return filtered
		}),
	)
	s := &Server{
		registry:  reg,
		mcpServer: mcpSrv,
		streamable: mcpserver.NewStreamableHTTPServer(mcpSrv,
			mcpserver.WithEndpointPath(MCPBaseURL),
			mcpserver.WithStateLess(true),
			mcpserver.WithDisableLocalhostProtection(true),
		),
		sse: mcpserver.NewSSEServer(mcpSrv,
			mcpserver.WithStaticBasePath(MCPBaseURL),
			mcpserver.WithMessageEndpoint("/sse"),
			mcpserver.WithSSEDisableLocalhostProtection(true),
		),
	}
	s.RefreshTools()
	return s
}

// RefreshTools rebuilds the MCP tool catalog from the registry.
func (s *Server) RefreshTools() {
	tools := s.registry.All()
	serverTools := make([]mcpserver.ServerTool, 0, len(tools))
	for _, tool := range tools {
		schema := toolSchemaJSON(tool)
		mcpTool := mcpgo.NewToolWithRawSchema(tool.Name, tool.Description, schema)
		readOnly := tool.Risk == RiskRead
		mcpTool.Annotations.ReadOnlyHint = &readOnly
		name := tool.Name
		handler := func(ctx context.Context, request mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
			args := request.GetArguments()
			if args == nil {
				args = map[string]any{}
			}
			rawArgs, marshalErr := json.Marshal(args)
			if marshalErr != nil {
				return mcpgo.NewToolResultError(fmt.Sprintf("marshal tool arguments: %v", marshalErr)), nil
			}
			output, err := s.registry.Execute(ctx, name, rawArgs)
			if err != nil {
				return mcpgo.NewToolResultError(err.Error()), nil
			}
			return mcpgo.NewToolResultText(output), nil
		}
		serverTools = append(serverTools, mcpserver.ServerTool{
			Tool:    mcpTool,
			Handler: handler,
		})
	}
	s.refreshMu.Lock()
	s.mcpServer.SetTools(serverTools...)
	s.refreshMu.Unlock()
}

func toolSchemaJSON(tool *Tool) json.RawMessage {
	if tool != nil && len(tool.InputSchema) > 0 {
		if data, err := json.Marshal(tool.InputSchema); err == nil && string(data) != "null" {
			return data
		}
	}
	return json.RawMessage(`{"type":"object","properties":{}}`)
}

// ToolDescriptors returns the auth-filtered tool catalog for the caller.
func (s *Server) ToolDescriptors(ctx context.Context) ([]types.MCPToolDescriptor, error) {
	user, err := httputils.GetUserFromContext(ctx)
	if err != nil {
		return nil, err
	}
	tools := s.registry.SchemasFor(user)
	items := make([]types.MCPToolDescriptor, 0, len(tools))
	for i := range tools {
		tool := &tools[i]
		var schema interface{} = tool.InputSchema
		if data := toolSchemaJSON(tool); len(data) > 0 {
			var parsed interface{}
			if err = json.Unmarshal(data, &parsed); err == nil {
				schema = parsed
			}
		}
		items = append(items, types.MCPToolDescriptor{
			Name:        tool.Name,
			Description: tool.Description,
			Risk:        string(tool.Risk),
			InputSchema: schema,
			Source:      tool.Source,
			Server:      tool.ServerName,
		})
	}
	return items, nil
}

// StreamableHandler returns a gin handler serving MCP StreamableHTTP.
func (s *Server) StreamableHandler() gin.HandlerFunc {
	return ginHandlerWithUser(s.streamable)
}

// SSEHandler returns a gin handler serving the MCP SSE stream endpoint.
func (s *Server) SSEHandler() gin.HandlerFunc {
	return ginHandlerWithUser(s.sse.SSEHandler())
}

// MessageHandler returns a gin handler serving the MCP SSE message endpoint.
func (s *Server) MessageHandler() gin.HandlerFunc {
	return ginHandlerWithUser(s.sse.MessageHandler())
}

// ginHandlerWithUser copies the gin-authenticated user into the request context
// so mcp-go transports and tool handlers can resolve it via httputils.
func ginHandlerWithUser(next http.Handler) gin.HandlerFunc {
	return func(c *gin.Context) {
		if user, err := httputils.GetUserFromContext(c); err == nil && user != nil {
			c.Request = c.Request.WithContext(httputils.WithUserContext(c.Request.Context(), user))
		}
		next.ServeHTTP(c.Writer, c.Request)
	}
}
