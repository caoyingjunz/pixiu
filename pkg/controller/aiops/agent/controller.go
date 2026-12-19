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

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-contrib/requestid"
	"github.com/gin-gonic/gin"
	"k8s.io/klog/v2"

	apierrors "github.com/caoyingjunz/pixiu/api/server/errors"
	"github.com/caoyingjunz/pixiu/cmd/app/config"
	agentruntime "github.com/caoyingjunz/pixiu/pkg/aiops/agent"
	"github.com/caoyingjunz/pixiu/pkg/aiops/llm"
	controllerutil "github.com/caoyingjunz/pixiu/pkg/controller/util"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/types"
	"github.com/caoyingjunz/pixiu/pkg/util/encryptutil"
	utilerrors "github.com/caoyingjunz/pixiu/pkg/util/errors"
)

const (
	// BuiltinAgentAssistant is the name of the builtin chat/assistant agent.
	BuiltinAgentAssistant = model.AgentScenarioAssistant
	// BuiltinAgentInspection is the name of the builtin daily inspection agent.
	BuiltinAgentInspection = model.AgentScenarioInspection
	// BuiltinAgentAlertAnalysis is the name of the builtin alert analysis agent.
	BuiltinAgentAlertAnalysis = model.AgentScenarioAlertAnalysis
	// BuiltinAgentRCA is the name of the builtin root cause analysis agent.
	BuiltinAgentRCA = "rca"
	// BuiltinAgentChangeAnalysis is the name of the builtin change analysis agent.
	BuiltinAgentChangeAnalysis = "change_analysis"
	// BuiltinAgentCapacity is the name of the builtin capacity analysis agent.
	BuiltinAgentCapacity = "capacity"

	defaultMaxIterations = 15
	maxIterationsLimit   = 50
	defaultTimeout       = 300
	maxTimeout           = 3600
)

type Interface interface {
	Create(ctx context.Context, req *types.CreateAiopsAgentRequest) error
	Update(ctx context.Context, req *types.UpdateAiopsAgentRequest) error
	Delete(ctx context.Context, id int64) error
	Get(ctx context.Context, id int64) (*types.AiopsAgent, error)
	List(ctx context.Context, listOption types.ListOptions) (interface{}, error)

	Run(ctx context.Context, agentId int64, req *types.RunAiopsAgentRequest, emit func(*types.AiopsStreamEvent) error) (*types.AiopsAgentRunResult, error)
	GetRun(ctx context.Context, runId int64) (*types.AiopsAgentRunDetail, error)
	ListRuns(ctx context.Context, agentId int64, listOption types.ListOptions) (interface{}, error)

	EnsureBuiltin(ctx context.Context) error
	RunBuiltin(ctx context.Context, name, input, triggerType, triggerRef, extraContext string, emit func(*types.AiopsStreamEvent) error) (*agentruntime.RunResult, error)
}

type controller struct {
	cc      config.Config
	factory db.ShareDaoFactory
	runtime *agentruntime.Runtime
	cipher  *encryptutil.Cipher
}

func New(cfg config.Config, f db.ShareDaoFactory, rt *agentruntime.Runtime) Interface {
	return &controller{
		cc:      cfg,
		factory: f,
		runtime: rt,
		cipher:  encryptutil.NewCipher(encryptutil.SaltAIOpsAccount, cfg),
	}
}

func (c *controller) Create(ctx context.Context, req *types.CreateAiopsAgentRequest) error {
	user, err := controllerutil.CurrentUser(ctx)
	if err != nil {
		return err
	}
	scenario, policy, maxIterations, timeout, err := validateAgentFields(
		req.Name, req.Scenario, req.ApprovalPolicy, req.MaxIterations, req.TokenBudget, req.Timeout)
	if err != nil {
		return err
	}
	if err = c.validateModelRef(ctx, user, req.ProviderId, req.AccountId); err != nil {
		return err
	}
	name := strings.TrimSpace(req.Name)
	if err = c.ensureNameAvailable(ctx, name, 0); err != nil {
		return err
	}

	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	memoryScope := strings.TrimSpace(req.MemoryScope)
	if memoryScope == "" {
		memoryScope = "conversation"
	}
	if _, err = c.factory.Aiops().Agent().Create(ctx, &model.AiopsAgent{
		Name:           name,
		Description:    strings.TrimSpace(req.Description),
		Version:        1,
		Scenario:       scenario,
		ProviderId:     req.ProviderId,
		AccountId:      req.AccountId,
		SystemPrompt:   req.SystemPrompt,
		ToolsWhitelist: req.ToolsWhitelist,
		McpServers:     req.McpServers,
		Triggers:       req.Triggers,
		MaxIterations:  maxIterations,
		TokenBudget:    req.TokenBudget,
		Timeout:        timeout,
		ApprovalPolicy: policy,
		MemoryScope:    memoryScope,
		Builtin:        false,
		Enabled:        enabled,
		UserId:         user.Id,
	}); err != nil {
		klog.Errorf("failed to create aiops agent: %v", err)
		return apierrors.ErrServerInternal
	}
	return nil
}

