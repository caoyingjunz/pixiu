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
	"net/url"
	"strings"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
	mcpgo "github.com/mark3labs/mcp-go/mcp"
)

const (
	TransportSSE            = "sse"
	TransportStreamableHTTP = "streamable_http"

	AuthTypeNone   = "none"
	AuthTypeBearer = "bearer"
)

// ServerConfig describes an external MCP server endpoint. Only HTTP transports
// are accepted; stdio is explicitly rejected.
type ServerConfig struct {
	Transport  string
	Endpoint   string
	AuthType   string
	Credential string
	Headers    map[string]string
	Timeout    time.Duration
}

// RemoteTool is a tool descriptor discovered from an external MCP server.
type RemoteTool struct {
	Name        string
	Description string
	InputSchema json.RawMessage
	Risk        Risk
}

// NormalizeTransport lowercases and normalizes an MCP transport name.
func NormalizeTransport(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	value = strings.ReplaceAll(value, "-", "_")
	return value
}

// NormalizeAuthType lowercases an auth type, defaulting to none.
func NormalizeAuthType(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return AuthTypeNone
	}
	return value
}

// ValidateTransport ensures only HTTP-based MCP transports are supported.
func ValidateTransport(value string) error {
	switch NormalizeTransport(value) {
	case TransportSSE, TransportStreamableHTTP:
		return nil
	case "stdio":
		return fmt.Errorf("stdio transport is not supported; external MCP servers must use sse or streamable_http over HTTP")
	default:
		return fmt.Errorf("unsupported MCP transport %q; only sse and streamable_http are supported", value)
	}
}

// ValidateEndpoint ensures the endpoint is an absolute http(s) URL with a host.
func ValidateEndpoint(endpoint string) error {
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" {
		return fmt.Errorf("endpoint is required")
	}
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return fmt.Errorf("invalid endpoint URL: %v", err)
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https":
	default:
		return fmt.Errorf("unsupported endpoint scheme %q; only http and https are supported", parsed.Scheme)
	}
	if parsed.Host == "" {
		return fmt.Errorf("endpoint must include a host")
	}
	return nil
}

// ValidateAuthType ensures the configured auth type is supported.
func ValidateAuthType(value string) error {
	switch NormalizeAuthType(value) {
	case AuthTypeNone, AuthTypeBearer:
		return nil
	default:
		return fmt.Errorf("unsupported auth_type %q; only none and bearer are supported", value)
	}
}

func validateServerConfig(cfg ServerConfig) error {
	if err := ValidateTransport(cfg.Transport); err != nil {
		return err
	}
	if err := ValidateEndpoint(cfg.Endpoint); err != nil {
		return err
	}
	return ValidateAuthType(cfg.AuthType)
}

func buildHeaders(cfg ServerConfig) map[string]string {
	headers := make(map[string]string, len(cfg.Headers)+1)
	for key, value := range cfg.Headers {
		if strings.TrimSpace(key) == "" {
			continue
		}
		headers[key] = value
	}
	if NormalizeAuthType(cfg.AuthType) == AuthTypeBearer && cfg.Credential != "" {
		headers["Authorization"] = "Bearer " + cfg.Credential
	}
	return headers
}

