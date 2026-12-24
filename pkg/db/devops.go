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

// DevopsInterface DevOps 集群登记持久化 DAO。
type DevopsInterface interface {
	// ListClusters 列出全部 DevOps 集群登记（按 id 升序）。
	ListClusters(ctx context.Context) ([]model.DevopsCluster, error)
	// GetCluster 按 id 读取集群登记；不存在返回 nil, nil。
	GetCluster(ctx context.Context, id int64) (*model.DevopsCluster, error)
	// GetClusterByName 按集群名读取集群登记；不存在返回 nil, nil。
	GetClusterByName(ctx context.Context, cluster string) (*model.DevopsCluster, error)
	// GetClusterByDisplayName 按自定义名称读取集群登记；不存在返回 nil, nil。
	GetClusterByDisplayName(ctx context.Context, name string) (*model.DevopsCluster, error)
	// UpsertCluster 按集群名写入登记（存在则更新 namespace、gmt_modified，不覆盖 name、description、run_nodes、run_namespace）。
	UpsertCluster(ctx context.Context, object *model.DevopsCluster) error
	// DeleteCluster 按 id 删除登记；不存在返回 ErrRecordNotFound。
	DeleteCluster(ctx context.Context, id int64) error
	// DeleteClusterByName 按集群名 + 命名空间删除登记；不存在视为成功（幂等）。
	DeleteClusterByName(ctx context.Context, cluster, namespace string) error
}

type devops struct {
	db *gorm.DB
}

func newDevops(db *gorm.DB) DevopsInterface {
	return &devops{db: db}
}

var _ DevopsInterface = &devops{}

func (d *devops) ListClusters(ctx context.Context) ([]model.DevopsCluster, error) {
	var objects []model.DevopsCluster
	if err := d.db.WithContext(ctx).Order("id asc").Find(&objects).Error; err != nil {
		return nil, err
	}
	return objects, nil
}

func (d *devops) GetCluster(ctx context.Context, id int64) (*model.DevopsCluster, error) {
	var object model.DevopsCluster
	if err := d.db.WithContext(ctx).Where("id = ?", id).First(&object).Error; err != nil {
		if errors.IsRecordNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return &object, nil
}

func (d *devops) GetClusterByName(ctx context.Context, cluster string) (*model.DevopsCluster, error) {
	var object model.DevopsCluster
	if err := d.db.WithContext(ctx).Where("cluster = ?", cluster).First(&object).Error; err != nil {
		if errors.IsRecordNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return &object, nil
}

func (d *devops) GetClusterByDisplayName(ctx context.Context, name string) (*model.DevopsCluster, error) {
	var object model.DevopsCluster
	if err := d.db.WithContext(ctx).Where("name = ?", name).First(&object).Error; err != nil {
		if errors.IsRecordNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return &object, nil
}

func (d *devops) UpsertCluster(ctx context.Context, object *model.DevopsCluster) error {
	now := time.Now()
	if object.GmtCreate.IsZero() {
		object.GmtCreate = now
	}
	object.GmtModified = now
	return d.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "cluster"}},
		DoUpdates: clause.Assignments(map[string]interface{}{
			"namespace":    object.Namespace,
			"gmt_modified": now,
		}),
	}).Create(object).Error
}

func (d *devops) DeleteCluster(ctx context.Context, id int64) error {
	f := d.db.WithContext(ctx).Where("id = ?", id).Delete(&model.DevopsCluster{})
	if f.Error != nil {
		return f.Error
	}
	if f.RowsAffected == 0 {
		return errors.ErrRecordNotFound
	}
	return nil
}

func (d *devops) DeleteClusterByName(ctx context.Context, cluster, namespace string) error {
	return d.db.WithContext(ctx).
		Where("cluster = ? and namespace = ?", cluster, namespace).
		Delete(&model.DevopsCluster{}).Error
}
