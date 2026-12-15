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

// Package rca implements the builtin root cause analysis flow: trigger an RCA
// agent run against a cluster/problem, normalize the structured report and
// persist the result for later queries.
package rca

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-contrib/requestid"
	"github.com/gin-gonic/gin"
	"k8s.io/klog/v2"

	apierrors "github.com/caoyingjunz/pixiu/api/server/errors"
	"github.com/caoyingjunz/pixiu/api/server/httputils"
	"github.com/caoyingjunz/pixiu/cmd/app/config"
	"github.com/caoyingjunz/pixiu/pkg/aiops/clusteraccess"
	rcapkg "github.com/caoyingjunz/pixiu/pkg/aiops/rca"
	agentctrl "github.com/caoyingjunz/pixiu/pkg/controller/aiops/agent"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/types"
)

const (
	evidenceDetailMaxRunes = 600
	fallbackTimelineFormat = "15:04:05"
)

type Interface interface {
	Run(ctx context.Context, req *types.RunRcaRequest) (*types.AiopsRcaReport, error)
	List(ctx context.Context, listOption types.ListOptions) (interface{}, error)
	Get(ctx context.Context, reportId int64) (*types.AiopsRcaReport, error)
}

type controller struct {
	cc      config.Config
	factory db.ShareDaoFactory
	agents  agentctrl.Interface
}

func New(cfg config.Config, f db.ShareDaoFactory, agents agentctrl.Interface) Interface {
	return &controller{cc: cfg, factory: f, agents: agents}
}

