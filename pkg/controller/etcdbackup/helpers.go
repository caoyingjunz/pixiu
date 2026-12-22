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

	"github.com/robfig/cron/v3"
	"k8s.io/klog/v2"

	"github.com/caoyingjunz/pixiu/api/server/httputils"
	controllerutil "github.com/caoyingjunz/pixiu/pkg/controller/util"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/types"
)

func defaultBackupPrefix(cluster *model.Cluster) string {
	dir := strings.Trim(firstNonEmpty(cluster.AliasName, cluster.Name), " .")
	return "pixiu/" + strings.NewReplacer("/", "-", "\\", "-").Replace(firstNonEmpty(dir, "unknown")) + "/etcd"
}

func (c *controller) savePlan(ctx context.Context, clusterId, planId int64, req *types.CreateEtcdBackupPlanRequest) (*types.EtcdBackupPlan, error) {
	cluster, err := c.getAuthorizedCluster(ctx, clusterId)
	if err != nil {
		return nil, err
	}
	userId, err := httputils.GetUserIdFromContext(ctx)
	if err != nil {
		return nil, err
	}
	p := &model.BackupPlan{SourceClusterId: clusterId, UserId: userId, Enabled: true, RetentionCount: defaultRetention, Prefix: defaultBackupPrefix(cluster)}
	if planId > 0 {
		p, err = c.getClusterPlan(ctx, clusterId, planId)
		if err != nil {
			return nil, err
		}
	}
	p.UpdatedBy = userId
	p.Name = strings.TrimSpace(firstNonEmpty(req.Name, p.Name))
	if p.Name == "" {
		return nil, fmt.Errorf("请填写名称")
	}
	if req.Enabled != nil {
		p.Enabled = *req.Enabled
	}
	if req.ScheduleCron != nil {
		p.Schedule = strings.TrimSpace(*req.ScheduleCron)
		if p.Schedule != "" {
			if _, err := cron.ParseStandard(p.Schedule); err != nil {
				return nil, fmt.Errorf("备份周期无效")
			}
		}
	}
	if req.RetentionCount != nil {
		p.RetentionCount = *req.RetentionCount
	}
	// 镜像按计划保存：创建页填了就用填的，留空沿用已保存值，都没有时执行阶段用默认镜像兜底。
	p.Image = strings.TrimSpace(firstNonEmpty(req.Image, p.Image))
	if strings.ContainsAny(p.Image, " \t\r\n") {
		return nil, fmt.Errorf("镜像地址不能包含空格")
	}
	if req.StorageDatasourceId > 0 && req.StorageDatasourceId != p.StorageDatasourceId {
		p.StorageDatasourceId, p.StorageBucket = req.StorageDatasourceId, ""
	}
	p.StorageBucket = strings.TrimSpace(firstNonEmpty(req.Bucket, p.StorageBucket))
	p.Prefix = strings.Trim(strings.TrimSpace(firstNonEmpty(req.Prefix, p.Prefix)), "/")
	if p.Enabled {
		if p.StorageDatasourceId <= 0 {
			return nil, fmt.Errorf("请选择对象存储")
		}
		source, err := c.storage.ResolveConfig(ctx, p.StorageDatasourceId)
		if err != nil {
			return nil, fmt.Errorf("对象存储不可用: %w", err)
		}
		p.StorageBucket = firstNonEmpty(p.StorageBucket, source.Bucket)
		if p.StorageBucket == "" {
			return nil, fmt.Errorf("请选择 Bucket")
		}
	}
	if err = c.configureTarget(p, req); err != nil {
		return nil, err
	}
	err = c.withClusterLock(ctx, clusterId, func(dao db.BackupInterface) error {
		exists, err := dao.EtcdPlan().NameExists(ctx, clusterId, planId, p.Name)
		if err != nil {
			return err
		}
		if exists {
			return fmt.Errorf("名称已存在")
		}
		if planId == 0 {
			plans, err := dao.EtcdPlan().ListByCluster(ctx, clusterId)
			if err != nil {
				return err
			}
			if err = ensureSingleEtcdPlan(plans); err != nil {
				return err
			}
			_, err = dao.EtcdPlan().Create(ctx, p)
			return err
		}
		return dao.EtcdPlan().Update(ctx, planId, p.ResourceVersion, map[string]interface{}{
			"name": p.Name, "enabled": p.Enabled, "updated_by": p.UpdatedBy, "schedule": p.Schedule,
			"retention_count": p.RetentionCount, "storage_datasource_id": p.StorageDatasourceId,
			"storage_bucket": p.StorageBucket, "prefix": p.Prefix, "endpoints": p.Endpoints,
			"image": p.Image, "ca_pem": p.CAPem, "cert_pem": p.CertPem, "key_pem": p.KeyPem,
		})
	})
	if err != nil {
		return nil, err
	}
	if planId > 0 {
		p, err = c.getClusterPlan(ctx, clusterId, planId)
		if err != nil {
			return nil, err
		}
	}
	return planToType(p), nil
}