func (c *controller) Update(ctx context.Context, req *types.UpdateAiopsAgentRequest) error {
	user, err := controllerutil.CurrentUser(ctx)
	if err != nil {
		return err
	}
	scenario, policy, maxIterations, timeout, err := validateAgentFields(
		req.Name, req.Scenario, req.ApprovalPolicy, req.MaxIterations, req.TokenBudget, req.Timeout)
	if err != nil {
		return err
	}
	old, err := c.factory.Aiops().Agent().Get(ctx, req.Id)
	if err != nil {
		klog.Errorf("failed to get aiops agent(%d): %v", req.Id, err)
		return apierrors.ErrServerInternal
	}
	if old == nil {
		return apierrors.NewError(fmt.Errorf("agent not found"), http.StatusNotFound)
	}
	if err = ensureAgentWritable(user, old); err != nil {
		return err
	}
	if err = c.validateModelRef(ctx, user, req.ProviderId, req.AccountId); err != nil {
		return err
	}
	name := strings.TrimSpace(req.Name)
	if err = c.ensureNameAvailable(ctx, name, req.Id); err != nil {
		return err
	}

	enabled := old.Enabled
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	memoryScope := strings.TrimSpace(req.MemoryScope)
	if memoryScope == "" {
		memoryScope = old.MemoryScope
		if memoryScope == "" {
			memoryScope = "conversation"
		}
	}
	updates := map[string]interface{}{
		"name":            name,
		"description":     strings.TrimSpace(req.Description),
		"scenario":        scenario,
		"provider_id":     req.ProviderId,
		"account_id":      req.AccountId,
		"system_prompt":   req.SystemPrompt,
		"tools_whitelist": req.ToolsWhitelist,
		"mcp_servers":     req.McpServers,
		"triggers":        req.Triggers,
		"max_iterations":  maxIterations,
		"token_budget":    req.TokenBudget,
		"timeout":         timeout,
		"approval_policy": policy,
		"memory_scope":    memoryScope,
		"enabled":         enabled,
		"version":         old.Version + 1,
	}
	if err = c.factory.Aiops().Agent().Update(ctx, req.Id, req.ResourceVersion, updates); err != nil {
		if utilerrors.IsRecordNotFound(err) {
			return apierrors.NewError(fmt.Errorf("agent not found or resource version conflict"), http.StatusConflict)
		}
		klog.Errorf("failed to update aiops agent(%d): %v", req.Id, err)
		return apierrors.ErrServerInternal
	}
	return nil
}

func (c *controller) Delete(ctx context.Context, id int64) error {
	user, err := controllerutil.CurrentUser(ctx)
	if err != nil {
		return err
	}
	old, err := c.factory.Aiops().Agent().Get(ctx, id)
	if err != nil {
		klog.Errorf("failed to get aiops agent(%d): %v", id, err)
		return apierrors.ErrServerInternal
	}
	if old == nil {
		return apierrors.NewError(fmt.Errorf("agent not found"), http.StatusNotFound)
	}
	if err = ensureAgentWritable(user, old); err != nil {
		return err
	}
	if err = c.factory.Aiops().Agent().Delete(ctx, id); err != nil {
		if utilerrors.IsRecordNotFound(err) {
			return apierrors.NewError(fmt.Errorf("agent not found"), http.StatusNotFound)
		}
		klog.Errorf("failed to delete aiops agent(%d): %v", id, err)
		return apierrors.ErrServerInternal
	}
	return nil
}

func (c *controller) Get(ctx context.Context, id int64) (*types.AiopsAgent, error) {
	user, err := controllerutil.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	object, err := c.factory.Aiops().Agent().Get(ctx, id)
	if err != nil {
		klog.Errorf("failed to get aiops agent(%d): %v", id, err)
		return nil, apierrors.ErrServerInternal
	}
	if object == nil {
		return nil, apierrors.NewError(fmt.Errorf("agent not found"), http.StatusNotFound)
	}
	if !canReadAgent(user, object) {
		return nil, apierrors.NewError(fmt.Errorf("agent not found"), http.StatusNotFound)
	}
	return modelToType(object), nil
}

func (c *controller) List(ctx context.Context, listOption types.ListOptions) (interface{}, error) {
	user, err := controllerutil.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	listOption.SetDefaultPageOption()

	opts := []db.Options{
		db.WithNameLike(listOption.NameSelector),
		db.WithAiopsAgentScenario(listOption.Scenario),
		db.WithAiopsAgentVisibility(user.Role == model.RoleRoot, user.Id),
	}
	if listOption.Enabled != nil {
		opts = append(opts, db.WithEnabled(*listOption.Enabled))
	}
	if user.Role == model.RoleRoot && listOption.UserId != 0 {
		opts = append(opts, db.WithUser(listOption.UserId))
	}

	total, err := c.factory.Aiops().Agent().Count(ctx, opts...)
	if err != nil {
		klog.Errorf("failed to count aiops agents: %v", err)
		return nil, apierrors.ErrServerInternal
	}
	offset := (listOption.Page - 1) * listOption.Limit
	opts = append(opts, db.WithModifyOrderByDesc(), db.WithOffset(offset), db.WithLimit(listOption.Limit))
	objects, err := c.factory.Aiops().Agent().List(ctx, opts...)
	if err != nil {
		klog.Errorf("failed to list aiops agents: %v", err)
		return nil, apierrors.ErrServerInternal
	}

	items := make([]types.AiopsAgent, 0, len(objects))
	for i := range objects {
		items = append(items, *modelToType(&objects[i]))
	}
	return types.PageResult{
		PageRequest: types.PageRequest{Page: listOption.Page, Limit: listOption.Limit},
		Total:       total,
		Items:       items,
	}, nil
}

