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

// Package agent implements the Pixiu agent runtime: a ReAct loop over MCP
// tools with token/iteration/time budgets, trace + step persistence, SSE event
// emission and a human approval gate for write-risk tools.
package agent

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"k8s.io/klog/v2"

	"github.com/caoyingjunz/pixiu/api/server/httputils"
	"github.com/caoyingjunz/pixiu/pkg/aiops/guard"
	"github.com/caoyingjunz/pixiu/pkg/aiops/llm"
	"github.com/caoyingjunz/pixiu/pkg/aiops/mcp"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/types"
)

const (
	defaultMaxIterations   = 15
	maxIterationsLimit     = 50
	defaultTimeoutSeconds  = 300
	defaultApprovalTimeout = 10 * time.Minute
	defaultApprovalPoll    = 400 * time.Millisecond
)

var (
	errApprovalExpired  = errors.New("approval expired")
	errApprovalRejected = errors.New("approval rejected")
	// ErrQuotaExceeded indicates the user's token/run quota was exhausted.
	ErrQuotaExceeded = errors.New("aiops quota exceeded")
)

// RunRequest describes one agent execution.
type RunRequest struct {
	Agent          *model.AiopsAgent
	Account        *model.AiopsAccount
	Provider       *model.AiopsProvider
	Input          string
	TriggerType    string
	TriggerRef     string
	RequestId      string
	ConversationId int64
	History        []llm.ChatMessage
	ExtraContext   string
	User           *model.User
	Emit           func(*types.AiopsStreamEvent) error
	// SkipMessageRecord lets callers (assistant conversation flow) persist the
	// compatibility messages record themselves after resolving conversation id.
	SkipMessageRecord bool
}

// RunResult is the outcome of one agent execution.
type RunResult struct {
	Run            *model.AiopsAgentRun
	Text           string
	ResponseId     string
	Raw            map[string]any
	Model          string
	ConversationId int64
	Usage          llm.Usage
	Iterations     int
}

// Runtime executes agents against the MCP registry and an LLM provider.
type Runtime struct {
	factory    db.ShareDaoFactory
	registry   *mcp.Registry
	httpClient *http.Client

	mu      sync.Mutex
	cancels map[int64]context.CancelFunc

	approvalPollInterval time.Duration
	approvalWaitTimeout  time.Duration
	guardEnabled         bool
}

// NewRuntime creates a Runtime bound to the given DAO factory and MCP registry.
func NewRuntime(factory db.ShareDaoFactory, registry *mcp.Registry) *Runtime {
	return &Runtime{
		factory:              factory,
		registry:             registry,
		httpClient:           &http.Client{},
		cancels:              make(map[int64]context.CancelFunc),
		approvalPollInterval: defaultApprovalPoll,
		approvalWaitTimeout:  defaultApprovalTimeout,
		guardEnabled:         true,
	}
}

// SetGuardEnabled toggles tool-output redaction and untrusted-data wrapping.
// It defaults to enabled.
func (r *Runtime) SetGuardEnabled(enabled bool) {
	r.guardEnabled = enabled
}

func (r *Runtime) registerCancel(runId int64, cancel context.CancelFunc) {
	r.mu.Lock()
	r.cancels[runId] = cancel
	r.mu.Unlock()
}

func (r *Runtime) unregisterCancel(runId int64) {
	r.mu.Lock()
	delete(r.cancels, runId)
	r.mu.Unlock()
}

// Cancel stops an in-flight run by id. When the run is not executing in this
// process it falls back to persisting the cancelled state for running rows.
func (r *Runtime) Cancel(ctx context.Context, runId int64) error {
	if ctx == nil {
		ctx = context.Background()
	}
	r.mu.Lock()
	cancel := r.cancels[runId]
	r.mu.Unlock()
	if cancel != nil {
		cancel()
		return nil
	}
	persistCtx := persistContext(ctx)
	run, err := r.factory.Aiops().AgentRun().Get(persistCtx, runId)
	if err != nil {
		return err
	}
	if run == nil || isTerminalRunStatus(run.Status) {
		return nil
	}
	now := time.Now()
	updates := map[string]any{
		"status":        model.RunStatusCancelled,
		"error_message": "cancelled by user",
		"finished_at":   &now,
	}
	if err := r.factory.Aiops().AgentRun().UpdateWithoutVersion(persistCtx, runId, updates); err != nil {
		return err
	}
	r.expireRunApprovals(persistCtx, runId)
	return nil
}

func (r *Runtime) expireRunApprovals(ctx context.Context, runId int64) {
	approvals, err := r.factory.Aiops().Approval().List(ctx,
		db.WithAiopsRunId(runId), db.WithAiopsApprovalStatus(model.ApprovalStatusPending))
	if err != nil {
		klog.Errorf("failed to list pending approvals for run(%d): %v", runId, err)
		return
	}
	for i := range approvals {
		if err := r.factory.Aiops().Approval().UpdateWithoutVersion(ctx, approvals[i].Id, map[string]any{
			"status": model.ApprovalStatusExpired,
		}); err != nil {
			klog.Errorf("failed to expire approval(%d) for run(%d): %v", approvals[i].Id, runId, err)
		}
	}
}

