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

type AiopsAgentInterface interface {
	Create(ctx context.Context, object *model.AiopsAgent) (*model.AiopsAgent, error)
	Update(ctx context.Context, id int64, resourceVersion int64, updates map[string]interface{}) error
	Delete(ctx context.Context, id int64) error
	Get(ctx context.Context, id int64) (*model.AiopsAgent, error)
	List(ctx context.Context, opts ...Options) ([]model.AiopsAgent, error)
	Count(ctx context.Context, opts ...Options) (int64, error)
}

type AgentRunInterface interface {
	Create(ctx context.Context, object *model.AiopsAgentRun) (*model.AiopsAgentRun, error)
	Update(ctx context.Context, id int64, resourceVersion int64, updates map[string]interface{}) error
	UpdateWithoutVersion(ctx context.Context, id int64, updates map[string]interface{}) error
	Get(ctx context.Context, id int64) (*model.AiopsAgentRun, error)
	List(ctx context.Context, opts ...Options) ([]model.AiopsAgentRun, error)
	Count(ctx context.Context, opts ...Options) (int64, error)
}

type AgentStepInterface interface {
	Create(ctx context.Context, object *model.AiopsAgentStep) (*model.AiopsAgentStep, error)
	UpdateWithoutVersion(ctx context.Context, id int64, updates map[string]interface{}) error
	List(ctx context.Context, opts ...Options) ([]model.AiopsAgentStep, error)
	Count(ctx context.Context, opts ...Options) (int64, error)
}

type ApprovalInterface interface {
	Create(ctx context.Context, object *model.AiopsApproval) (*model.AiopsApproval, error)
	Update(ctx context.Context, id int64, resourceVersion int64, updates map[string]interface{}) error
	UpdateWithoutVersion(ctx context.Context, id int64, updates map[string]interface{}) error
	Get(ctx context.Context, id int64) (*model.AiopsApproval, error)
	List(ctx context.Context, opts ...Options) ([]model.AiopsApproval, error)
	Count(ctx context.Context, opts ...Options) (int64, error)
	Consume(ctx context.Context, id int64) (bool, error)
}

type AlertPolicyInterface interface {
	Get(ctx context.Context) (*model.AiopsAlertPolicy, error)
	Upsert(ctx context.Context, object *model.AiopsAlertPolicy) (*model.AiopsAlertPolicy, error)
}

func WithAiopsAgentId(agentId int64) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if agentId == 0 {
			return tx
		}
		return tx.Where("agent_id = ?", agentId)
	}
}

func WithAiopsRunId(runId int64) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if runId == 0 {
			return tx
		}
		return tx.Where("run_id = ?", runId)
	}
}

func WithAiopsTraceId(traceId string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if traceId == "" {
			return tx
		}
		return tx.Where("trace_id = ?", traceId)
	}
}

func WithAiopsRunTriggerRef(triggerRef string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if triggerRef == "" {
			return tx
		}
		return tx.Where("trigger_ref = ?", triggerRef)
	}
}

func WithAiopsApprovalStatus(status string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if status == "" {
			return tx
		}
		return tx.Where("status = ?", status)
	}
}

func WithAiopsApprovalRunId(runId int64) Options {
	return WithAiopsRunId(runId)
}

// WithAiopsAgentVisibility applies agent visibility: root sees all agents,
// other users see builtin agents or agents they created.
func WithAiopsAgentVisibility(isRoot bool, userId int64) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if isRoot {
			return tx
		}
		return tx.Where("builtin = ? OR user_id = ?", true, userId)
	}
}

func WithAiopsAgentScenario(scenario string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if scenario == "" {
			return tx
		}
		return tx.Where("scenario = ?", scenario)
	}
}

func WithAiopsRunStatus(status string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if status == "" {
			return tx
		}
		return tx.Where("status = ?", status)
	}
}

func WithSeqAsc() Options {
	return func(tx *gorm.DB) *gorm.DB {
		return tx.Order("seq ASC, id ASC")
	}
}

type aiopsAgent struct{ db *gorm.DB }

func newAiopsAgent(db *gorm.DB) AiopsAgentInterface { return &aiopsAgent{db: db} }

func (a *aiopsAgent) Create(ctx context.Context, object *model.AiopsAgent) (*model.AiopsAgent, error) {
	now := time.Now()
	object.GmtCreate = now
	object.GmtModified = now
	if err := a.db.WithContext(ctx).Create(object).Error; err != nil {
		return nil, err
	}
	return object, nil
}

func (a *aiopsAgent) Update(ctx context.Context, id int64, resourceVersion int64, updates map[string]interface{}) error {
	updates["gmt_modified"] = time.Now()
	updates["resource_version"] = resourceVersion + 1
	f := a.db.WithContext(ctx).Model(&model.AiopsAgent{}).
		Where("id = ? and resource_version = ?", id, resourceVersion).Updates(updates)
	if f.Error != nil {
		return f.Error
	}
	if f.RowsAffected == 0 {
		return errors.ErrRecordNotFound
	}
	return nil
}