func (c *controller) Run(
	ctx context.Context,
	agentId int64,
	req *types.RunAiopsAgentRequest,
	emit func(*types.AiopsStreamEvent) error,
) (*types.AiopsAgentRunResult, error) {
	user, err := controllerutil.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	agentObj, err := c.factory.Aiops().Agent().Get(ctx, agentId)
	if err != nil {
		klog.Errorf("failed to get aiops agent(%d): %v", agentId, err)
		return nil, apierrors.ErrServerInternal
	}
	if agentObj == nil {
		return nil, apierrors.NewError(fmt.Errorf("agent not found"), http.StatusNotFound)
	}

	// 管理员可以执行所有的智能体，普通用户只可以执行自己的智能体
	if !canReadAgent(user, agentObj) {
		return nil, apierrors.NewError(fmt.Errorf("agent not found"), http.StatusNotFound)
	}
	if !agentObj.Enabled {
		return nil, apierrors.NewError(fmt.Errorf("agent %s is disabled", agentObj.Name), http.StatusBadRequest)
	}
	if strings.TrimSpace(req.Input) == "" {
		return nil, apierrors.NewError(fmt.Errorf("input is required"), http.StatusBadRequest)
	}

	accountId := req.AccountId
	if accountId == 0 {
		accountId = agentObj.AccountId
	}
	account, provider, err := c.resolveAccount(ctx, user, accountId, true)
	if err != nil {
		return nil, err
	}

	var history []llm.ChatMessage
	if req.ConversationId > 0 {
		conversation, convErr := c.factory.Aiops().Conversation().Get(ctx, req.ConversationId)
		if convErr != nil {
			klog.Errorf("failed to get ai conversation(%d): %v", req.ConversationId, convErr)
			return nil, apierrors.ErrServerInternal
		}
		if conversation == nil {
			return nil, apierrors.NewError(fmt.Errorf("ai conversation not found"), http.StatusNotFound)
		}
		history = conversationHistory(conversation.History)
	}

	triggerType := strings.TrimSpace(req.TriggerType)
	if triggerType == "" {
		triggerType = "manual"
	}
	result, runErr := c.runtime.Run(ctx, &agentruntime.RunRequest{
		Agent:          agentObj,
		Account:        account,
		Provider:       provider,
		Input:          req.Input,
		TriggerType:    triggerType,
		TriggerRef:     fmt.Sprintf("agent:%d", agentObj.Id),
		RequestId:      requestIDFromContext(ctx),
		ConversationId: req.ConversationId,
		History:        history,
		User:           user,
		Emit:           emit,
	})
	if runErr != nil {
		if errors.Is(runErr, agentruntime.ErrQuotaExceeded) {
			return runtimeResultToType(result), apierrors.NewError(fmt.Errorf("agent run failed: %w", runErr), http.StatusTooManyRequests)
		}
		return runtimeResultToType(result), apierrors.NewError(fmt.Errorf("agent run failed: %w", runErr), http.StatusBadGateway)
	}
	return runtimeResultToType(result), nil
}

func (c *controller) ListRuns(ctx context.Context, agentId int64, listOption types.ListOptions) (interface{}, error) {
	user, err := controllerutil.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	agentObj, err := c.factory.Aiops().Agent().Get(ctx, agentId)
	if err != nil {
		klog.Errorf("failed to get aiops agent(%d): %v", agentId, err)
		return nil, apierrors.ErrServerInternal
	}
	if agentObj == nil || !canReadAgent(user, agentObj) {
		return nil, apierrors.NewError(fmt.Errorf("agent not found"), http.StatusNotFound)
	}
	listOption.SetDefaultPageOption()

	opts := []db.Options{
		db.WithAiopsAgentId(agentId),
		db.WithAiopsRunStatus(listOption.RunStatus),
	}
	if user.Role != model.RoleRoot && user.Role != model.RoleAdmin {
		opts = append(opts, db.WithUser(user.Id))
	}
	total, err := c.factory.Aiops().AgentRun().Count(ctx, opts...)
	if err != nil {
		klog.Errorf("failed to count agent runs for agent(%d): %v", agentId, err)
		return nil, apierrors.ErrServerInternal
	}
	offset := (listOption.Page - 1) * listOption.Limit
	opts = append(opts, db.WithOrderByDesc(), db.WithOffset(offset), db.WithLimit(listOption.Limit))
	objects, err := c.factory.Aiops().AgentRun().List(ctx, opts...)
	if err != nil {
		klog.Errorf("failed to list agent runs for agent(%d): %v", agentId, err)
		return nil, apierrors.ErrServerInternal
	}
	items := make([]types.AiopsAgentRun, 0, len(objects))
	for i := range objects {
		items = append(items, *runToType(&objects[i]))
	}
	return types.PageResult{
		PageRequest: types.PageRequest{Page: listOption.Page, Limit: listOption.Limit},
		Total:       total,
		Items:       items,
	}, nil
}