func (c *controller) Run(ctx context.Context, req *types.RunRcaRequest) (*types.AiopsRcaReport, error) {
	user, err := currentUser(ctx)
	if err != nil {
		return nil, err
	}
	if req == nil || strings.TrimSpace(req.Cluster) == "" {
		return nil, apierrors.NewError(fmt.Errorf("cluster is required"), http.StatusBadRequest)
	}
	problem := strings.TrimSpace(req.Problem)
	if problem == "" && req.AlertEventId == 0 && req.RunId == 0 {
		return nil, apierrors.NewError(fmt.Errorf("problem description or alert_event_id is required"), http.StatusBadRequest)
	}

	cluster, err := clusteraccess.Authorize(ctx, c.factory, strings.TrimSpace(req.Cluster))
	if err != nil {
		return nil, err
	}

	var (
		alertEvent *model.AlertEvent
		sourceRun  *model.AiopsAgentRun
	)
	if req.AlertEventId > 0 {
		alertEvent, err = c.factory.Alert().Event().Get(ctx, req.AlertEventId)
		if err != nil {
			klog.Errorf("failed to get alert event(%d): %v", req.AlertEventId, err)
			return nil, apierrors.ErrServerInternal
		}
		if alertEvent == nil {
			return nil, apierrors.NewError(fmt.Errorf("alert event not found"), http.StatusNotFound)
		}
		if alertEvent.ClusterId != 0 && alertEvent.ClusterId != cluster.Id {
			return nil, apierrors.NewError(fmt.Errorf("alert event does not belong to cluster %q", cluster.Name), http.StatusBadRequest)
		}
	}
	if req.RunId > 0 {
		sourceRun, err = c.factory.Aiops().AgentRun().Get(ctx, req.RunId)
		if err != nil {
			klog.Errorf("failed to get source agent run(%d): %v", req.RunId, err)
			return nil, apierrors.ErrServerInternal
		}
		if sourceRun == nil || !canReadRun(user, sourceRun) {
			return nil, apierrors.NewError(fmt.Errorf("agent run not found"), http.StatusNotFound)
		}
	}

	agentObj, err := c.resolveRcaAgent(ctx)
	if err != nil {
		return nil, err
	}

	input := buildRcaInput(cluster, problem, alertEvent, sourceRun)
	agentReq := &types.RunAiopsAgentRequest{
		Input:       input,
		AccountId:   req.AccountId,
		TriggerType: "rca",
	}
	result, runErr := c.agents.Run(ctx, agentObj.Id, agentReq, nil)
	if runErr != nil {
		klog.Errorf("rca agent run failed for cluster %q: %v", cluster.Name, runErr)
		report := c.persistFailed(ctx, cluster, problem, req, agentObj, result, runErr, user, traceIDFromContext(ctx))
		if report != nil {
			return reportToType(report), runErr
		}
		return nil, runErr
	}

	runId := int64(0)
	runObj := (*model.AiopsAgentRun)(nil)
	if result != nil && result.Run != nil {
		runId = result.Run.Id
		if run, getErr := c.factory.Aiops().AgentRun().Get(ctx, runId); getErr == nil && run != nil {
			runObj = run
		}
	}

	parsed := rcapkg.Parse(resultText(result))
	steps, stepErr := c.factory.Aiops().AgentStep().List(ctx, db.WithAiopsRunId(runId), db.WithSeqAsc())
	if stepErr != nil {
		klog.Warningf("failed to list steps for rca run(%d): %v", runId, stepErr)
	}
	evidence := enrichEvidence(parsed.EvidenceChain, steps, runId)
	if len(parsed.Timeline) == 0 {
		parsed.Timeline = buildFallbackTimeline(runObj, steps)
	}

	report := &model.AiopsRcaReport{
		ClusterId:    cluster.Id,
		ClusterName:  cluster.Name,
		Problem:      problem,
		AlertEventId: req.AlertEventId,
		SourceRunId:  req.RunId,
		RunId:        runId,
		AgentId:      agentObj.Id,
		AgentName:    agentObj.Name,
		TraceId:      traceIDFromContext(ctx),
		Status:       model.RcaReportStatusSucceeded,
		Conclusion:   parsed.Conclusion,
		RootCause:    parsed.RootCause,
		Evidence:     marshalJSON(evidence),
		Timeline:     marshalJSON(parsed.Timeline),
		Confidence:   parsed.Confidence,
		Report:       resultText(result),
		ModelName:    resultModel(result),
		UserId:       user.Id,
	}
	if runObj != nil {
		if report.TraceId == "" {
			report.TraceId = runObj.TraceId
		}
		if report.ModelName == "" {
			report.ModelName = runObj.ModelName
		}
		report.Duration = runObj.Duration
		report.StartedAt = runObj.StartedAt
		report.FinishedAt = runObj.FinishedAt
	}
	created, err := c.factory.Aiops().RcaReport().Create(ctx, report)
	if err != nil {
		klog.Errorf("failed to persist rca report for cluster %q: %v", cluster.Name, err)
		return nil, apierrors.ErrServerInternal
	}
	return reportToType(created), nil
}

func (c *controller) persistFailed(
	ctx context.Context,
	cluster *model.Cluster,
	problem string,
	req *types.RunRcaRequest,
	agentObj *model.AiopsAgent,
	result *types.AiopsAgentRunResult,
	runErr error,
	user *model.User,
	traceId string,
) *model.AiopsRcaReport {
	now := time.Now()
	report := &model.AiopsRcaReport{
		ClusterId:    cluster.Id,
		ClusterName:  cluster.Name,
		Problem:      problem,
		AlertEventId: req.AlertEventId,
		SourceRunId:  req.RunId,
		AgentId:      agentObj.Id,
		AgentName:    agentObj.Name,
		TraceId:      traceId,
		Status:       model.RcaReportStatusFailed,
		ErrorMessage: runErr.Error(),
		Confidence:   rcapkg.ConfidenceLow,
		UserId:       user.Id,
		FinishedAt:   &now,
	}
	if result != nil && result.Run != nil {
		report.RunId = result.Run.Id
		if report.TraceId == "" {
			report.TraceId = result.Run.TraceId
		}
		report.ModelName = result.Run.Model
		report.Duration = result.Run.Duration
		report.StartedAt = result.Run.StartedAt
		report.FinishedAt = result.Run.FinishedAt
	}
	created, err := c.factory.Aiops().RcaReport().Create(ctx, report)
	if err != nil {
		klog.Errorf("failed to persist failed rca report: %v", err)
		return nil
	}
	return created
}

