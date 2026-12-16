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

package model

import (
	"time"

	"github.com/caoyingjunz/pixiu/pkg/db/model/pixiu"
)

func init() {
	register(&BackupPlan{}, &Backup{}, &RestoreTask{}, &RestoreRecord{})
}

type BackupStatus string

const (
	BackupStatusNew        BackupStatus = "New"
	BackupStatusInProgress BackupStatus = "InProgress"
	BackupStatusCompleted  BackupStatus = "Completed"
	BackupStatusFailed     BackupStatus = "Failed"
	BackupStatusDeleting   BackupStatus = "Deleting"
	BackupStatusUnknown    BackupStatus = "Unknown"
)

const (
	BackupKindVelero = "velero"
	BackupKindEtcd   = "etcd"
)

// 备份记录的触发方式，目前仅 etcd 使用（Velero 的记录由控制器同步而来）。
const (
	BackupTriggerManual   = "manual"
	BackupTriggerSchedule = "schedule"
)

// etcd 拓扑：stacked 是 kubeadm 默认的静态 Pod，external 是自建/托管的独立 etcd。
const (
	EtcdBackupTopologyStacked  = "stacked"
	EtcdBackupTopologyExternal = "external"
)

const (
	EtcdBackupCertSourceManual = "manual" // 标准集群：证书由用户上传
	EtcdBackupCertSourceNode   = "node"   // 自建集群：读控制面节点上的证书
)

type RestoreStatus string

const (
	RestoreStatusNew        RestoreStatus = "New"
	RestoreStatusInProgress RestoreStatus = "InProgress"
	RestoreStatusCompleted  RestoreStatus = "Completed"
	RestoreStatusFailed     RestoreStatus = "Failed"
	RestoreStatusUnknown    RestoreStatus = "Unknown"
)

type BackupPlan struct {
	pixiu.Model

	Kind                string `gorm:"type:varchar(16);not null;default:'velero';index:idx_backup_plans_kind" json:"kind"`
	Name                string `gorm:"type:varchar(128);not null;index:idx_backup_plans_name" json:"name"`
	Description         string `gorm:"type:text" json:"description"`
	UserId              int64  `gorm:"not null;index:idx_backup_plans_user_id" json:"user_id"`
	SourceClusterId     int64  `gorm:"not null;index:idx_backup_plans_source_cluster_id" json:"source_cluster_id"`
	StorageDatasourceId int64  `gorm:"default:0;index:idx_backup_plans_storage_datasource_id" json:"storage_datasource_id"`
	StorageBucket       string `gorm:"type:varchar(256)" json:"storage_bucket"`
	StorageLocation     string `gorm:"type:varchar(128);not null;default:''" json:"storage_location"`
	StorageConfig       string `gorm:"type:text" json:"storage_config"`
	Schedule            string `gorm:"type:varchar(128)" json:"schedule"`
	Enabled             bool   `gorm:"not null;default:false" json:"enabled"`

	// Velero 备份范围，kind=etcd 时为空。
	VeleroNamespace             string `gorm:"type:varchar(128);not null;default:''" json:"velero_namespace"`
	RetentionDays               int    `gorm:"default:30" json:"retention_days"`
	Namespaces                  string `gorm:"type:text" json:"namespaces"`
	IncludedResources           string `gorm:"type:text" json:"included_resources"`
	LabelSelector               string `gorm:"type:text" json:"label_selector"`
	IncludeClusterResources     bool   `gorm:"default:false" json:"include_cluster_resources"`
	SnapshotVolumes             bool   `gorm:"default:true" json:"snapshot_volumes"`
	RestoreTargetClusterId      int64  `gorm:"default:0" json:"restore_target_cluster_id"`
	RestoreNamespace            string `gorm:"type:varchar(128)" json:"restore_namespace"`
	RestoreExistingResourceMode string `gorm:"type:varchar(16);default:'none'" json:"restore_existing_resource_mode"`
	RestoreVolumes              bool   `gorm:"default:true" json:"restore_volumes"`

	// etcd 计划专属，kind=velero 时为空。快照按份数保留，和 Velero 的按天保留是两套语义。
	// Image 是该计划备份 Pod 使用的 pixiu-cli 镜像，按计划可改，不再读全局 config.yaml。
	RetentionCount int        `gorm:"not null;default:0" json:"retention_count"`
	Prefix         string     `gorm:"type:varchar(256)" json:"prefix"`
	Topology       string     `gorm:"type:varchar(32)" json:"topology"`
	Endpoints      string     `gorm:"type:text" json:"endpoints"`
	CertSource     string     `gorm:"type:varchar(16)" json:"cert_source"`
	Image          string     `gorm:"type:varchar(256)" json:"image"`
	CAPem          string     `gorm:"type:longtext" json:"-"`
	CertPem        string     `gorm:"type:longtext" json:"-"`
	KeyPem         string     `gorm:"type:longtext" json:"-"`
	LastRunAt      *time.Time `gorm:"type:datetime" json:"last_run_at"`
	LastStatus     string     `gorm:"type:varchar(32)" json:"last_status"`
	LastError      string     `gorm:"type:text" json:"last_error"`
	UpdatedBy      int64      `gorm:"default:0" json:"updated_by"`
}