func (c *controller) GetRun(ctx context.Context, runId int64) (*types.AiopsAgentRunDetail, error) {
	user, err := controllerutil.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	run, err := c.factory.Aiops().AgentRun().Get(ctx, runId)
	if err != nil {
		klog.Errorf("failed to get agent run(%d): %v", runId, err)
		return nil, apierrors.ErrServerInternal
	}
	if run == nil || !canReadRun(user, run) {
		return nil, apierrors.NewError(fmt.Errorf("agent run not found"), http.StatusNotFound)
	}

	steps, err := c.factory.Aiops().AgentStep().List(ctx, db.WithAiopsRunId(runId), db.WithSeqAsc())
	if err != nil {
		klog.Errorf("failed to list agent steps for run(%d): %v", runId, err)
		return nil, apierrors.ErrServerInternal
	}
	approvals, err := c.factory.Aiops().Approval().List(ctx, db.WithAiopsRunId(runId), db.WithOrderByASC())
	if err != nil {
		klog.Errorf("failed to list agent approvals for run(%d): %v", runId, err)
		return nil, apierrors.ErrServerInternal
	}

	detail := &types.AiopsAgentRunDetail{
		Run:       runToType(run),
		Steps:     make([]types.AiopsAgentStep, 0, len(steps)),
		Approvals: make([]types.AiopsApproval, 0, len(approvals)),
	}
	for i := range steps {
		detail.Steps = append(detail.Steps, *stepToType(&steps[i]))
	}
	for i := range approvals {
		detail.Approvals = append(detail.Approvals, *approvalToType(&approvals[i]))
	}
	return detail, nil
}

