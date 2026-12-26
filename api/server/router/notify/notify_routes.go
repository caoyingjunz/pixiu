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

package notify

import (
	"github.com/gin-gonic/gin"

	"github.com/caoyingjunz/pixiu/api/server/httputils"
	"github.com/caoyingjunz/pixiu/api/server/router/apiregistry"
	"github.com/caoyingjunz/pixiu/cmd/app/options"
	"github.com/caoyingjunz/pixiu/pkg/controller"
	"github.com/caoyingjunz/pixiu/pkg/types"
)

const notifyBaseURL = "/pixiu/notifications"

type notifyRouter struct {
	c controller.PixiuInterface
}

// NewRouter initializes a new notification router.
func NewRouter(o *options.Options) {
	r := &notifyRouter{c: o.Controller}
	r.initRoutes(o.HttpEngine)
}

func (r *notifyRouter) initRoutes(ginEngine *gin.Engine) {
	group := &apiregistry.Group{
		Name:    "通知管理",
		BaseURL: notifyBaseURL,
		Entries: []apiregistry.RouteEntry{
			{Method: "POST", RelativePath: "/send", Handler: r.sendNotification, Description: "发送通知"},
			{Method: "POST", RelativePath: "/ping", Handler: r.pingChannel, Description: "测试通知渠道连通性"},
		},
	}
	group.Register(ginEngine.Group(notifyBaseURL), r.c.APIResource())
}

func (r *notifyRouter) sendNotification(c *gin.Context) {
	resp := httputils.NewResponse()

	var req types.SendNotificationRequest
	if err := httputils.BindCreateRequest(c, &req); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if err := r.c.Notify().Send(c, &req); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *notifyRouter) pingChannel(c *gin.Context) {
	resp := httputils.NewResponse()

	var req types.PingNotificationChannelRequest
	if err := httputils.BindCreateRequest(c, &req); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if err := r.c.Notify().Ping(c, &req); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}
