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
	"fmt"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/caoyingjunz/pixiu/api/server/httputils"
	"github.com/caoyingjunz/pixiu/api/server/router/apiregistry"
	"github.com/caoyingjunz/pixiu/cmd/app/options"
	"github.com/caoyingjunz/pixiu/pkg/controller"
	"github.com/caoyingjunz/pixiu/pkg/types"
)

const (
	devopsBaseURL     = "/pixiu/devops"
	devopsClustersURL = devopsBaseURL + "/clusters"
	devopsGroupsURL   = devopsBaseURL + "/groups"
	devopsGitRefsURL  = devopsBaseURL + "/git-refs"
)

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
			{Method: "GET", RelativePath: "", Handler: dr.listGitRefs, Description: "获取流水线代码仓库远端分支与 Tag"},
		},
	}
	gitRefsGroup.Register(ginEngine.Group(devopsGitRefsURL), dr.c.APIResource())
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

func parseClusterID(c *gin.Context) (int64, error) {
	id, err := strconv.ParseInt(c.Param("clusterId"), 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("invalid cluster id")
	}
	return id, nil
}

func (dr *devopsRouter) deleteCluster(c *gin.Context) {
	r := httputils.NewResponse()

	id, err := parseClusterID(c)
	if err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	if err := dr.c.Devops().DeleteCluster(c, id); err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	httputils.SetSuccess(c, r)
}

func parseGroupID(c *gin.Context) (int64, error) {
	id, err := strconv.ParseInt(c.Param("groupId"), 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("invalid group id")
	}
	return id, nil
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

	id, err := parseGroupID(c)
	if err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	var req types.UpdateDevopsGroupRequest
	if err := httputils.ShouldBindAny(c, &req, nil, nil); err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	group, err := dr.c.Devops().UpdateGroup(c, id, &req)
	if err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	r.Result = group
	httputils.SetSuccess(c, r)
}

func (dr *devopsRouter) deleteGroup(c *gin.Context) {
	r := httputils.NewResponse()

	id, err := parseGroupID(c)
	if err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	if err := dr.c.Devops().DeleteGroup(c, id); err != nil {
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
