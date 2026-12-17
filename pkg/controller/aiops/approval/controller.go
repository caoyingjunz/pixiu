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

package approval

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
	"time"

	"k8s.io/klog/v2"

	apierrors "github.com/caoyingjunz/pixiu/api/server/errors"
	"github.com/caoyingjunz/pixiu/api/server/httputils"
	"github.com/caoyingjunz/pixiu/cmd/app/config"
	controllerutil "github.com/caoyingjunz/pixiu/pkg/controller/util"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/types"
	utilerrors "github.com/caoyingjunz/pixiu/pkg/util/errors"
)

const approvalValidity = 10 * time.Minute

type Interface interface {
	List(ctx context.Context, listOption types.ListOptions) (interface{}, error)
	Approve(ctx context.Context, id int64, req *types.AiopsApprovalDecisionRequest) (*types.AiopsApproval, error)
	Reject(ctx context.Context, id int64, req *types.AiopsApprovalDecisionRequest) (*types.AiopsApproval, error)
}

type controller struct {
	cc      config.Config
	factory db.ShareDaoFactory
}

func New(cfg config.Config, f db.ShareDaoFactory) Interface {
	return &controller{cc: cfg, factory: f}
}

func (c *controller) List(ctx context.Context, listOption types.ListOptions) (interface{}, error) {
	user, err := httputils.GetUserFromContext(ctx)
	if err != nil || user == nil {
		return nil, apierrors.NewError(fmt.Errorf("failed to get current user"), http.StatusUnauthorized)
	}
	listOption.SetDefaultPageOption()

	status := strings.TrimSpace(listOption.ApprovalStatus)
	if status == "" {
		status = model.ApprovalStatusPending
	}
	opts := []db.Options{db.WithAiopsApprovalRunId(listOption.RunId)}
	if status != "all" {
		opts = append(opts, db.WithAiopsApprovalStatus(status))
	}
	if user.Role != model.RoleRoot && user.Role != model.RoleAdmin {
		opts = append(opts, db.WithUser(user.Id))
	}

	total, err := c.factory.Aiops().Approval().Count(ctx, opts...)
	if err != nil {
		klog.Errorf("failed to count aiops approvals: %v", err)
		return nil, apierrors.ErrServerInternal
	}
	offset := (listOption.Page - 1) * listOption.Limit
	opts = append(opts, db.WithOrderByDesc(), db.WithOffset(offset), db.WithLimit(listOption.Limit))
	objects, err := c.factory.Aiops().Approval().List(ctx, opts...)
	if err != nil {
		klog.Errorf("failed to list aiops approvals: %v", err)
		return nil, apierrors.ErrServerInternal
	}

	items := make([]types.AiopsApproval, 0, len(objects))
	for i := range objects {
		items = append(items, *modelToType(&objects[i]))
	}
	return types.PageResult{
		PageRequest: types.PageRequest{Page: listOption.Page, Limit: listOption.Limit},
		Total:       total,
		Items:       items,
	}, nil
}

