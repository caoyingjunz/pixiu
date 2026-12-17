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

package types

import "time"

type AiopsProvider struct {
	PixiuMeta `json:",inline"`
	TimeMeta  `json:",inline"`

	Name        string `json:"name"`
	BaseURL     string `json:"base_url"`
	Protocol    string `json:"protocol"`
	Description string `json:"description"`
	MaxTokens   int    `json:"max_tokens"`
	Builtin     bool   `json:"builtin"`
}

type AiopsAccount struct {
	PixiuMeta `json:",inline"`
	TimeMeta  `json:",inline"`

	Name       string         `json:"name"`
	APIKey     string         `json:"api_key"`
	Model      string         `json:"model"`
	ProviderId int64          `json:"provider_id"`
	UserId     int64          `json:"user_id"`
	Provider   *AiopsProvider `json:"provider,omitempty"`
}

type Conversation struct {
	PixiuMeta `json:",inline"`
	TimeMeta  `json:",inline"`

	ProviderId         int64  `json:"provider_id"`
	Provider           string `json:"provider"`
	Model              string `json:"model"`
	Title              string `json:"title"`
	PreviousResponseId string `json:"previous_response_id"`
	History            string `json:"history"`
}

type Execution struct {
	PixiuMeta `json:",inline"`
	TimeMeta  `json:",inline"`

	RequestId    string `json:"request_id"`
	ToolName     string `json:"tool_name"`
	Arguments    string `json:"arguments"`
	Output       string `json:"output"`
	Success      bool   `json:"success"`
	ErrorMessage string `json:"error_message"`
	Duration     int64  `json:"duration"`
}

type Message struct {
	PixiuMeta `json:",inline"`
	TimeMeta  `json:",inline"`

	RequestId       string `json:"request_id"`
	TraceId         string `json:"trace_id"`
	AgentId         int64  `json:"agent_id"`
	ProviderId      int64  `json:"provider_id"`
	ConversationId  int64  `json:"conversation_id"`
	Provider        string `json:"provider"`
	Model           string `json:"model"`
	ResponseId      string `json:"response_id"`
	InputText       string `json:"input_text"`
	OutputText      string `json:"output_text"`
	Success         bool   `json:"success"`
	ErrorMessage    string `json:"error_message"`
	Duration        int64  `json:"duration"`
	InputTokens     int64  `json:"input_tokens"`
	OutputTokens    int64  `json:"output_tokens"`
	TotalTokens     int64  `json:"total_tokens"`
	CachedTokens    int64  `json:"cached_tokens"`
	ReasoningTokens int64  `json:"reasoning_tokens"`
}

type AiopsRespondResponse struct {
	ConversationId int64       `json:"conversation_id"`
	ResponseId     string      `json:"response_id"`
	Text           string      `json:"text"`
	Model          string      `json:"model"`
	Raw            interface{} `json:"raw,omitempty"`
}

type AiopsStreamEvent struct {
	Type           string      `json:"type"`
	Stage          string      `json:"stage,omitempty"`
	Message        string      `json:"message,omitempty"`
	Delta          string      `json:"delta,omitempty"`
	Text           string      `json:"text,omitempty"`
	Model          string      `json:"model,omitempty"`
	ToolName       string      `json:"tool_name,omitempty"`
	ToolCallId     string      `json:"tool_call_id,omitempty"`
	ToolArgs       string      `json:"tool_args,omitempty"`
	ToolOutput     string      `json:"tool_output,omitempty"`
	ConversationId int64       `json:"conversation_id,omitempty"`
	ResponseId     string      `json:"response_id,omitempty"`
	Raw            interface{} `json:"raw,omitempty"`

	// Agent runtime extensions.
	AgentId      int64   `json:"agent_id,omitempty"`
	AgentName    string  `json:"agent_name,omitempty"`
	RunId        int64   `json:"run_id,omitempty"`
	TraceId      string  `json:"trace_id,omitempty"`
	StepId       int64   `json:"step_id,omitempty"`
	ApprovalId   int64   `json:"approval_id,omitempty"`
	ToolRisk     string  `json:"tool_risk,omitempty"`
	Iteration    int     `json:"iteration,omitempty"`
	Status       string  `json:"status,omitempty"`
	Cost         float64 `json:"cost,omitempty"`
	InputTokens  int64   `json:"input_tokens,omitempty"`
	OutputTokens int64   `json:"output_tokens,omitempty"`
	TotalTokens  int64   `json:"total_tokens,omitempty"`
}

