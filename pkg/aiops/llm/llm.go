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

// Package llm implements the protocol-neutral streaming LLM client used by the
// agent runtime. It supports OpenAI chat completions, OpenAI responses and
// Anthropic messages protocols over HTTP+SSE.
package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	ProtocolOpenAIChat      = "openai_chat"
	ProtocolOpenAIResponses = "openai_responses"
	ProtocolAnthropic       = "anthropic"
	// ProtocolAnthropicMessages is an accepted alias for ProtocolAnthropic.
	ProtocolAnthropicMessages = "anthropic_messages"

	anthropicVersion = "2023-06-01"

	defaultRequestTimeout = 180 * time.Second
	defaultMaxAttempts    = 3
)

var versionPathPattern = regexp.MustCompile(`/v[0-9]+$`)

// NormalizeProtocol returns the canonical lowercase protocol name.
func NormalizeProtocol(protocol string) string {
	name := strings.ToLower(strings.TrimSpace(protocol))
	if name == ProtocolAnthropicMessages {
		return ProtocolAnthropic
	}
	return name
}

// IsSupportedProtocol reports whether the protocol is implemented.
func IsSupportedProtocol(protocol string) bool {
	switch NormalizeProtocol(protocol) {
	case ProtocolOpenAIChat, ProtocolOpenAIResponses, ProtocolAnthropic:
		return true
	default:
		return false
	}
}

// ResolveEndpoint builds the full API endpoint for the given protocol and base URL.
func ResolveEndpoint(protocol, baseURL string) (string, error) {
	name := NormalizeProtocol(protocol)
	var resource string
	switch name {
	case ProtocolOpenAIResponses:
		resource = "responses"
	case ProtocolOpenAIChat:
		resource = "chat/completions"
	case ProtocolAnthropic:
		resource = "messages"
	default:
		return "", fmt.Errorf("unsupported ai protocol %q", protocol)
	}

	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		return "", fmt.Errorf("ai provider base_url is empty")
	}
	if versionPathPattern.MatchString(base) {
		return base + "/" + resource, nil
	}
	return base + "/v1/" + resource, nil
}

// ToolSpec describes a callable tool exposed to the model.
type ToolSpec struct {
	Name        string
	Description string
	Parameters  map[string]any
}

// ToolCall is a single tool invocation requested by the model.
type ToolCall struct {
	ID        string
	Name      string
	Arguments string
}

// Role identifies the speaker of a chat message.
type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// ChatMessage is the protocol-neutral conversation message.
type ChatMessage struct {
	Name       string
	Role       Role
	Content    string
	ToolCalls  []ToolCall
	ToolCallID string
}

// Usage aggregates token accounting for one model turn.
type Usage struct {
	InputTokens     int64
	OutputTokens    int64
	TotalTokens     int64
	CachedTokens    int64
	ReasoningTokens int64
}

// Normalize fills total tokens when the provider omitted it.
func (u Usage) Normalize() Usage {
	if u.TotalTokens == 0 {
		u.TotalTokens = u.InputTokens + u.OutputTokens
	}
	return u
}

// Add accumulates another usage into the receiver.
func (u Usage) Add(other Usage) Usage {
	u.InputTokens += other.InputTokens
	u.OutputTokens += other.OutputTokens
	u.TotalTokens += other.TotalTokens
	u.CachedTokens += other.CachedTokens
	u.ReasoningTokens += other.ReasoningTokens
	if u.TotalTokens == 0 {
		u.TotalTokens = u.InputTokens + u.OutputTokens
	}
	return u
}

// Turn is the result of one streaming model call.
type Turn struct {
	Text       string
	ToolCalls  []ToolCall
	ResponseId string
	Usage      Usage
	Raw        map[string]any
	StopReason string
}

// Client streams a single model turn.
type Client struct {
	HTTPClient *http.Client
	Protocol   string
	Endpoint   string
	APIKey     string
	Model      string
	MaxTokens  int

	// RequestTimeout overrides the per-attempt timeout when positive.
	RequestTimeout time.Duration
	// MaxAttempts overrides the retry attempts when positive.
	MaxAttempts int
}