// ensureSingleEtcdPlan 每个集群仅支持一个 ETCD 备份计划，创建前在集群行锁事务内校验。
func ensureSingleEtcdPlan(plans []model.BackupPlan) error {
	if len(plans) > 0 {
		return fmt.Errorf("每个集群仅支持一个 ETCD 备份计划")
	}
	return nil
}

// withClusterLock 同一集群的计划变更和任务入队串行执行，事务内不访问 Kubernetes 或对象存储。
func (c *controller) withClusterLock(ctx context.Context, clusterId int64, fn func(db.BackupInterface) error) error {
	return c.factory.Transaction(ctx, func(tx db.ShareDaoFactory) error {
		cluster, err := tx.Cluster().Get(ctx, clusterId, db.WithForUpdate())
		if err != nil {
			return err
		}
		if cluster == nil {
			return fmt.Errorf("集群不存在")
		}
		return fn(tx.Backup())
	})
}

func (c *controller) getClusterRecord(ctx context.Context, clusterId, recordId int64) (*model.Backup, error) {
	if _, err := c.getAuthorizedCluster(ctx, clusterId); err != nil {
		return nil, err
	}
	record, err := c.factory.Backup().EtcdRecord().Get(ctx, recordId)
	if err != nil {
		return nil, err
	}
	if record == nil || record.SourceClusterId != clusterId {
		return nil, fmt.Errorf("备份记录不存在")
	}
	return record, nil
}

func (c *controller) deleteRecord(ctx context.Context, record *model.Backup) error {
	if record.ObjectKey != "" {
		if record.StorageDatasourceId <= 0 || record.StorageBucket == "" {
			return fmt.Errorf("备份的存储信息缺失")
		}
		if err := c.storage.DeleteObjects(ctx, record.StorageDatasourceId, record.StorageBucket, []string{record.ObjectKey}); err != nil {
			return fmt.Errorf("删除快照失败: %w", err)
		}
	}
	return c.factory.Backup().EtcdRecord().Delete(ctx, record.Id)
}

func (c *controller) enqueueBackup(ctx context.Context, clusterId, planId int64, trigger, name string) (*model.Backup, error) {
	cluster, err := c.getAuthorizedCluster(ctx, clusterId)
	if err != nil {
		return nil, err
	}
	user, err := httputils.GetUserFromContext(ctx)
	if err != nil {
		return nil, err
	}
	var plan *model.BackupPlan
	var record *model.Backup
	err = c.withClusterLock(ctx, clusterId, func(dao db.BackupInterface) error {
		var err error
		plan, err = dao.EtcdPlan().Get(ctx, planId)
		if err != nil {
			return err
		}
		if plan == nil || plan.SourceClusterId != clusterId {
			return fmt.Errorf("备份计划不存在")
		}
		if !plan.Enabled {
			return fmt.Errorf("备份计划已停用")
		}
		now := time.Now()
		if trigger == model.BackupTriggerSchedule && (user.Id != plan.UpdatedBy || !isDue(*plan, now)) {
			return fmt.Errorf("计划已变更或尚未到期")
		}
		running, err := dao.EtcdRecord().HasRunning(ctx, clusterId, 0)
		if err != nil {
			return err
		}
		if running {
			return fmt.Errorf("该集群已有备份正在进行")
		}
		record, err = dao.EtcdRecord().Create(ctx, &model.Backup{
			PlanId: plan.Id, SourceClusterId: clusterId, UserId: user.Id,
			Name: newBackupRecordName(name, plan.Name, now), Trigger: trigger, Status: model.BackupStatusInProgress, StartedAt: &now,
			StorageDatasourceId: plan.StorageDatasourceId, StorageBucket: plan.StorageBucket,
			ExternalName: fmt.Sprintf("etcd-%d-%d", clusterId, now.UnixNano()),
		})
		if err != nil {
			return err
		}
		// 对象路径依赖全局唯一的 record.Id，创建拿到主键后在同一事务内回填。
		objectKey := backupObjectKey(firstNonEmpty(plan.Prefix, defaultBackupPrefix(cluster)), now, record.Id)
		if err = dao.EtcdRecord().UpdateInternal(ctx, record.Id, map[string]interface{}{"object_key": objectKey}); err != nil {
			return err
		}
		record.ObjectKey = objectKey
		return nil
	})
	if err != nil {
		return nil, err
	}
	go c.runBackupJob(httputils.WithUserContext(context.Background(), user), cluster, plan, record)
	return record, nil
}

