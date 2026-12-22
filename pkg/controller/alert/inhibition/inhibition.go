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

package inhibition

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"k8s.io/klog/v2"

	apierrors "github.com/caoyingjunz/pixiu/api/server/errors"
	"github.com/caoyingjunz/pixiu/cmd/app/config"
	ctrlutil "github.com/caoyingjunz/pixiu/pkg/controller/util"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/types"
	utilerrors "github.com/caoyingjunz/pixiu/pkg/util/errors"
)

type Interface interface {
	Create(ctx context.Context, req *types.CreateAlertInhibitionRequest) error
	Update(ctx context.Context, inhibitionId int64, req *types.UpdateAlertInhibitionRequest) error
	Delete(ctx context.Context, inhibitionId int64) error
	Get(ctx context.Context, inhibitionId int64) (*types.AlertInhibition, error)
	List(ctx context.Context, listOption types.ListOptions) (interface{}, error)
}

type controller struct {
	cc      config.Config
	factory db.ShareDaoFactory
}

func New(cfg config.Config, f db.ShareDaoFactory) Interface {
	return &controller{cc: cfg, factory: f}
}

func (c *controller) Create(ctx context.Context, req *types.CreateAlertInhibitionRequest) error {
	if err := ctrlutil.CheckAdmin(ctx); err != nil {
		return err
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return apierrors.NewError(fmt.Errorf("name is required"), http.StatusBadRequest)
	}
	sourceMatchLabels, err := normalizeMatchLabels(req.SourceMatchLabels, "source_match_labels")
	if err != nil {
		return apierrors.NewError(err, http.StatusBadRequest)
	}
	targetMatchLabels, err := normalizeMatchLabels(req.TargetMatchLabels, "target_match_labels")
	if err != nil {
		return apierrors.NewError(err, http.StatusBadRequest)
	}

	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}

	createdBy, err := ctrlutil.UserNameFromContext(ctx)
	if err != nil {
		return err
	}
	_, err = c.factory.Alert().Inhibition().Create(ctx, &model.AlertInhibition{
		Name:              name,
		Description:       req.Description,
		SourceMatchLabels: sourceMatchLabels,
		TargetMatchLabels: targetMatchLabels,
		EqualLabels:       normalizeEqualLabels(req.EqualLabels),
		Enabled:           enabled,
		CreatedBy:         createdBy,
		Extension:         req.Extension,
	})
	if err != nil {
		klog.Errorf("failed to create alert inhibition(%s): %v", name, err)
		return apierrors.ErrServerInternal
	}
	return nil
}

// 更新前置检查：资源存在
func (c *controller) preUpdate(ctx context.Context, inhibitionId int64) error {
	object, err := c.factory.Alert().Inhibition().Get(ctx, inhibitionId)
	if err != nil {
		klog.Errorf("failed to get alert inhibition(%d): %v", inhibitionId, err)
		return apierrors.ErrServerInternal
	}
	if object == nil {
		return apierrors.NewError(fmt.Errorf("alert inhibition not found"), http.StatusNotFound)
	}
	return nil
}

func (c *controller) Update(ctx context.Context, inhibitionId int64, req *types.UpdateAlertInhibitionRequest) error {
	if err := ctrlutil.CheckAdmin(ctx); err != nil {
		return err
	}
	if err := c.preUpdate(ctx, inhibitionId); err != nil {
		klog.Errorf("pre-update check failed for alert inhibition(%d): %v", inhibitionId, err)
		return err
	}

	updates := map[string]interface{}{}
	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" {
			return apierrors.NewError(fmt.Errorf("name is required"), http.StatusBadRequest)
		}
		updates["name"] = name
	}
	if req.Description != nil {
		updates["description"] = *req.Description
	}
	if req.SourceMatchLabels != nil {
		sourceMatchLabels, err := normalizeMatchLabels(*req.SourceMatchLabels, "source_match_labels")
		if err != nil {
			return apierrors.NewError(err, http.StatusBadRequest)
		}
		updates["source_match_labels"] = sourceMatchLabels
	}
	if req.TargetMatchLabels != nil {
		targetMatchLabels, err := normalizeMatchLabels(*req.TargetMatchLabels, "target_match_labels")
		if err != nil {
			return apierrors.NewError(err, http.StatusBadRequest)
		}
		updates["target_match_labels"] = targetMatchLabels
	}
	if req.EqualLabels != nil {
		updates["equal_labels"] = normalizeEqualLabels(*req.EqualLabels)
	}
	if req.Enabled != nil {
		updates["enabled"] = *req.Enabled
	}
	if req.Extension != nil {
		updates["extension"] = *req.Extension
	}
	if len(updates) == 0 {
		klog.V(2).Infof("alert inhibition(%d): no fields to update", inhibitionId)
		return apierrors.NewError(fmt.Errorf("no fields to update"), http.StatusBadRequest)
	}
	if err := c.factory.Alert().Inhibition().Update(ctx, inhibitionId, req.ResourceVersion, updates); err != nil {
		if utilerrors.IsRecordNotFound(err) {
			return apierrors.NewError(fmt.Errorf("alert inhibition not found"), http.StatusNotFound)
		}
		klog.Errorf("failed to update alert inhibition(%d): %v", inhibitionId, err)
		return apierrors.ErrServerInternal
	}
	return nil
}

