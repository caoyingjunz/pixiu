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

package diagnostic

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-contrib/requestid"
	"github.com/gin-gonic/gin"
	"k8s.io/klog/v2"

	apierrors "github.com/caoyingjunz/pixiu/api/server/errors"
	"github.com/caoyingjunz/pixiu/cmd/app/config"
	diagnosticengine "github.com/caoyingjunz/pixiu/pkg/aiops/diagnostic"
	"github.com/caoyingjunz/pixiu/pkg/aiops/runstream"
	controllerutil "github.com/caoyingjunz/pixiu/pkg/controller/util"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/types"
)

type Interface interface {
	Trigger(ctx context.Context, req *types.CreateDiagnosticRequest) (*types.AiopsDiagnosticDetail, error)
	List(ctx context.Context, listOption types.ListOptions) (interface{}, error)
	Get(ctx context.Context, reportId int64) (*types.AiopsDiagnosticDetail, error)
	Stream(ctx context.Context, reportId int64, emit func(*types.AiopsStreamEvent) error) error
}

type controller struct {
	cc      config.Config
	factory db.ShareDaoFactory
}

func New(cfg config.Config, f db.ShareDaoFactory) Interface {
	return &controller{cc: cfg, factory: f}
}

func (c *controller) Trigger(ctx context.Context, req *types.CreateDiagnosticRequest) (*types.AiopsDiagnosticDetail, error) {
	user, err := controllerutil.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	if req == nil || strings.TrimSpace(req.Cluster) == "" {
		return nil, apierrors.NewError(fmt.Errorf("cluster is required"), http.StatusBadRequest)
	}
	report, issues, err := diagnosticengine.Run(ctx, c.factory, strings.TrimSpace(req.Cluster), diagnosticengine.Options{
		Namespace:   strings.TrimSpace(req.Namespace),
		Kind:        strings.TrimSpace(req.Kind),
		Name:        strings.TrimSpace(req.Name),
		TriggerType: "manual",
		TraceId:     traceIDFromContext(ctx),
		UserId:      user.Id,
	})
	if err != nil {
		if report != nil {
			klog.Errorf("diagnostic for cluster %q failed: %v", req.Cluster, err)
			return buildDetail(report, issues), err
		}
		return nil, err
	}
	return buildDetail(report, issues), nil
}

func (c *controller) List(ctx context.Context, listOption types.ListOptions) (interface{}, error) {
	user, err := controllerutil.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	listOption.SetDefaultPageOption()

	opts := []db.Options{
		db.WithAiopsReportClusterName(strings.TrimSpace(listOption.ClusterName)),
		db.WithAiopsReportTaskId(listOption.TaskId),
	}
	if user.Role != model.RoleRoot && user.Role != model.RoleAdmin {
		opts = append(opts, db.WithUser(user.Id))
	} else if listOption.UserId != 0 {
		opts = append(opts, db.WithUser(listOption.UserId))
	}
	total, err := c.factory.Aiops().InspectionReport().Count(ctx, opts...)
	if err != nil {
		klog.Errorf("failed to count aiops diagnostic reports: %v", err)
		return nil, apierrors.ErrServerInternal
	}
	offset := (listOption.Page - 1) * listOption.Limit
	opts = append(opts, db.WithOrderByDesc(), db.WithOffset(offset), db.WithLimit(listOption.Limit))
	objects, err := c.factory.Aiops().InspectionReport().List(ctx, opts...)
	if err != nil {
		klog.Errorf("failed to list aiops diagnostic reports: %v", err)
		return nil, apierrors.ErrServerInternal
	}
	items := make([]types.AiopsDiagnosticReport, 0, len(objects))
	for i := range objects {
		items = append(items, *reportToType(&objects[i]))
	}
	return types.PageResult{
		PageRequest: types.PageRequest{Page: listOption.Page, Limit: listOption.Limit},
		Total:       total,
		Items:       items,
	}, nil
}

