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

// DevopsCredentialInterface CI/CD 凭据持久化 DAO。
type DevopsCredentialInterface interface {
	Create(ctx context.Context, object *model.DevopsCredential) (*model.DevopsCredential, error)
	Update(ctx context.Context, id int64, resourceVersion int64, updates map[string]interface{}) error
	Delete(ctx context.Context, id int64) error
	Get(ctx context.Context, id int64) (*model.DevopsCredential, error)
	List(ctx context.Context, opts ...Options) ([]model.DevopsCredential, error)
}

type devopsCredential struct {
	db *gorm.DB
}

func newDevopsCredential(db *gorm.DB) DevopsCredentialInterface {
	return &devopsCredential{db: db}
}

var _ DevopsCredentialInterface = &devopsCredential{}

func (d *devopsCredential) Create(ctx context.Context, object *model.DevopsCredential) (*model.DevopsCredential, error) {
	now := time.Now()
	object.GmtCreate = now
	object.GmtModified = now
	if err := d.db.WithContext(ctx).Create(object).Error; err != nil {
		return nil, err
	}
	return object, nil
}

func (d *devopsCredential) Update(ctx context.Context, id int64, resourceVersion int64, updates map[string]interface{}) error {
	updates["gmt_modified"] = time.Now()
	updates["resource_version"] = resourceVersion + 1
	f := d.db.WithContext(ctx).
		Model(&model.DevopsCredential{}).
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

func (d *devopsCredential) Delete(ctx context.Context, id int64) error {
	f := d.db.WithContext(ctx).Where("id = ?", id).Delete(&model.DevopsCredential{})
	if f.Error != nil {
		return f.Error
	}
	if f.RowsAffected == 0 {
		return errors.ErrRecordNotFound
	}
	return nil
}

func (d *devopsCredential) Get(ctx context.Context, id int64) (*model.DevopsCredential, error) {
	var object model.DevopsCredential
	if err := d.db.WithContext(ctx).Where("id = ?", id).First(&object).Error; err != nil {
		if errors.IsRecordNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return &object, nil
}

func (d *devopsCredential) List(ctx context.Context, opts ...Options) ([]model.DevopsCredential, error) {
	var objects []model.DevopsCredential
	tx := d.db.WithContext(ctx)
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Find(&objects).Error; err != nil {
		return nil, err
	}
	return objects, nil
}
