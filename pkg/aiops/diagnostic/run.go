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

// Package diagnostic orchestrates deterministic cluster diagnostics: resolves
// the cluster with user authorization, collects a structured snapshot, runs
// the analyzer rules and persists the report + issues.
package diagnostic

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/caoyingjunz/pixiu/pkg/aiops/analyzer"
	"github.com/caoyingjunz/pixiu/pkg/aiops/clusteraccess"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
)

const summaryMaxIssues = 15

// Options controls one diagnostic run.
type Options struct {
	Namespace   string
	Kind        string
	Name        string
	TriggerType string
	TraceId     string
	UserId      int64
	TaskId      int64
}

// Run executes deterministic diagnostics against the named cluster and stores
// the report + issues. Failures still persist a failed report for auditability
// when the cluster row itself was resolvable.
func Run(
	ctx context.Context,
	factory db.ShareDaoFactory,
	clusterName string,
	opts Options,
) (*model.AiopsInspectionReport, []model.AiopsDiagnosticIssue, error) {
	if strings.TrimSpace(clusterName) == "" {
		return nil, nil, fmt.Errorf("cluster is required")
	}
	startedAt := time.Now()
	cs, clusterObj, err := clusteraccess.Resolve(ctx, factory, clusterName)
	if err != nil {
		return nil, nil, err
	}

	triggerType := strings.TrimSpace(opts.TriggerType)
	if triggerType == "" {
		triggerType = "manual"
	}

	snapshot, err := analyzer.Collect(ctx, cs.Client, strings.TrimSpace(opts.Namespace))
	if err != nil {
		finishedAt := time.Now()
		failed := &model.AiopsInspectionReport{
			ClusterId:    clusterObj.Id,
			TaskId:       opts.TaskId,
			ClusterName:  clusterObj.Name,
			Namespace:    strings.TrimSpace(opts.Namespace),
			Kind:         strings.TrimSpace(opts.Kind),
			Name:         strings.TrimSpace(opts.Name),
			TriggerType:  triggerType,
			Status:       model.DiagnosticStatusFailed,
			ErrorMessage: err.Error(),
			Duration:     time.Since(startedAt).Milliseconds(),
			StartedAt:    &startedAt,
			FinishedAt:   &finishedAt,
			TraceId:      opts.TraceId,
			UserId:       opts.UserId,
		}
		if created, createErr := factory.Aiops().InspectionReport().Create(ctx, failed); createErr == nil {
			failed = created
		}
		return failed, nil, err
	}

	issues := analyzer.DefaultRegistry().Analyze(snapshot)
	issues = filterIssues(issues, opts)

	finishedAt := time.Now()
	critical, warning, info := countSeverities(issues)
	summary := buildSummary(clusterObj.Name, issues, critical, warning, info)
	if len(snapshot.CollectionWarnings) > 0 {
		summary += "\ncollection warnings: " + strings.Join(snapshot.CollectionWarnings, "; ")
	}
	report := &model.AiopsInspectionReport{
		ClusterId:     clusterObj.Id,
		TaskId:        opts.TaskId,
		ClusterName:   clusterObj.Name,
		Namespace:     strings.TrimSpace(opts.Namespace),
		Kind:          strings.TrimSpace(opts.Kind),
		Name:          strings.TrimSpace(opts.Name),
		TriggerType:   triggerType,
		Status:        model.DiagnosticStatusSucceeded,
		Summary:       summary,
		IssueCount:    len(issues),
		CriticalCount: critical,
		WarningCount:  warning,
		InfoCount:     info,
		Duration:      finishedAt.Sub(startedAt).Milliseconds(),
		StartedAt:     &startedAt,
		FinishedAt:    &finishedAt,
		TraceId:       opts.TraceId,
		UserId:        opts.UserId,
	}
	if report, err = factory.Aiops().InspectionReport().Create(ctx, report); err != nil {
		return nil, nil, fmt.Errorf("create inspection report: %w", err)
	}

	rows := make([]model.AiopsDiagnosticIssue, 0, len(issues))
	for _, issue := range issues {
		rows = append(rows, model.AiopsDiagnosticIssue{
			ReportId:    report.Id,
			ClusterId:   clusterObj.Id,
			ClusterName: clusterObj.Name,
			Kind:        issue.Kind,
			Namespace:   issue.Namespace,
			Name:        issue.Name,
			Reason:      issue.Reason,
			Severity:    issue.Severity,
			Message:     fmt.Sprintf("%s %s: %s", issue.Kind, resourceRef(issue.Namespace, issue.Name), issue.Reason),
			Evidence:    issue.Evidence,
			Fingerprint: fingerprint(issue),
		})
	}
	if len(rows) > 0 {
		if err = factory.Aiops().DiagnosticIssue().CreateBatch(ctx, rows); err != nil {
			return report, nil, fmt.Errorf("create diagnostic issues: %w", err)
		}
	}
	return report, rows, nil
}

