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

package model

import (
	"time"

	"github.com/caoyingjunz/pixiu/pkg/db/model/pixiu"
)

const (
	AgentScenarioAssistant     = "assistant"
	AgentScenarioInspection    = "inspection"
	AgentScenarioAlertAnalysis = "alert_analysis"
	AgentScenarioRCA           = "rca"
	AgentScenarioChange        = "change_analysis"
	AgentScenarioCapacity      = "capacity"
	AgentScenarioCustom        = "custom"

	ApprovalPolicyNever         = "never"
	ApprovalPolicyWriteAlways   = "write_always"
	ApprovalPolicyWriteHighRisk = "write_high_risk"

	RunStatusPending         = "pending"
	RunStatusRunning         = "running"
	RunStatusWaitingApproval = "waiting_approval"
	RunStatusSucceeded       = "succeeded"
	RunStatusFailed          = "failed"
	RunStatusCancelled       = "cancelled"

	StepTypePlan     = "plan"
	StepTypeLLM      = "llm"
	StepTypeTool     = "tool"
	StepTypeReflect  = "reflect"
	StepTypeHandoff  = "handoff"
	StepTypeApproval = "approval"

	ApprovalStatusPending  = "pending"
	ApprovalStatusApproved = "approved"
	ApprovalStatusRejected = "rejected"
	ApprovalStatusExpired  = "expired"
	ApprovalStatusConsumed = "consumed"
)

func init() {
	register(&AiopsAgent{}, &AiopsAgentRun{}, &AiopsAgentStep{}, &AiopsApproval{}, &AiopsAlertPolicy{})
}

// AiopsAgent stores one agent definition (builtin scenario agent or custom).
type AiopsAgent struct {
	pixiu.Model

	Name           string `gorm:"column:name;type:varchar(128);not null;uniqueIndex:uk_aiops_agents_name" json:"name"`
	Description    string `gorm:"column:description;type:text" json:"description"`
	Version        int    `gorm:"column:version;not null;default:1" json:"version"`
	Scenario       string `gorm:"column:scenario;type:varchar(32);not null;default:'custom'" json:"scenario"`
	ProviderId     int64  `gorm:"column:provider_id;not null;default:0" json:"provider_id"`
	AccountId      int64  `gorm:"column:account_id;not null;default:0" json:"account_id"`
	SystemPrompt   string `gorm:"column:system_prompt;type:longtext" json:"system_prompt"`
	ToolsWhitelist string `gorm:"column:tools_whitelist;type:text" json:"tools_whitelist"`
	McpServers     string `gorm:"column:mcp_servers;type:text" json:"mcp_servers"`
	Triggers       string `gorm:"column:triggers;type:text" json:"triggers"`
	MaxIterations  int    `gorm:"column:max_iterations;not null;default:15" json:"max_iterations"`
	TokenBudget    int64  `gorm:"column:token_budget;not null;default:0" json:"token_budget"`
	Timeout        int    `gorm:"column:timeout;not null;default:300" json:"timeout"`
	ApprovalPolicy string `gorm:"column:approval_policy;type:varchar(32);not null;default:'write_always'" json:"approval_policy"`
	MemoryScope    string `gorm:"column:memory_scope;type:varchar(32);not null;default:'conversation'" json:"memory_scope"`
	Builtin        bool   `gorm:"column:builtin;not null;default:false" json:"builtin"`
	Enabled        bool   `gorm:"column:enabled;not null;default:true" json:"enabled"`
	UserId         int64  `gorm:"column:user_id;not null;default:0;index:idx_aiops_agents_user_id" json:"user_id"`
}

func (AiopsAgent) TableName() string {
	return "aiops_agents"
}

// AiopsAgentRun records one execution instance of an agent.
type AiopsAgentRun struct {
	pixiu.Model

	AgentId        int64      `gorm:"column:agent_id;not null;index:idx_aiops_agent_runs_agent_id" json:"agent_id"`
	AgentName      string     `gorm:"column:agent_name;type:varchar(128)" json:"agent_name"`
	Scenario       string     `gorm:"column:scenario;type:varchar(32)" json:"scenario"`
	TraceId        string     `gorm:"column:trace_id;type:varchar(64);index:idx_aiops_agent_runs_trace_id" json:"trace_id"`
	TriggerType    string     `gorm:"column:trigger_type;type:varchar(32)" json:"trigger_type"`
	TriggerRef     string     `gorm:"column:trigger_ref;type:varchar(256)" json:"trigger_ref"`
	InputText      string     `gorm:"column:input_text;type:longtext" json:"input_text"`
	OutputText     string     `gorm:"column:output_text;type:longtext" json:"output_text"`
	Status         string     `gorm:"column:status;type:varchar(32);not null;default:'pending';index:idx_aiops_agent_runs_status" json:"status"`
	ErrorMessage   string     `gorm:"column:error_message;type:text" json:"error_message"`
	ProviderId     int64      `gorm:"column:provider_id;not null;default:0" json:"provider_id"`
	AccountId      int64      `gorm:"column:account_id;not null;default:0" json:"account_id"`
	ModelName      string     `gorm:"column:model;type:varchar(128)" json:"model"`
	ConversationId int64      `gorm:"column:conversation_id;not null;default:0;index:idx_aiops_agent_runs_conversation_id" json:"conversation_id"`
	RequestId      string     `gorm:"column:request_id;type:varchar(64);index:idx_aiops_agent_runs_request_id" json:"request_id"`
	Iterations     int        `gorm:"column:iterations;not null;default:0" json:"iterations"`
	InputTokens    int64      `gorm:"column:input_tokens;type:bigint;default:0" json:"input_tokens"`
	OutputTokens   int64      `gorm:"column:output_tokens;type:bigint;default:0" json:"output_tokens"`
	TotalTokens    int64      `gorm:"column:total_tokens;type:bigint;default:0" json:"total_tokens"`
	Cost           float64    `gorm:"column:cost;type:double;default:0" json:"cost"`
	Duration       int64      `gorm:"column:duration;type:bigint;default:0" json:"duration"`
	StartedAt      *time.Time `gorm:"column:started_at;type:datetime" json:"started_at"`
	FinishedAt     *time.Time `gorm:"column:finished_at;type:datetime" json:"finished_at"`
	ContextData    string     `gorm:"column:context_data;type:longtext" json:"context_data"`
	UserId         int64      `gorm:"column:user_id;not null;default:0;index:idx_aiops_agent_runs_user_id" json:"user_id"`
	Extension      string     `gorm:"column:extension;type:text" json:"extension"`
}