// Stream calls the model and forwards text deltas to onDelta
// 请求在还没产出任何增量内容之前遇到网络错误、限流（429）或服务端 5xx，就会自动重试，但重试有上限；
// 一旦已经给前端发过 delta，就不再重试，避免内容重复或错乱。
func (c *Client) Stream(ctx context.Context, messages []ChatMessage, tools []ToolSpec, onDelta func(string)) (*Turn, error) {
	if c == nil {
		return nil, fmt.Errorf("llm client is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	protocol := NormalizeProtocol(c.Protocol)
	if !IsSupportedProtocol(protocol) {
		return nil, fmt.Errorf("unsupported ai protocol %q", c.Protocol)
	}
	if strings.TrimSpace(c.Endpoint) == "" {
		return nil, fmt.Errorf("ai endpoint is empty")
	}

	timeout := c.RequestTimeout
	if timeout <= 0 {
		timeout = defaultRequestTimeout
	}
	maxAttempts := c.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = defaultMaxAttempts
	}

	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		emitted := false
		wrappedDelta := func(delta string) {
			if delta == "" {
				return
			}
			emitted = true
			if onDelta != nil {
				onDelta(delta)
			}
		}

		attemptCtx, cancel := context.WithTimeout(ctx, timeout)
		turn, retryable, err := c.streamOnce(attemptCtx, protocol, messages, tools, wrappedDelta)
		cancel()
		if err == nil {
			return turn, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if emitted || !retryable || attempt == maxAttempts-1 {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Duration(attempt+1) * time.Second):
		}
	}
	return nil, lastErr
}

func (c *Client) streamOnce(
	ctx context.Context,
	protocol string,
	messages []ChatMessage,
	tools []ToolSpec,
	onDelta func(string),
) (*Turn, bool, error) {
	payload, err := c.buildPayload(protocol, messages, tools)
	if err != nil {
		return nil, false, err
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, false, fmt.Errorf("marshal ai request: %w", err)
	}

	// 构建请求
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, false, fmt.Errorf("build ai request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	switch protocol {
	case ProtocolAnthropic:
		req.Header.Set("x-api-key", c.APIKey)
		req.Header.Set("anthropic-version", anthropicVersion)
	default:
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}

	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		// Network errors are retryable.
		return nil, true, fmt.Errorf("request ai endpoint failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
		retryable := resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500
		return nil, retryable, fmt.Errorf("ai endpoint returned status %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}

	var turn *Turn
	switch protocol {
	case ProtocolOpenAIResponses:
		turn, err = parseResponsesSSE(resp.Body, onDelta)
	case ProtocolAnthropic:
		turn, err = parseAnthropicSSE(resp.Body, onDelta)
	default:
		turn, err = parseChatCompletionsSSE(resp.Body, onDelta)
	}
	if err != nil {
		// Streaming parse failures are not retryable once the response started.
		return nil, false, err
	}
	if turn == nil {
		return nil, false, fmt.Errorf("empty ai response")
	}
	turn.Usage = turn.Usage.Normalize()
	return turn, false, nil
}

func (c *Client) buildPayload(protocol string, messages []ChatMessage, tools []ToolSpec) (map[string]any, error) {
	maxTokens := c.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 4096
	}
	switch protocol {
	case ProtocolOpenAIResponses:
		return buildResponsesPayload(c.Model, maxTokens, messages, tools), nil
	case ProtocolAnthropic:
		return buildAnthropicPayload(c.Model, maxTokens, messages, tools), nil
	default:
		return buildChatPayload(c.Model, maxTokens, messages, tools), nil
	}
}

func buildChatPayload(model string, maxTokens int, messages []ChatMessage, tools []ToolSpec) map[string]any {
	wireMessages := make([]map[string]any, 0, len(messages))
	for _, m := range messages {
		item := map[string]any{"role": m.Role}
		switch m.Role {
		case RoleAssistant:
			item["content"] = m.Content
			if len(m.ToolCalls) > 0 {
				calls := make([]map[string]any, 0, len(m.ToolCalls))
				for _, call := range m.ToolCalls {
					calls = append(calls, map[string]any{
						"id":   call.ID,
						"type": "function",
						"function": map[string]any{
							"name":      call.Name,
							"arguments": call.Arguments,
						},
					})
				}
				item["tool_calls"] = calls
			}
		case RoleTool:
			item["tool_call_id"] = m.ToolCallID
			item["content"] = m.Content
			if m.Name != "" {
				item["name"] = m.Name
			}
		default:
			item["content"] = m.Content
		}
		wireMessages = append(wireMessages, item)
	}

	payload := map[string]any{
		"model":          model,
		"messages":       wireMessages,
		"stream":         true,
		"max_tokens":     maxTokens,
		"stream_options": map[string]any{"include_usage": true},
	}
	if len(tools) > 0 {
		wireTools := make([]map[string]any, 0, len(tools))
		for _, tool := range tools {
			wireTools = append(wireTools, map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        tool.Name,
					"description": tool.Description,
					"parameters":  tool.Parameters,
				},
			})
		}
		payload["tools"] = wireTools
	}
	return payload
}

