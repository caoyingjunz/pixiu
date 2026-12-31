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

// DevopsInterface DevOps 持久化 DAO。
type DevopsInterface interface {
	Group() DevopsGroupInterface
	Credential() DevopsCredentialInterface

	Create(ctx context.Context, object *model.DevopsCluster) (*model.DevopsCluster, error)
	Update(ctx context.Context, id int64, resourceVersion int64, updates map[string]interface{}) error
	Delete(ctx context.Context, id int64) error
	Get(ctx context.Context, id int64) (*model.DevopsCluster, error)
	List(ctx context.Context, opts ...Options) ([]model.DevopsCluster, error)
	Count(ctx context.Context, opts ...Options) (int64, error)
}

// WithDevopsCluster 按集群名过滤执行集群。
func WithDevopsCluster(cluster string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if cluster == "" {
			return tx
		}
		return tx.Where("cluster = ?", cluster)
	}
}

type devops struct {
	db *gorm.DB
}

func newDevops(db *gorm.DB) DevopsInterface {
	return &devops{db: db}
}

func (d *devops) Group() DevopsGroupInterface { return newDevopsGroup(d.db) }

func (d *devops) Credential() DevopsCredentialInterface { return newDevopsCredential(d.db) }

var _ DevopsInterface = &devops{}

func (d *devops) Create(ctx context.Context, object *model.DevopsCluster) (*model.DevopsCluster, error) {
	now := time.Now()
	object.GmtCreate = now
	object.GmtModified = now
	if err := d.db.WithContext(ctx).Create(object).Error; err != nil {
		return nil, err
	}
	return object, nil
}

func (d *devops) Update(ctx context.Context, id int64, resourceVersion int64, updates map[string]interface{}) error {
	updates["gmt_modified"] = time.Now()
	updates["resource_version"] = resourceVersion + 1
	f := d.db.WithContext(ctx).
		Model(&model.DevopsCluster{}).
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

func (d *devops) Delete(ctx context.Context, id int64) error {
	f := d.db.WithContext(ctx).Where("id = ?", id).Delete(&model.DevopsCluster{})
	if f.Error != nil {
		return f.Error
	}
	if f.RowsAffected == 0 {
		return errors.ErrRecordNotFound
	}
	return nil
}

func (d *devops) Get(ctx context.Context, id int64) (*model.DevopsCluster, error) {
	var object model.DevopsCluster
	if err := d.db.WithContext(ctx).Where("id = ?", id).First(&object).Error; err != nil {
		if errors.IsRecordNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return &object, nil
}

func (d *devops) List(ctx context.Context, opts ...Options) ([]model.DevopsCluster, error) {
	var objects []model.DevopsCluster
	tx := d.db.WithContext(ctx)
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Find(&objects).Error; err != nil {
		return nil, err
	}
	return objects, nil
}

func (d *devops) Count(ctx context.Context, opts ...Options) (int64, error) {
	var total int64
	tx := d.db.WithContext(ctx).Model(&model.DevopsCluster{})
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Count(&total).Error; err != nil {
		return 0, err
	}
	return total, nil
}