func filterIssues(issues []analyzer.Issue, opts Options) []analyzer.Issue {
	namespace := strings.TrimSpace(opts.Namespace)
	kind := normalizeKindFilter(opts.Kind)
	name := strings.TrimSpace(opts.Name)

	result := make([]analyzer.Issue, 0, len(issues))
	for _, issue := range issues {
		if namespace != "" && issue.Namespace != namespace {
			// Namespace-scoped runs skip cluster-scoped findings (e.g. Nodes).
			continue
		}
		if kind != "" && normalizeKindFilter(issue.Kind) != kind {
			continue
		}
		if name != "" && issue.Name != name {
			continue
		}
		result = append(result, issue)
	}
	return result
}

func normalizeKindFilter(kind string) string {
	kind = strings.ToLower(strings.TrimSpace(kind))
	kind = strings.TrimSuffix(kind, "s")
	switch kind {
	case "persistentvolumeclaim":
		return "pvc"
	case "horizontalpodautoscaler":
		return "hpa"
	case "poddisruptionbudget":
		return "pdb"
	default:
		return kind
	}
}

func countSeverities(issues []analyzer.Issue) (critical, warning, info int) {
	for _, issue := range issues {
		switch issue.Severity {
		case analyzer.SeverityCritical:
			critical++
		case analyzer.SeverityWarning:
			warning++
		case analyzer.SeverityInfo:
			info++
		}
	}
	return critical, warning, info
}

func buildSummary(clusterName string, issues []analyzer.Issue, critical, warning, info int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "cluster=%s total=%d critical=%d warning=%d info=%d",
		clusterName, len(issues), critical, warning, info)
	if len(issues) == 0 {
		b.WriteString("\nno abnormal resources detected")
		return b.String()
	}
	limit := len(issues)
	if limit > summaryMaxIssues {
		limit = summaryMaxIssues
	}
	for i := 0; i < limit; i++ {
		issue := issues[i]
		fmt.Fprintf(&b, "\n- [%s] %s %s: %s", issue.Severity, issue.Kind,
			resourceRef(issue.Namespace, issue.Name), issue.Reason)
		if evidence := strings.TrimSpace(issue.Evidence); evidence != "" {
			if runes := []rune(evidence); len(runes) > 200 {
				evidence = string(runes[:200])
			}
			fmt.Fprintf(&b, " (%s)", evidence)
		}
	}
	if len(issues) > limit {
		fmt.Fprintf(&b, "\n... and %d more issues", len(issues)-limit)
	}
	return b.String()
}

func resourceRef(namespace, name string) string {
	if namespace == "" {
		return name
	}
	return namespace + "/" + name
}

func fingerprint(issue analyzer.Issue) string {
	sum := sha256.Sum256([]byte(issue.Kind + "|" + issue.Namespace + "|" + issue.Name + "|" + issue.Reason))
	return hex.EncodeToString(sum[:16])
}