func buildResponsesPayload(model string, maxTokens int, messages []ChatMessage, tools []ToolSpec) map[string]any {
	var instructions []string
	inputItems := make([]map[string]any, 0, len(messages))
	for _, m := range messages {
		switch m.Role {
		case RoleSystem:
			if strings.TrimSpace(m.Content) != "" {
				instructions = append(instructions, m.Content)
			}
		case RoleAssistant:
			if strings.TrimSpace(m.Content) != "" {
				inputItems = append(inputItems, map[string]any{
					"role": "assistant",
					"content": []map[string]any{
						{"type": "output_text", "text": m.Content},
					},
				})
			}
			for _, call := range m.ToolCalls {
				inputItems = append(inputItems, map[string]any{
					"type":      "function_call",
					"call_id":   call.ID,
					"name":      call.Name,
					"arguments": call.Arguments,
				})
			}
		case RoleTool:
			inputItems = append(inputItems, map[string]any{
				"type":    "function_call_output",
				"call_id": m.ToolCallID,
				"output":  m.Content,
			})
		default:
			inputItems = append(inputItems, map[string]any{
				"role": "user",
				"content": []map[string]any{
					{"type": "input_text", "text": m.Content},
				},
			})
		}
	}

	payload := map[string]any{
		"model":             model,
		"input":             inputItems,
		"stream":            true,
		"max_output_tokens": maxTokens,
	}
	if len(instructions) > 0 {
		payload["instructions"] = strings.Join(instructions, "\n")
	}
	if len(tools) > 0 {
		wireTools := make([]map[string]any, 0, len(tools))
		for _, tool := range tools {
			item := map[string]any{
				"type":        "function",
				"name":        tool.Name,
				"description": tool.Description,
				"parameters":  tool.Parameters,
			}
			wireTools = append(wireTools, item)
		}
		payload["tools"] = wireTools
	}
	return payload
}

