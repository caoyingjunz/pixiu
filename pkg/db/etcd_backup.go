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
	utilerrors "github.com/caoyingjunz/pixiu/pkg/util/errors"
)

// 通用 CRUD 复用 BackupPlanInterface / BackupRecordInterface，这里只声明 etcd 专属查询。
type EtcdBackupPlanInterface interface {
	BackupPlanInterface
	NameExists(context.Context, int64, int64, string) (bool, error)
	ListByCluster(context.Context, int64) ([]model.BackupPlan, error)
	ListEnabled(context.Context) ([]model.BackupPlan, error)
	UpdateInternal(context.Context, int64, map[string]interface{}) error
	DeleteByCluster(context.Context, int64) error
}

type EtcdBackupRecordInterface interface {
	BackupRecordInterface
	ListByCluster(context.Context, int64, int64) ([]model.Backup, error)
	ListExpired(context.Context, int64, int) ([]model.Backup, error)
	Finish(context.Context, int64, map[string]interface{}) error
	DeleteByCluster(context.Context, int64) error
	HasRunning(context.Context, int64, int64) (bool, error)
	ReclaimStale(context.Context, time.Time, string) (int64, error)
}

type etcdBackupPlan struct{ backupPlan }
type etcdBackupRecord struct{ backupRecord }

func (e *etcdBackupPlan) NameExists(ctx context.Context, clusterId, excludeId int64, name string) (bool, error) {
	var n int64
	err := e.db.WithContext(ctx).Model(&model.BackupPlan{}).
		Where("kind = ? AND source_cluster_id = ? AND id <> ? AND name = ?", e.kind, clusterId, excludeId, name).
		Count(&n).Error
	return n > 0, err
}

func (e *etcdBackupRecord) Finish(ctx context.Context, id int64, updates map[string]interface{}) error {
	updates["gmt_modified"] = time.Now()
	updates["resource_version"] = gorm.Expr("resource_version + 1")
	r := e.db.WithContext(ctx).Model(&model.Backup{}).
		Where("id = ? AND kind = ? AND status = ?", id, e.kind, model.BackupStatusInProgress).
		Updates(updates)
	if r.Error == nil && r.RowsAffected == 0 {
		return utilerrors.ErrRecordNotFound
	}
	return r.Error
}

func (e *etcdBackupPlan) ListByCluster(ctx context.Context, clusterId int64) ([]model.BackupPlan, error) {
	var o []model.BackupPlan
	err := e.db.WithContext(ctx).
		Where("kind = ? AND source_cluster_id = ?", e.kind, clusterId).
		Order("id desc").Find(&o).Error
	return o, err
}

func (e *etcdBackupPlan) ListEnabled(ctx context.Context) ([]model.BackupPlan, error) {
	var o []model.BackupPlan
	err := e.db.WithContext(ctx).Select("id", "source_cluster_id", "schedule", "gmt_create", "last_run_at", "updated_by").
		Where("kind = ? AND enabled = ?", e.kind, true).Find(&o).Error
	return o, err
}

func (e *etcdBackupPlan) DeleteByCluster(ctx context.Context, clusterId int64) error {
	return e.db.WithContext(ctx).
		Where("kind = ? AND source_cluster_id = ?", e.kind, clusterId).
		Delete(&model.BackupPlan{}).Error
}

func (e *etcdBackupRecord) ListByCluster(ctx context.Context, clusterId, planId int64) ([]model.Backup, error) {
	var o []model.Backup
	tx := e.db.WithContext(ctx).
		Where("kind = ? AND source_cluster_id = ?", e.kind, clusterId).
		Order("id desc")
	if planId > 0 {
		tx = tx.Where("plan_id = ?", planId)
	}
	err := tx.Find(&o).Error
	return o, err
}

func (e *etcdBackupRecord) ListExpired(ctx context.Context, planId int64, keep int) ([]model.Backup, error) {
	var o []model.Backup
	err := e.db.WithContext(ctx).Select("id", "storage_datasource_id", "storage_bucket", "object_key").
		Where("kind = ? AND plan_id = ? AND status = ?", e.kind, planId, model.BackupStatusCompleted).
		Order("id desc").Offset(keep).Limit(100).Find(&o).Error
	return o, err
}

func (e *etcdBackupRecord) DeleteByCluster(ctx context.Context, clusterId int64) error {
	return e.db.WithContext(ctx).
		Where("kind = ? AND source_cluster_id = ?", e.kind, clusterId).
		Delete(&model.Backup{}).Error
}

func (e *etcdBackupRecord) HasRunning(ctx context.Context, clusterId, planId int64) (bool, error) {
	var n int64
	tx := e.db.WithContext(ctx).Model(&model.Backup{}).
		Where("kind = ? AND source_cluster_id = ? AND status IN ?",
			e.kind, clusterId, []model.BackupStatus{model.BackupStatusNew, model.BackupStatusInProgress})
	if planId > 0 {
		tx = tx.Where("plan_id = ?", planId)
	}
	err := tx.Count(&n).Error
	return n > 0, err
}

// ReclaimStale 把所有超过截止时间仍未结束的记录标记为失败，不按集群限定：
// 计划可能被禁用、集群可能被删，只扫启用计划会漏掉僵死记录。
func (e *etcdBackupRecord) ReclaimStale(ctx context.Context, cutoff time.Time, message string) (int64, error) {
	now := time.Now()
	res := e.db.WithContext(ctx).Model(&model.Backup{}).
		Where("kind = ? AND status IN ? AND started_at IS NOT NULL AND started_at < ?",
			e.kind,
			[]model.BackupStatus{model.BackupStatusNew, model.BackupStatusInProgress}, cutoff).
		Updates(map[string]interface{}{
			"status":        model.BackupStatusFailed,
			"error_message": message,
			"completed_at":  now,
			"gmt_modified":  now,
		})
	return res.RowsAffected, res.Error
}
