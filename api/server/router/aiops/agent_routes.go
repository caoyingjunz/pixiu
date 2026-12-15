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
	"encoding/json"
	"errors"
	"io"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/caoyingjunz/pixiu/api/server/httputils"
	"github.com/caoyingjunz/pixiu/api/server/router/apiregistry"
	"github.com/caoyingjunz/pixiu/pkg/types"
)

const (
	agentsBaseURL    = aiopsBaseURL + "/agents"
	runsBaseURL      = aiopsBaseURL + "/runs"
	approvalsBaseURL = aiopsBaseURL + "/approvals"
)

type agentMeta struct {
	AgentId int64 `uri:"agentId"`
}

type runMeta struct {
	RunId int64 `uri:"runId"`
}

type approvalMeta struct {
	ApprovalId int64 `uri:"approvalId"`
}

func (r *router) initAgentRoutes(ginEngine *gin.Engine) {
	agentGroup := &apiregistry.Group{
		Name:    "AI运维",
		BaseURL: agentsBaseURL,
		Entries: []apiregistry.RouteEntry{
			{Method: "POST", RelativePath: "", Handler: r.createAgent, Description: "Create aiops agent"},
			{Method: "PUT", RelativePath: "/:agentId", Handler: r.updateAgent, Description: "Update aiops agent"},
			{Method: "DELETE", RelativePath: "/:agentId", Handler: r.deleteAgent, Description: "Delete aiops agent"},
			{Method: "GET", RelativePath: "", Handler: r.listAgents, Description: "List aiops agents"},
			{Method: "GET", RelativePath: "/:agentId", Handler: r.getAgent, Description: "Get aiops agent"},
			{Method: "POST", RelativePath: "/:agentId/run", Handler: r.runAgent, Description: "Run aiops agent"},
			{Method: "GET", RelativePath: "/:agentId/runs", Handler: r.listAgentRuns, Description: "List aiops agent runs"},
		},
	}
	agentGroup.Register(ginEngine.Group(agentsBaseURL), r.c.APIResource())

	runGroup := &apiregistry.Group{
		Name:    "AI运维",
		BaseURL: runsBaseURL,
		Entries: []apiregistry.RouteEntry{
			{Method: "GET", RelativePath: "/:runId", Handler: r.getAgentRun, Description: "Get aiops agent run detail"},
			{Method: "POST", RelativePath: "/:runId/cancel", Handler: r.cancelAgentRun, Description: "Cancel aiops agent run"},
		},
	}
	runGroup.Register(ginEngine.Group(runsBaseURL), r.c.APIResource())

	approvalGroup := &apiregistry.Group{
		Name:    "AI运维",
		BaseURL: approvalsBaseURL,
		Entries: []apiregistry.RouteEntry{
			{Method: "GET", RelativePath: "", Handler: r.listApprovals, Description: "List aiops approvals"},
			{Method: "POST", RelativePath: "/:approvalId/approve", Handler: r.approveApproval, Description: "Approve aiops approval"},
			{Method: "POST", RelativePath: "/:approvalId/reject", Handler: r.rejectApproval, Description: "Reject aiops approval"},
		},
	}
	approvalGroup.Register(ginEngine.Group(approvalsBaseURL), r.c.APIResource())
}

