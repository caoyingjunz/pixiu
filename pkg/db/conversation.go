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

package db

import (
	"context"
	"time"

	"gorm.io/gorm"

	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/util/errors"
)

type ConversationInterface interface {
	Create(ctx context.Context, object *model.Conversation) (*model.Conversation, error)
	Update(ctx context.Context, id int64, resourceVersion int64, updates map[string]interface{}) error
	UpdateWithoutVersion(ctx context.Context, id int64, updates map[string]interface{}) error
	Delete(ctx context.Context, id int64) error
	Get(ctx context.Context, id int64) (*model.Conversation, error)
	GetCurrent(ctx context.Context, userId int64) (*model.Conversation, error)
	SetCurrent(ctx context.Context, userId, id int64) error
	List(ctx context.Context, opts ...Options) ([]model.Conversation, error)
	Count(ctx context.Context, opts ...Options) (int64, error)
}

type conversation struct {
	db *gorm.DB
}

func newConversation(db *gorm.DB) ConversationInterface {
	return &conversation{db}
}

func (a *conversation) Create(ctx context.Context, object *model.Conversation) (*model.Conversation, error) {
	now := time.Now()
	object.GmtCreate = now
	object.GmtModified = now
	if err := a.db.WithContext(ctx).Create(object).Error; err != nil {
		return nil, err
	}
	return object, nil
}

func (a *conversation) Update(ctx context.Context, id int64, resourceVersion int64, updates map[string]interface{}) error {
	updates["gmt_modified"] = time.Now()
	updates["resource_version"] = resourceVersion + 1

	f := a.db.WithContext(ctx).Model(&model.Conversation{}).Where("id = ? and resource_version = ?", id, resourceVersion).Updates(updates)
	if f.Error != nil {
		return f.Error
	}
	if f.RowsAffected == 0 {
		return errors.ErrRecordNotFound
	}
	return nil
}

// UpdateWithoutVersion 更新会话元数据，不校验/不递增 resource_version。
// 用于非冲突敏感的元数据续写（每轮回复后的 provider/model/previous_response_id）。
func (a *conversation) UpdateWithoutVersion(ctx context.Context, id int64, updates map[string]interface{}) error {
	updates["gmt_modified"] = time.Now()
	return a.db.WithContext(ctx).Model(&model.Conversation{}).Where("id = ?", id).Updates(updates).Error
}

func (a *conversation) Delete(ctx context.Context, id int64) error {
	f := a.db.WithContext(ctx).Where("id = ?", id).Delete(&model.Conversation{})
	if f.Error != nil {
		return f.Error
	}
	if f.RowsAffected == 0 {
		return errors.ErrRecordNotFound
	}
	return nil
}

func (a *conversation) Get(ctx context.Context, id int64) (*model.Conversation, error) {
	var object model.Conversation
	if err := a.db.WithContext(ctx).Where("id = ?", id).First(&object).Error; err != nil {
		if errors.IsRecordNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return &object, nil
}

func (a *conversation) GetCurrent(ctx context.Context, userId int64) (*model.Conversation, error) {
	var object model.Conversation
	tx := a.db.WithContext(ctx).Where("is_current = ?", true)
	if userId > 0 {
		tx = tx.Where("user_id = ?", userId)
	}
	if err := tx.Order("gmt_modified DESC").First(&object).Error; err != nil {
		if errors.IsRecordNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return &object, nil
}

func (a *conversation) SetCurrent(ctx context.Context, userId, id int64) error {
	return a.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		clearing := tx.Model(&model.Conversation{}).Where("is_current = ?", true)
		if userId > 0 {
			clearing = clearing.Where("user_id = ?", userId)
		}
		if err := clearing.Update("is_current", false).Error; err != nil {
			return err
		}
		if id <= 0 {
			return nil
		}

		setting := tx.Model(&model.Conversation{}).Where("id = ?", id)
		if userId > 0 {
			setting = setting.Where("user_id = ?", userId)
		}
		f := setting.Updates(map[string]interface{}{
			"is_current":   true,
			"gmt_modified": time.Now(),
		})
		if f.Error != nil {
			return f.Error
		}
		if f.RowsAffected == 0 {
			return errors.ErrRecordNotFound
		}
		return nil
	})
}

func (a *conversation) List(ctx context.Context, opts ...Options) ([]model.Conversation, error) {
	var objects []model.Conversation
	tx := a.db.WithContext(ctx)
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Find(&objects).Error; err != nil {
		return nil, err
	}
	return objects, nil
}

func (a *conversation) Count(ctx context.Context, opts ...Options) (int64, error) {
	var total int64
	tx := a.db.WithContext(ctx).Model(&model.Conversation{})
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Count(&total).Error; err != nil {
		return 0, err
	}
	return total, nil
}