func (c *controller) finishBackup(ctx context.Context, record *model.Backup, result *backupJobResult, runErr error) bool {
	now := time.Now()
	status, message, updates := finishBackupUpdates(result, runErr, now)
	if runErr != nil {
		klog.Errorf("etcd backup %d failed: %s", record.Id, message)
	}
	err := c.factory.Transaction(ctx, func(tx db.ShareDaoFactory) error {
		if err := tx.Backup().EtcdRecord().Finish(ctx, record.Id, updates); err != nil {
			return err
		}
		return tx.Backup().EtcdPlan().UpdateInternal(ctx, record.PlanId, map[string]interface{}{
			"last_status": status, "last_error": message, "last_run_at": now,
		})
	})
	if err != nil {
		klog.Errorf("save etcd backup %d: %v", record.Id, err)
	}
	return err == nil
}

func (c *controller) applyRetention(ctx context.Context, plan *model.BackupPlan) {
	if plan.RetentionCount <= 0 {
		return
	}
	records, err := c.factory.Backup().EtcdRecord().ListExpired(ctx, plan.Id, plan.RetentionCount)
	if err != nil {
		klog.Warningf("list expired etcd backups: %v", err)
		return
	}
	for i := range records {
		if err := c.deleteRecord(ctx, &records[i]); err != nil {
			klog.Warningf("delete expired etcd backup %d: %v", records[i].Id, err)
		}
	}
}

// getAuthorizedCluster 读取集群并校验当前用户对集群及主节点 kubeconfig 的访问权限。
func (c *controller) getAuthorizedCluster(ctx context.Context, clusterId int64) (*model.Cluster, error) {
	cluster, err := c.factory.Cluster().Get(ctx, clusterId)
	if err != nil {
		return nil, err
	}
	if cluster == nil {
		return nil, fmt.Errorf("集群不存在")
	}
	if err = controllerutil.CheckResourceAccess(ctx, c.factory, cluster.UserId, types.ResourceTypeCluster, cluster.Id); err != nil {
		return nil, err
	}
	if err = controllerutil.CheckMasterKubeconfigAccess(ctx, cluster); err != nil {
		return nil, err
	}
	return cluster, nil
}

func planToType(object *model.BackupPlan) *types.EtcdBackupPlan {
	return &types.EtcdBackupPlan{
		PixiuMeta:           types.PixiuMeta{Id: object.Id, ResourceVersion: object.ResourceVersion},
		TimeMeta:            types.TimeMeta{GmtCreate: object.GmtCreate, GmtModified: object.GmtModified},
		ClusterId:           object.SourceClusterId,
		Name:                object.Name,
		Enabled:             object.Enabled,
		ScheduleCron:        object.Schedule,
		RetentionCount:      object.RetentionCount,
		StorageDatasourceId: object.StorageDatasourceId,
		Bucket:              object.StorageBucket,
		Prefix:              object.Prefix,
		Endpoints:           splitCSV(object.Endpoints),
		Image:               object.Image,
		HasCA:               strings.TrimSpace(object.CAPem) != "",
		HasCert:             strings.TrimSpace(object.CertPem) != "",
		HasKey:              strings.TrimSpace(object.KeyPem) != "",
		LastRunAt:           object.LastRunAt,
		LastStatus:          model.BackupStatus(object.LastStatus),
		LastError:           object.LastError,
	}
}

