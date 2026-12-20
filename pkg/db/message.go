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
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/util/errors"
)

type MessageInterface interface {
	Create(ctx context.Context, object *model.Message) (*model.Message, error)
	Delete(ctx context.Context, id int64) error
	Get(ctx context.Context, id int64) (*model.Message, error)
	List(ctx context.Context, opts ...Options) ([]model.Message, error)
	Count(ctx context.Context, opts ...Options) (int64, error)

	DeleteBy(ctx context.Context, opts ...Options) error
}

type message struct {
	db *gorm.DB
}

func newMessage(db *gorm.DB) MessageInterface {
	return &message{db}
}

func (a *message) Create(ctx context.Context, object *model.Message) (*model.Message, error) {
	now := time.Now()
	object.GmtCreate = now
	object.GmtModified = now
	if err := a.db.WithContext(ctx).Create(object).Error; err != nil {
		return nil, err
	}
	return object, nil
}

func (a *message) Delete(ctx context.Context, id int64) error {
	f := a.db.WithContext(ctx).Where("id = ?", id).Delete(&model.Message{})
	if f.Error != nil {
		return f.Error
	}
	if f.RowsAffected == 0 {
		return errors.ErrRecordNotFound
	}
	return nil
}

// DeleteBy 按条件删除消息记录（用于删除会话时的级联清理）。
// 至少需要一个过滤条件，避免误删全表；无匹配记录时返回 nil（幂等）。
func (a *message) DeleteBy(ctx context.Context, opts ...Options) error {
	if len(opts) == 0 {
		return fmt.Errorf("delete messages requires at least one filter option")
	}
	tx := a.db.WithContext(ctx)
	for _, opt := range opts {
		tx = opt(tx)
	}
	return tx.Delete(&model.Message{}).Error
}

func (a *message) Get(ctx context.Context, id int64) (*model.Message, error) {
	var object model.Message
	if err := a.db.WithContext(ctx).Where("id = ?", id).First(&object).Error; err != nil {
		if errors.IsRecordNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return &object, nil
}

func (a *message) List(ctx context.Context, opts ...Options) ([]model.Message, error) {
	var objects []model.Message
	tx := a.db.WithContext(ctx)
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Find(&objects).Error; err != nil {
		return nil, err
	}
	return objects, nil
}

func (a *message) Count(ctx context.Context, opts ...Options) (int64, error) {
	var total int64
	tx := a.db.WithContext(ctx).Model(&model.Message{})
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Count(&total).Error; err != nil {
		return 0, err
	}
	return total, nil
}
