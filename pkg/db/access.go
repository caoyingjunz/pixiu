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

// AccessInterface 用户 API 密钥（AK/SK）的数据访问接口。
type AccessInterface interface {
	Create(ctx context.Context, object *model.Access) (*model.Access, error)
	// Get 按 access_key 查询；不存在时返回 (nil, nil)。
	Get(ctx context.Context, accessKey string) (*model.Access, error)
	// Update 按 access_key + resource_version 乐观锁更新；版本不匹配返回 errors.ErrRecordNotUpdate。
	Update(ctx context.Context, accessKey string, resourceVersion int64, updates map[string]interface{}) error
	// Delete 物理删除。
	Delete(ctx context.Context, accessKey string) error
	List(ctx context.Context, opts ...Options) ([]model.Access, error)
	Count(ctx context.Context, opts ...Options) (int64, error)
	// TouchLastUsed 仅更新最近使用时间，不触碰 gmt_modified / resource_version，避免与乐观锁更新冲突。
	TouchLastUsed(ctx context.Context, accessKey string, at time.Time) error
}

type access struct {
	db *gorm.DB
}

func newAccess(db *gorm.DB) AccessInterface {
	return &access{db: db}
}

func (a *access) Create(ctx context.Context, object *model.Access) (*model.Access, error) {
	now := time.Now()
	object.GmtCreate = now
	object.GmtModified = now

	if err := a.db.WithContext(ctx).Create(object).Error; err != nil {
		return nil, err
	}
	return object, nil
}

func (a *access) Get(ctx context.Context, accessKey string) (*model.Access, error) {
	var object model.Access
	if err := a.db.WithContext(ctx).Where("access_key = ?", accessKey).First(&object).Error; err != nil {
		if errors.IsRecordNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return &object, nil
}

func (a *access) Update(ctx context.Context, accessKey string, resourceVersion int64, updates map[string]interface{}) error {
	updates["gmt_modified"] = time.Now()
	updates["resource_version"] = resourceVersion + 1

	f := a.db.WithContext(ctx).Model(&model.Access{}).
		Where("access_key = ? and resource_version = ?", accessKey, resourceVersion).
		Updates(updates)
	if f.Error != nil {
		return f.Error
	}
	if f.RowsAffected == 0 {
		return errors.ErrRecordNotUpdate
	}
	return nil
}

func (a *access) Delete(ctx context.Context, accessKey string) error {
	return a.db.WithContext(ctx).Where("access_key = ?", accessKey).Delete(&model.Access{}).Error
}

func (a *access) List(ctx context.Context, opts ...Options) ([]model.Access, error) {
	var objects []model.Access
	tx := a.db.WithContext(ctx)
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Find(&objects).Error; err != nil {
		return nil, err
	}
	return objects, nil
}

func (a *access) Count(ctx context.Context, opts ...Options) (int64, error) {
	var total int64
	tx := a.db.WithContext(ctx).Model(&model.Access{})
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Count(&total).Error; err != nil {
		return 0, err
	}
	return total, nil
}

func (a *access) TouchLastUsed(ctx context.Context, accessKey string, at time.Time) error {
	return a.db.WithContext(ctx).Model(&model.Access{}).
		Where("access_key = ?", accessKey).
		UpdateColumn("last_used_at", at).Error
}
