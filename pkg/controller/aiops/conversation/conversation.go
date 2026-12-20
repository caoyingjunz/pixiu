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

package conversation

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"k8s.io/klog/v2"

	apierrors "github.com/caoyingjunz/pixiu/api/server/errors"
	"github.com/caoyingjunz/pixiu/cmd/app/config"
	conversationhistory "github.com/caoyingjunz/pixiu/pkg/controller/aiops/history"
	controllerutil "github.com/caoyingjunz/pixiu/pkg/controller/util"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/types"
	utilerrors "github.com/caoyingjunz/pixiu/pkg/util/errors"
)

type Interface interface {
	Delete(ctx context.Context, id int64) error
	Rename(ctx context.Context, id int64, title string) error
	Get(ctx context.Context, id int64) (*types.Conversation, error)
	GetCurrent(ctx context.Context) (*types.Conversation, error)
	SetCurrent(ctx context.Context, id int64) error
	List(ctx context.Context, listOption types.ListOptions) (interface{}, error)
	ListExecutions(ctx context.Context, conversationId int64, listOption types.ListOptions) (interface{}, error)
}

type controller struct {
	cc      config.Config
	factory db.ShareDaoFactory
}

func New(cfg config.Config, f db.ShareDaoFactory) Interface {
	return &controller{cc: cfg, factory: f}
}

const maxManualConversationTitleRunes = 60

func (c *controller) Rename(ctx context.Context, id int64, title string) error {
	user, err := controllerutil.CurrentUser(ctx)
	if err != nil {
		return err
	}
	normalized := strings.Join(strings.Fields(strings.TrimSpace(title)), " ")
	if normalized == "" {
		return apierrors.NewError(fmt.Errorf("title is required"), http.StatusBadRequest)
	}
	if runes := []rune(normalized); len(runes) > maxManualConversationTitleRunes {
		normalized = string(runes[:maxManualConversationTitleRunes])
	}
	object, err := c.factory.Aiops().Conversation().Get(ctx, id)
	if err != nil {
		klog.Errorf("failed to get conversation(%d): %v", id, err)
		return apierrors.ErrServerInternal
	}
	if object == nil || (user.Role != model.RoleRoot && object.UserId != user.Id) {
		return apierrors.NewError(fmt.Errorf("conversation not found"), http.StatusNotFound)
	}
	if err = c.factory.Aiops().Conversation().Update(ctx, object.Id, object.ResourceVersion, map[string]interface{}{
		"title": normalized,
	}); err != nil {
		if utilerrors.IsRecordNotFound(err) {
			return apierrors.NewError(fmt.Errorf("conversation not found"), http.StatusNotFound)
		}
		klog.Errorf("failed to rename conversation(%d): %v", id, err)
		return apierrors.ErrServerInternal
	}
	return nil
}

func (c *controller) Delete(ctx context.Context, id int64) error {
	user, err := controllerutil.CurrentUser(ctx)
	if err != nil {
		return err
	}
	old, err := c.factory.Aiops().Conversation().Get(ctx, id)
	if err != nil {
		klog.Errorf("failed to get conversation(%d): %v", id, err)
		return apierrors.ErrServerInternal
	}
	if old == nil || (user.Role != model.RoleRoot && old.UserId != user.Id) {
		return apierrors.NewError(fmt.Errorf("conversation not found"), http.StatusNotFound)
	}

	if err = c.factory.Transaction(ctx, func(tx db.ShareDaoFactory) error {
		if err := tx.Aiops().Conversation().Delete(ctx, id); err != nil {
			return err
		}
		return tx.Aiops().Message().DeleteBy(ctx, db.WithConversationId(id))
	}); err != nil {
		if utilerrors.IsRecordNotFound(err) {
			return apierrors.NewError(fmt.Errorf("conversation not found"), http.StatusNotFound)
		}
		klog.Errorf("failed to delete conversation(%d): %v", id, err)
		return apierrors.ErrServerInternal
	}
	return nil
}

func (c *controller) Get(ctx context.Context, id int64) (*types.Conversation, error) {
	user, err := controllerutil.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	object, err := c.factory.Aiops().Conversation().Get(ctx, id)
	if err != nil {
		klog.Errorf("failed to get conversation(%d): %v", id, err)
		return nil, apierrors.ErrServerInternal
	}
	if object == nil || (user.Role != model.RoleRoot && object.UserId != user.Id) {
		return nil, apierrors.NewError(fmt.Errorf("conversation not found"), http.StatusNotFound)
	}
	result := modelToType(object)
	c.fillHistory(ctx, result, object.Id)
	return result, nil
}

// fillHistory 从 messages 表实时组装会话详情的 history 字段，供前端渲染对话记录。
// 列表接口不调用此方法，避免 N+1 查询；详情/当前会话才需要完整历史。
func (c *controller) fillHistory(ctx context.Context, result *types.Conversation, conversationID int64) {
	msgs, err := conversationhistory.LoadConversationMessages(ctx, c.factory, conversationID)
	if err != nil {
		klog.Warningf("failed to load conversation(%d) messages for detail: %v", conversationID, err)
		return
	}
	result.History = conversationhistory.MessagesToHistoryJSON(msgs)
}

func (c *controller) GetCurrent(ctx context.Context) (*types.Conversation, error) {
	user, err := controllerutil.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	object, err := c.factory.Aiops().Conversation().GetCurrent(ctx, user.Id)
	if err != nil {
		klog.Errorf("failed to get current conversation: %v", err)
		return nil, apierrors.ErrServerInternal
	}
	if object == nil {
		return nil, nil
	}
	result := modelToType(object)
	c.fillHistory(ctx, result, object.Id)
	return result, nil
}

