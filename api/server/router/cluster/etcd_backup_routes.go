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

package cluster

import (
	"github.com/gin-gonic/gin"

	"github.com/caoyingjunz/pixiu/api/server/httputils"
	"github.com/caoyingjunz/pixiu/api/server/router/apiregistry"
	"github.com/caoyingjunz/pixiu/pkg/types"
)

type etcdBackupMeta struct {
	ClusterId int64 `uri:"clusterId" binding:"required"`
}

type etcdBackupRecordMeta struct {
	ClusterId int64 `uri:"clusterId" binding:"required"`
	RecordId  int64 `uri:"recordId" binding:"required"`
}

type etcdBackupPlanMeta struct {
	ClusterId int64 `uri:"clusterId" binding:"required"`
	PlanId    int64 `uri:"planId" binding:"required"`
}

// initEtcdBackupRoutes 注册 ETCD 备份相关路由
func (cr *clusterRouter) initEtcdBackupRoutes(ginEngine *gin.Engine) {
	etcdBackupGroup := &apiregistry.Group{
		Name:    "ETCD备份",
		BaseURL: "/pixiu/clusters",
		Entries: []apiregistry.RouteEntry{
			// 备份计划
			{Method: "POST", RelativePath: "/:clusterId/etcd-backup/plans", Handler: cr.createEtcdBackupPlan, Description: "创建 etcd 备份计划"},
			{Method: "GET", RelativePath: "/:clusterId/etcd-backup/plans/:planId", Handler: cr.getEtcdBackupPlan, Description: "查看 etcd 备份计划"},
			{Method: "PUT", RelativePath: "/:clusterId/etcd-backup/plans/:planId", Handler: cr.updateEtcdBackupPlan, Description: "更新 etcd 备份计划"},
			{Method: "DELETE", RelativePath: "/:clusterId/etcd-backup/plans/:planId", Handler: cr.deleteEtcdBackupPlan, Description: "删除 etcd 备份计划"},
			{Method: "GET", RelativePath: "/:clusterId/etcd-backup/plans", Handler: cr.listEtcdBackupPlans, Description: "etcd 备份计划列表"},

			// 备份记录
			{Method: "GET", RelativePath: "/:clusterId/etcd-backup/backups", Handler: cr.listEtcdBackups, Description: "etcd 备份记录列表"},
			{Method: "POST", RelativePath: "/:clusterId/etcd-backup/backups", Handler: cr.createEtcdBackup, Description: "立即备份 etcd"},
			{Method: "DELETE", RelativePath: "/:clusterId/etcd-backup/backups/:recordId", Handler: cr.deleteEtcdBackup, Description: "删除 etcd 备份"},
			{Method: "GET", RelativePath: "/:clusterId/etcd-backup/backups/:recordId/download", Handler: cr.downloadEtcdBackup, Description: "下载 etcd 备份"},

			// 控制面 etcd 证书
			{Method: "GET", RelativePath: "/:clusterId/etcd-backup/certs", Handler: cr.getEtcdBackupCerts, Description: "读取控制面节点 etcd 证书"},
		},
	}
	etcdBackupGroup.Register(ginEngine.Group("/pixiu/clusters"), cr.c.APIResource())
}

// 备份计划
func (cr *clusterRouter) listEtcdBackupPlans(c *gin.Context) {
	r := httputils.NewResponse()
	var meta etcdBackupMeta
	if err := c.ShouldBindUri(&meta); err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	var err error
	if r.Result, err = cr.c.EtcdBackup().ListPlans(c, meta.ClusterId); err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	httputils.SetSuccess(c, r)
}

func (cr *clusterRouter) createEtcdBackupPlan(c *gin.Context) {
	r := httputils.NewResponse()
	var (
		meta etcdBackupMeta
		req  types.CreateEtcdBackupPlanRequest
		err  error
	)
	if err = httputils.ShouldBindAny(c, &req, &meta, nil); err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	if r.Result, err = cr.c.EtcdBackup().CreatePlan(c, meta.ClusterId, &req); err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	httputils.SetSuccess(c, r)
}

func (cr *clusterRouter) getEtcdBackupPlan(c *gin.Context) {
	r := httputils.NewResponse()
	var meta etcdBackupPlanMeta
	if err := c.ShouldBindUri(&meta); err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	var err error
	if r.Result, err = cr.c.EtcdBackup().GetPlan(c, meta.ClusterId, meta.PlanId); err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	httputils.SetSuccess(c, r)
}

func (cr *clusterRouter) updateEtcdBackupPlan(c *gin.Context) {
	r := httputils.NewResponse()
	var (
		meta etcdBackupPlanMeta
		req  types.UpdateEtcdBackupPlanRequest
		err  error
	)
	if err = httputils.ShouldBindAny(c, &req, &meta, nil); err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	if r.Result, err = cr.c.EtcdBackup().UpdatePlan(c, meta.ClusterId, meta.PlanId, &req); err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	httputils.SetSuccess(c, r)
}

func (cr *clusterRouter) deleteEtcdBackupPlan(c *gin.Context) {
	r := httputils.NewResponse()
	var meta etcdBackupPlanMeta
	if err := c.ShouldBindUri(&meta); err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	if err := cr.c.EtcdBackup().DeletePlan(c, meta.ClusterId, meta.PlanId); err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	httputils.SetSuccess(c, r)
}

// 备份记录
func (cr *clusterRouter) listEtcdBackups(c *gin.Context) {
	r := httputils.NewResponse()
	var (
		meta  etcdBackupMeta
		query struct {
			PlanId int64 `form:"plan_id" binding:"gte=0"`
		}
		err error
	)
	if err = httputils.ShouldBindAny(c, nil, &meta, &query); err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	if r.Result, err = cr.c.EtcdBackup().ListBackups(c, meta.ClusterId, query.PlanId); err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	httputils.SetSuccess(c, r)
}

func (cr *clusterRouter) createEtcdBackup(c *gin.Context) {
	r := httputils.NewResponse()
	var (
		meta etcdBackupMeta
		req  types.CreateEtcdBackupRequest
		err  error
	)
	if err = httputils.ShouldBindAny(c, &req, &meta, nil); err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	if r.Result, err = cr.c.EtcdBackup().CreateBackup(c, meta.ClusterId, &req); err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	httputils.SetSuccess(c, r)
}

func (cr *clusterRouter) deleteEtcdBackup(c *gin.Context) {
	r := httputils.NewResponse()
	var meta etcdBackupRecordMeta
	if err := c.ShouldBindUri(&meta); err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	if err := cr.c.EtcdBackup().DeleteBackup(c, meta.ClusterId, meta.RecordId); err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	httputils.SetSuccess(c, r)
}

func (cr *clusterRouter) downloadEtcdBackup(c *gin.Context) {
	r := httputils.NewResponse()
	var meta etcdBackupRecordMeta
	if err := c.ShouldBindUri(&meta); err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	var err error
	if r.Result, err = cr.c.EtcdBackup().DownloadBackup(c, meta.ClusterId, meta.RecordId); err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	httputils.SetSuccess(c, r)
}

// 控制面 etcd 证书
// getEtcdBackupCerts 从控制面节点读取 etcd 客户端证书，供创建页「自动生成」一键回填。
func (cr *clusterRouter) getEtcdBackupCerts(c *gin.Context) {
	r := httputils.NewResponse()
	var meta etcdBackupMeta
	if err := c.ShouldBindUri(&meta); err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	var err error
	if r.Result, err = cr.c.EtcdBackup().GetNodeCerts(c, meta.ClusterId); err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	httputils.SetSuccess(c, r)
}
