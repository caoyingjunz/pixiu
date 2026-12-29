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

// DevopsPipelineGroupInterface 流水线分组持久化 DAO。
type DevopsPipelineGroupInterface interface {
	Create(ctx context.Context, object *model.DevopsPipelineGroup) (*model.DevopsPipelineGroup, error)
	Update(ctx context.Context, id int64, resourceVersion int64, updates map[string]interface{}) error
	Delete(ctx context.Context, id int64) error
	Get(ctx context.Context, id int64) (*model.DevopsPipelineGroup, error)
	List(ctx context.Context, opts ...Options) ([]model.DevopsPipelineGroup, error)
}

type devopsPipelineGroup struct {
	db *gorm.DB
}

func newDevopsPipelineGroup(db *gorm.DB) DevopsPipelineGroupInterface {
	return &devopsPipelineGroup{db: db}
}

var _ DevopsPipelineGroupInterface = &devopsPipelineGroup{}

func (d *devopsPipelineGroup) Create(ctx context.Context, object *model.DevopsPipelineGroup) (*model.DevopsPipelineGroup, error) {
	now := time.Now()
	object.GmtCreate = now
	object.GmtModified = now
	if err := d.db.WithContext(ctx).Create(object).Error; err != nil {
		return nil, err
	}
	return object, nil
}

func (d *devopsPipelineGroup) Update(ctx context.Context, id int64, resourceVersion int64, updates map[string]interface{}) error {
	updates["gmt_modified"] = time.Now()
	updates["resource_version"] = resourceVersion + 1
	f := d.db.WithContext(ctx).
		Model(&model.DevopsPipelineGroup{}).
		Where("id = ? and resource_version = ?", id, resourceVersion).
		Updates(updates)
	if f.Error != nil {
		return f.Error
	}
	if f.RowsAffected == 0 {
		return errors.ErrRecordNotFound
	}
	return nil
}

func (d *devopsPipelineGroup) Delete(ctx context.Context, id int64) error {
	f := d.db.WithContext(ctx).Where("id = ?", id).Delete(&model.DevopsPipelineGroup{})
	if f.Error != nil {
		return f.Error
	}
	if f.RowsAffected == 0 {
		return errors.ErrRecordNotFound
	}
	return nil
}

func (d *devopsPipelineGroup) Get(ctx context.Context, id int64) (*model.DevopsPipelineGroup, error) {
	var object model.DevopsPipelineGroup
	if err := d.db.WithContext(ctx).Where("id = ?", id).First(&object).Error; err != nil {
		if errors.IsRecordNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return &object, nil
}

func (d *devopsPipelineGroup) List(ctx context.Context, opts ...Options) ([]model.DevopsPipelineGroup, error) {
	var objects []model.DevopsPipelineGroup
	tx := d.db.WithContext(ctx)
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Find(&objects).Error; err != nil {
		return nil, err
	}
	return objects, nil
}
