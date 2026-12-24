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

// DevopsInterface DevOps 配置与自定义视图持久化 DAO。
type DevopsInterface interface {
	// Get 读取单例配置；尚未写入时返回 nil, nil。
	Get(ctx context.Context) (*model.DevopsConfig, error)
	// Upsert 按固定 key 写入单例配置（存在则更新 cluster/namespace/enabled）。
	Upsert(ctx context.Context, object *model.DevopsConfig) error
	// View 访问 DevOps 自定义视图 DAO。
	View() DevopsViewInterface
}

// DevopsViewInterface DevOps 自定义视图 CRUD DAO。
type DevopsViewInterface interface {
	Create(ctx context.Context, object *model.DevopsView) (*model.DevopsView, error)
	Update(ctx context.Context, id int64, resourceVersion int64, updates map[string]interface{}) error
	Delete(ctx context.Context, id int64) error
	Get(ctx context.Context, id int64) (*model.DevopsView, error)
	List(ctx context.Context, opts ...Options) ([]model.DevopsView, error)
	Count(ctx context.Context, opts ...Options) (int64, error)
	// ClearDefault 清除其他视图的默认标记，保证同一时刻最多一个默认视图。
	ClearDefault(ctx context.Context, exceptId int64) error
}

type devops struct {
	db *gorm.DB
}

func newDevops(db *gorm.DB) DevopsInterface {
	return &devops{db: db}
}

func (d *devops) View() DevopsViewInterface { return &devopsView{db: d.db} }

type devopsView struct{ db *gorm.DB }

var _ DevopsViewInterface = &devopsView{}

func (d *devopsView) Create(ctx context.Context, object *model.DevopsView) (*model.DevopsView, error) {
	now := time.Now()
	object.GmtCreate = now
	object.GmtModified = now
	if err := d.db.WithContext(ctx).Create(object).Error; err != nil {
		return nil, err
	}
	return object, nil
}

func (d *devopsView) Update(ctx context.Context, id int64, resourceVersion int64, updates map[string]interface{}) error {
	updates["gmt_modified"] = time.Now()
	updates["resource_version"] = resourceVersion + 1
	f := d.db.WithContext(ctx).Model(&model.DevopsView{}).
		Where("id = ? and resource_version = ?", id, resourceVersion).Updates(updates)
	if f.Error != nil {
		return f.Error
	}
	if f.RowsAffected == 0 {
		return errors.ErrRecordNotFound
	}
	return nil
}

func (d *devopsView) Delete(ctx context.Context, id int64) error {
	f := d.db.WithContext(ctx).Where("id = ?", id).Delete(&model.DevopsView{})
	if f.Error != nil {
		return f.Error
	}
	if f.RowsAffected == 0 {
		return errors.ErrRecordNotFound
	}
	return nil
}

func (d *devopsView) Get(ctx context.Context, id int64) (*model.DevopsView, error) {
	var object model.DevopsView
	if err := d.db.WithContext(ctx).Where("id = ?", id).First(&object).Error; err != nil {
		if errors.IsRecordNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return &object, nil
}

func (d *devopsView) List(ctx context.Context, opts ...Options) ([]model.DevopsView, error) {
	var objects []model.DevopsView
	tx := d.db.WithContext(ctx).Order("is_default desc, id desc")
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Find(&objects).Error; err != nil {
		return nil, err
	}
	return objects, nil
}

func (d *devopsView) Count(ctx context.Context, opts ...Options) (int64, error) {
	var count int64
	tx := d.db.WithContext(ctx).Model(&model.DevopsView{})
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Count(&count).Error; err != nil {
		return 0, err
	}
	return count, nil
}

func (d *devopsView) ClearDefault(ctx context.Context, exceptId int64) error {
	return d.db.WithContext(ctx).Model(&model.DevopsView{}).
		Where("is_default = ? and id != ?", true, exceptId).
		Updates(map[string]interface{}{
			"is_default":   false,
			"gmt_modified": time.Now(),
		}).Error
}

var _ DevopsInterface = &devops{}

func (d *devops) Get(ctx context.Context) (*model.DevopsConfig, error) {
	var object model.DevopsConfig
	if err := d.db.WithContext(ctx).Where("config_key = ?", model.DevopsDefaultConfigKey).First(&object).Error; err != nil {
		if errors.IsRecordNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return &object, nil
}

func (d *devops) Upsert(ctx context.Context, object *model.DevopsConfig) error {
	now := time.Now()
	if object.ConfigKey == "" {
		object.ConfigKey = model.DevopsDefaultConfigKey
	}
	if object.GmtCreate.IsZero() {
		object.GmtCreate = now
	}
	object.GmtModified = now
	return d.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "config_key"}},
		DoUpdates: clause.Assignments(map[string]interface{}{
			"cluster":      object.Cluster,
			"namespace":    object.Namespace,
			"enabled":      object.Enabled,
			"gmt_modified": now,
		}),
	}).Create(object).Error
}