// EnsureBuiltin seeds the builtin scenario agents (assistant, inspection,
// alert_analysis). Existing rows are left untouched so user customizations of
// enabled/policy fields survive restarts.
func (c *controller) EnsureBuiltin(ctx context.Context) error {
	builtins := []model.AiopsAgent{
		{
			Name:           BuiltinAgentAssistant,
			Description:    "Pixiu 容器平台内置智能助手（小P）",
			Version:        1,
			Scenario:       model.AgentScenarioAssistant,
			SystemPrompt:   agentruntime.DefaultSystemPrompt(model.AgentScenarioAssistant),
			ToolsWhitelist: "",
			MaxIterations:  defaultMaxIterations,
			Timeout:        defaultTimeout,
			ApprovalPolicy: model.ApprovalPolicyWriteAlways,
			MemoryScope:    "conversation",
			Builtin:        true,
			Enabled:        true,
			UserId:         0,
		},
		{
			Name:           BuiltinAgentInspection,
			Description:    "Pixiu 平台内置 Kubernetes 集群巡检智能体",
			Version:        1,
			Scenario:       model.AgentScenarioInspection,
			SystemPrompt:   agentruntime.DefaultSystemPrompt(model.AgentScenarioInspection),
			ToolsWhitelist: `["list_clusters","query_resources","get_events","query_metrics","get_pod_logs","query_logs","run_diagnostic","query_metrics_range"]`,
			Triggers:       `["cron"]`,
			MaxIterations:  defaultMaxIterations,
			Timeout:        defaultTimeout,
			ApprovalPolicy: model.ApprovalPolicyNever,
			MemoryScope:    "none",
			Builtin:        true,
			Enabled:        true,
			UserId:         0,
		},
		{
			Name:           BuiltinAgentAlertAnalysis,
			Description:    "Pixiu 平台内置告警分析智能体",
			Version:        1,
			Scenario:       model.AgentScenarioAlertAnalysis,
			SystemPrompt:   agentruntime.DefaultSystemPrompt(model.AgentScenarioAlertAnalysis),
			ToolsWhitelist: `["list_clusters","list_alerts","query_resources","get_events","query_metrics","get_pod_logs","query_logs","describe_change","run_diagnostic","query_metrics_range"]`,
			Triggers:       `["alert"]`,
			MaxIterations:  defaultMaxIterations,
			Timeout:        defaultTimeout,
			ApprovalPolicy: model.ApprovalPolicyNever,
			MemoryScope:    "none",
			Builtin:        true,
			Enabled:        true,
			UserId:         0,
		},
		{
			Name:           BuiltinAgentRCA,
			Description:    "Pixiu 平台内置根因分析（RCA）智能体",
			Version:        1,
			Scenario:       model.AgentScenarioRCA,
			SystemPrompt:   agentruntime.DefaultSystemPrompt(model.AgentScenarioRCA),
			ToolsWhitelist: `["list_clusters","list_alerts","query_resources","get_events","query_metrics","get_pod_logs","query_logs","run_diagnostic","query_metrics_range"]`,
			Triggers:       `[]`,
			MaxIterations:  defaultMaxIterations,
			Timeout:        defaultTimeout,
			ApprovalPolicy: model.ApprovalPolicyNever,
			MemoryScope:    "none",
			Builtin:        true,
			Enabled:        true,
			UserId:         0,
		},
		{
			Name:           BuiltinAgentChangeAnalysis,
			Description:    "Pixiu 平台内置变更分析智能体",
			Version:        1,
			Scenario:       model.AgentScenarioChange,
			SystemPrompt:   agentruntime.DefaultSystemPrompt(model.AgentScenarioChange),
			ToolsWhitelist: `["list_clusters","query_resources","get_events","query_metrics","get_pod_logs","query_logs","describe_change","run_diagnostic","query_metrics_range"]`,
			Triggers:       `[]`,
			MaxIterations:  defaultMaxIterations,
			Timeout:        defaultTimeout,
			ApprovalPolicy: model.ApprovalPolicyNever,
			MemoryScope:    "none",
			Builtin:        true,
			Enabled:        true,
			UserId:         0,
		},
		{
			Name:           BuiltinAgentCapacity,
			Description:    "Pixiu 平台内置容量分析智能体",
			Version:        1,
			Scenario:       model.AgentScenarioCapacity,
			SystemPrompt:   agentruntime.DefaultSystemPrompt(model.AgentScenarioCapacity),
			ToolsWhitelist: `["list_clusters","query_resources","get_events","query_metrics","run_diagnostic"]`,
			Triggers:       `[]`,
			MaxIterations:  defaultMaxIterations,
			Timeout:        defaultTimeout,
			ApprovalPolicy: model.ApprovalPolicyNever,
			MemoryScope:    "none",
			Builtin:        true,
			Enabled:        true,
			UserId:         0,
		},
	}
	for i := range builtins {
		item := builtins[i]
		existing, err := c.factory.Aiops().Agent().List(ctx, db.WithName(item.Name))
		if err != nil {
			return fmt.Errorf("check builtin agent %s: %w", item.Name, err)
		}
		if len(existing) > 0 {
			updates := map[string]interface{}{}
			// 内置助手默认身份/提示词升级：仅当存量仍为旧默认提示词时同步，避免覆盖用户自定义
			if item.Name == BuiltinAgentAssistant &&
				(strings.Contains(existing[0].SystemPrompt, "你是 Pixiu 平台里的中文 Kubernetes 运维助手") ||
					strings.Contains(existing[0].SystemPrompt, "你是 Pixiu 容器平台的智能小助")) {
				updates["system_prompt"] = item.SystemPrompt
				updates["description"] = item.Description
			}
			// 告警分析默认提示词升级：仅当存量仍是旧版默认提示词时同步
			if item.Name == BuiltinAgentAlertAnalysis &&
				strings.Contains(existing[0].SystemPrompt, "输出结构固定为：1) 告警解读") {
				updates["system_prompt"] = item.SystemPrompt
			}
			// 知识库已下线：清理内置智能体存量提示词/白名单中的 search_runbook 与知识库引用
			if strings.Contains(existing[0].SystemPrompt, "search_runbook") || strings.Contains(existing[0].SystemPrompt, "知识库") {
				updates["system_prompt"] = item.SystemPrompt
			}
			whitelist := existing[0].ToolsWhitelist
			if strings.Contains(whitelist, `"search_runbook"`) {
				whitelist = strings.ReplaceAll(whitelist, `,"search_runbook"`, "")
				whitelist = strings.ReplaceAll(whitelist, `"search_runbook",`, "")
				whitelist = strings.ReplaceAll(whitelist, `"search_runbook"`, "")
				updates["tools_whitelist"] = whitelist
			}
			// 日志数据源查询工具上线：已包含 get_pod_logs 的内置智能体补充 query_logs 白名单
			if strings.Contains(whitelist, `"get_pod_logs"`) && !strings.Contains(whitelist, `"query_logs"`) {
				whitelist = strings.Replace(whitelist, `"get_pod_logs"`, `"get_pod_logs","query_logs"`, 1)
				updates["tools_whitelist"] = whitelist
			}
			if len(updates) > 0 {
				if err = c.factory.Aiops().Agent().Update(ctx, existing[0].Id, existing[0].ResourceVersion, updates); err != nil {
					return fmt.Errorf("update builtin agent %s: %w", item.Name, err)
				}
			}
			continue
		}
		if _, err = c.factory.Aiops().Agent().Create(ctx, &item); err != nil {
			return fmt.Errorf("create builtin agent %s: %w", item.Name, err)
		}
	}
	return nil
}

// RunBuiltin executes a builtin scenario agent on behalf of the platform
// (cron jobs / alert engine hooks). It resolves the run account from the agent
// definition, then the root user's first account, then any available account.
func (c *controller) RunBuiltin(
	ctx context.Context,
	name, input, triggerType, triggerRef, extraContext string,
	emit func(*types.AiopsStreamEvent) error,
) (*agentruntime.RunResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	agents, err := c.factory.Aiops().Agent().List(ctx, db.WithName(name))
	if err != nil {
		return nil, fmt.Errorf("resolve builtin agent %s: %w", name, err)
	}
	var agentObj *model.AiopsAgent
	for i := range agents {
		if agents[i].Builtin {
			agentObj = &agents[i]
			break
		}
	}
	if agentObj == nil {
		return nil, fmt.Errorf("builtin agent %s not found", name)
	}
	if !agentObj.Enabled {
		return nil, fmt.Errorf("builtin agent %s is disabled", name)
	}
	account, provider, err := c.resolveBuiltinAccount(ctx, agentObj)
	if err != nil {
		return nil, err
	}
	root, _ := c.factory.User().GetRoot(ctx)
	return c.runtime.Run(ctx, &agentruntime.RunRequest{
		Agent:             agentObj,
		Account:           account,
		Provider:          provider,
		Input:             input,
		TriggerType:       triggerType,
		TriggerRef:        triggerRef,
		ExtraContext:      extraContext,
		User:              root,
		SkipMessageRecord: false,
		Emit:              emit,
	})
}

