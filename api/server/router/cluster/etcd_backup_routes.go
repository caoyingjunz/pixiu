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

func (cr *clusterRouter) listEtcdBackupPlans(c *gin.Context) {
	r := httputils.NewResponse()
	var meta etcdBackupMeta
	err := c.ShouldBindUri(&meta)
	if err == nil {
		r.Result, err = cr.c.EtcdBackup().ListPlans(c, meta.ClusterId)
	}
	if err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	httputils.SetSuccess(c, r)
}

func (cr *clusterRouter) createEtcdBackupPlan(c *gin.Context) {
	r := httputils.NewResponse()
	var meta etcdBackupMeta
	var req types.EtcdBackupPlanRequest
	err := httputils.ShouldBindAny(c, &req, &meta, nil)
	if err == nil {
		r.Result, err = cr.c.EtcdBackup().CreatePlan(c, meta.ClusterId, &req)
	}
	if err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	httputils.SetSuccess(c, r)
}

func (cr *clusterRouter) getEtcdBackupPlan(c *gin.Context) {
	r := httputils.NewResponse()
	var meta etcdBackupPlanMeta
	err := c.ShouldBindUri(&meta)
	if err == nil {
		r.Result, err = cr.c.EtcdBackup().GetPlan(c, meta.ClusterId, meta.PlanId)
	}
	if err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	httputils.SetSuccess(c, r)
}

func (cr *clusterRouter) updateEtcdBackupPlan(c *gin.Context) {
	r := httputils.NewResponse()
	var meta etcdBackupPlanMeta
	var req types.EtcdBackupPlanRequest
	err := httputils.ShouldBindAny(c, &req, &meta, nil)
	if err == nil {
		r.Result, err = cr.c.EtcdBackup().UpdatePlan(c, meta.ClusterId, meta.PlanId, &req)
	}
	if err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	httputils.SetSuccess(c, r)
}

func (cr *clusterRouter) deleteEtcdBackupPlan(c *gin.Context) {
	r := httputils.NewResponse()
	var meta etcdBackupPlanMeta
	err := c.ShouldBindUri(&meta)
	if err == nil {
		err = cr.c.EtcdBackup().DeletePlan(c, meta.ClusterId, meta.PlanId)
	}
	if err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	httputils.SetSuccess(c, r)
}

func (cr *clusterRouter) listEtcdBackups(c *gin.Context) {
	r := httputils.NewResponse()
	var meta etcdBackupMeta
	var query struct {
		PlanId int64 `form:"plan_id" binding:"gte=0"`
	}
	err := httputils.ShouldBindAny(c, nil, &meta, &query)
	if err == nil {
		r.Result, err = cr.c.EtcdBackup().ListBackups(c, meta.ClusterId, query.PlanId)
	}
	if err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	httputils.SetSuccess(c, r)
}

func (cr *clusterRouter) createEtcdBackup(c *gin.Context) {
	r := httputils.NewResponse()
	var meta etcdBackupMeta
	var req types.CreateEtcdBackupRequest
	err := httputils.ShouldBindAny(c, &req, &meta, nil)
	if err == nil {
		r.Result, err = cr.c.EtcdBackup().CreateBackup(c, meta.ClusterId, &req)
	}
	if err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	httputils.SetSuccess(c, r)
}

func (cr *clusterRouter) deleteEtcdBackup(c *gin.Context) {
	r := httputils.NewResponse()
	var meta etcdBackupRecordMeta
	err := c.ShouldBindUri(&meta)
	if err == nil {
		err = cr.c.EtcdBackup().DeleteBackup(c, meta.ClusterId, meta.RecordId)
	}
	if err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	httputils.SetSuccess(c, r)
}

func (cr *clusterRouter) downloadEtcdBackup(c *gin.Context) {
	r := httputils.NewResponse()
	var meta etcdBackupRecordMeta
	err := c.ShouldBindUri(&meta)
	if err == nil {
		r.Result, err = cr.c.EtcdBackup().DownloadBackup(c, meta.ClusterId, meta.RecordId)
	}
	if err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	httputils.SetSuccess(c, r)
}

// getEtcdBackupCerts 从控制面节点读取 etcd 客户端证书，供创建页「自动生成」一键回填。
func (cr *clusterRouter) getEtcdBackupCerts(c *gin.Context) {
	r := httputils.NewResponse()
	var meta etcdBackupMeta
	err := c.ShouldBindUri(&meta)
	if err == nil {
		r.Result, err = cr.c.EtcdBackup().ReadNodeCerts(c, meta.ClusterId)
	}
	if err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	httputils.SetSuccess(c, r)
}
