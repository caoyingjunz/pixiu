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

const diagnosticsBaseURL = aiopsBaseURL + "/diagnostics"

type diagnosticMeta struct {
	ReportId int64 `uri:"reportId"`
}

func (r *router) initDiagnosticRoutes(ginEngine *gin.Engine) {
	group := &apiregistry.Group{
		Name:    "AI运维",
		BaseURL: diagnosticsBaseURL,
		Entries: []apiregistry.RouteEntry{
			{Method: "POST", RelativePath: "", Handler: r.triggerDiagnostic, Description: "Trigger cluster diagnostic"},
			{Method: "GET", RelativePath: "", Handler: r.listDiagnostics, Description: "List diagnostic reports"},
			{Method: "GET", RelativePath: "/:reportId", Handler: r.getDiagnostic, Description: "Get diagnostic report detail"},
			{Method: "GET", RelativePath: "/:reportId/stream", Handler: r.streamDiagnostic, Description: "Stream diagnostic inspection progress"},
		},
	}
	group.Register(ginEngine.Group(diagnosticsBaseURL), r.c.APIResource())
}

func (r *router) triggerDiagnostic(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		req types.CreateDiagnosticRequest
		err error
	)
	if err = httputils.ShouldBindAny(c, &req, nil, nil); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	detail, err := r.c.Aiops().Diagnostic().Trigger(c, &req)
	if err != nil {
		if detail != nil {
			resp.Result = detail
		}
		httputils.SetFailed(c, resp, err)
		return
	}
	resp.Result = detail
	httputils.SetSuccess(c, resp)
}

func (r *router) listDiagnostics(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		listOption types.ListOptions
		err        error
	)
	if err = httputils.BindListOptionsWithUser(c, &listOption); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if resp.Result, err = r.c.Aiops().Diagnostic().List(c, listOption); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) getDiagnostic(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		meta diagnosticMeta
		err  error
	)
	if err = httputils.ShouldBindAny(c, nil, &meta, nil); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if resp.Result, err = r.c.Aiops().Diagnostic().Get(c, meta.ReportId); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) streamDiagnostic(c *gin.Context) {
	var (
		meta diagnosticMeta
		err  error
	)
	if err = httputils.ShouldBindAny(c, nil, &meta, nil); err != nil {
		resp := httputils.NewResponse()
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.WriteSSEHeaders(c)
	emit := httputils.SSEEmitter(c)
	if err = r.c.Aiops().Diagnostic().Stream(c, meta.ReportId, emit); err != nil {
		_ = emit(&types.AiopsStreamEvent{Type: "error", Stage: "failed", Message: err.Error()})
	}
}
