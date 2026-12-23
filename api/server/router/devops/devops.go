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

const devopsBaseURL = "/pixiu/devops"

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