func (BackupPlan) TableName() string { return "backup_plans" }

type Backup struct {
	pixiu.Model

	Kind                string       `gorm:"type:varchar(16);not null;default:'velero';index:idx_backups_kind" json:"kind"`
	PlanId              int64        `gorm:"index:idx_backups_plan_id" json:"plan_id"`
	UserId              int64        `gorm:"not null;index:idx_backups_user_id" json:"user_id"`
	SourceClusterId     int64        `gorm:"not null;index:idx_backups_source_cluster_id" json:"source_cluster_id"`
	StorageDatasourceId int64        `gorm:"default:0;index:idx_backups_storage_datasource_id" json:"storage_datasource_id"`
	StorageBucket       string       `gorm:"type:varchar(256)" json:"storage_bucket"`
	StorageConfig       string       `gorm:"type:text" json:"storage_config"`
	StorageLocation     string       `gorm:"type:varchar(128);not null;default:''" json:"storage_location"`
	VeleroNamespace     string       `gorm:"type:varchar(128);not null;default:''" json:"velero_namespace"`
	ExternalName        string       `gorm:"type:varchar(253);not null;uniqueIndex:idx_backups_external" json:"external_name"`
	Status              BackupStatus `gorm:"type:varchar(32);not null;index:idx_backups_status" json:"status"`
	StartedAt           *time.Time   `gorm:"type:datetime" json:"started_at"`
	CompletedAt         *time.Time   `gorm:"type:datetime" json:"completed_at"`
	ExpiresAt           *time.Time   `gorm:"type:datetime" json:"expires_at"`
	Warnings            string       `gorm:"type:text" json:"warnings"`
	ErrorMessage        string       `gorm:"type:text" json:"error_message"`

	// etcd 快照专属，kind=velero 时为空。
	Name string `gorm:"type:varchar(128)" json:"name"`
	// Trigger 记录是由手动触发还是定时触发。列名避开 MySQL 关键字 trigger。
	Trigger     string `gorm:"column:trigger_mode;type:varchar(16)" json:"trigger"`
	Topology    string `gorm:"type:varchar(32)" json:"topology"`
	ObjectKey   string `gorm:"type:varchar(512)" json:"object_key"`
	SizeBytes   int64  `gorm:"default:0" json:"size_bytes"`
	SHA256      string `gorm:"type:varchar(64)" json:"sha256"`
	Revision    int64  `gorm:"default:0" json:"revision"`
	EtcdVersion string `gorm:"type:varchar(64)" json:"etcd_version"`
	Source      string `gorm:"type:varchar(256)" json:"source"`
}

func (Backup) TableName() string { return "backup_records" }

// RestoreTask keeps the source and target cluster explicit to support A-to-B and B-to-A recovery.
type RestoreTask struct {
	pixiu.Model

	Name                 string `gorm:"type:varchar(128);not null;default:'';index:idx_restore_tasks_name" json:"name"`
	Description          string `gorm:"type:text" json:"description"`
	UserId               int64  `gorm:"not null;index:idx_restore_tasks_user_id" json:"user_id"`
	BackupId             int64  `gorm:"not null;index:idx_restore_tasks_backup_id" json:"backup_id"`
	SourceClusterId      int64  `gorm:"not null;index:idx_restore_tasks_source_cluster_id" json:"source_cluster_id"`
	TargetClusterId      int64  `gorm:"not null;index:idx_restore_tasks_target_cluster_id" json:"target_cluster_id"`
	VeleroNamespace      string `gorm:"type:varchar(128);not null;default:'velero'" json:"velero_namespace"`
	IncludedNamespaces   string `gorm:"type:text" json:"included_namespaces"`
	ExcludedNamespaces   string `gorm:"type:text" json:"excluded_namespaces"`
	NamespaceMapping     string `gorm:"type:text" json:"namespace_mapping"`
	StorageClassMapping  string `gorm:"type:text" json:"storage_class_mapping"`
	ExistingResourceMode string `gorm:"type:varchar(16);not null;default:'skip'" json:"existing_resource_mode"`
	RestoreVolumes       bool   `gorm:"default:true" json:"restore_volumes"`
}

func (RestoreTask) TableName() string { return "restore_tasks" }

// RestoreRecord 是一次恢复执行（对应一个 Velero Restore CR）。
type RestoreRecord struct {
	pixiu.Model

	TaskId       int64         `gorm:"not null;index:idx_restore_records_task_id" json:"task_id"`
	ExternalName string        `gorm:"type:varchar(253);not null;uniqueIndex:idx_restore_records_external" json:"external_name"`
	Status       RestoreStatus `gorm:"type:varchar(32);not null;index:idx_restore_records_status" json:"status"`
	StartedAt    *time.Time    `gorm:"type:datetime" json:"started_at"`
	CompletedAt  *time.Time    `gorm:"type:datetime" json:"completed_at"`
	Warnings     string        `gorm:"type:text" json:"warnings"`
	ErrorMessage string        `gorm:"type:text" json:"error_message"`
}

func (RestoreRecord) TableName() string { return "restore_records" }