func (c *controller) resolveAccount(
	ctx context.Context,
	user *model.User,
	accountId int64,
	requireOwner bool,
) (*model.AiopsAccount, *model.AiopsProvider, error) {
	if accountId == 0 {
		accounts, err := c.factory.Aiops().Account().List(ctx, db.WithUser(user.Id))
		if err != nil {
			klog.Errorf("failed to list ai accounts for user(%d): %v", user.Id, err)
			return nil, nil, apierrors.ErrServerInternal
		}
		if len(accounts) == 0 && user.Role == model.RoleRoot {
			accounts, err = c.factory.Aiops().Account().List(ctx)
			if err != nil {
				klog.Errorf("failed to list ai accounts: %v", err)
				return nil, nil, apierrors.ErrServerInternal
			}
		}
		if len(accounts) == 0 {
			return nil, nil, apierrors.NewError(fmt.Errorf("ai account is required"), http.StatusBadRequest)
		}
		accountId = accounts[0].Id
	}

	account, err := c.factory.Aiops().Account().Get(ctx, accountId)
	if err != nil {
		klog.Errorf("failed to get ai account(%d): %v", accountId, err)
		return nil, nil, apierrors.ErrServerInternal
	}
	if account == nil {
		return nil, nil, apierrors.NewError(fmt.Errorf("ai account not found"), http.StatusNotFound)
	}
	if requireOwner && account.UserId != user.Id && user.Role != model.RoleRoot {
		return nil, nil, apierrors.NewError(fmt.Errorf("ai account is not accessible"), http.StatusForbidden)
	}
	provider, err := c.factory.Aiops().Provider().Get(ctx, account.ProviderId)
	if err != nil {
		klog.Errorf("failed to get ai provider(%d): %v", account.ProviderId, err)
		return nil, nil, apierrors.ErrServerInternal
	}
	if provider == nil {
		return nil, nil, apierrors.NewError(fmt.Errorf("ai provider not found"), http.StatusNotFound)
	}
	// api_key 以密文落库，调用 AI 服务前需解密为明文。
	plaintextAPIKey, err := c.cipher.DecryptOrPlain(account.APIKey)
	if err != nil {
		klog.Errorf("failed to decrypt ai account(%d) api key: %v", account.Id, err)
		return nil, nil, apierrors.ErrServerInternal
	}
	account.APIKey = plaintextAPIKey
	return account, provider, nil
}

func (c *controller) resolveBuiltinAccount(
	ctx context.Context,
	agentObj *model.AiopsAgent,
) (*model.AiopsAccount, *model.AiopsProvider, error) {
	findAccount := func() (*model.AiopsAccount, error) {
		accountId := agentObj.AccountId
		if accountId > 0 {
			return c.factory.Aiops().Account().Get(ctx, accountId)
		}
		if root, err := c.factory.User().GetRoot(ctx); err == nil && root != nil {
			accounts, listErr := c.factory.Aiops().Account().List(ctx, db.WithUser(root.Id))
			if listErr != nil {
				return nil, listErr
			}
			if len(accounts) > 0 {
				return &accounts[0], nil
			}
		}
		accounts, err := c.factory.Aiops().Account().List(ctx)
		if err != nil {
			return nil, err
		}
		if len(accounts) == 0 {
			return nil, nil
		}
		return &accounts[0], nil
	}

	account, err := findAccount()
	if err != nil {
		return nil, nil, fmt.Errorf("resolve ai account for builtin agent %s: %w", agentObj.Name, err)
	}
	if account == nil {
		return nil, nil, fmt.Errorf("no ai account configured for builtin agent %s", agentObj.Name)
	}
	provider, err := c.factory.Aiops().Provider().Get(ctx, account.ProviderId)
	if err != nil {
		return nil, nil, fmt.Errorf("resolve ai provider for builtin agent %s: %w", agentObj.Name, err)
	}
	if provider == nil {
		return nil, nil, fmt.Errorf("ai provider(%d) not found for builtin agent %s", account.ProviderId, agentObj.Name)
	}
	// api_key 以密文落库，调用 AI 服务前需解密为明文。
	plaintextAPIKey, err := c.cipher.DecryptOrPlain(account.APIKey)
	if err != nil {
		return nil, nil, fmt.Errorf("decrypt api key for builtin agent %s: %w", agentObj.Name, err)
	}
	account.APIKey = plaintextAPIKey
	return account, provider, nil
}

func (c *controller) validateModelRef(ctx context.Context, user *model.User, providerId, accountId int64) error {
	if providerId < 0 || accountId < 0 {
		return apierrors.NewError(fmt.Errorf("invalid model reference"), http.StatusBadRequest)
	}
	if providerId > 0 {
		provider, err := c.factory.Aiops().Provider().Get(ctx, providerId)
		if err != nil {
			klog.Errorf("failed to get ai provider(%d): %v", providerId, err)
			return apierrors.ErrServerInternal
		}
		if provider == nil {
			return apierrors.NewError(fmt.Errorf("ai provider not found"), http.StatusBadRequest)
		}
	}
	if accountId > 0 {
		account, err := c.factory.Aiops().Account().Get(ctx, accountId)
		if err != nil {
			klog.Errorf("failed to get ai account(%d): %v", accountId, err)
			return apierrors.ErrServerInternal
		}
		if account == nil {
			return apierrors.NewError(fmt.Errorf("ai account not found"), http.StatusBadRequest)
		}
		if account.UserId != user.Id && user.Role != model.RoleRoot {
			return apierrors.NewError(fmt.Errorf("ai account is not accessible"), http.StatusForbidden)
		}
	}
	return nil
}