type CreateProviderRequest struct {
	Name        string `json:"name" binding:"required"`
	BaseURL     string `json:"base_url" binding:"required,url"`
	Protocol    string `json:"protocol" binding:"required"`
	Description string `json:"description" binding:"omitempty"`
	MaxTokens   int    `json:"max_tokens" binding:"omitempty"`
}

type UpdateProviderRequest struct {
	PixiuMeta `json:",inline"`

	Name        string `json:"name" binding:"required"`
	BaseURL     string `json:"base_url" binding:"required,url"`
	Protocol    string `json:"protocol" binding:"required"`
	Description string `json:"description" binding:"omitempty"`
	MaxTokens   int    `json:"max_tokens" binding:"omitempty"`
}

type CreateAiopsAccountRequest struct {
	Name       string `json:"name" binding:"required"`
	APIKey     string `json:"api_key" binding:"required"`
	Model      string `json:"model" binding:"required"`
	ProviderId int64  `json:"provider_id" binding:"required"`
}

type UpdateAiopsAccountRequest struct {
	PixiuMeta `json:",inline"`

	Name       string `json:"name" binding:"required"`
	APIKey     string `json:"api_key" binding:"omitempty"`
	Model      string `json:"model" binding:"required"`
	ProviderId int64  `json:"provider_id" binding:"required"`
}

type AiopsRespondRequest struct {
	ConversationId int64  `json:"conversation_id"`
	AccountId      int64  `json:"account_id" binding:"required"`
	Input          string `json:"input" binding:"required"`
}

type UpdateConversationRequest struct {
	Title string `json:"title" binding:"required"`
}

type MCPServer struct {
	PixiuMeta `json:",inline"`
	TimeMeta  `json:",inline"`

	Name         string     `json:"name"`
	Description  string     `json:"description"`
	Transport    string     `json:"transport"`
	Endpoint     string     `json:"endpoint"`
	AuthType     string     `json:"auth_type"`
	Enabled      bool       `json:"enabled"`
	ToolFilter   string     `json:"tool_filter,omitempty"`
	Status       string     `json:"status"`
	ErrorMessage string     `json:"error_message,omitempty"`
	LastSyncAt   *time.Time `json:"last_sync_at,omitempty"`
}

type MCPTool struct {
	PixiuMeta `json:",inline"`
	TimeMeta  `json:",inline"`

	ServerId    int64      `json:"server_id"`
	ServerName  string     `json:"server_name,omitempty"`
	Name        string     `json:"name"`
	Description string     `json:"description"`
	InputSchema string     `json:"input_schema"`
	Risk        string     `json:"risk"`
	Enabled     bool       `json:"enabled"`
	LastSeen    *time.Time `json:"last_seen,omitempty"`
}

type CreateMCPServerRequest struct {
	Name        string `json:"name" binding:"required"`
	Description string `json:"description"`
	Transport   string `json:"transport" binding:"required"`
	Endpoint    string `json:"endpoint" binding:"required,url"`
	AuthType    string `json:"auth_type"`
	Credential  string `json:"credential"`
	Enabled     *bool  `json:"enabled"`
	ToolFilter  string `json:"tool_filter"`
}

type UpdateMCPServerRequest struct {
	PixiuMeta `json:",inline"`

	Name        string `json:"name" binding:"required"`
	Description string `json:"description"`
	Transport   string `json:"transport" binding:"required"`
	Endpoint    string `json:"endpoint" binding:"required,url"`
	AuthType    string `json:"auth_type"`
	Credential  string `json:"credential"`
	Enabled     *bool  `json:"enabled"`
	ToolFilter  string `json:"tool_filter"`
}

