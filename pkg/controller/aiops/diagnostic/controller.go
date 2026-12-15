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

	"github.com/gin-contrib/requestid"
	"github.com/gin-gonic/gin"
	"k8s.io/klog/v2"

	apierrors "github.com/caoyingjunz/pixiu/api/server/errors"
	"github.com/caoyingjunz/pixiu/api/server/httputils"
	"github.com/caoyingjunz/pixiu/cmd/app/config"
	diagnosticengine "github.com/caoyingjunz/pixiu/pkg/aiops/diagnostic"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/types"
)

type Interface interface {
	Trigger(ctx context.Context, req *types.CreateDiagnosticRequest) (*types.AiopsDiagnosticDetail, error)
	List(ctx context.Context, listOption types.ListOptions) (interface{}, error)
	Get(ctx context.Context, reportId int64) (*types.AiopsDiagnosticDetail, error)
}

type controller struct {
	cc      config.Config
	factory db.ShareDaoFactory
}

func New(cfg config.Config, f db.ShareDaoFactory) Interface {
	return &controller{cc: cfg, factory: f}
}

func (c *controller) Trigger(ctx context.Context, req *types.CreateDiagnosticRequest) (*types.AiopsDiagnosticDetail, error) {
	user, err := currentUser(ctx)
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
	user, err := currentUser(ctx)
	if err != nil {
		return nil, err
	}
	listOption.SetDefaultPageOption()

	opts := []db.Options{
		db.WithAiopsReportClusterName(strings.TrimSpace(listOption.ClusterName)),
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
	user, err := currentUser(ctx)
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
	return &types.AiopsDiagnosticDetail{
		Report: reportToType(report),
		Issues: issues,
	}, nil
}

func currentUser(ctx context.Context) (*model.User, error) {
	user, err := httputils.GetUserFromContext(ctx)
	if err != nil || user == nil {
		return nil, apierrors.NewError(fmt.Errorf("failed to get current user"), http.StatusUnauthorized)
	}
	return user, nil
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
