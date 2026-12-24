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
	devopsBaseURL  = "/pixiu/devops"
	devopsViewsURL = devopsBaseURL + "/views"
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
	persist := true
	group := &apiregistry.Group{
		Name:    "DevOps",
		BaseURL: devopsBaseURL,
		Entries: []apiregistry.RouteEntry{
			{Method: "GET", RelativePath: "/config", Handler: dr.getConfig, Description: "获取 DevOps 启用配置", Persist: &persist},
			{Method: "PUT", RelativePath: "/config", Handler: dr.updateConfig, Description: "更新 DevOps 启用配置", Persist: &persist},
		},
	}
	group.Register(ginEngine.Group(devopsBaseURL), dr.c.APIResource())

	viewsGroup := &apiregistry.Group{
		Name:    "DevOps",
		BaseURL: devopsViewsURL,
		Entries: []apiregistry.RouteEntry{
			{Method: "POST", RelativePath: "", Handler: dr.createView, Description: "创建 DevOps 视图"},
			{Method: "PUT", RelativePath: "/:viewId", Handler: dr.updateView, Description: "更新 DevOps 视图"},
			{Method: "DELETE", RelativePath: "/:viewId", Handler: dr.deleteView, Description: "删除 DevOps 视图"},
			{Method: "GET", RelativePath: "", Handler: dr.listViews, Description: "获取 DevOps 视图列表"},
			{Method: "GET", RelativePath: "/:viewId", Handler: dr.getView, Description: "获取 DevOps 视图详情"},
		},
	}
	viewsGroup.Register(ginEngine.Group(devopsViewsURL), dr.c.APIResource())
}

func (dr *devopsRouter) getConfig(c *gin.Context) {
	r := httputils.NewResponse()

	cfg, err := dr.c.Devops().GetConfig(c)
	if err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	r.Result = cfg
	httputils.SetSuccess(c, r)
}

func (dr *devopsRouter) updateConfig(c *gin.Context) {
	r := httputils.NewResponse()

	var req types.UpdateDevopsConfigRequest
	if err := httputils.ShouldBindAny(c, &req, nil, nil); err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	cfg, err := dr.c.Devops().UpdateConfig(c, &req)
	if err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	r.Result = cfg
	httputils.SetSuccess(c, r)
}

func parseViewID(c *gin.Context) (int64, error) {
	id, err := strconv.ParseInt(c.Param("viewId"), 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("invalid view id")
	}
	return id, nil
}

func (dr *devopsRouter) createView(c *gin.Context) {
	r := httputils.NewResponse()

	var req types.CreateDevopsViewRequest
	if err := httputils.ShouldBindAny(c, &req, nil, nil); err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	view, err := dr.c.Devops().CreateView(c, &req)
	if err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	r.Result = view
	httputils.SetSuccess(c, r)
}

func (dr *devopsRouter) updateView(c *gin.Context) {
	r := httputils.NewResponse()

	id, err := parseViewID(c)
	if err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	var req types.UpdateDevopsViewRequest
	if err := httputils.ShouldBindAny(c, &req, nil, nil); err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	view, err := dr.c.Devops().UpdateView(c, id, &req)
	if err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	r.Result = view
	httputils.SetSuccess(c, r)
}

func (dr *devopsRouter) deleteView(c *gin.Context) {
	r := httputils.NewResponse()

	id, err := parseViewID(c)
	if err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	if err := dr.c.Devops().DeleteView(c, id); err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	httputils.SetSuccess(c, r)
}

func (dr *devopsRouter) getView(c *gin.Context) {
	r := httputils.NewResponse()

	id, err := parseViewID(c)
	if err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	view, err := dr.c.Devops().GetView(c, id)
	if err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	r.Result = view
	httputils.SetSuccess(c, r)
}

func (dr *devopsRouter) listViews(c *gin.Context) {
	r := httputils.NewResponse()

	var opts types.ListOptions
	if err := httputils.ShouldBindAny(c, nil, nil, &opts); err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	result, err := dr.c.Devops().ListViews(c, opts)
	if err != nil {
		httputils.SetFailed(c, r, err)
		return
	}
	r.Result = result
	httputils.SetSuccess(c, r)
}
