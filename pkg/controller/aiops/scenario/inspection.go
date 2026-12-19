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

	"k8s.io/klog/v2"

	"github.com/caoyingjunz/pixiu/api/server/httputils"
	"github.com/caoyingjunz/pixiu/pkg/aiops/clusteraccess"
	diagnosticengine "github.com/caoyingjunz/pixiu/pkg/aiops/diagnostic"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
)

const (
	// inspectionAgentName must match the builtin agent seeded by the agent controller.
	inspectionAgentName        = "inspection"
	inspectionSummaryMaxIssues = 5
)

// InspectionRunner runs deterministic diagnostics across all clusters, persists
// a report per cluster and then executes the builtin inspection agent with the
// deterministic summaries as extra context.
type InspectionRunner struct {
	runner  BuiltinRunner
	factory db.ShareDaoFactory
}

func NewInspectionRunner(runner BuiltinRunner, factory db.ShareDaoFactory) *InspectionRunner {
	return &InspectionRunner{runner: runner, factory: factory}
}

// Run performs one scheduled inspection cycle.
func (r *InspectionRunner) Run(ctx context.Context, input, triggerRef string) error {
	if r == nil || r.factory == nil {
		return nil
	}
	root, err := r.factory.User().GetRoot(ctx)
	if err != nil || root == nil {
		return fmt.Errorf("resolve root user for inspection: %w", err)
	}
	runCtx := httputils.WithUserContext(ctx, root)

	clusters, err := r.factory.Cluster().List(runCtx)
	if err != nil {
		return fmt.Errorf("list clusters for inspection: %w", err)
	}
	clusters = clusteraccess.VisibleClusters(clusters)

	summaries := make([]string, 0, len(clusters))
	for i := range clusters {
		cluster := &clusters[i]
		if strings.TrimSpace(cluster.KubeConfig) == "" {
			klog.V(2).Infof("skip inspection diagnostic for cluster %q: empty kubeconfig", cluster.Name)
			continue
		}
		report, issues, runErr := diagnosticengine.Run(runCtx, r.factory, cluster.Name, diagnosticengine.Options{
			TriggerType: "inspection",
			TraceId:     triggerRef,
			UserId:      root.Id,
		})
		if runErr != nil {
			klog.Warningf("inspection diagnostic failed for cluster %q: %v", cluster.Name, runErr)
			summaries = append(summaries, fmt.Sprintf("- 集群 %s: 确定性诊断失败 (%v)", cluster.Name, runErr))
			continue
		}
		if report == nil {
			continue
		}
		summaries = append(summaries, formatInspectionSummary(cluster.Name, report.Status, report.IssueCount, report.CriticalCount, report.WarningCount, report.InfoCount, issues))
	}

	extraContext := strings.Join(summaries, "\n")
	if r.runner == nil {
		return nil
	}
	if _, err = r.runner.RunBuiltin(runCtx, inspectionAgentName, input, "cron", triggerRef, extraContext, nil); err != nil {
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
