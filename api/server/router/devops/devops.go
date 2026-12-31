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

package devops

import (
	"github.com/gin-gonic/gin"

	"github.com/caoyingjunz/pixiu/api/server/httputils"
	"github.com/caoyingjunz/pixiu/api/server/router/apiregistry"
	"github.com/caoyingjunz/pixiu/cmd/app/options"
	"github.com/caoyingjunz/pixiu/pkg/controller"
	"github.com/caoyingjunz/pixiu/pkg/types"
)

const (
	devopsBaseURL        = "/pixiu/devops"
	devopsClustersURL    = devopsBaseURL + "/clusters"
	devopsGroupsURL      = devopsBaseURL + "/groups"
	devopsGitRefsURL     = devopsBaseURL + "/git-refs"
	devopsCredentialsURL = devopsBaseURL + "/credentials"
)

type clusterMeta struct {
	ClusterId int64 `uri:"clusterId" binding:"required"`
}

type groupMeta struct {
	GroupId int64 `uri:"groupId" binding:"required"`
}

type credentialMeta struct {
	CredentialId int64 `uri:"credentialId" binding:"required"`
}

type devopsRouter struct {
	c controller.PixiuInterface
}

func NewRouter(o *options.Options) {
	dr := &devopsRouter{
		c: o.Controller,
	}
	dr.initRoutes(o.HttpEngine)
}

func (dr *devopsRouter) initRoutes(ginEngine *gin.Engine) {
	clustersGroup := &apiregistry.Group{
		Name:    "DevOps",
		BaseURL: devopsClustersURL,
		Entries: []apiregistry.RouteEntry{
			{Method: "GET", RelativePath: "", Handler: dr.listClusters, Description: "获取执行集群列表"},
			{Method: "POST", RelativePath: "", Handler: dr.createCluster, Description: "新增执行集群"},
			{Method: "DELETE", RelativePath: "/:clusterId", Handler: dr.deleteCluster, Description: "删除执行集群"},
		},
	}
	clustersGroup.Register(ginEngine.Group(devopsClustersURL), dr.c.APIResource())

	groupsGroup := &apiregistry.Group{
		Name:    "DevOps",
		BaseURL: devopsGroupsURL,
		Entries: []apiregistry.RouteEntry{
			{Method: "GET", RelativePath: "", Handler: dr.listGroups, Description: "获取分组列表"},
			{Method: "POST", RelativePath: "", Handler: dr.createGroup, Description: "新增分组"},
			{Method: "PUT", RelativePath: "/:groupId", Handler: dr.updateGroup, Description: "更新分组"},
			{Method: "DELETE", RelativePath: "/:groupId", Handler: dr.deleteGroup, Description: "删除分组"},
		},
	}
	groupsGroup.Register(ginEngine.Group(devopsGroupsURL), dr.c.APIResource())

	gitRefsGroup := &apiregistry.Group{
		Name:    "DevOps",
		BaseURL: devopsGitRefsURL,
		Entries: []apiregistry.RouteEntry{
			{Method: "GET", RelativePath: "", Handler: dr.listGitRefs, Description: "获取代码仓库远端分支和 Tag"},
		},
	}
	gitRefsGroup.Register(ginEngine.Group(devopsGitRefsURL), dr.c.APIResource())

	credentialsGroup := &apiregistry.Group{
		Name:    "DevOps",
		BaseURL: devopsCredentialsURL,
		Entries: []apiregistry.RouteEntry{
			{Method: "GET", RelativePath: "", Handler: dr.listCredentials, Description: "获取 CI/CD 凭据列表"},
			{Method: "POST", RelativePath: "", Handler: dr.createCredential, Description: "新增 CI/CD 凭据"},
			{Method: "PUT", RelativePath: "/:credentialId", Handler: dr.updateCredential, Description: "更新 CI/CD 凭据"},
			{Method: "DELETE", RelativePath: "/:credentialId", Handler: dr.deleteCredential, Description: "删除 CI/CD 凭据"},
			{Method: "POST", RelativePath: "/sync", Handler: dr.syncCredentials, Description: "同步 CI/CD 凭据到目标集群"},
		},
	}
	credentialsGroup.Register(ginEngine.Group(devopsCredentialsURL), dr.c.APIResource())
}

func (dr *devopsRouter) listClusters(c *gin.Context) {
	r := httputils.NewResponse()

	result, err := dr.c.Devops().ListClusters(c)
	if err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	r.Result = result
	httputils.SetSuccess(c, r)
}