func (c *controller) resolveRcaAgent(ctx context.Context) (*model.AiopsAgent, error) {
	agents, err := c.factory.Aiops().Agent().List(ctx, db.WithAiopsAgentScenario(model.AgentScenarioRCA))
	if err != nil {
		klog.Errorf("failed to list rca agents: %v", err)
		return nil, apierrors.ErrServerInternal
	}
	for i := range agents {
		if agents[i].Builtin {
			if !agents[i].Enabled {
				return nil, apierrors.NewError(fmt.Errorf("rca agent is disabled"), http.StatusBadRequest)
			}
			return &agents[i], nil
		}
	}
	return nil, apierrors.NewError(fmt.Errorf("builtin rca agent is not available"), http.StatusBadRequest)
}

func (c *controller) List(ctx context.Context, listOption types.ListOptions) (interface{}, error) {
	user, err := currentUser(ctx)
	if err != nil {
		return nil, err
	}
	listOption.SetDefaultPageOption()

	opts := []db.Options{
		db.WithAiopsRcaReportClusterName(strings.TrimSpace(listOption.ClusterName)),
		db.WithAiopsRcaReportStatus(listOption.RunStatus),
	}
	if user.Role != model.RoleRoot && user.Role != model.RoleAdmin {
		opts = append(opts, db.WithUser(user.Id))
	} else if listOption.UserId != 0 {
		opts = append(opts, db.WithUser(listOption.UserId))
	}
	total, err := c.factory.Aiops().RcaReport().Count(ctx, opts...)
	if err != nil {
		klog.Errorf("failed to count aiops rca reports: %v", err)
		return nil, apierrors.ErrServerInternal
	}
	offset := (listOption.Page - 1) * listOption.Limit
	opts = append(opts, db.WithOrderByDesc(), db.WithOffset(offset), db.WithLimit(listOption.Limit))
	objects, err := c.factory.Aiops().RcaReport().List(ctx, opts...)
	if err != nil {
		klog.Errorf("failed to list aiops rca reports: %v", err)
		return nil, apierrors.ErrServerInternal
	}
	items := make([]types.AiopsRcaReport, 0, len(objects))
	for i := range objects {
		items = append(items, *reportToType(&objects[i]))
	}
	return types.PageResult{
		PageRequest: types.PageRequest{Page: listOption.Page, Limit: listOption.Limit},
		Total:       total,
		Items:       items,
	}, nil
}

func (c *controller) Get(ctx context.Context, reportId int64) (*types.AiopsRcaReport, error) {
	user, err := currentUser(ctx)
	if err != nil {
		return nil, err
	}
	report, err := c.factory.Aiops().RcaReport().Get(ctx, reportId)
	if err != nil {
		klog.Errorf("failed to get aiops rca report(%d): %v", reportId, err)
		return nil, apierrors.ErrServerInternal
	}
	if report == nil || !canReadReport(user, report) {
		return nil, apierrors.NewError(fmt.Errorf("rca report not found"), http.StatusNotFound)
	}
	return reportToType(report), nil
}

func currentUser(ctx context.Context) (*model.User, error) {
	user, err := httputils.GetUserFromContext(ctx)
	if err != nil || user == nil {
		return nil, apierrors.NewError(fmt.Errorf("failed to get current user"), http.StatusUnauthorized)
	}
	return user, nil
}

func canReadReport(user *model.User, report *model.AiopsRcaReport) bool {
	if user == nil || report == nil {
		return false
	}
	if user.Role == model.RoleRoot || user.Role == model.RoleAdmin {
		return true
	}
	return report.UserId == user.Id
}