func (c *controller) Get(ctx context.Context, reportId int64) (*types.AiopsDiagnosticDetail, error) {
	user, err := controllerutil.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	report, err := c.factory.Aiops().InspectionReport().Get(ctx, reportId)
	if err != nil {
		klog.Errorf("failed to get aiops diagnostic report(%d): %v", reportId, err)
		return nil, apierrors.ErrServerInternal
	}
	if report == nil || !canReadReport(user, report) {
		return nil, apierrors.NewError(fmt.Errorf("diagnostic report not found"), http.StatusNotFound)
	}
	rows, err := c.factory.Aiops().DiagnosticIssue().List(ctx, db.WithAiopsReportId(reportId))
	if err != nil {
		klog.Errorf("failed to list issues for diagnostic report(%d): %v", reportId, err)
		return nil, apierrors.ErrServerInternal
	}
	issues := make([]types.AiopsDiagnosticIssue, 0, len(rows))
	for i := range rows {
		issues = append(issues, *issueToType(&rows[i]))
	}
	detail := &types.AiopsDiagnosticDetail{
		Report: reportToType(report),
		Issues: issues,
	}
	c.attachAgentConclusion(ctx, detail, report)
	return detail, nil
}

// Stream subscribes to the in-process live event stream for an inspection
// execution report. Buffered events are replayed first, then live events are
// forwarded until the run finishes or the client disconnects. When no active
// (or recently finished) stream exists for the report, Stream returns
// immediately so callers can fall back to polling the report detail.
func (c *controller) Stream(ctx context.Context, reportId int64, emit func(*types.AiopsStreamEvent) error) error {
	user, err := controllerutil.CurrentUser(ctx)
	if err != nil {
		return err
	}
	report, err := c.factory.Aiops().InspectionReport().Get(ctx, reportId)
	if err != nil {
		klog.Errorf("failed to get aiops diagnostic report(%d): %v", reportId, err)
		return apierrors.ErrServerInternal
	}
	if report == nil || !canReadReport(user, report) {
		return apierrors.NewError(fmt.Errorf("diagnostic report not found"), http.StatusNotFound)
	}
	if emit == nil {
		return nil
	}
	sub := runstream.Subscribe(reportId)
	if sub == nil {
		return nil
	}
	defer sub.Cancel()
	for _, ev := range sub.Replay {
		if err = emit(ev); err != nil {
			return nil
		}
	}
	if sub.Done {
		return nil
	}
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case ev, ok := <-sub.Events:
			if !ok {
				return nil
			}
			if err = emit(ev); err != nil {
				return nil
			}
		case <-ticker.C:
			if err = emit(&types.AiopsStreamEvent{Type: "heartbeat"}); err != nil {
				return nil
			}
		}
	}
}

// attachAgentConclusion matches the inspection agent run for an inspection
// task report (same trigger_ref, scenario=inspection) and attaches its
// Markdown conclusion. Matching failures are logged and never fail the detail
// request; non-task reports are left untouched.
func (c *controller) attachAgentConclusion(ctx context.Context, detail *types.AiopsDiagnosticDetail, report *model.AiopsInspectionReport) {
	if detail == nil || report == nil {
		return
	}
	if report.TriggerType != "inspection" || report.TaskId <= 0 || strings.TrimSpace(report.TraceId) == "" {
		return
	}
	runs, err := c.factory.Aiops().AgentRun().List(ctx,
		db.WithAiopsRunTriggerRef(report.TraceId),
		db.WithAiopsAgentScenario(model.AgentScenarioInspection),
		db.WithOrderByDesc(),
		db.WithLimit(50),
	)
	if err != nil {
		klog.Warningf("failed to list inspection agent runs for report(%d): %v", report.Id, err)
		return
	}
	run := pickAgentRunForReport(runs, report)
	if run == nil {
		return
	}
	detail.AgentRunId = run.Id
	detail.AgentStatus = run.Status
	detail.AgentOutput = run.OutputText
}

