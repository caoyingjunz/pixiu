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
)

type ExecutionInterface interface {
	Create(ctx context.Context, object *model.Execution) (*model.Execution, error)
	List(ctx context.Context, opts ...Options) ([]model.Execution, error)
	Count(ctx context.Context, opts ...Options) (int64, error)
	BindConversation(ctx context.Context, requestId string, conversationId int64) error
}

type execution struct {
	db *gorm.DB
}

func newExecution(db *gorm.DB) ExecutionInterface {
	return &execution{db}
}

func (a *execution) Create(ctx context.Context, object *model.Execution) (*model.Execution, error) {
	now := time.Now()
	object.GmtCreate = now
	object.GmtModified = now
	if err := a.db.WithContext(ctx).Create(object).Error; err != nil {
		return nil, err
	}
	return object, nil
}

func (a *execution) List(ctx context.Context, opts ...Options) ([]model.Execution, error) {
	var objects []model.Execution
	tx := a.db.WithContext(ctx)
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Find(&objects).Error; err != nil {
		return nil, err
	}
	return objects, nil
}

func (a *execution) Count(ctx context.Context, opts ...Options) (int64, error) {
	var total int64
	tx := a.db.WithContext(ctx).Model(&model.Execution{})
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Count(&total).Error; err != nil {
		return 0, err
	}
	return total, nil
}

// BindConversation associates execution records created during a new
// conversation's first turn (conversation_id = 0) with the persisted conversation.
func (a *execution) BindConversation(ctx context.Context, requestId string, conversationId int64) error {
	if requestId == "" || conversationId <= 0 {
		return nil
	}
	return a.db.WithContext(ctx).
		Model(&model.Execution{}).
		Where("request_id = ? AND conversation_id = 0", requestId).
		Update("conversation_id", conversationId).Error
}