func (c *controller) ensureNameAvailable(ctx context.Context, name string, excludeId int64) error {
	objects, err := c.factory.Aiops().Agent().List(ctx, db.WithName(name))
	if err != nil {
		klog.Errorf("failed to check duplicate agent name %q: %v", name, err)
		return apierrors.ErrServerInternal
	}
	for i := range objects {
		if objects[i].Id != excludeId {
			return apierrors.NewError(fmt.Errorf("agent name %q already exists", name), http.StatusConflict)
		}
	}
	return nil
}

func validateAgentFields(
	name, scenario, approvalPolicy string,
	maxIterations int,
	tokenBudget int64,
	timeout int,
) (string, string, int, int, error) {
	if strings.TrimSpace(name) == "" {
		return "", "", 0, 0, apierrors.NewError(fmt.Errorf("name is required"), http.StatusBadRequest)
	}
	scenario = strings.TrimSpace(scenario)
	if scenario == "" {
		scenario = model.AgentScenarioCustom
	}
	switch scenario {
	case model.AgentScenarioAssistant, model.AgentScenarioInspection,
		model.AgentScenarioAlertAnalysis, model.AgentScenarioRCA,
		model.AgentScenarioChange, model.AgentScenarioCapacity,
		model.AgentScenarioCustom:
	default:
		return "", "", 0, 0, apierrors.NewError(fmt.Errorf("unsupported scenario %q", scenario), http.StatusBadRequest)
	}

	approvalPolicy = strings.TrimSpace(approvalPolicy)
	if approvalPolicy == "" {
		approvalPolicy = model.ApprovalPolicyWriteAlways
	}
	switch approvalPolicy {
	case model.ApprovalPolicyNever, model.ApprovalPolicyWriteAlways, model.ApprovalPolicyWriteHighRisk:
	default:
		return "", "", 0, 0, apierrors.NewError(fmt.Errorf("unsupported approval_policy %q", approvalPolicy), http.StatusBadRequest)
	}

	if maxIterations < 0 || maxIterations > maxIterationsLimit {
		return "", "", 0, 0, apierrors.NewError(fmt.Errorf("max_iterations must be between 1 and %d", maxIterationsLimit), http.StatusBadRequest)
	}
	if maxIterations == 0 {
		maxIterations = defaultMaxIterations
	}
	if tokenBudget < 0 {
		return "", "", 0, 0, apierrors.NewError(fmt.Errorf("token_budget must not be negative"), http.StatusBadRequest)
	}
	if timeout < 0 || timeout > maxTimeout {
		return "", "", 0, 0, apierrors.NewError(fmt.Errorf("timeout must be between 1 and %d", maxTimeout), http.StatusBadRequest)
	}
	if timeout == 0 {
		timeout = defaultTimeout
	}
	return scenario, approvalPolicy, maxIterations, timeout, nil
}

func canReadAgent(user *model.User, agentObj *model.AiopsAgent) bool {
	if agentObj == nil {
		return false
	}
	if agentObj.Builtin {
		return true
	}
	return user.Id == agentObj.UserId || user.Role == model.RoleRoot
}

func ensureAgentWritable(user *model.User, agentObj *model.AiopsAgent) error {
	if agentObj.Builtin {
		return apierrors.NewError(fmt.Errorf("builtin agent cannot be modified"), http.StatusForbidden)
	}
	if user.Role != model.RoleRoot && user.Id != agentObj.UserId {
		return apierrors.NewError(fmt.Errorf("agent not found"), http.StatusNotFound)
	}
	return nil
}

func canReadRun(user *model.User, run *model.AiopsAgentRun) bool {
	if run == nil {
		return false
	}
	if user.Role == model.RoleRoot || user.Role == model.RoleAdmin {
		return true
	}
	return run.UserId == user.Id
}

func requestIDFromContext(ctx context.Context) string {
	ginCtx, ok := ctx.(*gin.Context)
	if !ok {
		return ""
	}
	return requestid.Get(ginCtx)
}

func conversationHistory(history string) []llm.ChatMessage {
	history = strings.TrimSpace(history)
	if history == "" {
		return nil
	}
	var items []map[string]interface{}
	if err := json.Unmarshal([]byte(history), &items); err != nil {
		klog.Warningf("failed to parse conversation history: %v", err)
		return nil
	}
	messages := make([]llm.ChatMessage, 0, len(items))
	for _, item := range items {
		role, _ := item["role"].(string)
		text := conversationContentText(item["content"])
		if strings.TrimSpace(role) == "" || strings.TrimSpace(text) == "" {
			continue
		}
		messages = append(messages, llm.ChatMessage{Role: llm.Role(role), Content: text})
	}
	return messages
}