func (a *aiopsAgent) Delete(ctx context.Context, id int64) error {
	f := a.db.WithContext(ctx).Where("id = ?", id).Delete(&model.AiopsAgent{})
	if f.Error != nil {
		return f.Error
	}
	if f.RowsAffected == 0 {
		return errors.ErrRecordNotFound
	}
	return nil
}

func (a *aiopsAgent) Get(ctx context.Context, id int64) (*model.AiopsAgent, error) {
	var object model.AiopsAgent
	if err := a.db.WithContext(ctx).Where("id = ?", id).First(&object).Error; err != nil {
		if errors.IsRecordNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return &object, nil
}

func (a *aiopsAgent) List(ctx context.Context, opts ...Options) ([]model.AiopsAgent, error) {
	var objects []model.AiopsAgent
	tx := a.db.WithContext(ctx)
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Find(&objects).Error; err != nil {
		return nil, err
	}
	return objects, nil
}

func (a *aiopsAgent) Count(ctx context.Context, opts ...Options) (int64, error) {
	var total int64
	tx := a.db.WithContext(ctx).Model(&model.AiopsAgent{})
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Count(&total).Error; err != nil {
		return 0, err
	}
	return total, nil
}

type aiopsAgentRun struct{ db *gorm.DB }

func newAgentRun(db *gorm.DB) AgentRunInterface { return &aiopsAgentRun{db: db} }

func (r *aiopsAgentRun) Create(ctx context.Context, object *model.AiopsAgentRun) (*model.AiopsAgentRun, error) {
	now := time.Now()
	object.GmtCreate = now
	object.GmtModified = now
	if err := r.db.WithContext(ctx).Create(object).Error; err != nil {
		return nil, err
	}
	return object, nil
}

func (r *aiopsAgentRun) Update(ctx context.Context, id int64, resourceVersion int64, updates map[string]interface{}) error {
	updates["gmt_modified"] = time.Now()
	updates["resource_version"] = resourceVersion + 1
	f := r.db.WithContext(ctx).Model(&model.AiopsAgentRun{}).
		Where("id = ? and resource_version = ?", id, resourceVersion).Updates(updates)
	if f.Error != nil {
		return f.Error
	}
	if f.RowsAffected == 0 {
		return errors.ErrRecordNotFound
	}
	return nil
}

func (r *aiopsAgentRun) UpdateWithoutVersion(ctx context.Context, id int64, updates map[string]interface{}) error {
	updates["gmt_modified"] = time.Now()
	return r.db.WithContext(ctx).Model(&model.AiopsAgentRun{}).
		Where("id = ?", id).Updates(updates).Error
}

func (r *aiopsAgentRun) Get(ctx context.Context, id int64) (*model.AiopsAgentRun, error) {
	var object model.AiopsAgentRun
	if err := r.db.WithContext(ctx).Where("id = ?", id).First(&object).Error; err != nil {
		if errors.IsRecordNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return &object, nil
}

func (r *aiopsAgentRun) List(ctx context.Context, opts ...Options) ([]model.AiopsAgentRun, error) {
	var objects []model.AiopsAgentRun
	tx := r.db.WithContext(ctx)
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Find(&objects).Error; err != nil {
		return nil, err
	}
	return objects, nil
}

func (r *aiopsAgentRun) Count(ctx context.Context, opts ...Options) (int64, error) {
	var total int64
	tx := r.db.WithContext(ctx).Model(&model.AiopsAgentRun{})
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Count(&total).Error; err != nil {
		return 0, err
	}
	return total, nil
}

type aiopsAgentStep struct{ db *gorm.DB }

func newAgentStep(db *gorm.DB) AgentStepInterface { return &aiopsAgentStep{db: db} }

func (s *aiopsAgentStep) Create(ctx context.Context, object *model.AiopsAgentStep) (*model.AiopsAgentStep, error) {
	now := time.Now()
	object.GmtCreate = now
	object.GmtModified = now
	if err := s.db.WithContext(ctx).Create(object).Error; err != nil {
		return nil, err
	}
	return object, nil
}

func (s *aiopsAgentStep) UpdateWithoutVersion(ctx context.Context, id int64, updates map[string]interface{}) error {
	updates["gmt_modified"] = time.Now()
	return s.db.WithContext(ctx).Model(&model.AiopsAgentStep{}).
		Where("id = ?", id).Updates(updates).Error
}

func (s *aiopsAgentStep) List(ctx context.Context, opts ...Options) ([]model.AiopsAgentStep, error) {
	var objects []model.AiopsAgentStep
	tx := s.db.WithContext(ctx)
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Find(&objects).Error; err != nil {
		return nil, err
	}
	return objects, nil
}

func (s *aiopsAgentStep) Count(ctx context.Context, opts ...Options) (int64, error) {
	var total int64
	tx := s.db.WithContext(ctx).Model(&model.AiopsAgentStep{})
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Count(&total).Error; err != nil {
		return 0, err
	}
	return total, nil
}

type aiopsApproval struct{ db *gorm.DB }

func newApproval(db *gorm.DB) ApprovalInterface { return &aiopsApproval{db: db} }

func (a *aiopsApproval) Create(ctx context.Context, object *model.AiopsApproval) (*model.AiopsApproval, error) {
	now := time.Now()
	object.GmtCreate = now
	object.GmtModified = now
	if err := a.db.WithContext(ctx).Create(object).Error; err != nil {
		return nil, err
	}
	return object, nil
}

func (a *aiopsApproval) Update(ctx context.Context, id int64, resourceVersion int64, updates map[string]interface{}) error {
	updates["gmt_modified"] = time.Now()
	updates["resource_version"] = resourceVersion + 1
	f := a.db.WithContext(ctx).Model(&model.AiopsApproval{}).
		Where("id = ? and resource_version = ?", id, resourceVersion).Updates(updates)
	if f.Error != nil {
		return f.Error
	}
	if f.RowsAffected == 0 {
		return errors.ErrRecordNotFound
	}
	return nil
}

func (a *aiopsApproval) UpdateWithoutVersion(ctx context.Context, id int64, updates map[string]interface{}) error {
	updates["gmt_modified"] = time.Now()
	return a.db.WithContext(ctx).Model(&model.AiopsApproval{}).
		Where("id = ?", id).Updates(updates).Error
}

func (a *aiopsApproval) Get(ctx context.Context, id int64) (*model.AiopsApproval, error) {
	var object model.AiopsApproval
	if err := a.db.WithContext(ctx).Where("id = ?", id).First(&object).Error; err != nil {
		if errors.IsRecordNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return &object, nil
}

func (a *aiopsApproval) List(ctx context.Context, opts ...Options) ([]model.AiopsApproval, error) {
	var objects []model.AiopsApproval
	tx := a.db.WithContext(ctx)
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Find(&objects).Error; err != nil {
		return nil, err
	}
	return objects, nil
}

func (a *aiopsApproval) Count(ctx context.Context, opts ...Options) (int64, error) {
	var total int64
	tx := a.db.WithContext(ctx).Model(&model.AiopsApproval{})
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Count(&total).Error; err != nil {
		return 0, err
	}
	return total, nil
}

// Consume marks an approved, unexpired, unconsumed approval as consumed exactly
// once. It returns false when the approval is no longer usable.
func (a *aiopsApproval) Consume(ctx context.Context, id int64) (bool, error) {
	now := time.Now()
	f := a.db.WithContext(ctx).Model(&model.AiopsApproval{}).
		Where("id = ? and status = ? and consumed_at IS NULL and (expires_at IS NULL OR expires_at > ?)",
			id, model.ApprovalStatusApproved, now).
		Updates(map[string]interface{}{
			"status":       model.ApprovalStatusConsumed,
			"consumed_at":  now,
			"gmt_modified": now,
		})
	if f.Error != nil {
		return false, f.Error
	}
	return f.RowsAffected > 0, nil
}

const alertPolicySingletonId int64 = 1

type alertPolicy struct{ db *gorm.DB }

func newAlertPolicy(db *gorm.DB) AlertPolicyInterface { return &alertPolicy{db: db} }

func (a *alertPolicy) Get(ctx context.Context) (*model.AiopsAlertPolicy, error) {
	var object model.AiopsAlertPolicy
	if err := a.db.WithContext(ctx).Where("id = ?", alertPolicySingletonId).First(&object).Error; err != nil {
		if errors.IsRecordNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return &object, nil
}

func (a *alertPolicy) Upsert(ctx context.Context, object *model.AiopsAlertPolicy) (*model.AiopsAlertPolicy, error) {
	if object == nil {
		return nil, nil
	}
	existing, err := a.Get(ctx)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	if existing == nil {
		object.Id = alertPolicySingletonId
		object.GmtCreate = now
		object.GmtModified = now
		if object.ResourceVersion == 0 {
			object.ResourceVersion = 1
		}
		if err = a.db.WithContext(ctx).Create(object).Error; err != nil {
			return nil, err
		}
		return object, nil
	}
	updates := map[string]interface{}{
		"enabled":          object.Enabled,
		"cooldown_window":  object.CooldownWindow,
		"token_budget":     object.TokenBudget,
		"description":      object.Description,
		"gmt_modified":     now,
		"resource_version": existing.ResourceVersion + 1,
	}
	if err = a.db.WithContext(ctx).Model(&model.AiopsAlertPolicy{}).
		Where("id = ?", alertPolicySingletonId).Updates(updates).Error; err != nil {
		return nil, err
	}
	return a.Get(ctx)
}
