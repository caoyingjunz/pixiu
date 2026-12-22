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

type InspectionTaskInterface interface {
	Create(ctx context.Context, object *model.AiopsInspectionTask) (*model.AiopsInspectionTask, error)
	Get(ctx context.Context, id int64) (*model.AiopsInspectionTask, error)
	List(ctx context.Context, opts ...Options) ([]model.AiopsInspectionTask, error)
	Count(ctx context.Context, opts ...Options) (int64, error)
	UpdateWithoutVersion(ctx context.Context, id int64, updates map[string]interface{}) error
	UpdateLastRun(ctx context.Context, id int64, lastRunAt time.Time) error
	Delete(ctx context.Context, id int64) error
}

func WithInspectionTaskEnabled(enabled bool) Options {
	return func(tx *gorm.DB) *gorm.DB {
		return tx.Where("enabled = ?", enabled)
	}
}

func WithInspectionTaskClusterName(clusterName string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if clusterName == "" {
			return tx
		}
		return tx.Where("cluster_name = ?", clusterName)
	}
}

type inspectionTask struct{ db *gorm.DB }

func newInspectionTask(db *gorm.DB) InspectionTaskInterface { return &inspectionTask{db: db} }

func (t *inspectionTask) Create(ctx context.Context, object *model.AiopsInspectionTask) (*model.AiopsInspectionTask, error) {
	now := time.Now()
	object.GmtCreate = now
	object.GmtModified = now
	if err := t.db.WithContext(ctx).Create(object).Error; err != nil {
		return nil, err
	}
	return object, nil
}

func (t *inspectionTask) Get(ctx context.Context, id int64) (*model.AiopsInspectionTask, error) {
	var object model.AiopsInspectionTask
	if err := t.db.WithContext(ctx).Where("id = ?", id).First(&object).Error; err != nil {
		if errors.IsRecordNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return &object, nil
}

func (t *inspectionTask) List(ctx context.Context, opts ...Options) ([]model.AiopsInspectionTask, error) {
	var objects []model.AiopsInspectionTask
	tx := t.db.WithContext(ctx)
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Find(&objects).Error; err != nil {
		return nil, err
	}
	return objects, nil
}

func (t *inspectionTask) Count(ctx context.Context, opts ...Options) (int64, error) {
	var total int64
	tx := t.db.WithContext(ctx).Model(&model.AiopsInspectionTask{})
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Count(&total).Error; err != nil {
		return 0, err
	}
	return total, nil
}

// UpdateWithoutVersion 更新巡检任务字段，不校验/不递增 resource_version。
func (t *inspectionTask) UpdateWithoutVersion(ctx context.Context, id int64, updates map[string]interface{}) error {
	updates["gmt_modified"] = time.Now()
	return t.db.WithContext(ctx).Model(&model.AiopsInspectionTask{}).
		Where("id = ?", id).Updates(updates).Error
}

func (t *inspectionTask) UpdateLastRun(ctx context.Context, id int64, lastRunAt time.Time) error {
	return t.db.WithContext(ctx).Model(&model.AiopsInspectionTask{}).
		Where("id = ?", id).Updates(map[string]interface{}{
		"last_run_at":  lastRunAt,
		"gmt_modified": time.Now(),
	}).Error
}

func (t *inspectionTask) Delete(ctx context.Context, id int64) error {
	f := t.db.WithContext(ctx).Where("id = ?", id).Delete(&model.AiopsInspectionTask{})
	if f.Error != nil {
		return f.Error
	}
	if f.RowsAffected == 0 {
		return errors.ErrRecordNotFound
	}
	return nil
}