type MCPToolDescriptor struct {
	Name        string      `json:"name"`
	Description string      `json:"description"`
	Risk        string      `json:"risk"`
	InputSchema interface{} `json:"input_schema"`
	Source      string      `json:"source"`
	Server      string      `json:"server,omitempty"`
}

type AiopsAgent struct {
	PixiuMeta `json:",inline"`
	TimeMeta  `json:",inline"`

	Name           string `json:"name"`
	Description    string `json:"description"`
	Version        int    `json:"version"`
	Scenario       string `json:"scenario"`
	ProviderId     int64  `json:"provider_id"`
	AccountId      int64  `json:"account_id"`
	SystemPrompt   string `json:"system_prompt"`
	ToolsWhitelist string `json:"tools_whitelist"`
	McpServers     string `json:"mcp_servers"`
	Triggers       string `json:"triggers"`
	MaxIterations  int    `json:"max_iterations"`
	TokenBudget    int64  `json:"token_budget"`
	Timeout        int    `json:"timeout"`
	ApprovalPolicy string `json:"approval_policy"`
	MemoryScope    string `json:"memory_scope"`
	Builtin        bool   `json:"builtin"`
	Enabled        bool   `json:"enabled"`
	UserId         int64  `json:"user_id"`
}

type AiopsAgentRun struct {
	PixiuMeta `json:",inline"`
	TimeMeta  `json:",inline"`

	AgentId        int64      `json:"agent_id"`
	AgentName      string     `json:"agent_name"`
	Scenario       string     `json:"scenario"`
	TraceId        string     `json:"trace_id"`
	TriggerType    string     `json:"trigger_type"`
	TriggerRef     string     `json:"trigger_ref"`
	InputText      string     `json:"input_text"`
	OutputText     string     `json:"output_text"`
	Status         string     `json:"status"`
	ErrorMessage   string     `json:"error_message"`
	ProviderId     int64      `json:"provider_id"`
	AccountId      int64      `json:"account_id"`
	Model          string     `json:"model"`
	ConversationId int64      `json:"conversation_id"`
	RequestId      string     `json:"request_id"`
	Iterations     int        `json:"iterations"`
	InputTokens    int64      `json:"input_tokens"`
	OutputTokens   int64      `json:"output_tokens"`
	TotalTokens    int64      `json:"total_tokens"`
	Cost           float64    `json:"cost"`
	Duration       int64      `json:"duration"`
	StartedAt      *time.Time `json:"started_at"`
	FinishedAt     *time.Time `json:"finished_at"`
	ContextData    string     `json:"context_data"`
	UserId         int64      `json:"user_id"`
	Extension      string     `json:"extension"`
}

type AiopsAgentStep struct {
	PixiuMeta `json:",inline"`
	TimeMeta  `json:",inline"`

	RunId        int64  `json:"run_id"`
	TraceId      string `json:"trace_id"`
	AgentId      int64  `json:"agent_id"`
	Seq          int    `json:"seq"`
	Type         string `json:"type"`
	ToolName     string `json:"tool_name"`
	ToolCallId   string `json:"tool_call_id"`
	Arguments    string `json:"arguments"`
	Output       string `json:"output"`
	Success      bool   `json:"success"`
	ErrorMessage string `json:"error_message"`
	Duration     int64  `json:"duration"`
	InputTokens  int64  `json:"input_tokens"`
	OutputTokens int64  `json:"output_tokens"`
	ApprovalId   int64  `json:"approval_id"`
	Status       string `json:"status"`
	Meta         string `json:"meta"`
}