// pickAgentRunForReport selects the inspection agent run that belongs to the
// given report. Multiple runs may share the same daily trigger_ref (e.g.
// scheduled run plus manual runs), so the run whose started_at is closest to
// the report's finished_at wins; ties or missing timestamps fall back to the
// latest run by id. An empty output_text does not disqualify a candidate
// (the run may still be running or failed).
func pickAgentRunForReport(runs []model.AiopsAgentRun, report *model.AiopsInspectionReport) *model.AiopsAgentRun {
	if len(runs) == 0 {
		return nil
	}
	var latest *model.AiopsAgentRun
	for i := range runs {
		run := &runs[i]
		if latest == nil || run.Id > latest.Id {
			latest = run
		}
	}
	if report == nil || report.FinishedAt == nil {
		return latest
	}
	var (
		closest     *model.AiopsAgentRun
		closestDiff time.Duration
	)
	for i := range runs {
		run := &runs[i]
		if run.StartedAt == nil {
			continue
		}
		diff := run.StartedAt.Sub(*report.FinishedAt)
		if diff < 0 {
			diff = -diff
		}
		if closest == nil || diff < closestDiff || (diff == closestDiff && run.Id > closest.Id) {
			closest = run
			closestDiff = diff
		}
	}
	if closest != nil {
		return closest
	}
	return latest
}

// PickAgentRunForReport exposes the inspection agent run matcher so other
// packages (e.g. inspection task list summarizing the latest run status) can
// reuse the same matching rules as the diagnostic detail endpoint.
func PickAgentRunForReport(runs []model.AiopsAgentRun, report *model.AiopsInspectionReport) *model.AiopsAgentRun {
	return pickAgentRunForReport(runs, report)
}

func canReadReport(user *model.User, report *model.AiopsInspectionReport) bool {
	if report == nil {
		return false
	}
	if user.Role == model.RoleRoot || user.Role == model.RoleAdmin {
		return true
	}
	return report.UserId == user.Id
}

func traceIDFromContext(ctx context.Context) string {
	ginCtx, ok := ctx.(*gin.Context)
	if !ok {
		return ""
	}
	return requestid.Get(ginCtx)
}

func buildDetail(report *model.AiopsInspectionReport, rows []model.AiopsDiagnosticIssue) *types.AiopsDiagnosticDetail {
	issues := make([]types.AiopsDiagnosticIssue, 0, len(rows))
	for i := range rows {
		issues = append(issues, *issueToType(&rows[i]))
	}
	return &types.AiopsDiagnosticDetail{
		Report: reportToType(report),
		Issues: issues,
	}
}

func reportToType(object *model.AiopsInspectionReport) *types.AiopsDiagnosticReport {
	if object == nil {
		return nil
	}
	return &types.AiopsDiagnosticReport{
		PixiuMeta: types.PixiuMeta{
			Id:              object.Id,
			ResourceVersion: object.ResourceVersion,
		},
		TimeMeta: types.TimeMeta{
			GmtCreate:   object.GmtCreate,
			GmtModified: object.GmtModified,
		},
		ClusterId:     object.ClusterId,
		TaskId:        object.TaskId,
		ClusterName:   object.ClusterName,
		Namespace:     object.Namespace,
		Kind:          object.Kind,
		Name:          object.Name,
		TriggerType:   object.TriggerType,
		Status:        object.Status,
		Summary:       object.Summary,
		IssueCount:    object.IssueCount,
		CriticalCount: object.CriticalCount,
		WarningCount:  object.WarningCount,
		InfoCount:     object.InfoCount,
		ErrorMessage:  object.ErrorMessage,
		Duration:      object.Duration,
		StartedAt:     object.StartedAt,
		FinishedAt:    object.FinishedAt,
		TraceId:       object.TraceId,
		UserId:        object.UserId,
	}
}

func issueToType(object *model.AiopsDiagnosticIssue) *types.AiopsDiagnosticIssue {
	return &types.AiopsDiagnosticIssue{
		PixiuMeta: types.PixiuMeta{
			Id:              object.Id,
			ResourceVersion: object.ResourceVersion,
		},
		TimeMeta: types.TimeMeta{
			GmtCreate:   object.GmtCreate,
			GmtModified: object.GmtModified,
		},
		ReportId:    object.ReportId,
		ClusterId:   object.ClusterId,
		ClusterName: object.ClusterName,
		Kind:        object.Kind,
		Namespace:   object.Namespace,
		Name:        object.Name,
		Reason:      object.Reason,
		Severity:    object.Severity,
		Message:     object.Message,
		Evidence:    object.Evidence,
		Fingerprint: object.Fingerprint,
	}
}
