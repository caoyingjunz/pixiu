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

type accountMeta struct {
	AccountId int64 `uri:"accountId" binding:"required"`
}

const accountBaseURL = aiopsBaseURL + "/accounts"

func (r *router) initAccountRoutes(ginEngine *gin.Engine) {
	group := &apiregistry.Group{
		Name:    "AI运维",
		BaseURL: accountBaseURL,
		Entries: []apiregistry.RouteEntry{
			{Method: "POST", RelativePath: "", Handler: r.createAccount, Description: "Create aiops account"},
			{Method: "PUT", RelativePath: "/:accountId", Handler: r.updateAccount, Description: "Update aiops account"},
			{Method: "DELETE", RelativePath: "/:accountId", Handler: r.deleteAccount, Description: "Delete aiops account"},
			{Method: "GET", RelativePath: "", Handler: r.listAccounts, Description: "List aiops accounts"},
			{Method: "GET", RelativePath: "/:accountId", Handler: r.getAccount, Description: "Get aiops account"},
		},
	}
	group.Register(ginEngine.Group(accountBaseURL), r.c.APIResource())
}

func (r *router) createAccount(c *gin.Context) {
	resp := httputils.NewResponse()
	var req types.CreateAiopsAccountRequest
	if err := httputils.BindCreateRequest(c, &req); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if err := r.c.Aiops().Account().Create(c, &req); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) updateAccount(c *gin.Context) {
	resp := httputils.NewResponse()
	var meta accountMeta
	var req types.UpdateAiopsAccountRequest
	if err := httputils.ShouldBindAny(c, &req, &meta, nil); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	req.Id = meta.AccountId
	if err := r.c.Aiops().Account().Update(c, &req); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) deleteAccount(c *gin.Context) {
	resp := httputils.NewResponse()
	var meta accountMeta
	if err := httputils.ShouldBindAny(c, nil, &meta, nil); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if err := r.c.Aiops().Account().Delete(c, meta.AccountId); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) getAccount(c *gin.Context) {
	resp := httputils.NewResponse()
	var meta accountMeta
	var err error
	if err = httputils.ShouldBindAny(c, nil, &meta, nil); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if resp.Result, err = r.c.Aiops().Account().Get(c, meta.AccountId); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) listAccounts(c *gin.Context) {
	resp := httputils.NewResponse()
	var opts types.ListOptions
	var err error
	if err = httputils.BindListOptionsWithUser(c, &opts); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if resp.Result, err = r.c.Aiops().Account().List(c, opts); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}
