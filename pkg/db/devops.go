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

// DevopsInterface DevOps 配置持久化 DAO（全局单例记录）。
type DevopsInterface interface {
	// Get 读取单例配置；尚未写入时返回 nil, nil。
	Get(ctx context.Context) (*model.DevopsConfig, error)
	// Upsert 按固定 key 写入单例配置（存在则更新 cluster/namespace/enabled）。
	Upsert(ctx context.Context, object *model.DevopsConfig) error
}

type devops struct {
	db *gorm.DB
}

func newDevops(db *gorm.DB) DevopsInterface {
	return &devops{db: db}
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
