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

package aiops

import (
	"github.com/gin-gonic/gin"

	"github.com/caoyingjunz/pixiu/api/server/httputils"
	"github.com/caoyingjunz/pixiu/api/server/router/apiregistry"
	"github.com/caoyingjunz/pixiu/pkg/types"
)

const conversationBaseURL = aiopsBaseURL + "/conversations"

func (r *router) initConversationRoutes(ginEngine *gin.Engine) {
	group := &apiregistry.Group{
		Name:    "AI运维",
		BaseURL: conversationBaseURL,
		Entries: []apiregistry.RouteEntry{
			{Method: "DELETE", RelativePath: "/:conversationId", Handler: r.deleteConversation, Description: "Delete conversation"},
			{Method: "GET", RelativePath: "", Handler: r.listConversations, Description: "List conversations"},
			{Method: "GET", RelativePath: "/current", Handler: r.getCurrentConversation, Description: "Get current conversation"},
			{Method: "GET", RelativePath: "/:conversationId", Handler: r.getConversation, Description: "Get conversation"},
			{Method: "GET", RelativePath: "/:conversationId/executions", Handler: r.listConversationExecutions, Description: "List conversation executions"},
			{Method: "PUT", RelativePath: "/current", Handler: r.setCurrentConversation, Description: "Set current conversation"},
			{Method: "PUT", RelativePath: "/:conversationId", Handler: r.updateConversation, Description: "Update conversation title"},
		},
	}
	group.Register(ginEngine.Group(conversationBaseURL), r.c.APIResource())
}

type conversationMeta struct {
	ConversationId int64 `uri:"conversationId"`
}

type currentConversationRequest struct {
	ConversationId int64 `json:"conversation_id"`
}

func (r *router) updateConversation(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		idMeta conversationMeta
		req    types.UpdateConversationRequest
		err    error
	)
	if err = httputils.ShouldBindAny(c, &req, &idMeta, nil); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if err = r.c.Aiops().Conversation().Rename(c, idMeta.ConversationId, req.Title); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) deleteConversation(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		idMeta conversationMeta
		err    error
	)
	if err = httputils.ShouldBindAny(c, nil, &idMeta, nil); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if err = r.c.Aiops().Conversation().Delete(c, idMeta.ConversationId); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) getConversation(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		idMeta conversationMeta
		err    error
	)
	if err = httputils.ShouldBindAny(c, nil, &idMeta, nil); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if resp.Result, err = r.c.Aiops().Conversation().Get(c, idMeta.ConversationId); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) getCurrentConversation(c *gin.Context) {
	resp := httputils.NewResponse()

	var err error
	if resp.Result, err = r.c.Aiops().Conversation().GetCurrent(c); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) setCurrentConversation(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		req currentConversationRequest
		err error
	)
	if err = httputils.ShouldBindAny(c, &req, nil, nil); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if err = r.c.Aiops().Conversation().SetCurrent(c, req.ConversationId); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) listConversations(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		listOption types.ListOptions
		err        error
	)
	if err = httputils.BindListOptionsWithUser(c, &listOption); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if resp.Result, err = r.c.Aiops().Conversation().List(c, listOption); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) listConversationExecutions(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		idMeta     conversationMeta
		listOption types.ListOptions
		err        error
	)
	if err = httputils.ShouldBindAny(c, nil, &idMeta, nil); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if err = httputils.BindListOptionsWithUser(c, &listOption); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if resp.Result, err = r.c.Aiops().Conversation().ListExecutions(c, idMeta.ConversationId, listOption); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}