func buildAnthropicPayload(model string, maxTokens int, messages []ChatMessage, tools []ToolSpec) map[string]any {
	var systemParts []string
	wireMessages := make([]map[string]any, 0, len(messages))
	appendBlocks := func(role string, blocks []map[string]any) {
		if len(blocks) == 0 {
			return
		}
		if len(wireMessages) > 0 {
			last := wireMessages[len(wireMessages)-1]
			if last["role"] == role {
				// Anthropic requires alternating roles; merge consecutive same-role blocks.
				existing, _ := last["content"].([]map[string]any)
				last["content"] = append(existing, blocks...)
				return
			}
		}
		wireMessages = append(wireMessages, map[string]any{"role": role, "content": blocks})
	}

	for _, m := range messages {
		switch m.Role {
		case RoleSystem:
			if strings.TrimSpace(m.Content) != "" {
				systemParts = append(systemParts, m.Content)
			}
		case RoleAssistant:
			blocks := make([]map[string]any, 0, len(m.ToolCalls)+1)
			if strings.TrimSpace(m.Content) != "" {
				blocks = append(blocks, map[string]any{"type": "text", "text": m.Content})
			}
			for _, call := range m.ToolCalls {
				blocks = append(blocks, map[string]any{
					"type":  "tool_use",
					"id":    call.ID,
					"name":  call.Name,
					"input": parseJSONObject(call.Arguments),
				})
			}
			appendBlocks("assistant", blocks)
		case RoleTool:
			appendBlocks("user", []map[string]any{{
				"type":        "tool_result",
				"tool_use_id": m.ToolCallID,
				"content":     m.Content,
			}})
		default:
			blocks := []map[string]any{}
			if m.Content != "" {
				blocks = append(blocks, map[string]any{"type": "text", "text": m.Content})
			}
			appendBlocks("user", blocks)
		}
	}

	payload := map[string]any{
		"model":      model,
		"max_tokens": maxTokens,
		"stream":     true,
		"messages":   wireMessages,
	}
	if len(systemParts) > 0 {
		payload["system"] = strings.Join(systemParts, "\n")
	}
	if len(tools) > 0 {
		wireTools := make([]map[string]any, 0, len(tools))
		for _, tool := range tools {
			wireTools = append(wireTools, map[string]any{
				"name":         tool.Name,
				"description":  tool.Description,
				"input_schema": tool.Parameters,
			})
		}
		payload["tools"] = wireTools
	}
	return payload
}

func parseJSONObject(raw string) map[string]any {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return map[string]any{}
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(raw), &obj); err == nil && obj != nil {
		return obj
	}
	return map[string]any{}
}

// ---- SSE parsing ----

type chatToolCallAccumulator struct {
	index     int
	id        string
	name      string
	arguments strings.Builder
}

