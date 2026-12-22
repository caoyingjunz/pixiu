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

package types

import (
	"time"

	"github.com/caoyingjunz/pixiu/pkg/db/model"
)

// EtcdBackupPlan 的 Image 是该计划备份 Pod 使用的 pixiu-cli 镜像，为空时后端用默认镜像兜底。
type EtcdBackupPlan struct {
	PixiuMeta `json:",inline"`
	TimeMeta  `json:",inline"`

	ClusterId           int64              `json:"cluster_id"`
	Name                string             `json:"name"`
	Enabled             bool               `json:"enabled"`
	ScheduleCron        string             `json:"schedule_cron"`
	RetentionCount      int                `json:"retention_count"`
	StorageDatasourceId int64              `json:"storage_datasource_id"`
	Bucket              string             `json:"bucket"`
	Prefix              string             `json:"prefix"`
	Endpoints           []string           `json:"endpoints"`
	Image               string             `json:"image"`
	HasCA               bool               `json:"has_ca"`
	HasCert             bool               `json:"has_cert"`
	HasKey              bool               `json:"has_key"`
	LastRunAt           *time.Time         `json:"last_run_at,omitempty"`
	LastStatus          model.BackupStatus `json:"last_status,omitempty"`
	LastError           string             `json:"last_error,omitempty"`
}

// CreateEtcdBackupPlanRequest 创建 etcd 备份计划的请求；Image 由创建页「镜像配置」填写，未传时沿用计划已保存值。
type CreateEtcdBackupPlanRequest struct {
	Enabled      *bool   `json:"enabled"`
	ScheduleCron *string `json:"schedule_cron"`
	// 指针用于区分「未传」和「显式传 0（不限制保留份数）」
	RetentionCount      *int   `json:"retention_count" binding:"omitempty,gte=0"`
	StorageDatasourceId int64  `json:"storage_datasource_id"`
	Bucket              string `json:"bucket"`
	Prefix              string `json:"prefix"`
	// 统一备份模型：目标 etcd 地址由 endpoints 显式提交，证书一律走 ca_pem/cert_pem/key_pem。
	Endpoints []string `json:"endpoints"`
	CAPem     string   `json:"ca_pem"`
	CertPem   string   `json:"cert_pem"`
	KeyPem    string   `json:"key_pem"`
	Image     string   `json:"image" binding:"max=256"`
	Name      string   `json:"name" binding:"max=128"`
}

// UpdateEtcdBackupPlanRequest 更新 etcd 备份计划的请求，字段与创建一致。
type UpdateEtcdBackupPlanRequest = CreateEtcdBackupPlanRequest

// EtcdBackupNodeCerts 是从控制面节点读到的 etcd 客户端证书。
// 创建页的「自动生成」用它回填 CA / 客户端证书 / 私钥，省去用户手工上传三个文件。
type EtcdBackupNodeCerts struct {
	Node     string `json:"node"`     // 证书读自哪台节点（IP）
	Hostname string `json:"hostname"` // 节点主机名，便于前端提示
	CAPath   string `json:"ca_path"`  // 三个文件在节点上的绝对路径
	CertPath string `json:"cert_path"`
	KeyPath  string `json:"key_path"`
	CAPem    string `json:"ca_pem"`
	CertPem  string `json:"cert_pem"`
	KeyPem   string `json:"key_pem"`
}

type CreateEtcdBackupRequest struct {
	Name   string `json:"name" binding:"max=128"`
	PlanId int64  `json:"plan_id" binding:"gt=0"`
}

type EtcdBackupRecord struct {
	PixiuMeta `json:",inline"`
	TimeMeta  `json:",inline"`

	PlanId       int64              `json:"plan_id"`
	ClusterId    int64              `json:"cluster_id"`
	Name         string             `json:"name"`
	Trigger      string             `json:"trigger"`
	Status       model.BackupStatus `json:"status"`
	ObjectKey    string             `json:"object_key"`
	SizeBytes    int64              `json:"size_bytes"`
	SHA256       string             `json:"sha256"`
	Revision     int64              `json:"revision"`
	EtcdVersion  string             `json:"etcd_version"`
	Source       string             `json:"source"`
	StartedAt    *time.Time         `json:"started_at,omitempty"`
	FinishedAt   *time.Time         `json:"finished_at,omitempty"`
	ErrorMessage string             `json:"error,omitempty"`
}