func (c *controller) Approve(
	ctx context.Context,
	id int64,
	req *types.AiopsApprovalDecisionRequest,
) (*types.AiopsApproval, error) {
	if err := controllerutil.CheckAdmin(ctx); err != nil {
		return nil, err
	}
	user, err := httputils.GetUserFromContext(ctx)
	if err != nil || user == nil {
		return nil, apierrors.NewError(fmt.Errorf("failed to get current user"), http.StatusUnauthorized)
	}
	object, err := c.factory.Aiops().Approval().Get(ctx, id)
	if err != nil {
		klog.Errorf("failed to get aiops approval(%d): %v", id, err)
		return nil, apierrors.ErrServerInternal
	}
	if object == nil {
		return nil, apierrors.NewError(fmt.Errorf("approval not found"), http.StatusNotFound)
	}
	if object.Status != model.ApprovalStatusPending {
		return nil, apierrors.NewError(fmt.Errorf("approval is not pending"), http.StatusConflict)
	}
	now := time.Now()
	if object.ExpiresAt != nil && now.After(*object.ExpiresAt) {
		if err = c.factory.Aiops().Approval().UpdateWithoutVersion(ctx, id, map[string]interface{}{
			"status": model.ApprovalStatusExpired,
		}); err != nil {
			klog.Warningf("failed to mark approval(%d) expired: %v", id, err)
		}
		return nil, apierrors.NewError(fmt.Errorf("approval expired"), http.StatusConflict)
	}
	token, err := newApprovalToken()
	if err != nil {
		klog.Errorf("failed to generate approval token: %v", err)
		return nil, apierrors.ErrServerInternal
	}
	comment := ""
	if req != nil {
		comment = strings.TrimSpace(req.Comment)
	}
	expiresAt := now.Add(approvalValidity)
	updates := map[string]interface{}{
		"status":        model.ApprovalStatusApproved,
		"approver_id":   user.Id,
		"approver_name": user.Name,
		"comment":       comment,
		"token":         token,
		"decided_at":    now,
		"expires_at":    expiresAt,
	}
	if err = c.factory.Aiops().Approval().Update(ctx, id, object.ResourceVersion, updates); err != nil {
		if utilerrors.IsRecordNotFound(err) {
			return nil, apierrors.NewError(fmt.Errorf("approval already decided or resource version conflict"), http.StatusConflict)
		}
		klog.Errorf("failed to approve aiops approval(%d): %v", id, err)
		return nil, apierrors.ErrServerInternal
	}
	object.Status = model.ApprovalStatusApproved
	object.ApproverId = user.Id
	object.ApproverName = user.Name
	object.Comment = comment
	object.Token = token
	object.DecidedAt = &now
	object.ExpiresAt = &expiresAt
	object.ResourceVersion++
	return modelToType(object), nil
}

func (c *controller) Reject(
	ctx context.Context,
	id int64,
	req *types.AiopsApprovalDecisionRequest,
) (*types.AiopsApproval, error) {
	if err := controllerutil.CheckAdmin(ctx); err != nil {
		return nil, err
	}
	user, err := httputils.GetUserFromContext(ctx)
	if err != nil || user == nil {
		return nil, apierrors.NewError(fmt.Errorf("failed to get current user"), http.StatusUnauthorized)
	}
	object, err := c.factory.Aiops().Approval().Get(ctx, id)
	if err != nil {
		klog.Errorf("failed to get aiops approval(%d): %v", id, err)
		return nil, apierrors.ErrServerInternal
	}
	if object == nil {
		return nil, apierrors.NewError(fmt.Errorf("approval not found"), http.StatusNotFound)
	}
	if object.Status != model.ApprovalStatusPending {
		return nil, apierrors.NewError(fmt.Errorf("approval is not pending"), http.StatusConflict)
	}
	now := time.Now()
	comment := ""
	if req != nil {
		comment = strings.TrimSpace(req.Comment)
	}
	updates := map[string]interface{}{
		"status":        model.ApprovalStatusRejected,
		"approver_id":   user.Id,
		"approver_name": user.Name,
		"comment":       comment,
		"decided_at":    now,
	}
	if err = c.factory.Aiops().Approval().Update(ctx, id, object.ResourceVersion, updates); err != nil {
		if utilerrors.IsRecordNotFound(err) {
			return nil, apierrors.NewError(fmt.Errorf("approval already decided or resource version conflict"), http.StatusConflict)
		}
		klog.Errorf("failed to reject aiops approval(%d): %v", id, err)
		return nil, apierrors.ErrServerInternal
	}
	object.Status = model.ApprovalStatusRejected
	object.ApproverId = user.Id
	object.ApproverName = user.Name
	object.Comment = comment
	object.DecidedAt = &now
	object.ResourceVersion++
	return modelToType(object), nil
}

func newApprovalToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func modelToType(object *model.AiopsApproval) *types.AiopsApproval {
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
