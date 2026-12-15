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

const rcaBaseURL = aiopsBaseURL + "/rca"

type rcaMeta struct {
	ReportId int64 `uri:"reportId"`
}

func (r *router) initRcaRoutes(ginEngine *gin.Engine) {
	group := &apiregistry.Group{
		Name:    "AI运维",
		BaseURL: rcaBaseURL,
		Entries: []apiregistry.RouteEntry{
			{Method: "POST", RelativePath: "", Handler: r.runRca, Description: "Run root cause analysis"},
			{Method: "GET", RelativePath: "", Handler: r.listRca, Description: "List RCA reports"},
			{Method: "GET", RelativePath: "/:reportId", Handler: r.getRca, Description: "Get RCA report"},
		},
	}
	group.Register(ginEngine.Group(rcaBaseURL), r.c.APIResource())
}

func (r *router) runRca(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		req types.RunRcaRequest
		err error
	)
	if err = httputils.ShouldBindAny(c, &req, nil, nil); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	report, err := r.c.Aiops().Rca().Run(c, &req)
	if err != nil {
		if report != nil {
			resp.Result = report
		}
		httputils.SetFailed(c, resp, err)
		return
	}
	resp.Result = report
	httputils.SetSuccess(c, resp)
}

func (r *router) listRca(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		listOption types.ListOptions
		err        error
	)
	if err = httputils.BindListOptionsWithUser(c, &listOption); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if resp.Result, err = r.c.Aiops().Rca().List(c, listOption); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) getRca(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		meta rcaMeta
		err  error
	)
	if err = httputils.ShouldBindAny(c, nil, &meta, nil); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if resp.Result, err = r.c.Aiops().Rca().Get(c, meta.ReportId); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}