func recordToType(object *model.Backup) *types.EtcdBackupRecord {
	return &types.EtcdBackupRecord{
		PixiuMeta:    types.PixiuMeta{Id: object.Id, ResourceVersion: object.ResourceVersion},
		TimeMeta:     types.TimeMeta{GmtCreate: object.GmtCreate, GmtModified: object.GmtModified},
		PlanId:       object.PlanId,
		ClusterId:    object.SourceClusterId,
		Name:         object.Name,
		Trigger:      object.Trigger,
		Status:       object.Status,
		ObjectKey:    recordObjectKey(object),
		SizeBytes:    object.SizeBytes,
		SHA256:       object.SHA256,
		Revision:     object.Revision,
		EtcdVersion:  object.EtcdVersion,
		Source:       object.Source,
		StartedAt:    object.StartedAt,
		FinishedAt:   object.CompletedAt,
		ErrorMessage: object.ErrorMessage,
	}
}

// finishBackupUpdates 构造备份结束时的落库字段；失败时清空 object_key，
// 保证「只有成功才有存储路径」，删除失败记录时也无需清理对象存储。
func finishBackupUpdates(result *backupJobResult, runErr error, now time.Time) (model.BackupStatus, string, map[string]interface{}) {
	status, message := model.BackupStatusCompleted, ""
	updates := map[string]interface{}{"completed_at": now}
	if runErr != nil {
		status, message = model.BackupStatusFailed, clipText(runErr.Error(), 2000)
		updates["object_key"] = ""
	} else {
		updates["size_bytes"] = result.Size
		updates["revision"] = result.Revision
	}
	updates["status"], updates["error_message"] = status, message
	return status, message, updates
}

// backupObjectKey 生成备份快照的对象存储路径：prefix/etcd-YYYYMMDD-<recordId>.db。
// recordId 全局唯一，保证同桶同前缀下多次备份不会撞名覆盖；日期只到天，路径尽量短。
func backupObjectKey(prefix string, now time.Time, recordId int64) string {
	return fmt.Sprintf("%s/etcd-%s-%d.db", prefix, now.Format("20060102"), recordId)
}

// recordObjectKey 仅成功完成的记录对外暴露存储路径，进行中/失败/新建均返回空。
func recordObjectKey(object *model.Backup) string {
	if object.Status != model.BackupStatusCompleted {
		return ""
	}
	return object.ObjectKey
}

// newBackupRecordName 生成可读的备份记录名：计划名 + 触发时间。
// 定时触发不带 name，手动触发前端传计划名；统一补上时间，避免列表里只剩一串快照文件名。
func newBackupRecordName(name, planName string, now time.Time) string {
	label := firstNonEmpty(name, planName, "etcd 备份")
	return clipText(label, 100) + " " + now.Format("2006-01-02 15:04:05")
}

func isDue(plan model.BackupPlan, now time.Time) bool {
	if strings.TrimSpace(plan.Schedule) == "" {
		return false
	}
	sched, err := cron.ParseStandard(plan.Schedule)
	if err != nil {
		return false
	}
	anchor := plan.GmtCreate
	if plan.LastRunAt != nil {
		anchor = *plan.LastRunAt
	}
	next := sched.Next(anchor)
	return !next.IsZero() && !next.After(now)
}

func (c *controller) getClusterPlan(ctx context.Context, clusterId, planId int64) (*model.BackupPlan, error) {
	if planId <= 0 {
		return nil, fmt.Errorf("请选择备份计划")
	}
	object, err := c.factory.Backup().EtcdPlan().Get(ctx, planId)
	if err != nil {
		return nil, err
	}
	if object == nil || object.SourceClusterId != clusterId {
		return nil, fmt.Errorf("备份计划不存在")
	}
	return object, nil
}
