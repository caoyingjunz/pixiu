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
	"gorm.io/gorm/clause"

	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/util/errors"
)

type AiopsProviderInterface interface {
	Create(ctx context.Context, object *model.AiopsProvider) (*model.AiopsProvider, error)
	EnsureBuiltin(ctx context.Context, object *model.AiopsProvider) error
	RenameBuiltin(ctx context.Context, oldName, newName string) error
	Update(ctx context.Context, id int64, resourceVersion int64, updates map[string]interface{}) error
	Delete(ctx context.Context, id int64) error
	Get(ctx context.Context, id int64) (*model.AiopsProvider, error)
	List(ctx context.Context, opts ...Options) ([]model.AiopsProvider, error)
	Count(ctx context.Context, opts ...Options) (int64, error)
}

type aiProvider struct {
	db *gorm.DB
}

func newAiopsProvider(db *gorm.DB) AiopsProviderInterface {
	return &aiProvider{db}
}

func (a *aiProvider) Create(ctx context.Context, object *model.AiopsProvider) (*model.AiopsProvider, error) {
	now := time.Now()
	object.GmtCreate = now
	object.GmtModified = now
	if err := a.db.WithContext(ctx).Create(object).Error; err != nil {
		return nil, err
	}
	return object, nil
}

func (a *aiProvider) EnsureBuiltin(ctx context.Context, object *model.AiopsProvider) error {
	now := time.Now()
	object.GmtCreate = now
	object.GmtModified = now
	return a.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "name"}},
		DoUpdates: clause.Assignments(map[string]interface{}{"builtin": true}),
	}).Create(object).Error
}

// RenameBuiltin 原地重命名内置 Provider，保留原有 ID 及账号引用；若目标名称已被占用则跳过。
func (a *aiProvider) RenameBuiltin(ctx context.Context, oldName, newName string) error {
	var existing int64
	if err := a.db.WithContext(ctx).Model(&model.AiopsProvider{}).Where("name = ?", newName).Count(&existing).Error; err != nil {
		return err
	}
	if existing > 0 {
		return nil
	}
	return a.db.WithContext(ctx).Model(&model.AiopsProvider{}).
		Where("name = ? AND builtin = ?", oldName, true).
		Updates(map[string]interface{}{"name": newName, "gmt_modified": time.Now()}).Error
}

func (a *aiProvider) Update(ctx context.Context, id int64, resourceVersion int64, updates map[string]interface{}) error {
	updates["gmt_modified"] = time.Now()
	updates["resource_version"] = resourceVersion + 1

	f := a.db.WithContext(ctx).Model(&model.AiopsProvider{}).Where("id = ? and resource_version = ?", id, resourceVersion).Updates(updates)
	if f.Error != nil {
		return f.Error
	}
	if f.RowsAffected == 0 {
		return errors.ErrRecordNotFound
	}
	return nil
}

func (a *aiProvider) Delete(ctx context.Context, id int64) error {
	f := a.db.WithContext(ctx).Where("id = ?", id).Delete(&model.AiopsProvider{})
	if f.Error != nil {
		return f.Error
	}
	if f.RowsAffected == 0 {
		return errors.ErrRecordNotFound
	}
	return nil
}

func (a *aiProvider) Get(ctx context.Context, id int64) (*model.AiopsProvider, error) {
	var object model.AiopsProvider
	if err := a.db.WithContext(ctx).Where("id = ?", id).First(&object).Error; err != nil {
		if errors.IsRecordNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return &object, nil
}

func (a *aiProvider) List(ctx context.Context, opts ...Options) ([]model.AiopsProvider, error) {
	var objects []model.AiopsProvider
	tx := a.db.WithContext(ctx)
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Find(&objects).Error; err != nil {
		return nil, err
	}
	return objects, nil
}

func (a *aiProvider) Count(ctx context.Context, opts ...Options) (int64, error) {
	var total int64
	tx := a.db.WithContext(ctx).Model(&model.AiopsProvider{})
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Count(&total).Error; err != nil {
		return 0, err
	}
	return total, nil
}