func canReadRun(user *model.User, run *model.AiopsAgentRun) bool {
	if user == nil || run == nil {
		return false
	}
	if user.Role == model.RoleRoot || user.Role == model.RoleAdmin {
		return true
	}
	return run.UserId == user.Id
}

func traceIDFromContext(ctx context.Context) string {
	ginCtx, ok := ctx.(*gin.Context)
	if !ok {
		return ""
	}
	return requestid.Get(ginCtx)
}

func buildRcaInput(
	cluster *model.Cluster,
	problem string,
	alertEvent *model.AlertEvent,
	sourceRun *model.AiopsAgentRun,
) string {
	var b strings.Builder
	b.WriteString("请对以下集群问题做根因分析（RCA），优先调用只读工具（query_resources/get_events/query_metrics/get_pod_logs/run_diagnostic/search_runbook）收集证据。\n")
	fmt.Fprintf(&b, "集群: %s\n", cluster.Name)
	if problem != "" {
		fmt.Fprintf(&b, "问题描述: %s\n", problem)
	}
	if alertEvent != nil {
		b.WriteString("关联告警:\n")
		fmt.Fprintf(&b, "- 告警规则: %s\n", alertEvent.RuleName)
		fmt.Fprintf(&b, "- 严重级别: %d\n", alertEvent.Severity)
		fmt.Fprintf(&b, "- 资源: %s/%s/%s\n", alertEvent.ResourceType, alertEvent.ResourceNamespace, alertEvent.ResourceName)
		if alertEvent.TriggerValue != "" {
			fmt.Fprintf(&b, "- 触发值: %s\n", alertEvent.TriggerValue)
		}
		if alertEvent.Annotations != "" {
			fmt.Fprintf(&b, "- 注解: %s\n", alertEvent.Annotations)
		}
		if strings.TrimSpace(alertEvent.AiSummary) != "" {
			fmt.Fprintf(&b, "- 告警摘要: %s\n", truncateRunes(strings.TrimSpace(alertEvent.AiSummary), 1500))
		}
	}
	if sourceRun != nil {
		b.WriteString("关联运行记录:\n")
		fmt.Fprintf(&b, "- Agent: %s, 状态: %s\n", sourceRun.AgentName, sourceRun.Status)
		if strings.TrimSpace(sourceRun.InputText) != "" {
			fmt.Fprintf(&b, "- 输入: %s\n", truncateRunes(strings.TrimSpace(sourceRun.InputText), 800))
		}
		if strings.TrimSpace(sourceRun.OutputText) != "" {
			fmt.Fprintf(&b, "- 输出: %s\n", truncateRunes(strings.TrimSpace(sourceRun.OutputText), 1500))
		}
	}
	b.WriteString("\n输出要求：必须只输出一个 JSON 对象，字段如下：\n")
	b.WriteString(`{"conclusion":"总体结论","root_cause":"根本原因","evidence_chain":[{"source":"tool|kb|event","ref":"引用","tool":"工具名","detail":"证据细节"}],"timeline":["时间线事件"],"confidence":"high|medium|low"}`)
	b.WriteString("\n证据链必须引用工具调用或知识库检索到的具体证据；时间线按发生顺序列出关键事件；置信度只能是 high、medium 或 low。\n")
	return b.String()
}

func enrichEvidence(parsed []rcapkg.EvidenceItem, steps []model.AiopsAgentStep, runId int64) []types.AiopsRcaEvidence {
	items := make([]types.AiopsRcaEvidence, 0, len(parsed)+len(steps))
	for _, item := range parsed {
		items = append(items, types.AiopsRcaEvidence{
			Source: item.Source,
			Ref:    item.Ref,
			Tool:   item.Tool,
			Detail: item.Detail,
		})
	}
	for i := range steps {
		step := &steps[i]
		if step.Type != model.StepTypeTool && strings.TrimSpace(step.ToolName) == "" {
			continue
		}
		detail := strings.TrimSpace(step.Output)
		if detail == "" {
			detail = strings.TrimSpace(step.ErrorMessage)
		}
		if detail == "" {
			continue
		}
		items = append(items, types.AiopsRcaEvidence{
			Source: "tool",
			Tool:   step.ToolName,
			Ref:    fmt.Sprintf("run:%d/step:%d", runId, step.Id),
			Detail: truncateRunes(detail, evidenceDetailMaxRunes),
		})
	}
	return items
}

