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

const (
	notifyBaseURL        = "/pixiu/notifications"
	notifyChannelBaseURL = notifyBaseURL + "/channels"
)

type channelMeta struct {
	ChannelId int64 `uri:"channelId"`
}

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
			{Method: "POST", RelativePath: "/send", Handler: r.send, Description: "发送通知"},
			{Method: "POST", RelativePath: "/ping", Handler: r.ping, Description: "通知连通性测试"},
		},
	}
	group.Register(ginEngine.Group(notifyBaseURL), r.c.APIResource())

	channelGroup := &apiregistry.Group{
		Name:    "通知管理",
		BaseURL: notifyChannelBaseURL,
		Entries: []apiregistry.RouteEntry{
			{Method: "POST", RelativePath: "", Handler: r.createChannel, Description: "创建通知渠道"},
			{Method: "PUT", RelativePath: "/:channelId", Handler: r.updateChannel, Description: "更新通知渠道"},
			{Method: "DELETE", RelativePath: "/:channelId", Handler: r.deleteChannel, Description: "删除通知渠道"},
			{Method: "GET", RelativePath: "", Handler: r.listChannels, Description: "查看通知渠道列表"},
			{Method: "GET", RelativePath: "/:channelId", Handler: r.getChannel, Description: "查看通知渠道详情"},
		},
	}
	channelGroup.Register(ginEngine.Group(notifyChannelBaseURL), r.c.APIResource())
}

func (r *notifyRouter) send(c *gin.Context) {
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

func (r *notifyRouter) ping(c *gin.Context) {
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

func (r *notifyRouter) createChannel(c *gin.Context) {
	resp := httputils.NewResponse()

	var req types.CreateNotificationChannelRequest
	if err := httputils.BindCreateRequest(c, &req); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if err := r.c.Notify().Channel().Create(c, &req); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *notifyRouter) updateChannel(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		meta channelMeta
		req  types.UpdateNotificationChannelRequest
	)
	if err := httputils.ShouldBindAny(c, &req, &meta, nil); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if err := r.c.Notify().Channel().Update(c, meta.ChannelId, &req); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *notifyRouter) deleteChannel(c *gin.Context) {
	resp := httputils.NewResponse()

	var meta channelMeta
	if err := httputils.ShouldBindAny(c, nil, &meta, nil); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if err := r.c.Notify().Channel().Delete(c, meta.ChannelId); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *notifyRouter) getChannel(c *gin.Context) {
	resp := httputils.NewResponse()

	var meta channelMeta
	if err := httputils.ShouldBindAny(c, nil, &meta, nil); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	result, err := r.c.Notify().Channel().Get(c, meta.ChannelId)
	if err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	resp.Result = result
	httputils.SetSuccess(c, resp)
}

func (r *notifyRouter) listChannels(c *gin.Context) {
	resp := httputils.NewResponse()

	var listOption types.ListOptions
	if err := httputils.BindListOptionsWithUser(c, &listOption); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	result, err := r.c.Notify().Channel().List(c, listOption)
	if err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	resp.Result = result
	httputils.SetSuccess(c, resp)
}