func (AiopsAgentRun) TableName() string {
	return "aiops_agent_runs"
}

// AiopsAgentStep records one observable step inside an agent run trace.
type AiopsAgentStep struct {
	pixiu.Model

	RunId        int64  `gorm:"column:run_id;not null;index:idx_aiops_agent_steps_run_id" json:"run_id"`
	TraceId      string `gorm:"column:trace_id;type:varchar(64);index:idx_aiops_agent_steps_trace_id" json:"trace_id"`
	AgentId      int64  `gorm:"column:agent_id;not null;default:0;index:idx_aiops_agent_steps_agent_id" json:"agent_id"`
	Seq          int    `gorm:"column:seq;not null;default:0" json:"seq"`
	Type         string `gorm:"column:type;type:varchar(32);not null" json:"type"`
	ToolName     string `gorm:"column:tool_name;type:varchar(128)" json:"tool_name"`
	ToolCallId   string `gorm:"column:tool_call_id;type:varchar(128)" json:"tool_call_id"`
	Arguments    string `gorm:"column:arguments;type:longtext" json:"arguments"`
	Output       string `gorm:"column:output;type:longtext" json:"output"`
	Success      bool   `gorm:"column:success;not null;default:false" json:"success"`
	ErrorMessage string `gorm:"column:error_message;type:text" json:"error_message"`
	Duration     int64  `gorm:"column:duration;type:bigint;default:0" json:"duration"`
	InputTokens  int64  `gorm:"column:input_tokens;type:bigint;default:0" json:"input_tokens"`
	OutputTokens int64  `gorm:"column:output_tokens;type:bigint;default:0" json:"output_tokens"`
	ApprovalId   int64  `gorm:"column:approval_id;not null;default:0" json:"approval_id"`
	Status       string `gorm:"column:status;type:varchar(32)" json:"status"`
	Meta         string `gorm:"column:meta;type:text" json:"meta"`
}

func (AiopsAgentStep) TableName() string {
	return "aiops_agent_steps"
}

// AiopsApproval stores a human approval decision for a write-risk tool call.
type AiopsApproval struct {
	pixiu.Model

	RunId        int64      `gorm:"column:run_id;not null;index:idx_aiops_approvals_run_id" json:"run_id"`
	StepId       int64      `gorm:"column:step_id;not null;default:0" json:"step_id"`
	AgentId      int64      `gorm:"column:agent_id;not null;default:0" json:"agent_id"`
	TraceId      string     `gorm:"column:trace_id;type:varchar(64);index:idx_aiops_approvals_trace_id" json:"trace_id"`
	ToolName     string     `gorm:"column:tool_name;type:varchar(128);not null" json:"tool_name"`
	RequestId    string     `gorm:"column:request_id;type:varchar(64)" json:"request_id"`
	Args         string     `gorm:"column:args;type:longtext" json:"args"`
	ArgsHash     string     `gorm:"column:args_hash;type:varchar(64);index:idx_aiops_approvals_args_hash" json:"args_hash"`
	Risk         string     `gorm:"column:risk;type:varchar(16);not null;default:'write'" json:"risk"`
	Status       string     `gorm:"column:status;type:varchar(32);not null;default:'pending';index:idx_aiops_approvals_status" json:"status"`
	ApproverId   int64      `gorm:"column:approver_id;not null;default:0" json:"approver_id"`
	ApproverName string     `gorm:"column:approver_name;type:varchar(128)" json:"approver_name"`
	Comment      string     `gorm:"column:comment;type:text" json:"comment"`
	Token        string     `gorm:"column:token;type:varchar(128);index:idx_aiops_approvals_token" json:"token,omitempty"`
	ExpiresAt    *time.Time `gorm:"column:expires_at;type:datetime" json:"expires_at"`
	DecidedAt    *time.Time `gorm:"column:decided_at;type:datetime" json:"decided_at"`
	ConsumedAt   *time.Time `gorm:"column:consumed_at;type:datetime" json:"consumed_at"`
	UserId       int64      `gorm:"column:user_id;not null;default:0" json:"user_id"`
}

func (AiopsApproval) TableName() string {
	return "aiops_approvals"
}

// AiopsAlertPolicy stores the singleton alert AI analysis policy (toggle,
// fingerprint cooldown window in seconds and token budget).
type AiopsAlertPolicy struct {
	pixiu.Model

	Enabled        bool   `gorm:"column:enabled;not null;default:true" json:"enabled"`
	CooldownWindow int    `gorm:"column:cooldown_window;not null;default:600" json:"cooldown_window"`
	TokenBudget    int64  `gorm:"column:token_budget;not null;default:0" json:"token_budget"`
	Description    string `gorm:"column:description;type:text" json:"description"`
}

func (AiopsAlertPolicy) TableName() string {
	return "aiops_alert_policies"
}