func parseChatCompletionsSSE(reader io.Reader, onDelta func(string)) (*Turn, error) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	var (
		responseID string
		text       strings.Builder
		usage      Usage
		toolCalls  = map[int]*chatToolCallAccumulator{}
		seen       bool
		stopReason string
	)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" || payload == "[DONE]" {
			continue
		}
		var event map[string]any
		if err := json.Unmarshal([]byte(payload), &event); err != nil {
			continue
		}
		seen = true
		if id, _ := event["id"].(string); id != "" {
			responseID = id
		}
		if usageObj, ok := event["usage"].(map[string]any); ok {
			usage = parseOpenAIUsage(usageObj)
		}
		if errObj, ok := event["error"].(map[string]any); ok {
			message, _ := errObj["message"].(string)
			if message == "" {
				message = "ai stream error"
			}
			return nil, fmt.Errorf("%s", message)
		}
		choices, _ := event["choices"].([]any)
		for _, value := range choices {
			choice, _ := value.(map[string]any)
			if reason, _ := choice["finish_reason"].(string); reason != "" {
				stopReason = reason
			}
			delta, _ := choice["delta"].(map[string]any)
			if content, _ := delta["content"].(string); content != "" {
				text.WriteString(content)
				if onDelta != nil {
					onDelta(content)
				}
			}
			deltas, _ := delta["tool_calls"].([]any)
			for _, deltaValue := range deltas {
				item, _ := deltaValue.(map[string]any)
				index := int(toInt64(item["index"]))
				acc := toolCalls[index]
				if acc == nil {
					acc = &chatToolCallAccumulator{index: index}
					toolCalls[index] = acc
				}
				if id, _ := item["id"].(string); id != "" {
					acc.id = id
				}
				if function, ok := item["function"].(map[string]any); ok {
					if name, _ := function["name"].(string); name != "" {
						acc.name = name
					}
					if args, _ := function["arguments"].(string); args != "" {
						acc.arguments.WriteString(args)
					}
				}
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if !seen {
		return nil, fmt.Errorf("empty sse response")
	}

	indices := make([]int, 0, len(toolCalls))
	for index := range toolCalls {
		indices = append(indices, index)
	}
	sort.Ints(indices)
	calls := make([]ToolCall, 0, len(indices))
	for _, index := range indices {
		acc := toolCalls[index]
		if acc.name == "" {
			continue
		}
		calls = append(calls, ToolCall{ID: acc.id, Name: acc.name, Arguments: acc.arguments.String()})
	}

	raw := map[string]any{
		"id": responseID,
		"choices": []any{map[string]any{
			"message":       map[string]any{"role": "assistant", "content": text.String()},
			"finish_reason": stopReason,
		}},
	}
	if usage.TotalTokens > 0 || usage.InputTokens > 0 || usage.OutputTokens > 0 {
		raw["usage"] = map[string]any{
			"input_tokens":  usage.InputTokens,
			"output_tokens": usage.OutputTokens,
			"total_tokens":  usage.TotalTokens,
		}
	}
	return &Turn{
		Text:       text.String(),
		ToolCalls:  calls,
		ResponseId: responseID,
		Usage:      usage,
		Raw:        raw,
		StopReason: stopReason,
	}, nil
}

func parseOpenAIUsage(usageObj map[string]any) Usage {
	usage := Usage{
		InputTokens:  toInt64(usageObj["input_tokens"]),
		OutputTokens: toInt64(usageObj["output_tokens"]),
		TotalTokens:  toInt64(usageObj["total_tokens"]),
	}
	if usage.InputTokens == 0 {
		usage.InputTokens = toInt64(usageObj["prompt_tokens"])
	}
	if usage.OutputTokens == 0 {
		usage.OutputTokens = toInt64(usageObj["completion_tokens"])
	}
	if usage.TotalTokens == 0 {
		usage.TotalTokens = usage.InputTokens + usage.OutputTokens
	}
	if details, ok := usageObj["input_tokens_details"].(map[string]any); ok {
		usage.CachedTokens = toInt64(details["cached_tokens"])
	}
	if details, ok := usageObj["prompt_tokens_details"].(map[string]any); ok && usage.CachedTokens == 0 {
		usage.CachedTokens = toInt64(details["cached_tokens"])
	}
	if details, ok := usageObj["output_tokens_details"].(map[string]any); ok {
		usage.ReasoningTokens = toInt64(details["reasoning_tokens"])
	}
	if details, ok := usageObj["completion_tokens_details"].(map[string]any); ok && usage.ReasoningTokens == 0 {
		usage.ReasoningTokens = toInt64(details["reasoning_tokens"])
	}
	return usage.Normalize()
}

func parseResponsesSSE(reader io.Reader, onDelta func(string)) (*Turn, error) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	var (
		lastEvent    map[string]any
		baseResponse map[string]any
		texts        []string
		outputItems  []any
		streamErr    error
	)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" || payload == "[DONE]" {
			continue
		}
		var event map[string]any
		if err := json.Unmarshal([]byte(payload), &event); err != nil {
			continue
		}
		lastEvent = event
		if response, ok := event["response"].(map[string]any); ok {
			baseResponse = response
		}
		switch eventType, _ := event["type"].(string); eventType {
		case "response.created":
			// Response accepted; id is carried in event.response.
		case "response.output_text.delta":
			if delta, _ := event["delta"].(string); delta != "" {
				texts = append(texts, delta)
				if onDelta != nil {
					onDelta(delta)
				}
			}
		case "response.output_item.added", "response.output_item.done":
			if item, ok := event["item"].(map[string]any); ok {
				outputItems = upsertOutputItem(outputItems, item)
			}
		case "response.completed":
			if response, ok := event["response"].(map[string]any); ok {
				baseResponse = response
			}
		case "response.failed", "error":
			message := "ai request failed"
			if msg, _ := event["message"].(string); msg != "" {
				message = msg
			}
			if errObj, ok := event["error"].(map[string]any); ok {
				if msg, _ := errObj["message"].(string); msg != "" {
					message = msg
				}
			}
			streamErr = fmt.Errorf("%s", message)
		}
		if streamErr != nil {
			break
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if streamErr != nil {
		return nil, streamErr
	}
	if lastEvent == nil {
		return nil, fmt.Errorf("empty sse response")
	}
	if baseResponse == nil {
		if response, ok := lastEvent["response"].(map[string]any); ok {
			baseResponse = response
		}
	}
	if baseResponse == nil {
		baseResponse = lastEvent
	}
	if len(outputItems) > 0 {
		baseResponse["output"] = outputItems
	}

	text := strings.Join(texts, "")
	if text == "" {
		text = extractResponsesText(baseResponse)
	}
	responseID := ""
	if id, _ := baseResponse["id"].(string); id != "" {
		responseID = id
	}
	usage := Usage{}
	if usageObj, ok := baseResponse["usage"].(map[string]any); ok {
		usage = parseOpenAIUsage(usageObj)
	}
	stopReason, _ := baseResponse["status"].(string)
	return &Turn{
		Text:       text,
		ToolCalls:  extractResponsesToolCalls(baseResponse),
		ResponseId: responseID,
		Usage:      usage,
		Raw:        baseResponse,
		StopReason: stopReason,
	}, nil
}

