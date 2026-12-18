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

type providerMeta struct {
	ProviderId int64 `uri:"providerId"`
}

const providerBaseURL = aiopsBaseURL + "/providers"

func (r *router) initProviderRoutes(ginEngine *gin.Engine) {
	group := &apiregistry.Group{
		Name:    "AI运维",
		BaseURL: providerBaseURL,
		Entries: []apiregistry.RouteEntry{
			{Method: "POST", RelativePath: "", Handler: r.createProvider, Description: "Create aiops provider"},
			{Method: "PUT", RelativePath: "/:providerId", Handler: r.updateProvider, Description: "Update aiops provider"},
			{Method: "DELETE", RelativePath: "/:providerId", Handler: r.deleteProvider, Description: "Delete aiops provider"},
			{Method: "GET", RelativePath: "", Handler: r.listProviders, Description: "List aiops providers"},
			{Method: "GET", RelativePath: "/:providerId", Handler: r.getProvider, Description: "Get aiops provider"},
		},
	}
	group.Register(ginEngine.Group(providerBaseURL), r.c.APIResource())
}

func (r *router) createProvider(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		req types.CreateProviderRequest
		err error
	)
	if err = httputils.BindCreateRequest(c, &req); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if err = r.c.Aiops().Provider().Create(c, &req); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) updateProvider(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		idMeta providerMeta
		req    types.UpdateProviderRequest
		err    error
	)
	if err = httputils.ShouldBindAny(c, &req, &idMeta, nil); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	req.Id = idMeta.ProviderId
	if err = r.c.Aiops().Provider().Update(c, &req); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) deleteProvider(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		idMeta providerMeta
		err    error
	)
	if err = httputils.ShouldBindAny(c, nil, &idMeta, nil); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if err = r.c.Aiops().Provider().Delete(c, idMeta.ProviderId); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) getProvider(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		idMeta providerMeta
		err    error
	)
	if err = httputils.ShouldBindAny(c, nil, &idMeta, nil); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if resp.Result, err = r.c.Aiops().Provider().Get(c, idMeta.ProviderId); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) listProviders(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		listOption types.ListOptions
		err        error
	)
	if err = httputils.BindListOptionsWithUser(c, &listOption); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if resp.Result, err = r.c.Aiops().Provider().List(c, listOption); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}