func isTerminalRunStatus(status string) bool {
	switch status {
	case model.RunStatusSucceeded, model.RunStatusFailed, model.RunStatusCancelled:
		return true
	default:
		return false
	}
}

// Run executes the agent ReAct loop until it produces a final answer, hits a
// budget/timeout/iteration limit, or is cancelled.
func (r *Runtime) Run(ctx context.Context, req *RunRequest) (*RunResult, error) {
	if req == nil || req.Agent == nil {
		return nil, fmt.Errorf("agent is required")
	}
	if req.Account == nil {
		return nil, fmt.Errorf("ai account is required")
	}
	if req.Provider == nil {
		return nil, fmt.Errorf("ai provider is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	persistCtx := persistContext(ctx)

	user := req.User
	if user == nil {
		if current, err := httputils.GetUserFromContext(ctx); err == nil && current != nil {
			user = current
		}
	}
	if user == nil {
		root, err := r.factory.User().GetRoot(persistCtx)
		if err != nil {
			return nil, fmt.Errorf("resolve run user: %w", err)
		}
		if root == nil {
			return nil, fmt.Errorf("root user not found")
		}
		user = root
	}
	execCtx := httputils.WithUserContext(ctx, user)

	agentObj := req.Agent
	quotas := r.loadRunQuotas(persistCtx, user.Id, agentObj.Id)
	if err := r.checkQuotasBeforeCall(persistCtx, quotas); err != nil {
		return nil, err
	}
	account := req.Account
	provider := req.Provider
	modelName := account.ModelName
	if modelName == "" {
		modelName = "default"
	}

	protocol := llm.NormalizeProtocol(provider.Protocol)
	endpoint, err := llm.ResolveEndpoint(protocol, provider.BaseURL)
	if err != nil {
		return nil, err
	}
	client := &llm.Client{
		HTTPClient: r.httpClient,
		Protocol:   protocol,
		Endpoint:   endpoint,
		APIKey:     account.APIKey,
		Model:      modelName,
		MaxTokens:  provider.MaxTokens,
	}

	traceID := newTraceID()
	now := time.Now()
	triggerType := strings.TrimSpace(req.TriggerType)
	if triggerType == "" {
		triggerType = "manual"
	}
	run, err := r.factory.Aiops().AgentRun().Create(persistCtx, &model.AiopsAgentRun{
		AgentId:        agentObj.Id,
		AgentName:      agentObj.Name,
		Scenario:       agentObj.Scenario,
		TraceId:        traceID,
		TriggerType:    triggerType,
		TriggerRef:     req.TriggerRef,
		InputText:      req.Input,
		Status:         model.RunStatusRunning,
		ProviderId:     provider.Id,
		AccountId:      account.Id,
		ModelName:      modelName,
		ConversationId: req.ConversationId,
		RequestId:      req.RequestId,
		StartedAt:      &now,
		UserId:         user.Id,
	})
	if err != nil {
		return nil, fmt.Errorf("create agent run: %w", err)
	}

	timeout := time.Duration(agentObj.Timeout) * time.Second
	if timeout <= 0 {
		timeout = defaultTimeoutSeconds * time.Second
	}
	runCtx, cancel := context.WithTimeout(execCtx, timeout)
	r.registerCancel(run.Id, cancel)
	defer func() {
		r.unregisterCancel(run.Id)
		cancel()
	}()

	emit := func(ev *types.AiopsStreamEvent) {
		if ev == nil {
			return
		}
		if ev.AgentId == 0 {
			ev.AgentId = agentObj.Id
		}
		if ev.AgentName == "" {
			ev.AgentName = agentObj.Name
		}
		if ev.RunId == 0 {
			ev.RunId = run.Id
		}
		if ev.TraceId == "" {
			ev.TraceId = traceID
		}
		if req.Emit != nil {
			_ = req.Emit(ev)
		}
	}

	maxIterations := agentObj.MaxIterations
	if maxIterations <= 0 {
		maxIterations = defaultMaxIterations
	}
	if maxIterations > maxIterationsLimit {
		maxIterations = maxIterationsLimit
	}

	available := r.availableTools(agentObj, user)

	// 构造可用的 tool map
	toolMap := make(map[string]mcp.Tool, len(available))
	toolNames := make([]string, 0, len(available))
	specs := make([]llm.ToolSpec, 0, len(available))
	for _, tool := range available {
		toolMap[tool.Name] = tool
		toolNames = append(toolNames, tool.Name)
		specs = append(specs, llm.ToolSpec{
			Name:        tool.Name,
			Description: tool.Description,
			Parameters:  tool.InputSchema,
		})
	}

	rec := &stepRecorder{r: r, ctx: persistCtx, run: run, traceID: traceID}
	planPayload, _ := json.Marshal(map[string]any{
		"goal":           truncateText(req.Input, 500),
		"tools":          toolNames,
		"max_iterations": maxIterations,
	})
	planStep := rec.create(model.StepTypePlan, "completed", "", "", "", string(planPayload), true, "", 0, 0, 0, 0, "")
	emit(&types.AiopsStreamEvent{
		Type:    "plan",
		Stage:   "plan",
		Message: "已生成执行计划",
		StepId:  planStep.Id,
		Text:    string(planPayload),
	})
	emit(&types.AiopsStreamEvent{
		Type:           "agent_start",
		Stage:          "started",
		Message:        "智能体开始执行",
		Status:         model.RunStatusRunning,
		Model:          modelName,
		ConversationId: run.ConversationId,
	})

	systemPrompt := strings.TrimSpace(agentObj.SystemPrompt)
	if systemPrompt == "" {
		systemPrompt = DefaultSystemPrompt(agentObj.Scenario)
	} else {
		if !strings.Contains(systemPrompt, UntrustedDataInstruction) {
			systemPrompt = systemPrompt + "\n" + UntrustedDataInstruction
		}
		if !strings.Contains(systemPrompt, InternalDetailInstruction) {
			systemPrompt = systemPrompt + "\n" + InternalDetailInstruction
		}
		if agentObj.Scenario == model.AgentScenarioAssistant {
			if !strings.Contains(systemPrompt, MultiClusterInstruction) {
				systemPrompt = systemPrompt + "\n" + MultiClusterInstruction
			}
			if !strings.Contains(systemPrompt, SectionHeadingInstruction) {
				systemPrompt = systemPrompt + "\n" + SectionHeadingInstruction
			}
			if !strings.Contains(systemPrompt, MetricsChartInstruction) {
				systemPrompt = systemPrompt + "\n" + MetricsChartInstruction
			}
			if !strings.Contains(systemPrompt, DataUncertaintyInstruction) {
				systemPrompt = systemPrompt + "\n" + DataUncertaintyInstruction
			}
			if !strings.Contains(systemPrompt, FormattedCodeInstruction) {
				systemPrompt = systemPrompt + "\n" + FormattedCodeInstruction
			}
			if !strings.Contains(systemPrompt, AnswerModeInstruction) {
				systemPrompt = systemPrompt + "\n" + AnswerModeInstruction
			}
			if !strings.Contains(systemPrompt, LogQueryInstruction) {
				systemPrompt = systemPrompt + "\n" + LogQueryInstruction
			}
		}
		if !strings.Contains(systemPrompt, ObservabilityInstruction) {
			systemPrompt = systemPrompt + "\n" + ObservabilityInstruction
		}
	}

	messages := make([]llm.ChatMessage, 0, len(req.History)+3)
	// 添加提示词
	messages = append(messages, llm.ChatMessage{Role: llm.RoleSystem, Content: systemPrompt})
	if strings.TrimSpace(req.ExtraContext) != "" {
		messages = append(messages, llm.ChatMessage{Role: llm.RoleSystem, Content: req.ExtraContext})
	}
	for _, h := range req.History {
		if strings.TrimSpace(string(h.Role)) == "" || strings.TrimSpace(h.Content) == "" {
			continue
		}
		messages = append(messages, h)
	}
	// 会话消息（含执行过程中的记录）
	messages = append(messages, llm.ChatMessage{Role: llm.RoleUser, Content: req.Input})

	var (
		totalUsage llm.Usage
		iterations int
	)

	type runOutcome struct {
		text       string
		responseID string
		raw        map[string]any
	}

	execute := func() (*runOutcome, error) {
		// ReAct = Reasoning（推理）+ Acting（行动）
		// 这是 Agent Runtime 的 ReAct 主循环：每一轮迭代 = 一次「模型思考决策（可能调工具）→ 执行工具 → 把结果回灌上下文」
		// 最多循环 maxIterations（默认 15）轮
		for iteration := 1; iteration <= maxIterations; iteration++ {
			if err := runCtx.Err(); err != nil {
				return nil, err
			}
			iterations = iteration
			emit(&types.AiopsStreamEvent{
				Type:      "status",
				Stage:     "model",
				Message:   "AI 正在生成分析内容",
				Model:     modelName,
				Iteration: iteration,
			})
			if err := r.checkQuotasBeforeCall(persistCtx, quotas); err != nil {
				return nil, err
			}

			start := time.Now()
			turn, callErr := client.Stream(runCtx, messages, specs, func(delta string) {
				emit(&types.AiopsStreamEvent{
					Type:      "delta",
					Stage:     "message",
					Delta:     delta,
					Iteration: iteration,
				})
			})
			duration := time.Since(start)
			if callErr != nil {
				rec.create(model.StepTypeLLM, "failed", "", "", "", "", false, callErr.Error(), duration, 0, 0, 0, "")
				return nil, fmt.Errorf("model call failed: %w", callErr)
			}

			usage := turn.Usage.Normalize()
			totalUsage = totalUsage.Add(usage)
			rec.create(model.StepTypeLLM, "completed", "", "", "", truncateText(turn.Text, 4000), true, "", duration, usage.InputTokens, usage.OutputTokens, 0, "")
			if quotaErr := r.recordQuotaUsage(persistCtx, quotas, usage.TotalTokens); quotaErr != nil {
				return nil, quotaErr
			}
			if agentObj.TokenBudget > 0 && totalUsage.TotalTokens > agentObj.TokenBudget {
				return nil, fmt.Errorf("token budget exceeded: used %d > budget %d", totalUsage.TotalTokens, agentObj.TokenBudget)
			}

			messages = append(messages, llm.ChatMessage{
				Role:      llm.RoleAssistant,
				Content:   turn.Text,
				ToolCalls: turn.ToolCalls,
			})

			// 业内通用做法，模型没有要求调用任何工具，也就是它认为已有信息足够、直接给出了答复，无需继续循环
			if len(turn.ToolCalls) == 0 {
				return &runOutcome{text: turn.Text, responseID: turn.ResponseId, raw: turn.Raw}, nil
			}

			for _, call := range turn.ToolCalls {
				if err := runCtx.Err(); err != nil {
					return nil, err
				}
				outcome := r.executeToolCall(runCtx, persistCtx, rec, req, emit, toolMap, call)
				content := outcome.output
				if content == "" {
					if outcome.errMsg != "" {
						content = jsonFailure(outcome.errMsg)
					} else {
						content = `{"success":true,"output":""}`
					}
				}
				messages = append(messages, llm.ChatMessage{
					Role:       llm.RoleTool,
					ToolCallID: call.ID,
					Name:       call.Name,
					Content:    content,
				})
			}

			if iteration == maxIterations {
				return nil, fmt.Errorf("agent exceeded max iterations (%d) without final answer", maxIterations)
			}
			reflectPayload, _ := json.Marshal(map[string]any{
				"iteration":    iteration,
				"tool_calls":   len(turn.ToolCalls),
				"total_tokens": totalUsage.TotalTokens,
			})
			reflectStep := rec.create(model.StepTypeReflect, "completed", "", "", "", string(reflectPayload), true, "", 0, 0, 0, 0, "")
			emit(&types.AiopsStreamEvent{
				Type:        "reflect",
				Stage:       "reflect",
				Message:     "已完成本轮工具调用，继续分析",
				StepId:      reflectStep.Id,
				Iteration:   iteration,
				TotalTokens: totalUsage.TotalTokens,
			})
		}
		return nil, fmt.Errorf("agent exceeded max iterations (%d)", maxIterations)
	}

	outcome, execErr := execute()
	finished := time.Now()
	duration := finished.Sub(now)
	status := model.RunStatusSucceeded
	var finalErr error
	if execErr != nil {
		switch {
		case errors.Is(execErr, context.Canceled) || errors.Is(runCtx.Err(), context.Canceled):
			status = model.RunStatusCancelled
			finalErr = fmt.Errorf("agent run cancelled")
		case errors.Is(execErr, context.DeadlineExceeded) || errors.Is(runCtx.Err(), context.DeadlineExceeded):
			status = model.RunStatusFailed
			finalErr = fmt.Errorf("agent run timeout after %s", timeout)
		default:
			status = model.RunStatusFailed
			finalErr = execErr
		}
		// Respect explicit cancellation requests even if the underlying error is wrapped.
		if ctx.Err() == nil && runCtx.Err() == context.Canceled {
			status = model.RunStatusCancelled
			finalErr = fmt.Errorf("agent run cancelled")
		}
	}

	var (
		text       string
		responseID string
		raw        map[string]any
	)
	if outcome != nil {
		text = outcome.text
		responseID = outcome.responseID
		raw = outcome.raw
	}

	updates := map[string]any{
		"status":        status,
		"iterations":    iterations,
		"input_tokens":  totalUsage.InputTokens,
		"output_tokens": totalUsage.OutputTokens,
		"total_tokens":  totalUsage.TotalTokens,
		"cost":          0,
		"duration":      duration.Milliseconds(),
		"finished_at":   &finished,
	}
	if outcome != nil {
		updates["output_text"] = text
		if contextData, err := json.Marshal(map[string]any{"response_id": responseID}); err == nil {
			updates["context_data"] = string(contextData)
		}
	}
	if finalErr != nil {
		updates["error_message"] = truncateText(finalErr.Error(), 2000)
		// Preserve partial output when the loop was interrupted after some steps.
		if outcome != nil {
			updates["output_text"] = text
		}
	}
	if err := r.factory.Aiops().AgentRun().UpdateWithoutVersion(persistCtx, run.Id, updates); err != nil {
		klog.Errorf("failed to update agent run(%d): %v", run.Id, err)
	}
	if status == model.RunStatusCancelled {
		r.expireRunApprovals(persistCtx, run.Id)
	}

	run.Status = status
	run.Iterations = iterations
	run.InputTokens = totalUsage.InputTokens
	run.OutputTokens = totalUsage.OutputTokens
	run.TotalTokens = totalUsage.TotalTokens
	run.Duration = duration.Milliseconds()
	run.FinishedAt = &finished
	run.OutputText = text
	if finalErr != nil {
		run.ErrorMessage = truncateText(finalErr.Error(), 2000)
	}

	if !req.SkipMessageRecord {
		var msgUserID int64
		var msgUserName string
		if req.User != nil {
			msgUserID = req.User.Id
			msgUserName = req.User.Name
		}
		message := &model.Message{
			UserId:          msgUserID,
			UserName:        msgUserName,
			RequestId:       req.RequestId,
			TraceId:         traceID,
			AgentId:         agentObj.Id,
			ProviderId:      provider.Id,
			ConversationId:  run.ConversationId,
			Provider:        provider.Name,
			ModelName:       modelName,
			ResponseId:      responseID,
			InputText:       truncateText(req.Input, 8000),
			OutputText:      truncateText(text, 8000),
			Success:         finalErr == nil,
			Duration:        duration.Milliseconds(),
			InputTokens:     totalUsage.InputTokens,
			OutputTokens:    totalUsage.OutputTokens,
			TotalTokens:     totalUsage.TotalTokens,
			CachedTokens:    totalUsage.CachedTokens,
			ReasoningTokens: totalUsage.ReasoningTokens,
		}
		if finalErr != nil {
			message.ErrorMessage = truncateText(finalErr.Error(), 8000)
		}
		msgCtx, cancelMsg := context.WithTimeout(context.Background(), 3*time.Second)
		if _, err := r.factory.Aiops().Message().Create(msgCtx, message); err != nil {
			klog.Errorf("failed to create ai message record for agent run(%d): %v", run.Id, err)
		}
		cancelMsg()
	}

	endEvent := &types.AiopsStreamEvent{
		Type:           "agent_end",
		Stage:          "completed",
		Message:        "智能体执行完成",
		Status:         status,
		Model:          modelName,
		ConversationId: run.ConversationId,
		ResponseId:     responseID,
		Text:           text,
		Iteration:      iterations,
		InputTokens:    totalUsage.InputTokens,
		OutputTokens:   totalUsage.OutputTokens,
		TotalTokens:    totalUsage.TotalTokens,
		Cost:           0,
	}
	if finalErr != nil {
		endEvent.Stage = "failed"
		endEvent.Message = finalErr.Error()
		if status == model.RunStatusCancelled {
			endEvent.Stage = "cancelled"
		}
	}
	emit(endEvent)

	result := &RunResult{
		Run:            run,
		Text:           text,
		ResponseId:     responseID,
		Raw:            raw,
		Model:          modelName,
		ConversationId: run.ConversationId,
		Usage:          totalUsage,
		Iterations:     iterations,
	}
	if finalErr != nil {
		return result, finalErr
	}
	return result, nil
}

type toolCallOutcome struct {
	output  string
	errMsg  string
	success bool
}

func (r *Runtime) executeToolCall(
	runCtx context.Context,
	persistCtx context.Context,
	rec *stepRecorder,
	req *RunRequest,
	emit func(*types.AiopsStreamEvent),
	toolMap map[string]mcp.Tool,
	call llm.ToolCall,
) toolCallOutcome {
	start := time.Now()
	tool, ok := toolMap[call.Name]
	if !ok {
		errMsg := fmt.Sprintf("tool %s is not available for this agent", call.Name)
		step := rec.create(model.StepTypeTool, "failed", call.Name, call.ID, call.Arguments, "", false, errMsg, time.Since(start), 0, 0, 0, "")
		emit(&types.AiopsStreamEvent{
			Type:       "tool_start",
			Stage:      "tool",
			Message:    fmt.Sprintf("AI 正在执行工具 %s", call.Name),
			ToolName:   call.Name,
			ToolCallId: call.ID,
			ToolArgs:   truncateText(call.Arguments, 2000),
			StepId:     step.Id,
		})
		emit(&types.AiopsStreamEvent{
			Type:       "tool_result",
			Stage:      "tool",
			Message:    fmt.Sprintf("工具 %s 不可用", call.Name),
			ToolName:   call.Name,
			ToolCallId: call.ID,
			ToolArgs:   truncateText(call.Arguments, 2000),
			ToolOutput: jsonFailure(errMsg),
			StepId:     step.Id,
		})
		return toolCallOutcome{output: jsonFailure(errMsg), errMsg: errMsg}
	}

	approvalID := int64(0)
	if tool.Risk == mcp.RiskWrite {
		policy := strings.TrimSpace(req.Agent.ApprovalPolicy)
		if policy == "" {
			policy = model.ApprovalPolicyWriteAlways
		}
		if policy == model.ApprovalPolicyNever {
			errMsg := fmt.Sprintf("write tool %s is disabled by approval policy %s", call.Name, policy)
			step := rec.create(model.StepTypeTool, "failed", call.Name, call.ID, call.Arguments, "", false, errMsg, time.Since(start), 0, 0, 0, "")
			emit(&types.AiopsStreamEvent{
				Type:       "tool_start",
				Stage:      "tool",
				Message:    fmt.Sprintf("AI 正在执行工具 %s", call.Name),
				ToolName:   call.Name,
				ToolCallId: call.ID,
				ToolArgs:   truncateText(call.Arguments, 2000),
				ToolRisk:   string(tool.Risk),
				StepId:     step.Id,
			})
			emit(&types.AiopsStreamEvent{
				Type:       "tool_result",
				Stage:      "tool",
				Message:    fmt.Sprintf("工具 %s 被审批策略拒绝", call.Name),
				ToolName:   call.Name,
				ToolCallId: call.ID,
				ToolArgs:   truncateText(call.Arguments, 2000),
				ToolOutput: jsonFailure(errMsg),
				ToolRisk:   string(tool.Risk),
				StepId:     step.Id,
			})
			return toolCallOutcome{output: jsonFailure(errMsg), errMsg: errMsg}
		}

		approvedID, approvalErr := r.requestApproval(runCtx, persistCtx, rec, req, emit, tool, call)
		if approvalErr != nil {
			errMsg := fmt.Sprintf("tool %s approval not granted: %v", call.Name, approvalErr)
			step := rec.create(model.StepTypeTool, "failed", call.Name, call.ID, call.Arguments, "", false, errMsg, time.Since(start), 0, 0, approvedID, "")
			emit(&types.AiopsStreamEvent{
				Type:       "tool_start",
				Stage:      "tool",
				Message:    fmt.Sprintf("AI 正在执行工具 %s", call.Name),
				ToolName:   call.Name,
				ToolCallId: call.ID,
				ToolArgs:   truncateText(call.Arguments, 2000),
				ToolRisk:   string(tool.Risk),
				ApprovalId: approvedID,
				StepId:     step.Id,
			})
			emit(&types.AiopsStreamEvent{
				Type:       "tool_result",
				Stage:      "tool",
				Message:    fmt.Sprintf("工具 %s 未获审批", call.Name),
				ToolName:   call.Name,
				ToolCallId: call.ID,
				ToolArgs:   truncateText(call.Arguments, 2000),
				ToolOutput: jsonFailure(errMsg),
				ToolRisk:   string(tool.Risk),
				ApprovalId: approvedID,
				StepId:     step.Id,
			})
			return toolCallOutcome{output: jsonFailure(errMsg), errMsg: errMsg}
		}
		approvalID = approvedID
	}

	emit(&types.AiopsStreamEvent{
		Type:       "tool_start",
		Stage:      "tool",
		Message:    fmt.Sprintf("AI 正在执行工具 %s", call.Name),
		ToolName:   call.Name,
		ToolCallId: call.ID,
		ToolArgs:   truncateText(call.Arguments, 2000),
		ToolRisk:   string(tool.Risk),
		ApprovalId: approvalID,
	})

	rawArgs := json.RawMessage(strings.TrimSpace(call.Arguments))
	if len(rawArgs) == 0 {
		rawArgs = json.RawMessage(`{}`)
	}
	execStart := time.Now()
	rawOutput, execErr := r.registry.Execute(runCtx, call.Name, rawArgs)
	duration := time.Since(execStart)

	success := true
	errMsg := ""
	output := rawOutput
	if execErr != nil {
		success = false
		errMsg = execErr.Error()
		output = ""
	} else {
		var parsed mcp.ExecuteResult
		if err := json.Unmarshal([]byte(rawOutput), &parsed); err == nil {
			if !parsed.Success {
				success = false
				errMsg = parsed.Error
			} else {
				output = parsed.Output
			}
		}
	}

	if r.guardEnabled {
		if errMsg != "" {
			errMsg = guard.Redact(errMsg)
		}
		output = guard.Redact(output)
		if guard.ContainsInjection(output) {
			klog.Warningf("tool %s output contains potential prompt injection (run=%d)", call.Name, rec.run.Id)
		}
	}

	status := "completed"
	if !success {
		status = "failed"
	}
	step := rec.create(model.StepTypeTool, status, call.Name, call.ID, call.Arguments, output, success, errMsg, duration, 0, 0, approvalID, "")
	emit(&types.AiopsStreamEvent{
		Type:       "tool_result",
		Stage:      "tool",
		Message:    toolResultMessage(call.Name, success),
		ToolName:   call.Name,
		ToolCallId: call.ID,
		ToolArgs:   truncateText(call.Arguments, 2000),
		ToolOutput: truncateText(output, 4000),
		ToolRisk:   string(tool.Risk),
		ApprovalId: approvalID,
		StepId:     step.Id,
	})

	auditOutput := output
	if !success {
		if rawOutput != "" {
			auditOutput = rawOutput
		} else {
			auditOutput = errMsg
		}
	}
	execUserID := rec.run.UserId
	execUserName := ""
	if req.User != nil {
		if execUserID == 0 {
			execUserID = req.User.Id
		}
		execUserName = req.User.Name
	}
	if _, err := r.factory.Aiops().Execution().Create(persistCtx, &model.Execution{
		UserId:         execUserID,
		UserName:       execUserName,
		RequestId:      req.RequestId,
		TraceId:        rec.traceID,
		AgentId:        rec.run.AgentId,
		ProviderId:     rec.run.ProviderId,
		ConversationId: rec.run.ConversationId,
		Provider:       req.Provider.Name,
		ModelName:      rec.run.ModelName,
		ToolName:       call.Name,
		CallId:         call.ID,
		Arguments:      truncateText(call.Arguments, 8000),
		Output:         truncateText(auditOutput, 8000),
		Success:        success,
		ErrorMessage:   truncateText(errMsg, 8000),
		Duration:       duration.Milliseconds(),
	}); err != nil {
		klog.Errorf("failed to create ai execution record for run(%d) tool(%s): %v", rec.run.Id, call.Name, err)
	}

	content := output
	if !success {
		if rawOutput != "" {
			content = rawOutput
		} else {
			content = jsonFailure(errMsg)
		}
	}
	// Tool output is untrusted: redact, neutralize and envelope it before it is
	// handed back to the LLM as a tool message.
	if r.guardEnabled {
		content = guard.WrapUntrusted(content)
	}
	return toolCallOutcome{output: content, errMsg: errMsg, success: success}
}

func toolResultMessage(toolName string, success bool) string {
	if success {
		return fmt.Sprintf("工具 %s 执行完成", toolName)
	}
	return fmt.Sprintf("工具 %s 执行失败", toolName)
}

func (r *Runtime) requestApproval(
	runCtx context.Context,
	persistCtx context.Context,
	rec *stepRecorder,
	req *RunRequest,
	emit func(*types.AiopsStreamEvent),
	tool mcp.Tool,
	call llm.ToolCall,
) (int64, error) {
	argsHash := sha256Hex(call.Arguments)
	approvalStep := rec.create(model.StepTypeApproval, "pending", call.Name, call.ID, call.Arguments, "", false, "", 0, 0, 0, 0, "")
	approval, err := r.factory.Aiops().Approval().Create(persistCtx, &model.AiopsApproval{
		RunId:     rec.run.Id,
		StepId:    approvalStep.Id,
		AgentId:   rec.run.AgentId,
		TraceId:   rec.traceID,
		ToolName:  call.Name,
		RequestId: req.RequestId,
		Args:      call.Arguments,
		ArgsHash:  argsHash,
		Risk:      string(tool.Risk),
		Status:    model.ApprovalStatusPending,
		UserId:    rec.run.UserId,
	})
	if err != nil {
		return 0, fmt.Errorf("create approval: %w", err)
	}
	if err := r.factory.Aiops().AgentStep().UpdateWithoutVersion(persistCtx, approvalStep.Id, map[string]any{
		"approval_id": approval.Id,
	}); err != nil {
		klog.Warningf("failed to bind approval(%d) to step(%d): %v", approval.Id, approvalStep.Id, err)
	}

	emit(&types.AiopsStreamEvent{
		Type:       "approval_required",
		Stage:      "approval",
		Message:    fmt.Sprintf("工具 %s 需要人工审批", call.Name),
		StepId:     approvalStep.Id,
		ApprovalId: approval.Id,
		ToolName:   call.Name,
		ToolCallId: call.ID,
		ToolArgs:   truncateText(call.Arguments, 2000),
		ToolRisk:   string(tool.Risk),
	})

	_ = r.factory.Aiops().AgentRun().UpdateWithoutVersion(persistCtx, rec.run.Id, map[string]any{
		"status": model.RunStatusWaitingApproval,
	})
	rec.run.Status = model.RunStatusWaitingApproval
	emit(&types.AiopsStreamEvent{
		Type:       "status",
		Stage:      "waiting_approval",
		Message:    "等待人工审批",
		Status:     model.RunStatusWaitingApproval,
		ApprovalId: approval.Id,
		StepId:     approvalStep.Id,
	})

	waitStart := time.Now()
	_, waitErr := r.waitForApproval(runCtx, persistCtx, approval.Id, rec.run.Id, call, argsHash)
	_ = r.factory.Aiops().AgentRun().UpdateWithoutVersion(persistCtx, rec.run.Id, map[string]any{
		"status": model.RunStatusRunning,
	})
	rec.run.Status = model.RunStatusRunning

	if waitErr != nil {
		stepStatus := "rejected"
		switch {
		case errors.Is(waitErr, errApprovalExpired):
			stepStatus = "expired"
		case errors.Is(waitErr, context.Canceled), errors.Is(waitErr, context.DeadlineExceeded),
			errors.Is(waitErr, errApprovalRejected):
			if errors.Is(waitErr, errApprovalRejected) {
				stepStatus = "rejected"
			} else {
				stepStatus = "cancelled"
			}
		}
		_ = r.factory.Aiops().AgentStep().UpdateWithoutVersion(persistCtx, approvalStep.Id, map[string]any{
			"status":        stepStatus,
			"success":       false,
			"error_message": waitErr.Error(),
			"duration":      time.Since(waitStart).Milliseconds(),
		})
		return approval.Id, waitErr
	}
	_ = r.factory.Aiops().AgentStep().UpdateWithoutVersion(persistCtx, approvalStep.Id, map[string]any{
		"status":   "approved",
		"success":  true,
		"output":   "approved",
		"duration": time.Since(waitStart).Milliseconds(),
	})
	return approval.Id, nil
}

func (r *Runtime) waitForApproval(
	runCtx context.Context,
	persistCtx context.Context,
	approvalID, runID int64,
	call llm.ToolCall,
	argsHash string,
) (*model.AiopsApproval, error) {
	interval := r.approvalPollInterval
	if interval <= 0 {
		interval = defaultApprovalPoll
	}
	waitTimeout := r.approvalWaitTimeout
	if waitTimeout <= 0 {
		waitTimeout = defaultApprovalTimeout
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	timer := time.NewTimer(waitTimeout)
	defer timer.Stop()

	for {
		select {
		case <-runCtx.Done():
			return nil, runCtx.Err()
		case <-timer.C:
			r.expireApproval(persistCtx, approvalID)
			return nil, errApprovalExpired
		case <-ticker.C:
			approval, err := r.factory.Aiops().Approval().Get(persistCtx, approvalID)
			if err != nil {
				klog.Errorf("failed to get approval(%d): %v", approvalID, err)
				continue
			}
			if approval == nil {
				return nil, fmt.Errorf("approval %d not found", approvalID)
			}
			if approval.RunId != runID || approval.ToolName != call.Name || approval.ArgsHash != argsHash {
				return nil, fmt.Errorf("approval %d binding mismatch", approvalID)
			}
			switch approval.Status {
			case model.ApprovalStatusPending:
				if approval.ExpiresAt != nil && time.Now().After(*approval.ExpiresAt) {
					r.expireApproval(persistCtx, approvalID)
					return nil, errApprovalExpired
				}
			case model.ApprovalStatusApproved:
				consumed, err := r.factory.Aiops().Approval().Consume(persistCtx, approvalID)
				if err != nil {
					return nil, fmt.Errorf("consume approval: %w", err)
				}
				if !consumed {
					return nil, errApprovalExpired
				}
				return approval, nil
			case model.ApprovalStatusRejected:
				return nil, errApprovalRejected
			case model.ApprovalStatusExpired:
				return nil, errApprovalExpired
			case model.ApprovalStatusConsumed:
				return nil, fmt.Errorf("approval %d already consumed", approvalID)
			}
		}
	}
}

func (r *Runtime) expireApproval(ctx context.Context, approvalID int64) {
	approval, err := r.factory.Aiops().Approval().Get(ctx, approvalID)
	if err != nil || approval == nil || approval.Status != model.ApprovalStatusPending {
		return
	}
	if err := r.factory.Aiops().Approval().UpdateWithoutVersion(ctx, approvalID, map[string]any{
		"status": model.ApprovalStatusExpired,
	}); err != nil {
		klog.Errorf("failed to expire approval(%d): %v", approvalID, err)
	}
}

func (r *Runtime) availableTools(agent *model.AiopsAgent, user *model.User) []mcp.Tool {
	if r.registry == nil || user == nil || agent == nil {
		return nil
	}
	all := r.registry.SchemasFor(user)
	whitelist := parseStringList(agent.ToolsWhitelist)
	allowAllNames := len(whitelist) == 0 || containsString(whitelist, "*")
	mcpServers := parseStringList(agent.McpServers)
	allowAllServers := len(mcpServers) == 0 || containsString(mcpServers, "*")
	policy := strings.TrimSpace(agent.ApprovalPolicy)
	if policy == "" {
		policy = model.ApprovalPolicyWriteAlways
	}

	result := make([]mcp.Tool, 0, len(all))
	for _, tool := range all {
		if tool.Risk == mcp.RiskWrite && policy == model.ApprovalPolicyNever {
			continue
		}
		if !allowAllNames && !containsString(whitelist, tool.Name) {
			continue
		}
		if tool.Source == mcp.SourceExternal && !allowAllServers && !containsString(mcpServers, tool.ServerName) {
			continue
		}
		result = append(result, tool)
	}
	return result
}

type stepRecorder struct {
	r       *Runtime
	ctx     context.Context
	run     *model.AiopsAgentRun
	traceID string
	seq     int
}

func (s *stepRecorder) create(
	typ, status, toolName, callID, args, output string,
	success bool, errMsg string, duration time.Duration,
	inputTokens, outputTokens int64, approvalID int64, meta string,
) *model.AiopsAgentStep {
	s.seq++
	step := &model.AiopsAgentStep{
		RunId:        s.run.Id,
		TraceId:      s.traceID,
		AgentId:      s.run.AgentId,
		Seq:          s.seq,
		Type:         typ,
		ToolName:     toolName,
		ToolCallId:   callID,
		Arguments:    truncateText(args, 8000),
		Output:       truncateText(output, 8000),
		Success:      success,
		ErrorMessage: truncateText(errMsg, 2000),
		Duration:     duration.Milliseconds(),
		InputTokens:  inputTokens,
		OutputTokens: outputTokens,
		ApprovalId:   approvalID,
		Status:       status,
		Meta:         meta,
	}
	created, err := s.r.factory.Aiops().AgentStep().Create(s.ctx, step)
	if err != nil {
		klog.Errorf("failed to create agent step(run=%d seq=%d type=%s): %v", s.run.Id, step.Seq, typ, err)
		return step
	}
	return created
}

func newTraceID() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}

func persistContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return context.WithoutCancel(ctx)
}

func sha256Hex(text string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(text)))
	return hex.EncodeToString(sum[:])
}

func truncateText(text string, max int) string {
	text = strings.TrimSpace(text)
	if max <= 0 {
		return ""
	}
	runes := []rune(text)
	if len(runes) <= max {
		return text
	}
	return string(runes[:max])
}

func jsonFailure(message string) string {
	data, err := json.Marshal(map[string]any{"success": false, "error": message})
	if err != nil {
		return fmt.Sprintf(`{"success":false,"error":%q}`, message)
	}
	return string(data)
}

func parseStringList(value string) []string {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	var items []string
	if err := json.Unmarshal([]byte(value), &items); err == nil {
		return normalizeStringList(items)
	}
	fields := strings.FieldsFunc(value, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	})
	return normalizeStringList(fields)
}

func normalizeStringList(items []string) []string {
	result := make([]string, 0, len(items))
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item != "" {
			result = append(result, item)
		}
	}
	return result
}

func containsString(items []string, target string) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}
	return false
}