func extractResponsesText(raw map[string]any) string {
	output, ok := raw["output"].([]any)
	if !ok {
		return ""
	}
	var result strings.Builder
	for _, item := range output {
		obj, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if itemType, _ := obj["type"].(string); itemType == "message" {
			if role, _ := obj["role"].(string); role != "" && role != "assistant" {
				continue
			}
		}
		content, ok := obj["content"].([]any)
		if !ok {
			continue
		}
		for _, c := range content {
			contentObj, ok := c.(map[string]any)
			if !ok {
				continue
			}
			if contentType, _ := contentObj["type"].(string); contentType != "" && contentType != "output_text" && contentType != "text" {
				continue
			}
			text, _ := contentObj["text"].(string)
			if text == "" {
				continue
			}
			if result.Len() > 0 {
				result.WriteString("\n")
			}
			result.WriteString(text)
		}
	}
	return result.String()
}

func extractResponsesToolCalls(raw map[string]any) []ToolCall {
	output, ok := raw["output"].([]any)
	if !ok {
		return nil
	}
	calls := make([]ToolCall, 0)
	for _, item := range output {
		obj, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if itemType, _ := obj["type"].(string); itemType != "function_call" {
			continue
		}
		callID, _ := obj["call_id"].(string)
		name, _ := obj["name"].(string)
		arguments, _ := obj["arguments"].(string)
		if name == "" {
			continue
		}
		if callID == "" {
			callID, _ = obj["id"].(string)
		}
		calls = append(calls, ToolCall{ID: callID, Name: name, Arguments: arguments})
	}
	return calls
}

func upsertOutputItem(items []any, item map[string]any) []any {
	newKey := responseOutputItemKey(item)
	if newKey == "" {
		return append(items, item)
	}
	for i, existing := range items {
		existingObj, ok := existing.(map[string]any)
		if !ok {
			continue
		}
		if responseOutputItemKey(existingObj) == newKey {
			items[i] = item
			return items
		}
	}
	return append(items, item)
}

func responseOutputItemKey(item map[string]any) string {
	if id, _ := item["id"].(string); id != "" {
		return "id:" + id
	}
	if callID, _ := item["call_id"].(string); callID != "" {
		return "call_id:" + callID
	}
	if itemType, _ := item["type"].(string); itemType != "" {
		if name, _ := item["name"].(string); name != "" {
			return itemType + ":" + name
		}
		return itemType
	}
	return ""
}

type anthropicToolAccumulator struct {
	index     int
	id        string
	name      string
	arguments strings.Builder
}

