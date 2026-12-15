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

type InspectionReportInterface interface {
	Create(ctx context.Context, object *model.AiopsInspectionReport) (*model.AiopsInspectionReport, error)
	Get(ctx context.Context, id int64) (*model.AiopsInspectionReport, error)
	List(ctx context.Context, opts ...Options) ([]model.AiopsInspectionReport, error)
	Count(ctx context.Context, opts ...Options) (int64, error)
}

type DiagnosticIssueInterface interface {
	CreateBatch(ctx context.Context, objects []model.AiopsDiagnosticIssue) error
	List(ctx context.Context, opts ...Options) ([]model.AiopsDiagnosticIssue, error)
	Count(ctx context.Context, opts ...Options) (int64, error)
	DeleteByReportId(ctx context.Context, reportId int64) error
}

type KbDocumentInterface interface {
	Create(ctx context.Context, object *model.AiopsKbDocument) (*model.AiopsKbDocument, error)
	Update(ctx context.Context, id int64, resourceVersion int64, updates map[string]interface{}) error
	Delete(ctx context.Context, id int64) error
	Get(ctx context.Context, id int64) (*model.AiopsKbDocument, error)
	List(ctx context.Context, opts ...Options) ([]model.AiopsKbDocument, error)
	Count(ctx context.Context, opts ...Options) (int64, error)
}

type KbChunkInterface interface {
	ReplaceForDocument(ctx context.Context, documentId int64, chunks []model.AiopsKbChunk) error
	DeleteByDocumentId(ctx context.Context, documentId int64) error
	List(ctx context.Context, opts ...Options) ([]model.AiopsKbChunk, error)
	Count(ctx context.Context, opts ...Options) (int64, error)
}

func WithAiopsReportId(reportId int64) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if reportId == 0 {
			return tx
		}
		return tx.Where("report_id = ?", reportId)
	}
}

func WithAiopsReportStatus(status string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if status == "" {
			return tx
		}
		return tx.Where("status = ?", status)
	}
}

func WithAiopsReportClusterName(clusterName string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if clusterName == "" {
			return tx
		}
		return tx.Where("cluster_name = ?", clusterName)
	}
}

func WithAiopsRunScenario(scenario string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if scenario == "" {
			return tx
		}
		return tx.Where("scenario = ?", scenario)
	}
}

func WithKbDocumentId(documentId int64) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if documentId == 0 {
			return tx
		}
		return tx.Where("document_id = ?", documentId)
	}
}

func WithKbDocumentIds(ids []int64) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if len(ids) == 0 {
			return tx
		}
		return tx.Where("document_id IN ?", ids)
	}
}

func WithKbDocumentTitleLike(title string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if title == "" {
			return tx
		}
		return tx.Where("title LIKE ?", "%"+title+"%")
	}
}

func WithKbDocumentCategory(category string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if category == "" {
			return tx
		}
		return tx.Where("category = ?", category)
	}
}

func WithKbDocumentEnabled(enabled bool) Options {
	return func(tx *gorm.DB) *gorm.DB {
		return tx.Where("enabled = ?", enabled)
	}
}

type inspectionReport struct{ db *gorm.DB }

func newInspectionReport(db *gorm.DB) InspectionReportInterface { return &inspectionReport{db: db} }

func (r *inspectionReport) Create(ctx context.Context, object *model.AiopsInspectionReport) (*model.AiopsInspectionReport, error) {
	now := time.Now()
	object.GmtCreate = now
	object.GmtModified = now
	if err := r.db.WithContext(ctx).Create(object).Error; err != nil {
		return nil, err
	}
	return object, nil
}