type AiopsApproval struct {
	PixiuMeta `json:",inline"`
	TimeMeta  `json:",inline"`

	RunId        int64      `json:"run_id"`
	StepId       int64      `json:"step_id"`
	AgentId      int64      `json:"agent_id"`
	TraceId      string     `json:"trace_id"`
	ToolName     string     `json:"tool_name"`
	RequestId    string     `json:"request_id"`
	Args         string     `json:"args"`
	ArgsHash     string     `json:"args_hash"`
	Risk         string     `json:"risk"`
	Status       string     `json:"status"`
	ApproverId   int64      `json:"approver_id"`
	ApproverName string     `json:"approver_name"`
	Comment      string     `json:"comment"`
	Token        string     `json:"token,omitempty"`
	ExpiresAt    *time.Time `json:"expires_at"`
	DecidedAt    *time.Time `json:"decided_at"`
	ConsumedAt   *time.Time `json:"consumed_at"`
	UserId       int64      `json:"user_id"`
}

type AiopsAgentRunResult struct {
	Run            *AiopsAgentRun `json:"run"`
	Text           string         `json:"text"`
	Model          string         `json:"model"`
	ResponseId     string         `json:"response_id"`
	ConversationId int64          `json:"conversation_id"`
	Raw            interface{}    `json:"raw,omitempty"`
}

type AiopsAgentRunDetail struct {
	Run       *AiopsAgentRun   `json:"run"`
	Steps     []AiopsAgentStep `json:"steps"`
	Approvals []AiopsApproval  `json:"approvals"`
}

type CreateAiopsAgentRequest struct {
	Name           string `json:"name" binding:"required"`
	Description    string `json:"description"`
	Scenario       string `json:"scenario"`
	ProviderId     int64  `json:"provider_id"`
	AccountId      int64  `json:"account_id"`
	SystemPrompt   string `json:"system_prompt"`
	ToolsWhitelist string `json:"tools_whitelist"`
	McpServers     string `json:"mcp_servers"`
	Triggers       string `json:"triggers"`
	MaxIterations  int    `json:"max_iterations"`
	TokenBudget    int64  `json:"token_budget"`
	Timeout        int    `json:"timeout"`
	ApprovalPolicy string `json:"approval_policy"`
	MemoryScope    string `json:"memory_scope"`
	Enabled        *bool  `json:"enabled"`
}

type UpdateAiopsAgentRequest struct {
	PixiuMeta `json:",inline"`

	Name           string `json:"name" binding:"required"`
	Description    string `json:"description"`
	Scenario       string `json:"scenario"`
	ProviderId     int64  `json:"provider_id"`
	AccountId      int64  `json:"account_id"`
	SystemPrompt   string `json:"system_prompt"`
	ToolsWhitelist string `json:"tools_whitelist"`
	McpServers     string `json:"mcp_servers"`
	Triggers       string `json:"triggers"`
	MaxIterations  int    `json:"max_iterations"`
	TokenBudget    int64  `json:"token_budget"`
	Timeout        int    `json:"timeout"`
	ApprovalPolicy string `json:"approval_policy"`
	MemoryScope    string `json:"memory_scope"`
	Enabled        *bool  `json:"enabled"`
}

type RunAiopsAgentRequest struct {
	Input          string `json:"input" binding:"required"`
	AccountId      int64  `json:"account_id"`
	ConversationId int64  `json:"conversation_id"`
	TriggerType    string `json:"trigger_type"`
}

type AiopsApprovalDecisionRequest struct {
	Comment string `json:"comment"`
}

type AiopsAlertPolicy struct {
	PixiuMeta `json:",inline"`
	TimeMeta  `json:",inline"`

	Enabled        bool   `json:"enabled"`
	CooldownWindow int    `json:"cooldown_window"`
	TokenBudget    int64  `json:"token_budget"`
	Description    string `json:"description"`
}

type UpdateAlertPolicyRequest struct {
	Enabled        *bool   `json:"enabled"`
	CooldownWindow *int    `json:"cooldown_window"`
	TokenBudget    *int64  `json:"token_budget"`
	Description    *string `json:"description"`
}