func parseAnthropicSSE(reader io.Reader, onDelta func(string)) (*Turn, error) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	var (
		responseID string
		text       strings.Builder
		usage      Usage
		stopReason string
		blocks     = map[int]*anthropicToolAccumulator{}
		seen       bool
		streamErr  error
	)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" || payload == "[DONE]" {
			continue
		}
		var event map[string]any
		if err := json.Unmarshal([]byte(payload), &event); err != nil {
			continue
		}
		seen = true
		eventType, _ := event["type"].(string)
		switch eventType {
		case "message_start":
			if message, ok := event["message"].(map[string]any); ok {
				if id, _ := message["id"].(string); id != "" {
					responseID = id
				}
				if usageObj, ok := message["usage"].(map[string]any); ok {
					usage.InputTokens = toInt64(usageObj["input_tokens"])
					usage.CachedTokens = toInt64(usageObj["cache_read_input_tokens"])
				}
			}
		case "content_block_start":
			index := int(toInt64(event["index"]))
			block, _ := event["content_block"].(map[string]any)
			if block == nil {
				continue
			}
			switch blockType, _ := block["type"].(string); blockType {
			case "text":
				if textValue, _ := block["text"].(string); textValue != "" {
					text.WriteString(textValue)
					if onDelta != nil {
						onDelta(textValue)
					}
				}
			case "tool_use":
				acc := &anthropicToolAccumulator{index: index}
				acc.id, _ = block["id"].(string)
				acc.name, _ = block["name"].(string)
				blocks[index] = acc
			}
		case "content_block_delta":
			index := int(toInt64(event["index"]))
			delta, _ := event["delta"].(map[string]any)
			if delta == nil {
				continue
			}
			switch deltaType, _ := delta["type"].(string); deltaType {
			case "text_delta":
				if deltaText, _ := delta["text"].(string); deltaText != "" {
					text.WriteString(deltaText)
					if onDelta != nil {
						onDelta(deltaText)
					}
				}
			case "input_json_delta":
				if partial, _ := delta["partial_json"].(string); partial != "" {
					acc := blocks[index]
					if acc == nil {
						acc = &anthropicToolAccumulator{index: index}
						blocks[index] = acc
					}
					acc.arguments.WriteString(partial)
				}
			}
		case "message_delta":
			if delta, ok := event["delta"].(map[string]any); ok {
				if reason, _ := delta["stop_reason"].(string); reason != "" {
					stopReason = reason
				}
			}
			if usageObj, ok := event["usage"].(map[string]any); ok {
				if out := toInt64(usageObj["output_tokens"]); out > 0 {
					usage.OutputTokens = out
				}
				if in := toInt64(usageObj["input_tokens"]); in > 0 && usage.InputTokens == 0 {
					usage.InputTokens = in
				}
			}
		case "error":
			message := "ai stream error"
			if errObj, ok := event["error"].(map[string]any); ok {
				if msg, _ := errObj["message"].(string); msg != "" {
					message = msg
				}
			}
			streamErr = fmt.Errorf("%s", message)
		}
		if streamErr != nil {
			break
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if streamErr != nil {
		return nil, streamErr
	}
	if !seen {
		return nil, fmt.Errorf("empty sse response")
	}

	indices := make([]int, 0, len(blocks))
	for index := range blocks {
		indices = append(indices, index)
	}
	sort.Ints(indices)
	calls := make([]ToolCall, 0, len(indices))
	for _, index := range indices {
		acc := blocks[index]
		if acc.name == "" {
			continue
		}
		args := strings.TrimSpace(acc.arguments.String())
		if args == "" {
			args = "{}"
		}
		calls = append(calls, ToolCall{ID: acc.id, Name: acc.name, Arguments: args})
	}
	raw := map[string]any{
		"id":          responseID,
		"stop_reason": stopReason,
		"usage": map[string]any{
			"input_tokens":  usage.InputTokens,
			"output_tokens": usage.OutputTokens,
		},
	}
	return &Turn{
		Text:       text.String(),
		ToolCalls:  calls,
		ResponseId: responseID,
		Usage:      usage,
		Raw:        raw,
		StopReason: stopReason,
	}, nil
}

func toInt64(value any) int64 {
	switch v := value.(type) {
	case int:
		return int64(v)
	case int32:
		return int64(v)
	case int64:
		return v
	case float64:
		return int64(v)
	case json.Number:
		i, _ := v.Int64()
		return i
	default:
		return 0
	}
}