func (c *controller) SetCurrent(ctx context.Context, id int64) error {
	user, err := controllerutil.CurrentUser(ctx)
	if err != nil {
		return err
	}
	// id<=0 表示新建会话 / 取消当前会话：直接清空当前用户的 is_current 标记
	if id <= 0 {
		if err = c.factory.Aiops().Conversation().SetCurrent(ctx, user.Id, 0); err != nil {
			klog.Errorf("failed to clear current conversation: %v", err)
			return apierrors.ErrServerInternal
		}
		return nil
	}
	object, err := c.factory.Aiops().Conversation().Get(ctx, id)
	if err != nil {
		klog.Errorf("failed to get conversation(%d): %v", id, err)
		return apierrors.ErrServerInternal
	}
	if object == nil || (user.Role != model.RoleRoot && object.UserId != user.Id) {
		return apierrors.NewError(fmt.Errorf("conversation not found"), http.StatusNotFound)
	}
	if err = c.factory.Aiops().Conversation().SetCurrent(ctx, object.UserId, id); err != nil {
		if utilerrors.IsRecordNotFound(err) {
			return apierrors.NewError(fmt.Errorf("conversation not found"), http.StatusNotFound)
		}
		klog.Errorf("failed to set current conversation(%d): %v", id, err)
		return apierrors.ErrServerInternal
	}
	return nil
}

func (c *controller) List(ctx context.Context, listOption types.ListOptions) (interface{}, error) {
	listOption.SetDefaultPageOption()

	user, err := controllerutil.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	var scopeUserID int64
	if user.Role != model.RoleRoot {
		scopeUserID = user.Id
	}

	pageResult := types.PageResult{
		PageRequest: types.PageRequest{
			Page:  listOption.Page,
			Limit: listOption.Limit,
		},
	}

	opts := []db.Options{
		db.WithProvider(listOption.Provider),
		db.WithUser(scopeUserID),
	}

	pageResult.Total, err = c.factory.Aiops().Conversation().Count(ctx, opts...)
	if err != nil {
		klog.Errorf("failed to count conversations: %v", err)
		return nil, apierrors.ErrServerInternal
	}

	offset := (listOption.Page - 1) * listOption.Limit
	opts = append(opts,
		db.WithModifyOrderByDesc(),
		db.WithOffset(offset),
		db.WithLimit(listOption.Limit),
	)

	objects, err := c.factory.Aiops().Conversation().List(ctx, opts...)
	if err != nil {
		klog.Errorf("failed to list conversations: %v", err)
		return nil, apierrors.ErrServerInternal
	}

	items := make([]types.Conversation, 0)
	for i := range objects {
		items = append(items, *modelToType(&objects[i]))
	}
	pageResult.Items = items

	return pageResult, nil
}

func (c *controller) ListExecutions(ctx context.Context, conversationId int64, listOption types.ListOptions) (interface{}, error) {
	listOption.SetDefaultPageOption()

	user, err := controllerutil.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	conversation, err := c.factory.Aiops().Conversation().Get(ctx, conversationId)
	if err != nil {
		klog.Errorf("failed to get conversation(%d): %v", conversationId, err)
		return nil, apierrors.ErrServerInternal
	}
	if conversation == nil || (user.Role != model.RoleRoot && conversation.UserId != user.Id) {
		return nil, apierrors.NewError(fmt.Errorf("conversation not found"), http.StatusNotFound)
	}

	pageResult := types.PageResult{
		PageRequest: types.PageRequest{
			Page:  listOption.Page,
			Limit: listOption.Limit,
		},
	}

	opts := []db.Options{db.WithConversationId(conversationId)}
	pageResult.Total, err = c.factory.Aiops().Execution().Count(ctx, opts...)
	if err != nil {
		klog.Errorf("failed to count executions for conversation(%d): %v", conversationId, err)
		return nil, apierrors.ErrServerInternal
	}

	offset := (listOption.Page - 1) * listOption.Limit
	opts = append(opts,
		db.WithModifyOrderByDesc(),
		db.WithOffset(offset),
		db.WithLimit(listOption.Limit),
	)
	objects, err := c.factory.Aiops().Execution().List(ctx, opts...)
	if err != nil {
		klog.Errorf("failed to list executions for conversation(%d): %v", conversationId, err)
		return nil, apierrors.ErrServerInternal
	}

	items := make([]types.Execution, 0, len(objects))
	for i := range objects {
		items = append(items, *executionToType(&objects[i]))
	}
	pageResult.Items = items

	return pageResult, nil
}

func executionToType(object *model.Execution) *types.Execution {
	return &types.Execution{
		PixiuMeta: types.PixiuMeta{
			Id:              object.Id,
			ResourceVersion: object.ResourceVersion,
		},
		TimeMeta: types.TimeMeta{
			GmtCreate:   object.GmtCreate,
			GmtModified: object.GmtModified,
		},
		RequestId:    object.RequestId,
		ToolName:     object.ToolName,
		Arguments:    object.Arguments,
		Output:       object.Output,
		Success:      object.Success,
		ErrorMessage: object.ErrorMessage,
		Duration:     object.Duration,
	}
}

func modelToType(object *model.Conversation) *types.Conversation {
	return &types.Conversation{
		PixiuMeta: types.PixiuMeta{
			Id:              object.Id,
			ResourceVersion: object.ResourceVersion,
		},
		TimeMeta: types.TimeMeta{
			GmtCreate:   object.GmtCreate,
			GmtModified: object.GmtModified,
		},
		ProviderId:         object.ProviderId,
		Provider:           object.Provider,
		Model:              object.ModelName,
		Title:              object.Title,
		PreviousResponseId: object.PreviousResponseId,
	}
}
