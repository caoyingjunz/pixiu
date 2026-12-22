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

package etcdbackup

import (
	"context"
	"fmt"
	"strings"
	"time"

	"k8s.io/klog/v2"

	"github.com/caoyingjunz/pixiu/api/server/httputils"
	"github.com/caoyingjunz/pixiu/cmd/app/config"
	clustercontroller "github.com/caoyingjunz/pixiu/pkg/controller/cluster"
	storagecontroller "github.com/caoyingjunz/pixiu/pkg/controller/extension/storage"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/types"
)

const (
	defaultRetention = 7
	// staleRunningTimeout 超过该时长仍未结束的备份视为异常退出，允许重新发起。
	// 等待协程正常 31 分钟超时（backupJobDeadline + 1 分钟），超过 35 分钟仍 InProgress 说明进程重启丢失了等待协程。
	staleRunningTimeout = backupJobDeadline + 5*time.Minute
)

type Getter interface {
	EtcdBackup() Interface
}

type Interface interface {
	// ListPlans 返回集群下的 etcd 备份计划列表
	ListPlans(ctx context.Context, clusterId int64) ([]types.EtcdBackupPlan, error)
	// GetPlan 返回集群下指定 etcd 备份计划的详情
	GetPlan(ctx context.Context, clusterId, planId int64) (*types.EtcdBackupPlan, error)
	// CreatePlan 创建 etcd 备份计划（每个集群仅支持一个）
	CreatePlan(ctx context.Context, clusterId int64, req *types.CreateEtcdBackupPlanRequest) (*types.EtcdBackupPlan, error)
	// UpdatePlan 更新 etcd 备份计划
	UpdatePlan(ctx context.Context, clusterId, planId int64, req *types.UpdateEtcdBackupPlanRequest) (*types.EtcdBackupPlan, error)
	// DeletePlan 删除 etcd 备份计划
	DeletePlan(ctx context.Context, clusterId, planId int64) error

	// CreateBackup 立即发起一次 etcd 备份
	CreateBackup(ctx context.Context, clusterId int64, req *types.CreateEtcdBackupRequest) (*types.EtcdBackupRecord, error)
	// ListBackups 返回集群下的 etcd 备份记录列表，planId 为 0 时不过滤计划
	ListBackups(ctx context.Context, clusterId, planId int64) ([]types.EtcdBackupRecord, error)
	// DeleteBackup 删除备份记录及其在对象存储中的快照
	DeleteBackup(ctx context.Context, clusterId, recordId int64) error

	// DownloadBackup 生成备份快照的下载链接
	DownloadBackup(ctx context.Context, clusterId, recordId int64) (*types.StoragePresignedObject, error)

	// GetCerts 从控制面节点读取 etcd 客户端证书，供创建页「自动生成」回填
	GetCerts(ctx context.Context, clusterId int64) (*types.EtcdBackupCerts, error)

	// EvaluateOnce 扫描启用中的计划，触发到期备份并回收僵死记录
	EvaluateOnce(ctx context.Context) error
}

type controller struct {
	cc       config.Config
	factory  db.ShareDaoFactory
	clusters clustercontroller.Interface
	storage  storagecontroller.Interface
}

func New(cc config.Config, factory db.ShareDaoFactory, clusters clustercontroller.Interface, storage storagecontroller.Interface) Interface {
	return &controller{cc: cc, factory: factory, clusters: clusters, storage: storage}
}

func (c *controller) ListPlans(ctx context.Context, clusterId int64) ([]types.EtcdBackupPlan, error) {
	if _, err := c.getAuthorizedCluster(ctx, clusterId); err != nil {
		return nil, err
	}
	objects, err := c.factory.Backup().EtcdPlan().ListByCluster(ctx, clusterId)
	if err != nil {
		return nil, err
	}
	out := make([]types.EtcdBackupPlan, 0, len(objects))
	for i := range objects {
		out = append(out, *planToType(&objects[i]))
	}
	return out, nil
}

func (c *controller) GetPlan(ctx context.Context, clusterId, planId int64) (*types.EtcdBackupPlan, error) {
	if _, err := c.getAuthorizedCluster(ctx, clusterId); err != nil {
		return nil, err
	}
	object, err := c.getClusterPlan(ctx, clusterId, planId)
	if err != nil {
		return nil, err
	}
	return planToType(object), nil
}