func (dr *devopsRouter) createCluster(c *gin.Context) {
	r := httputils.NewResponse()

	var req types.CreateDevopsClusterRequest
	if err := httputils.ShouldBindAny(c, &req, nil, nil); err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	cluster, err := dr.c.Devops().CreateCluster(c, &req)
	if err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	r.Result = cluster
	httputils.SetSuccess(c, r)
}

func (dr *devopsRouter) deleteCluster(c *gin.Context) {
	r := httputils.NewResponse()

	var (
		meta clusterMeta
		err  error
	)
	if err = c.ShouldBindUri(&meta); err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	if err = dr.c.Devops().DeleteCluster(c, meta.ClusterId); err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	httputils.SetSuccess(c, r)
}

func (dr *devopsRouter) listGroups(c *gin.Context) {
	r := httputils.NewResponse()

	result, err := dr.c.Devops().ListGroups(c)
	if err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	r.Result = result
	httputils.SetSuccess(c, r)
}

func (dr *devopsRouter) createGroup(c *gin.Context) {
	r := httputils.NewResponse()

	var req types.CreateDevopsGroupRequest
	if err := httputils.ShouldBindAny(c, &req, nil, nil); err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	group, err := dr.c.Devops().CreateGroup(c, &req)
	if err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	r.Result = group
	httputils.SetSuccess(c, r)
}

func (dr *devopsRouter) updateGroup(c *gin.Context) {
	r := httputils.NewResponse()

	var (
		meta groupMeta
		req  types.UpdateDevopsGroupRequest
		err  error
	)
	if err = httputils.ShouldBindAny(c, &req, &meta, nil); err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	group, err := dr.c.Devops().UpdateGroup(c, meta.GroupId, &req)
	if err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	r.Result = group
	httputils.SetSuccess(c, r)
}

func (dr *devopsRouter) deleteGroup(c *gin.Context) {
	r := httputils.NewResponse()

	var (
		meta groupMeta
		err  error
	)
	if err = c.ShouldBindUri(&meta); err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	if err = dr.c.Devops().DeleteGroup(c, meta.GroupId); err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	httputils.SetSuccess(c, r)
}

func (dr *devopsRouter) listGitRefs(c *gin.Context) {
	r := httputils.NewResponse()

	result, err := dr.c.Devops().ListGitRefs(c, c.Query("cluster"), c.Query("namespace"), c.Query("name"))
	if err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	r.Result = result
	httputils.SetSuccess(c, r)
}

func (dr *devopsRouter) listCredentials(c *gin.Context) {
	r := httputils.NewResponse()

	result, err := dr.c.Devops().ListCredentials(c)
	if err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	r.Result = result
	httputils.SetSuccess(c, r)
}

func (dr *devopsRouter) createCredential(c *gin.Context) {
	r := httputils.NewResponse()

	var req types.CreateDevopsCredentialRequest
	if err := httputils.ShouldBindAny(c, &req, nil, nil); err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	credential, err := dr.c.Devops().CreateCredential(c, &req)
	if err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	r.Result = credential
	httputils.SetSuccess(c, r)
}

func (dr *devopsRouter) updateCredential(c *gin.Context) {
	r := httputils.NewResponse()

	var (
		meta credentialMeta
		req  types.UpdateDevopsCredentialRequest
		err  error
	)
	if err = httputils.ShouldBindAny(c, &req, &meta, nil); err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	credential, err := dr.c.Devops().UpdateCredential(c, meta.CredentialId, &req)
	if err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	r.Result = credential
	httputils.SetSuccess(c, r)
}

func (dr *devopsRouter) deleteCredential(c *gin.Context) {
	r := httputils.NewResponse()

	var (
		meta credentialMeta
		err  error
	)
	if err = c.ShouldBindUri(&meta); err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	if err = dr.c.Devops().DeleteCredential(c, meta.CredentialId); err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	httputils.SetSuccess(c, r)
}

func (dr *devopsRouter) syncCredentials(c *gin.Context) {
	r := httputils.NewResponse()

	var req types.SyncDevopsCredentialRequest
	if err := httputils.ShouldBindAny(c, &req, nil, nil); err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	result, err := dr.c.Devops().SyncCredentials(c, &req)
	if err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	r.Result = result
	httputils.SetSuccess(c, r)
}