func buildFallbackTimeline(run *model.AiopsAgentRun, steps []model.AiopsAgentStep) []string {
	items := make([]string, 0, len(steps)+2)
	if run != nil && run.StartedAt != nil {
		items = append(items, run.StartedAt.Format(fallbackTimelineFormat)+" 开始 RCA 分析")
	}
	for i := range steps {
		step := &steps[i]
		if step.Type != model.StepTypeTool && strings.TrimSpace(step.ToolName) == "" {
			continue
		}
		status := "成功"
		if !step.Success {
			status = "失败"
		}
		items = append(items, fmt.Sprintf("%s 调用工具 %s (%s)", step.GmtCreate.Format(fallbackTimelineFormat), step.ToolName, status))
	}
	if run != nil && run.FinishedAt != nil {
		items = append(items, run.FinishedAt.Format(fallbackTimelineFormat)+" 分析完成")
	}
	return items
}

func resultText(result *types.AiopsAgentRunResult) string {
	if result == nil {
		return ""
	}
	return result.Text
}

func resultModel(result *types.AiopsAgentRunResult) string {
	if result == nil {
		return ""
	}
	return result.Model
}

func marshalJSON(value interface{}) string {
	data, err := json.Marshal(value)
	if err != nil {
		return "[]"
	}
	return string(data)
}

func reportToType(object *model.AiopsRcaReport) *types.AiopsRcaReport {
	if object == nil {
		return nil
	}
	evidence := make([]types.AiopsRcaEvidence, 0)
	if raw := strings.TrimSpace(object.Evidence); raw != "" {
		var parsed []types.AiopsRcaEvidence
		if err := json.Unmarshal([]byte(raw), &parsed); err == nil {
			evidence = append(evidence, parsed...)
		}
	}
	timeline := make([]string, 0)
	if raw := strings.TrimSpace(object.Timeline); raw != "" {
		var parsed []string
		if err := json.Unmarshal([]byte(raw), &parsed); err == nil {
			timeline = append(timeline, parsed...)
		}
	}
	return &types.AiopsRcaReport{
		PixiuMeta: types.PixiuMeta{
			Id:              object.Id,
			ResourceVersion: object.ResourceVersion,
		},
		TimeMeta: types.TimeMeta{
			GmtCreate:   object.GmtCreate,
			GmtModified: object.GmtModified,
		},
		ClusterId:     object.ClusterId,
		ClusterName:   object.ClusterName,
		Problem:       object.Problem,
		AlertEventId:  object.AlertEventId,
		SourceRunId:   object.SourceRunId,
		RunId:         object.RunId,
		AgentId:       object.AgentId,
		AgentName:     object.AgentName,
		TraceId:       object.TraceId,
		Status:        object.Status,
		Conclusion:    object.Conclusion,
		RootCause:     object.RootCause,
		EvidenceChain: evidence,
		Timeline:      timeline,
		Confidence:    object.Confidence,
		Report:        object.Report,
		ErrorMessage:  object.ErrorMessage,
		Model:         object.ModelName,
		Duration:      object.Duration,
		StartedAt:     object.StartedAt,
		FinishedAt:    object.FinishedAt,
		UserId:        object.UserId,
	}
}

func truncateRunes(text string, max int) string {
	if max <= 0 {
		return ""
	}
	runes := []rune(text)
	if len(runes) <= max {
		return text
	}
	return string(runes[:max])
}
