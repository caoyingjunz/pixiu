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

type RcaReportInterface interface {
	Create(ctx context.Context, object *model.AiopsRcaReport) (*model.AiopsRcaReport, error)
	Get(ctx context.Context, id int64) (*model.AiopsRcaReport, error)
	List(ctx context.Context, opts ...Options) ([]model.AiopsRcaReport, error)
	Count(ctx context.Context, opts ...Options) (int64, error)
}

func WithAiopsRcaReportClusterName(clusterName string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if clusterName == "" {
			return tx
		}
		return tx.Where("cluster_name = ?", clusterName)
	}
}

func WithAiopsRcaReportStatus(status string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if status == "" {
			return tx
		}
		return tx.Where("status = ?", status)
	}
}

type rcaReport struct{ db *gorm.DB }

func newRcaReport(db *gorm.DB) RcaReportInterface { return &rcaReport{db: db} }

func (r *rcaReport) Create(ctx context.Context, object *model.AiopsRcaReport) (*model.AiopsRcaReport, error) {
	now := time.Now()
	object.GmtCreate = now
	object.GmtModified = now
	if err := r.db.WithContext(ctx).Create(object).Error; err != nil {
		return nil, err
	}
	return object, nil
}

func (r *rcaReport) Get(ctx context.Context, id int64) (*model.AiopsRcaReport, error) {
	var object model.AiopsRcaReport
	if err := r.db.WithContext(ctx).Where("id = ?", id).First(&object).Error; err != nil {
		if errors.IsRecordNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return &object, nil
}

func (r *rcaReport) List(ctx context.Context, opts ...Options) ([]model.AiopsRcaReport, error) {
	var objects []model.AiopsRcaReport
	tx := r.db.WithContext(ctx)
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Find(&objects).Error; err != nil {
		return nil, err
	}
	return objects, nil
}

func (r *rcaReport) Count(ctx context.Context, opts ...Options) (int64, error) {
	var total int64
	tx := r.db.WithContext(ctx).Model(&model.AiopsRcaReport{})
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Count(&total).Error; err != nil {
		return 0, err
	}
	return total, nil
}
