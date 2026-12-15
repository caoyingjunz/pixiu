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

const quotasBaseURL = aiopsBaseURL + "/quotas"

func (r *router) initQuotaRoutes(ginEngine *gin.Engine) {
	quotaGroup := &apiregistry.Group{
		Name:    "AI运维",
		BaseURL: quotasBaseURL,
		Entries: []apiregistry.RouteEntry{
			{Method: "GET", RelativePath: "", Handler: r.listQuotas, Description: "List aiops quotas"},
			{Method: "PUT", RelativePath: "", Handler: r.upsertQuota, Description: "Create or update aiops quota"},
		},
	}
	quotaGroup.Register(ginEngine.Group(quotasBaseURL), r.c.APIResource())
}

func (r *router) listQuotas(c *gin.Context) {
	resp := httputils.NewResponse()

	var err error
	if resp.Result, err = r.c.Aiops().Quota().List(c, c.Query("subject_type")); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) upsertQuota(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		req types.UpsertAiopsQuotaRequest
		err error
	)
	if err = httputils.ShouldBindAny(c, &req, nil, nil); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if resp.Result, err = r.c.Aiops().Quota().Upsert(c, &req); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}