func (c *controller) Delete(ctx context.Context, inhibitionId int64) error {
	if err := ctrlutil.CheckAdmin(ctx); err != nil {
		return err
	}
	if err := c.factory.Alert().Inhibition().Delete(ctx, inhibitionId); err != nil {
		if utilerrors.IsRecordNotFound(err) {
			return apierrors.NewError(fmt.Errorf("alert inhibition not found"), http.StatusNotFound)
		}
		klog.Errorf("failed to delete alert inhibition(%d): %v", inhibitionId, err)
		return apierrors.ErrServerInternal
	}
	return nil
}

func (c *controller) Get(ctx context.Context, inhibitionId int64) (*types.AlertInhibition, error) {
	if err := ctrlutil.CheckAdmin(ctx); err != nil {
		return nil, err
	}
	object, err := c.factory.Alert().Inhibition().Get(ctx, inhibitionId)
	if err != nil {
		klog.Errorf("failed to get alert inhibition(%d): %v", inhibitionId, err)
		return nil, apierrors.ErrServerInternal
	}
	if object == nil {
		return nil, apierrors.NewError(fmt.Errorf("alert inhibition not found"), http.StatusNotFound)
	}
	return modelToType(object), nil
}

func (c *controller) List(ctx context.Context, listOption types.ListOptions) (interface{}, error) {
	if err := ctrlutil.CheckAdmin(ctx); err != nil {
		return nil, err
	}
	listOption.SetDefaultPageOption()

	pageResult := types.PageResult{
		PageRequest: types.PageRequest{
			Page:  listOption.Page,
			Limit: listOption.Limit,
		},
	}

	opts := buildListOpts(listOption)

	var err error
	pageResult.Total, err = c.factory.Alert().Inhibition().Count(ctx, opts...)
	if err != nil {
		klog.Errorf("failed to count alert inhibitions: %v", err)
		pageResult.Message = err.Error()
	}

	offset := (listOption.Page - 1) * listOption.Limit
	opts = append(opts, []db.Options{
		db.WithModifyOrderByDesc(),
		db.WithOffset(offset),
		db.WithLimit(listOption.Limit),
	}...)

	objects, err := c.factory.Alert().Inhibition().List(ctx, opts...)
	if err != nil {
		klog.Errorf("failed to list alert inhibitions: %v", err)
		pageResult.Message = err.Error()
		return nil, apierrors.ErrServerInternal
	}

	items := make([]types.AlertInhibition, 0, len(objects))
	for i := range objects {
		items = append(items, *modelToType(&objects[i]))
	}
	pageResult.Items = items

	return pageResult, nil
}

func buildListOpts(opt types.ListOptions) []db.Options {
	opts := []db.Options{}
	if opt.Enabled != nil {
		opts = append(opts, db.WithEnabled(*opt.Enabled))
	}
	if opt.NameSelector != "" {
		opts = append(opts, db.WithNameLike(opt.NameSelector))
	}
	return opts
}

// normalizeMatchLabels 校验并归一化匹配标签：必须是至少含一个非空 key 的 JSON object。
func normalizeMatchLabels(raw, field string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("%s must be a non-empty JSON object", field)
	}
	values := map[string]string{}
	if err := json.Unmarshal([]byte(trimmed), &values); err != nil {
		return "", fmt.Errorf("%s must be a JSON object of string key-values: %w", field, err)
	}
	if len(values) == 0 {
		return "", fmt.Errorf("%s must contain at least one label", field)
	}
	for key := range values {
		if strings.TrimSpace(key) == "" {
			return "", fmt.Errorf("%s contains an empty label key", field)
		}
	}
	normalized, err := json.Marshal(values)
	if err != nil {
		return "", fmt.Errorf("%s marshal failed: %w", field, err)
	}
	return string(normalized), nil
}

// normalizeEqualLabels 归一化 equal_labels：逗号分隔、去空白、忽略空项。
func normalizeEqualLabels(raw string) string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		out = append(out, part)
	}
	return strings.Join(out, ",")
}

func modelToType(object *model.AlertInhibition) *types.AlertInhibition {
	return &types.AlertInhibition{
		PixiuMeta: types.PixiuMeta{Id: object.Id, ResourceVersion: object.ResourceVersion},
		TimeMeta:  types.TimeMeta{GmtCreate: object.GmtCreate, GmtModified: object.GmtModified},
		Name:      object.Name, Description: object.Description,
		SourceMatchLabels: object.SourceMatchLabels, TargetMatchLabels: object.TargetMatchLabels,
		EqualLabels: object.EqualLabels, Enabled: object.Enabled,
		CreatedBy: object.CreatedBy, Extension: object.Extension,
	}
}
