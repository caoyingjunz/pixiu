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

func (r *router) initRespondRoutes(ginEngine *gin.Engine) {
	group := &apiregistry.Group{
		Name:    "AI运维",
		BaseURL: aiopsBaseURL,
		Entries: []apiregistry.RouteEntry{
			{Method: "POST", RelativePath: "/chat/stream", Handler: r.stream, Description: "Stream aiops chat response"},
		},
	}
	group.Register(ginEngine.Group(aiopsBaseURL), r.c.APIResource())
}

func (r *router) stream(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		req types.AiopsRespondRequest
		err error
	)
	if err = httputils.ShouldBindAny(c, &req, nil, nil); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}

	httputils.WriteSSEHeaders(c)

	emit := httputils.SSEEmitter(c)
	if _, err = r.c.Aiops().Stream(c, &req, emit); err != nil {
		_ = emit(&types.AiopsStreamEvent{Type: "error", Stage: "failed", Message: err.Error()})
	}
}