func (r *inspectionReport) Get(ctx context.Context, id int64) (*model.AiopsInspectionReport, error) {
	var object model.AiopsInspectionReport
	if err := r.db.WithContext(ctx).Where("id = ?", id).First(&object).Error; err != nil {
		if errors.IsRecordNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return &object, nil
}

func (r *inspectionReport) List(ctx context.Context, opts ...Options) ([]model.AiopsInspectionReport, error) {
	var objects []model.AiopsInspectionReport
	tx := r.db.WithContext(ctx)
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Find(&objects).Error; err != nil {
		return nil, err
	}
	return objects, nil
}

func (r *inspectionReport) Count(ctx context.Context, opts ...Options) (int64, error) {
	var total int64
	tx := r.db.WithContext(ctx).Model(&model.AiopsInspectionReport{})
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Count(&total).Error; err != nil {
		return 0, err
	}
	return total, nil
}

type diagnosticIssue struct{ db *gorm.DB }

func newDiagnosticIssue(db *gorm.DB) DiagnosticIssueInterface { return &diagnosticIssue{db: db} }

func (d *diagnosticIssue) CreateBatch(ctx context.Context, objects []model.AiopsDiagnosticIssue) error {
	if len(objects) == 0 {
		return nil
	}
	now := time.Now()
	for i := range objects {
		objects[i].GmtCreate = now
		objects[i].GmtModified = now
	}
	return d.db.WithContext(ctx).CreateInBatches(&objects, 100).Error
}

func (d *diagnosticIssue) List(ctx context.Context, opts ...Options) ([]model.AiopsDiagnosticIssue, error) {
	var objects []model.AiopsDiagnosticIssue
	tx := d.db.WithContext(ctx)
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Find(&objects).Error; err != nil {
		return nil, err
	}
	return objects, nil
}

func (d *diagnosticIssue) Count(ctx context.Context, opts ...Options) (int64, error) {
	var total int64
	tx := d.db.WithContext(ctx).Model(&model.AiopsDiagnosticIssue{})
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Count(&total).Error; err != nil {
		return 0, err
	}
	return total, nil
}

func (d *diagnosticIssue) DeleteByReportId(ctx context.Context, reportId int64) error {
	return d.db.WithContext(ctx).Where("report_id = ?", reportId).Delete(&model.AiopsDiagnosticIssue{}).Error
}

type kbDocument struct{ db *gorm.DB }

func newKbDocument(db *gorm.DB) KbDocumentInterface { return &kbDocument{db: db} }

func (k *kbDocument) Create(ctx context.Context, object *model.AiopsKbDocument) (*model.AiopsKbDocument, error) {
	now := time.Now()
	object.GmtCreate = now
	object.GmtModified = now
	// GORM replaces zero-value bool fields carrying default:true; force the
	// intended value through Select so an explicit false can be persisted.
	query := k.db.WithContext(ctx)
	if !object.Enabled {
		query = query.Select("*").Omit("id").Create(object)
	} else {
		query = query.Create(object)
	}
	if err := query.Error; err != nil {
		return nil, err
	}
	return object, nil
}

func (k *kbDocument) Update(ctx context.Context, id int64, resourceVersion int64, updates map[string]interface{}) error {
	updates["gmt_modified"] = time.Now()
	updates["resource_version"] = resourceVersion + 1
	f := k.db.WithContext(ctx).Model(&model.AiopsKbDocument{}).
		Where("id = ? and resource_version = ?", id, resourceVersion).Updates(updates)
	if f.Error != nil {
		return f.Error
	}
	if f.RowsAffected == 0 {
		return errors.ErrRecordNotFound
	}
	return nil
}

func (k *kbDocument) Delete(ctx context.Context, id int64) error {
	f := k.db.WithContext(ctx).Where("id = ?", id).Delete(&model.AiopsKbDocument{})
	if f.Error != nil {
		return f.Error
	}
	if f.RowsAffected == 0 {
		return errors.ErrRecordNotFound
	}
	return nil
}

func (k *kbDocument) Get(ctx context.Context, id int64) (*model.AiopsKbDocument, error) {
	var object model.AiopsKbDocument
	if err := k.db.WithContext(ctx).Where("id = ?", id).First(&object).Error; err != nil {
		if errors.IsRecordNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return &object, nil
}

func (k *kbDocument) List(ctx context.Context, opts ...Options) ([]model.AiopsKbDocument, error) {
	var objects []model.AiopsKbDocument
	tx := k.db.WithContext(ctx)
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Find(&objects).Error; err != nil {
		return nil, err
	}
	return objects, nil
}

func (k *kbDocument) Count(ctx context.Context, opts ...Options) (int64, error) {
	var total int64
	tx := k.db.WithContext(ctx).Model(&model.AiopsKbDocument{})
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Count(&total).Error; err != nil {
		return 0, err
	}
	return total, nil
}

type kbChunk struct{ db *gorm.DB }

func newKbChunk(db *gorm.DB) KbChunkInterface { return &kbChunk{db: db} }

func (k *kbChunk) ReplaceForDocument(ctx context.Context, documentId int64, chunks []model.AiopsKbChunk) error {
	return k.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("document_id = ?", documentId).Delete(&model.AiopsKbChunk{}).Error; err != nil {
			return err
		}
		if len(chunks) == 0 {
			return nil
		}
		now := time.Now()
		for i := range chunks {
			chunks[i].DocumentId = documentId
			chunks[i].GmtCreate = now
			chunks[i].GmtModified = now
		}
		return tx.CreateInBatches(&chunks, 100).Error
	})
}

func (k *kbChunk) DeleteByDocumentId(ctx context.Context, documentId int64) error {
	return k.db.WithContext(ctx).Where("document_id = ?", documentId).Delete(&model.AiopsKbChunk{}).Error
}

func (k *kbChunk) List(ctx context.Context, opts ...Options) ([]model.AiopsKbChunk, error) {
	var objects []model.AiopsKbChunk
	tx := k.db.WithContext(ctx)
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Find(&objects).Error; err != nil {
		return nil, err
	}
	return objects, nil
}

func (k *kbChunk) Count(ctx context.Context, opts ...Options) (int64, error) {
	var total int64
	tx := k.db.WithContext(ctx).Model(&model.AiopsKbChunk{})
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Count(&total).Error; err != nil {
		return 0, err
	}
	return total, nil
}