func (r *router) createAgent(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		req types.CreateAiopsAgentRequest
		err error
	)
	if err = httputils.ShouldBindAny(c, &req, nil, nil); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if err = r.c.Aiops().Agent().Create(c, &req); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) updateAgent(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		meta agentMeta
		req  types.UpdateAiopsAgentRequest
		err  error
	)
	if err = httputils.ShouldBindAny(c, &req, &meta, nil); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	req.Id = meta.AgentId
	if err = r.c.Aiops().Agent().Update(c, &req); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) deleteAgent(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		meta agentMeta
		err  error
	)
	if err = httputils.ShouldBindAny(c, nil, &meta, nil); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if err = r.c.Aiops().Agent().Delete(c, meta.AgentId); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) getAgent(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		meta agentMeta
		err  error
	)
	if err = httputils.ShouldBindAny(c, nil, &meta, nil); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if resp.Result, err = r.c.Aiops().Agent().Get(c, meta.AgentId); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) listAgents(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		listOption types.ListOptions
		err        error
	)
	if err = httputils.BindListOptionsWithUser(c, &listOption); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if resp.Result, err = r.c.Aiops().Agent().List(c, listOption); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) runAgent(c *gin.Context) {
	var (
		meta agentMeta
		req  types.RunAiopsAgentRequest
		err  error
	)
	if err = httputils.ShouldBindAny(c, &req, &meta, nil); err != nil {
		resp := httputils.NewResponse()
		httputils.SetFailed(c, resp, err)
		return
	}

	if wantsEventStream(c) {
		writeSSEHeaders(c)
		emit := sseEmitter(c)
		if _, err = r.c.Aiops().Agent().Run(c, meta.AgentId, &req, emit); err != nil {
			_ = emit(&types.AiopsStreamEvent{Type: "error", Stage: "failed", Message: err.Error()})
		}
		return
	}

	resp := httputils.NewResponse()
	result, err := r.c.Aiops().Agent().Run(c, meta.AgentId, &req, nil)
	if err != nil {
		if result != nil {
			resp.Result = result
		}
		httputils.SetFailed(c, resp, err)
		return
	}
	resp.Result = result
	httputils.SetSuccess(c, resp)
}

func (r *router) listAgentRuns(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		meta       agentMeta
		listOption types.ListOptions
		err        error
	)
	if err = httputils.ShouldBindAny(c, nil, &meta, &listOption); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	user, err := httputils.GetUserFromContext(c)
	if err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	listOption.SetUserOption(user)
	if resp.Result, err = r.c.Aiops().Agent().ListRuns(c, meta.AgentId, listOption); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) getAgentRun(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		meta runMeta
		err  error
	)
	if err = httputils.ShouldBindAny(c, nil, &meta, nil); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if resp.Result, err = r.c.Aiops().Agent().GetRun(c, meta.RunId); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) cancelAgentRun(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		meta runMeta
		err  error
	)
	if err = httputils.ShouldBindAny(c, nil, &meta, nil); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if err = r.c.Aiops().Agent().CancelRun(c, meta.RunId); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) listApprovals(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		listOption types.ListOptions
		err        error
	)
	if err = httputils.BindListOptionsWithUser(c, &listOption); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if resp.Result, err = r.c.Aiops().Approval().List(c, listOption); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) approveApproval(c *gin.Context) {
	r.decideApproval(c, true)
}

func (r *router) rejectApproval(c *gin.Context) {
	r.decideApproval(c, false)
}

func (r *router) decideApproval(c *gin.Context, approve bool) {
	resp := httputils.NewResponse()

	var (
		meta approvalMeta
		req  types.AiopsApprovalDecisionRequest
		err  error
	)
	if err = httputils.ShouldBindAny(c, &req, &meta, nil); err != nil && !errors.Is(err, io.EOF) {
		httputils.SetFailed(c, resp, err)
		return
	}
	if approve {
		resp.Result, err = r.c.Aiops().Approval().Approve(c, meta.ApprovalId, &req)
	} else {
		resp.Result, err = r.c.Aiops().Approval().Reject(c, meta.ApprovalId, &req)
	}
	if err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func wantsEventStream(c *gin.Context) bool {
	accept := strings.ToLower(c.GetHeader("Accept"))
	if strings.Contains(accept, "text/event-stream") {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(c.Query("stream"))) {
	case "true", "1", "yes":
		return true
	}
	return false
}

func writeSSEHeaders(c *gin.Context) {
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")
}

func sseEmitter(c *gin.Context) func(*types.AiopsStreamEvent) error {
	return func(event *types.AiopsStreamEvent) error {
		if event == nil {
			return nil
		}
		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}
		if _, err = c.Writer.WriteString("data: " + string(payload) + "\n\n"); err != nil {
			return err
		}
		c.Writer.Flush()
		return nil
	}
}
