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

package access

import (
	"github.com/gin-gonic/gin"

	"github.com/caoyingjunz/pixiu/api/server/router/apiregistry"
	"github.com/caoyingjunz/pixiu/cmd/app/options"
	"github.com/caoyingjunz/pixiu/pkg/controller"
)

type accessRouter struct {
	c controller.PixiuInterface
}

func NewRouter(o *options.Options) {
	router := &accessRouter{
		c: o.Controller,
	}
	router.initRoutes(o.HttpEngine)
}

func (a *accessRouter) initRoutes(httpEngine *gin.Engine) {
	accessGroup := &apiregistry.Group{
		Name:    "API密钥管理",
		BaseURL: "/pixiu/api-keys",
		Entries: []apiregistry.RouteEntry{
			{Method: "POST", RelativePath: "", Handler: a.createAccess, Description: "创建API密钥"},
			{Method: "GET", RelativePath: "", Handler: a.listAccesses, Description: "查看API密钥列表"},
			// 批量删除为静态路径，必须注册在 /:accessKey 参数路由之前
			{Method: "POST", RelativePath: "/batch/delete", Handler: a.batchDeleteAccesses, Description: "批量删除API密钥"},
			{Method: "POST", RelativePath: "/:accessKey/secret", Handler: a.viewAccessSecret, Description: "查看API密钥SecretKey"},
			{Method: "PUT", RelativePath: "/:accessKey", Handler: a.updateAccess, Description: "启用/禁用API密钥"},
			{Method: "DELETE", RelativePath: "/:accessKey", Handler: a.deleteAccess, Description: "删除API密钥"},
		},
	}
	accessGroup.Register(httpEngine.Group("/pixiu/api-keys"), a.c.APIResource())
}
