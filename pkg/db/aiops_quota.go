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

type QuotaInterface interface {
	Get(ctx context.Context, id int64) (*model.AiopsQuota, error)
	GetBySubject(ctx context.Context, subjectType string, subjectId int64) (*model.AiopsQuota, error)
	Create(ctx context.Context, object *model.AiopsQuota) (*model.AiopsQuota, error)
	// Upsert creates or replaces the quota for (subject_type, subject_id).
	Upsert(ctx context.Context, object *model.AiopsQuota) (*model.AiopsQuota, error)
	// AddUsage atomically adds tokens to used_tokens.
	AddUsage(ctx context.Context, id int64, tokens int64) error
	// ResetUsage clears used_tokens and updates the next reset boundary.
	ResetUsage(ctx context.Context, id int64, resetAt *time.Time) error
	List(ctx context.Context, opts ...Options) ([]model.AiopsQuota, error)
	Count(ctx context.Context, opts ...Options) (int64, error)
}

func WithAiopsQuotaSubjectType(subjectType string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if subjectType == "" {
			return tx
		}
		return tx.Where("subject_type = ?", subjectType)
	}
}

func WithAiopsQuotaSubject(subjectType string, subjectId int64) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if subjectType == "" {
			return tx
		}
		return tx.Where("subject_type = ? AND subject_id = ?", subjectType, subjectId)
	}
}

type aiopsQuota struct{ db *gorm.DB }

func newAiopsQuota(db *gorm.DB) QuotaInterface { return &aiopsQuota{db: db} }

func (q *aiopsQuota) Get(ctx context.Context, id int64) (*model.AiopsQuota, error) {
	var object model.AiopsQuota
	if err := q.db.WithContext(ctx).Where("id = ?", id).First(&object).Error; err != nil {
		if errors.IsRecordNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return &object, nil
}

func (q *aiopsQuota) GetBySubject(ctx context.Context, subjectType string, subjectId int64) (*model.AiopsQuota, error) {
	var object model.AiopsQuota
	err := q.db.WithContext(ctx).
		Where("subject_type = ? AND subject_id = ?", subjectType, subjectId).
		First(&object).Error
	if err != nil {
		if errors.IsRecordNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return &object, nil
}

func (q *aiopsQuota) Create(ctx context.Context, object *model.AiopsQuota) (*model.AiopsQuota, error) {
	now := time.Now()
	if object.SubjectType == "" {
		object.SubjectType = model.QuotaSubjectUser
	}
	if object.Period == "" {
		object.Period = model.QuotaPeriodMonthly
	}
	if object.ResetAt == nil {
		object.ResetAt = model.NextQuotaReset(object.Period, now)
	}
	object.GmtCreate = now
	object.GmtModified = now
	if err := q.db.WithContext(ctx).Create(object).Error; err != nil {
		return nil, err
	}
	return object, nil
}

// Upsert creates or replaces the quota keyed by (subject_type, subject_id).
// Updates use an explicit map so a false Enabled or nil ResetAt is persisted
// (GORM treats bool zero values with default tags specially on struct updates).
func (q *aiopsQuota) Upsert(ctx context.Context, object *model.AiopsQuota) (*model.AiopsQuota, error) {
	if object == nil {
		return nil, nil
	}
	now := time.Now()
	if object.SubjectType == "" {
		object.SubjectType = model.QuotaSubjectUser
	}
	if object.Period == "" {
		object.Period = model.QuotaPeriodMonthly
	}
	existing, err := q.GetBySubject(ctx, object.SubjectType, object.SubjectId)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return q.Create(ctx, object)
	}
	if object.ResetAt == nil && model.NormalizeQuotaPeriod(object.Period) != model.QuotaPeriodOnce {
		object.ResetAt = model.NextQuotaReset(object.Period, now)
	}
	updates := map[string]interface{}{
		"period":           object.Period,
		"token_limit":      object.TokenLimit,
		"used_tokens":      object.UsedTokens,
		"enabled":          object.Enabled,
		"reset_at":         object.ResetAt,
		"description":      object.Description,
		"gmt_modified":     now,
		"resource_version": existing.ResourceVersion + 1,
	}
	if err = q.db.WithContext(ctx).Model(&model.AiopsQuota{}).
		Where("id = ?", existing.Id).Updates(updates).Error; err != nil {
		return nil, err
	}
	return q.Get(ctx, existing.Id)
}

func (q *aiopsQuota) AddUsage(ctx context.Context, id int64, tokens int64) error {
	if tokens <= 0 {
		return nil
	}
	return q.db.WithContext(ctx).Model(&model.AiopsQuota{}).
		Where("id = ?", id).
		Updates(map[string]interface{}{
			"used_tokens":  gorm.Expr("used_tokens + ?", tokens),
			"gmt_modified": time.Now(),
		}).Error
}

func (q *aiopsQuota) ResetUsage(ctx context.Context, id int64, resetAt *time.Time) error {
	return q.db.WithContext(ctx).Model(&model.AiopsQuota{}).
		Where("id = ?", id).
		Updates(map[string]interface{}{
			"used_tokens":  int64(0),
			"reset_at":     resetAt,
			"gmt_modified": time.Now(),
		}).Error
}

func (q *aiopsQuota) List(ctx context.Context, opts ...Options) ([]model.AiopsQuota, error) {
	var objects []model.AiopsQuota
	tx := q.db.WithContext(ctx)
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Order("id ASC").Find(&objects).Error; err != nil {
		return nil, err
	}
	return objects, nil
}

func (q *aiopsQuota) Count(ctx context.Context, opts ...Options) (int64, error) {
	var total int64
	tx := q.db.WithContext(ctx).Model(&model.AiopsQuota{})
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Count(&total).Error; err != nil {
		return 0, err
	}
	return total, nil
}