func newExternalClient(cfg ServerConfig) (*mcpclient.Client, time.Duration, error) {
	if err := validateServerConfig(cfg); err != nil {
		return nil, 0, err
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	headers := buildHeaders(cfg)
	httpClient := &http.Client{Timeout: timeout}
	endpoint := strings.TrimSpace(cfg.Endpoint)

	switch NormalizeTransport(cfg.Transport) {
	case TransportSSE:
		opts := []transport.ClientOption{
			mcpclient.WithHTTPClient(httpClient),
			transport.WithEndpointTimeout(timeout),
			transport.WithResponseTimeout(timeout),
		}
		if len(headers) > 0 {
			opts = append(opts, mcpclient.WithHeaders(headers))
		}
		c, err := mcpclient.NewSSEMCPClient(endpoint, opts...)
		if err != nil {
			return nil, 0, fmt.Errorf("create SSE MCP client: %w", err)
		}
		return c, timeout, nil
	case TransportStreamableHTTP:
		opts := []transport.StreamableHTTPCOption{
			transport.WithHTTPBasicClient(httpClient),
			transport.WithHTTPTimeout(timeout),
		}
		if len(headers) > 0 {
			opts = append(opts, transport.WithHTTPHeaders(headers))
		}
		c, err := mcpclient.NewStreamableHttpClient(endpoint, opts...)
		if err != nil {
			return nil, 0, fmt.Errorf("create streamable HTTP MCP client: %w", err)
		}
		return c, timeout, nil
	default:
		return nil, 0, ValidateTransport(cfg.Transport)
	}
}

func withExternalClient(ctx context.Context, cfg ServerConfig, fn func(ctx context.Context, c *mcpclient.Client) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	c, timeout, err := newExternalClient(cfg)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if err = c.Start(runCtx); err != nil {
		return fmt.Errorf("start MCP client: %w", err)
	}
	initReq := mcpgo.InitializeRequest{
		Params: mcpgo.InitializeParams{
			ProtocolVersion: mcpgo.LATEST_PROTOCOL_VERSION,
			ClientInfo: mcpgo.Implementation{
				Name:    "pixiu-aiops",
				Version: "1.0.0",
			},
		},
	}
	if _, err = c.Initialize(runCtx, initReq); err != nil {
		return fmt.Errorf("initialize MCP client: %w", err)
	}
	return fn(runCtx, c)
}

// Connect validates the configuration and performs an MCP initialize
// handshake against the external server.
func Connect(ctx context.Context, cfg ServerConfig) error {
	return withExternalClient(ctx, cfg, func(context.Context, *mcpclient.Client) error { return nil })
}

// ListTools connects to an external MCP server over HTTP and returns its tool catalog.
func ListTools(ctx context.Context, cfg ServerConfig) ([]RemoteTool, error) {
	return ListExternalTools(ctx, cfg)
}

// CallTool invokes a tool on an external MCP server over HTTP.
func CallTool(ctx context.Context, cfg ServerConfig, toolName string, args map[string]interface{}) (string, error) {
	return CallExternalTool(ctx, cfg, toolName, args)
}

// ListExternalTools connects to an external MCP server over HTTP and returns
// its tool catalog.
func ListExternalTools(ctx context.Context, cfg ServerConfig) ([]RemoteTool, error) {
	var tools []RemoteTool
	err := withExternalClient(ctx, cfg, func(ctx context.Context, c *mcpclient.Client) error {
		result, err := c.ListTools(ctx, mcpgo.ListToolsRequest{})
		if err != nil {
			return err
		}
		tools = make([]RemoteTool, 0, len(result.Tools))
		for i := range result.Tools {
			tool := &result.Tools[i]
			schema := json.RawMessage(nil)
			if len(tool.RawInputSchema) > 0 {
				schema = append(json.RawMessage(nil), tool.RawInputSchema...)
			} else if data, marshalErr := json.Marshal(tool.InputSchema); marshalErr == nil {
				schema = data
			}
			risk := RiskRead
			if tool.Annotations.ReadOnlyHint != nil {
				if !*tool.Annotations.ReadOnlyHint {
					risk = RiskWrite
				}
			} else if tool.Annotations.DestructiveHint != nil && *tool.Annotations.DestructiveHint {
				risk = RiskWrite
			}
			tools = append(tools, RemoteTool{
				Name:        tool.Name,
				Description: tool.Description,
				InputSchema: schema,
				Risk:        risk,
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return tools, nil
}

// CallExternalTool invokes a tool on an external MCP server over HTTP and
// returns the combined text output.
func CallExternalTool(ctx context.Context, cfg ServerConfig, toolName string, args map[string]interface{}) (string, error) {
	if strings.TrimSpace(toolName) == "" {
		return "", fmt.Errorf("tool name is required")
	}
	if args == nil {
		args = map[string]interface{}{}
	}
	var output string
	err := withExternalClient(ctx, cfg, func(ctx context.Context, c *mcpclient.Client) error {
		result, err := c.CallTool(ctx, mcpgo.CallToolRequest{
			Params: mcpgo.CallToolParams{
				Name:      toolName,
				Arguments: args,
			},
		})
		if err != nil {
			return err
		}
		text := callToolResultText(result)
		if result.IsError {
			return fmt.Errorf("%s", text)
		}
		output = text
		return nil
	})
	if err != nil {
		return "", err
	}
	return TruncateOutput(output), nil
}

func callToolResultText(result *mcpgo.CallToolResult) string {
	if result == nil {
		return ""
	}
	parts := make([]string, 0, len(result.Content))
	for _, content := range result.Content {
		switch v := content.(type) {
		case mcpgo.TextContent:
			parts = append(parts, v.Text)
		case *mcpgo.TextContent:
			parts = append(parts, v.Text)
		default:
			if data, err := json.Marshal(content); err == nil {
				parts = append(parts, string(data))
			}
		}
	}
	if len(parts) == 0 && result.StructuredContent != nil {
		if data, err := json.Marshal(result.StructuredContent); err == nil {
			parts = append(parts, string(data))
		}
	}
	return strings.Join(parts, "\n")
}