func (c *controller) CreatePlan(ctx context.Context, clusterId int64, req *types.CreateEtcdBackupPlanRequest) (*types.EtcdBackupPlan, error) {
	return c.savePlan(ctx, clusterId, 0, req)
}

func (c *controller) UpdatePlan(ctx context.Context, clusterId, planId int64, req *types.UpdateEtcdBackupPlanRequest) (*types.EtcdBackupPlan, error) {
	if planId <= 0 {
		return nil, fmt.Errorf("请选择备份计划")
	}
	return c.savePlan(ctx, clusterId, planId, req)
}

func (c *controller) DeletePlan(ctx context.Context, clusterId, planId int64) error {
	if _, err := c.getAuthorizedCluster(ctx, clusterId); err != nil {
		return err
	}
	if _, err := c.getClusterPlan(ctx, clusterId, planId); err != nil {
		return err
	}
	return c.withClusterLock(ctx, clusterId, func(dao db.BackupInterface) error {
		running, err := dao.EtcdRecord().HasRunning(ctx, clusterId, planId)
		if err != nil {
			return err
		}
		if running {
			return fmt.Errorf("该计划有备份正在进行")
		}
		return dao.EtcdPlan().Delete(ctx, planId)
	})
}

func (c *controller) CreateBackup(ctx context.Context, clusterId int64, req *types.CreateEtcdBackupRequest) (*types.EtcdBackupRecord, error) {
	record, err := c.enqueueBackup(ctx, clusterId, req.PlanId, model.BackupTriggerManual, strings.TrimSpace(req.Name))
	if err != nil {
		return nil, err
	}
	return recordToType(record), nil
}

func (c *controller) ListBackups(ctx context.Context, clusterId, planId int64) ([]types.EtcdBackupRecord, error) {
	if _, err := c.getAuthorizedCluster(ctx, clusterId); err != nil {
		return nil, err
	}
	records, err := c.factory.Backup().EtcdRecord().ListByCluster(ctx, clusterId, planId)
	if err != nil {
		return nil, err
	}
	out := make([]types.EtcdBackupRecord, len(records))
	for i := range records {
		out[i] = *recordToType(&records[i])
	}
	return out, nil
}

func (c *controller) DeleteBackup(ctx context.Context, clusterId, recordId int64) error {
	record, err := c.getClusterRecord(ctx, clusterId, recordId)
	if err != nil {
		return err
	}
	if record.Status == model.BackupStatusInProgress || record.Status == model.BackupStatusNew {
		return fmt.Errorf("备份正在进行，完成后才能删除")
	}
	return c.deleteRecord(ctx, record)
}

func (c *controller) DownloadBackup(ctx context.Context, clusterId, recordId int64) (*types.StoragePresignedObject, error) {
	record, err := c.getClusterRecord(ctx, clusterId, recordId)
	if err != nil {
		return nil, err
	}
	if record.Status != model.BackupStatusCompleted || record.ObjectKey == "" || record.StorageDatasourceId <= 0 || record.StorageBucket == "" {
		return nil, fmt.Errorf("没有可下载的备份文件")
	}
	return c.storage.PresignedGetObject(ctx, record.StorageDatasourceId, record.StorageBucket, record.ObjectKey, 300)
}

func (c *controller) EvaluateOnce(ctx context.Context) error {
	plans, err := c.factory.Backup().EtcdPlan().ListEnabled(ctx)
	if err != nil {
		return err
	}
	now := time.Now()
	for i := range plans {
		plan := plans[i]
		if !isDue(plan, now) {
			continue
		}
		user, err := c.factory.User().Get(ctx, plan.UpdatedBy)
		if err != nil || user == nil || user.Status != model.UserStatusNormal {
			klog.Warningf("etcd backup plan %d: user %d unavailable", plan.Id, plan.UpdatedBy)
			continue
		}
		if _, err = c.enqueueBackup(httputils.WithUserContext(ctx, user), plan.SourceClusterId, plan.Id, model.BackupTriggerSchedule, ""); err != nil {
			klog.Warningf("scheduled etcd backup skipped, cluster=%d: %v", plan.SourceClusterId, err)
		}
	}
	if _, err := c.factory.Backup().EtcdRecord().ReclaimStale(ctx, now.Add(-staleRunningTimeout), "任务超时或 Pixiu 服务重启，已自动标记为失败"); err != nil {
		klog.Warningf("reclaim etcd backups: %v", err)
	}
	return nil
}
