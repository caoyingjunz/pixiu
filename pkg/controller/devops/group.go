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

package devops

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	apierrors "github.com/caoyingjunz/pixiu/api/server/errors"
	controllerutil "github.com/caoyingjunz/pixiu/pkg/controller/util"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/types"
	utilerrors "github.com/caoyingjunz/pixiu/pkg/util/errors"
)

const (
	groupNameMaxLen        = 64
	groupDescriptionMaxLen = 512
)

func modelToGroupType(object *model.DevopsGroup) *types.DevopsGroup {
	if object == nil {
		return nil
	}
	return &types.DevopsGroup{
		Id:          object.Id,
		Name:        object.Name,
		Description: object.Description,
		GmtCreate:   object.GmtCreate.Format("2006-01-02 15:04:05"),
	}
}

// normalizeGroupFields 去首尾空格并校验分组名称/描述规则。
func normalizeGroupFields(reqName, reqDescription string) (string, string, error) {
	name := strings.TrimSpace(reqName)
	if name == "" {
		return "", "", apierrors.NewError(fmt.Errorf("分组名称不能为空"), http.StatusBadRequest)
	}
	if utf8.RuneCountInString(name) > groupNameMaxLen {
		return "", "", apierrors.NewError(fmt.Errorf("分组名称长度不能超过 %d 个字符", groupNameMaxLen), http.StatusBadRequest)
	}
	description := strings.TrimSpace(reqDescription)
	if utf8.RuneCountInString(description) > groupDescriptionMaxLen {
		return "", "", apierrors.NewError(fmt.Errorf("分组描述长度不能超过 %d 个字符", groupDescriptionMaxLen), http.StatusBadRequest)
	}
	return name, description, nil
}

func (c *controller) ListGroups(ctx context.Context) (*types.ListDevopsGroupsResult, error) {
	objects, err := c.factory.Devops().Group().List(ctx, db.WithOrderByASC())
	if err != nil {
		return nil, apierrors.ErrServerInternal
	}
	items := make([]types.DevopsGroup, 0, len(objects))
	for i := range objects {
		items = append(items, *modelToGroupType(&objects[i]))
	}
	return &types.ListDevopsGroupsResult{Items: items}, nil
}

func (c *controller) CreateGroup(ctx context.Context, req *types.CreateDevopsGroupRequest) (*types.DevopsGroup, error) {
	if err := controllerutil.CheckAdmin(ctx); err != nil {
		return nil, err
	}
	if req == nil {
		return nil, apierrors.NewError(fmt.Errorf("empty devops group request"), http.StatusBadRequest)
	}
	name, description, err := normalizeGroupFields(req.Name, req.Description)
	if err != nil {
		return nil, err
	}
	dup, err := c.factory.Devops().Group().List(ctx, db.WithName(name))
	if err != nil {
		return nil, apierrors.ErrServerInternal
	}
	if len(dup) > 0 {
		return nil, apierrors.NewError(fmt.Errorf("分组名称 %s 已存在", name), http.StatusConflict)
	}
	object := &model.DevopsGroup{
		Name:        name,
		Description: description,
	}
	saved, err := c.factory.Devops().Group().Create(ctx, object)
	if err != nil {
		return nil, apierrors.ErrServerInternal
	}
	return modelToGroupType(saved), nil
}

func (c *controller) UpdateGroup(ctx context.Context, id int64, req *types.UpdateDevopsGroupRequest) (*types.DevopsGroup, error) {
	if err := controllerutil.CheckAdmin(ctx); err != nil {
		return nil, err
	}
	if req == nil {
		return nil, apierrors.NewError(fmt.Errorf("empty devops group request"), http.StatusBadRequest)
	}
	name, description, err := normalizeGroupFields(req.Name, req.Description)
	if err != nil {
		return nil, err
	}
	existing, err := c.factory.Devops().Group().Get(ctx, id)
	if err != nil {
		return nil, apierrors.ErrServerInternal
	}
	if existing == nil {
		return nil, apierrors.NewError(fmt.Errorf("分组不存在"), http.StatusNotFound)
	}
	dup, err := c.factory.Devops().Group().List(ctx, db.WithName(name))
	if err != nil {
		return nil, apierrors.ErrServerInternal
	}
	for i := range dup {
		if dup[i].Id != id {
			return nil, apierrors.NewError(fmt.Errorf("分组名称 %s 已存在", name), http.StatusConflict)
		}
	}
	updates := map[string]interface{}{
		"name":        name,
		"description": description,
	}
	if err := c.factory.Devops().Group().Update(ctx, id, existing.ResourceVersion, updates); err != nil {
		if utilerrors.IsRecordNotFound(err) {
			return nil, apierrors.NewError(fmt.Errorf("分组已被修改，请刷新后重试"), http.StatusConflict)
		}
		return nil, apierrors.ErrServerInternal
	}
	updated, err := c.factory.Devops().Group().Get(ctx, id)
	if err != nil {
		return nil, apierrors.ErrServerInternal
	}
	if updated == nil {
		return nil, apierrors.NewError(fmt.Errorf("分组不存在"), http.StatusNotFound)
	}
	return modelToGroupType(updated), nil
}

func (c *controller) DeleteGroup(ctx context.Context, id int64) error {
	if err := controllerutil.CheckAdmin(ctx); err != nil {
		return err
	}
	if err := c.factory.Devops().Group().Delete(ctx, id); err != nil {
		if utilerrors.IsRecordNotFound(err) {
			return apierrors.NewError(fmt.Errorf("分组不存在"), http.StatusNotFound)
		}
		return apierrors.ErrServerInternal
	}
	return nil
}