func conversationContentText(content interface{}) string {
	switch value := content.(type) {
	case string:
		return value
	case []interface{}:
		parts := make([]string, 0, len(value))
		for _, part := range value {
			obj, ok := part.(map[string]interface{})
			if !ok {
				continue
			}
			if text, _ := obj["text"].(string); strings.TrimSpace(text) != "" {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, "\n")
	default:
		return ""
	}
}

func modelToType(object *model.AiopsAgent) *types.AiopsAgent {
	return &types.AiopsAgent{
		PixiuMeta: types.PixiuMeta{
			Id:              object.Id,
			ResourceVersion: object.ResourceVersion,
		},
		TimeMeta: types.TimeMeta{
			GmtCreate:   object.GmtCreate,
			GmtModified: object.GmtModified,
		},
		Name:           object.Name,
		Description:    object.Description,
		Version:        object.Version,
		Scenario:       object.Scenario,
		ProviderId:     object.ProviderId,
		AccountId:      object.AccountId,
		SystemPrompt:   object.SystemPrompt,
		ToolsWhitelist: object.ToolsWhitelist,
		McpServers:     object.McpServers,
		Triggers:       object.Triggers,
		MaxIterations:  object.MaxIterations,
		TokenBudget:    object.TokenBudget,
		Timeout:        object.Timeout,
		ApprovalPolicy: object.ApprovalPolicy,
		MemoryScope:    object.MemoryScope,
		Builtin:        object.Builtin,
		Enabled:        object.Enabled,
		UserId:         object.UserId,
	}
}

func runToType(object *model.AiopsAgentRun) *types.AiopsAgentRun {
	return &types.AiopsAgentRun{
		PixiuMeta: types.PixiuMeta{
			Id:              object.Id,
			ResourceVersion: object.ResourceVersion,
		},
		TimeMeta: types.TimeMeta{
			GmtCreate:   object.GmtCreate,
			GmtModified: object.GmtModified,
		},
		AgentId:        object.AgentId,
		AgentName:      object.AgentName,
		Scenario:       object.Scenario,
		TraceId:        object.TraceId,
		TriggerType:    object.TriggerType,
		TriggerRef:     object.TriggerRef,
		InputText:      object.InputText,
		OutputText:     object.OutputText,
		Status:         object.Status,
		ErrorMessage:   object.ErrorMessage,
		ProviderId:     object.ProviderId,
		AccountId:      object.AccountId,
		Model:          object.ModelName,
		ConversationId: object.ConversationId,
		RequestId:      object.RequestId,
		Iterations:     object.Iterations,
		InputTokens:    object.InputTokens,
		OutputTokens:   object.OutputTokens,
		TotalTokens:    object.TotalTokens,
		Cost:           object.Cost,
		Duration:       object.Duration,
		StartedAt:      object.StartedAt,
		FinishedAt:     object.FinishedAt,
		ContextData:    object.ContextData,
		UserId:         object.UserId,
		Extension:      object.Extension,
	}
}

func stepToType(object *model.AiopsAgentStep) *types.AiopsAgentStep {
	return &types.AiopsAgentStep{
		PixiuMeta: types.PixiuMeta{
			Id:              object.Id,
			ResourceVersion: object.ResourceVersion,
		},
		TimeMeta: types.TimeMeta{
			GmtCreate:   object.GmtCreate,
			GmtModified: object.GmtModified,
		},
		RunId:        object.RunId,
		TraceId:      object.TraceId,
		AgentId:      object.AgentId,
		Seq:          object.Seq,
		Type:         object.Type,
		ToolName:     object.ToolName,
		ToolCallId:   object.ToolCallId,
		Arguments:    object.Arguments,
		Output:       object.Output,
		Success:      object.Success,
		ErrorMessage: object.ErrorMessage,
		Duration:     object.Duration,
		InputTokens:  object.InputTokens,
		OutputTokens: object.OutputTokens,
		ApprovalId:   object.ApprovalId,
		Status:       object.Status,
		Meta:         object.Meta,
	}
}

func approvalToType(object *model.AiopsApproval) *types.AiopsApproval {
	return &types.AiopsApproval{
		PixiuMeta: types.PixiuMeta{
			Id:              object.Id,
			ResourceVersion: object.ResourceVersion,
		},
		TimeMeta: types.TimeMeta{
			GmtCreate:   object.GmtCreate,
			GmtModified: object.GmtModified,
		},
		RunId:        object.RunId,
		StepId:       object.StepId,
		AgentId:      object.AgentId,
		TraceId:      object.TraceId,
		ToolName:     object.ToolName,
		RequestId:    object.RequestId,
		Args:         object.Args,
		ArgsHash:     object.ArgsHash,
		Risk:         object.Risk,
		Status:       object.Status,
		ApproverId:   object.ApproverId,
		ApproverName: object.ApproverName,
		Comment:      object.Comment,
		ExpiresAt:    object.ExpiresAt,
		DecidedAt:    object.DecidedAt,
		ConsumedAt:   object.ConsumedAt,
		UserId:       object.UserId,
	}
}

func runtimeResultToType(result *agentruntime.RunResult) *types.AiopsAgentRunResult {
	if result == nil {
		return nil
	}
	out := &types.AiopsAgentRunResult{
		Text:           result.Text,
		Model:          result.Model,
		ResponseId:     result.ResponseId,
		ConversationId: result.ConversationId,
		Raw:            result.Raw,
	}
	if result.Run != nil {
		out.Run = runToType(result.Run)
	}
	return out
}
