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

package scenario

import (
	"context"
	"fmt"
	"strings"
	"time"

	"k8s.io/klog/v2"

	"github.com/caoyingjunz/pixiu/api/server/httputils"
	diagnosticengine "github.com/caoyingjunz/pixiu/pkg/aiops/diagnostic"
	"github.com/caoyingjunz/pixiu/pkg/aiops/runstream"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/types"
)

const (
	// inspectionAgentName must match the builtin agent seeded by the agent controller.
	inspectionAgentName        = "inspection"
	inspectionSummaryMaxIssues = 5
)

// buildInspectionPrompt builds the input prompt for the builtin inspection
// agent, explicitly bound to the single cluster owned by the inspection task so
// the agent does not traverse other clusters.
func buildInspectionPrompt(clusterName string) string {
	return fmt.Sprintf("执行一次 Kubernetes 集群每日巡检，巡检目标集群：%s。仅针对该集群检查（集群与节点状态、异常 Pod、工作负载副本异常、资源压力与容量风险、近期 Warning 事件、证书与存储异常），不要巡检或汇报其它集群，并输出结构化巡检报告。", clusterName)
}

// InspectionRunner runs deterministic diagnostics for one inspection task's
// cluster, persists a report linked to the task and then executes the builtin
// inspection agent with the deterministic summary as extra context.
type InspectionRunner struct {
	runner  BuiltinRunner
	factory db.ShareDaoFactory
}

func NewInspectionRunner(runner BuiltinRunner, factory db.ShareDaoFactory) *InspectionRunner {
	return &InspectionRunner{runner: runner, factory: factory}
}

// RunTask performs one scheduled inspection for the single cluster bound to
// the task, using the task owner's user context for cluster authorization.
func (r *InspectionRunner) RunTask(ctx context.Context, task *model.AiopsInspectionTask) error {
	if r == nil || r.factory == nil {
		return fmt.Errorf("inspection runner is not initialized")
	}
	if task == nil || strings.TrimSpace(task.ClusterName) == "" {
		return fmt.Errorf("inspection task is invalid")
	}
	owner, err := r.factory.User().Get(ctx, task.UserId)
	if err != nil {
		return fmt.Errorf("resolve inspection task owner(%d): %w", task.UserId, err)
	}
	if owner == nil {
		return fmt.Errorf("inspection task owner(%d) not found", task.UserId)
	}
	runCtx := httputils.WithUserContext(ctx, owner)
	triggerRef := fmt.Sprintf("inspection:%d:%s", task.Id, time.Now().Format("2006-01-02"))

	report, issues, runErr := diagnosticengine.Run(runCtx, r.factory, task.ClusterName, diagnosticengine.Options{
		TriggerType: "inspection",
		TraceId:     triggerRef,
		UserId:      owner.Id,
		TaskId:      task.Id,
	})

	var emit func(*types.AiopsStreamEvent) error
	if report != nil && report.Id > 0 {
		reportID := report.Id
		runstream.Start(reportID)
		defer runstream.Finish(reportID)
		runstream.Publish(reportID, &types.AiopsStreamEvent{
			Type:    "status",
			Stage:   "started",
			Message: "确定性诊断完成，正在生成巡检结论",
		})
		emit = func(ev *types.AiopsStreamEvent) error {
			runstream.Publish(reportID, ev)
			return nil
		}
	}

	summary := ""
	if runErr != nil {
		klog.Warningf("inspection task(%d) diagnostic failed for cluster %q: %v", task.Id, task.ClusterName, runErr)
		summary = fmt.Sprintf("- 集群 %s: 确定性诊断失败 (%v)", task.ClusterName, runErr)
	} else if report != nil {
		summary = formatInspectionSummary(task.ClusterName, report.Status, report.IssueCount, report.CriticalCount, report.WarningCount, report.InfoCount, issues)
	}

	if r.runner == nil {
		return runErr
	}
	extraContext := fmt.Sprintf("巡检目标集群：%s。本次巡检只针对该集群，所有工具调用的 cluster 参数必须使用该集群名称，不要检查或输出其它集群的结论。", task.ClusterName)
	if strings.TrimSpace(summary) != "" {
		extraContext += "\n" + summary
	}
	if _, err = r.runner.RunBuiltin(runCtx, inspectionAgentName, buildInspectionPrompt(task.ClusterName), "cron", triggerRef, extraContext, emit); err != nil {
		return fmt.Errorf("run inspection agent: %w", err)
	}
	return nil
}

func formatInspectionSummary(
	clusterName, status string,
	total, critical, warning, info int,
	issues []model.AiopsDiagnosticIssue,
) string {
	var b strings.Builder
	fmt.Fprintf(&b, "- 集群 %s: 状态=%s, 问题总数=%d (critical=%d, warning=%d, info=%d)", clusterName, status, total, critical, warning, info)
	limit := len(issues)
	if limit > inspectionSummaryMaxIssues {
		limit = inspectionSummaryMaxIssues
	}
	if limit > 0 {
		b.WriteString("; 主要问题: ")
		parts := make([]string, 0, limit)
		for i := 0; i < limit; i++ {
			item := issues[i]
			parts = append(parts, fmt.Sprintf("%s %s/%s %s[%s]", item.Severity, item.Namespace, item.Name, item.Reason, item.Kind))
		}
		b.WriteString(strings.Join(parts, " | "))
	}
	return b.String()
}
