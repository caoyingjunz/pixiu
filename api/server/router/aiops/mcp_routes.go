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

const (
	mcpServersBaseURL = aiopsBaseURL + "/mcp-servers"
	mcpBaseURL        = "/pixiu/mcp"
)

type mcpServerMeta struct {
	ServerId int64 `uri:"serverId"`
}

func persistDisabled() *bool {
	disabled := false
	return &disabled
}

func (r *router) initMCPRoutes(ginEngine *gin.Engine) {
	serverGroup := &apiregistry.Group{
		Name:    "AI运维",
		BaseURL: mcpServersBaseURL,
		Entries: []apiregistry.RouteEntry{
			{Method: "POST", RelativePath: "", Handler: r.createMCPServer, Description: "Create external MCP server"},
			{Method: "PUT", RelativePath: "/:serverId", Handler: r.updateMCPServer, Description: "Update external MCP server"},
			{Method: "DELETE", RelativePath: "/:serverId", Handler: r.deleteMCPServer, Description: "Delete external MCP server"},
			{Method: "GET", RelativePath: "", Handler: r.listMCPServers, Description: "List external MCP servers"},
			{Method: "GET", RelativePath: "/:serverId", Handler: r.getMCPServer, Description: "Get external MCP server"},
			{Method: "POST", RelativePath: "/:serverId/sync", Handler: r.syncMCPServer, Description: "Sync external MCP server tools"},
			{Method: "GET", RelativePath: "/:serverId/tools", Handler: r.listMCPServerTools, Description: "List external MCP server tools"},
		},
	}
	serverGroup.Register(ginEngine.Group(mcpServersBaseURL), r.c.APIResource())

	protocolGroup := &apiregistry.Group{
		Name:    "AI运维",
		BaseURL: mcpBaseURL,
		Entries: []apiregistry.RouteEntry{
			{Method: "GET", RelativePath: "", Handler: r.mcpStreamable, Description: "MCP StreamableHTTP endpoint", Persist: persistDisabled()},
			{Method: "POST", RelativePath: "", Handler: r.mcpStreamable, Description: "MCP StreamableHTTP endpoint", Persist: persistDisabled()},
			{Method: "DELETE", RelativePath: "", Handler: r.mcpStreamable, Description: "MCP StreamableHTTP endpoint", Persist: persistDisabled()},
			{Method: "GET", RelativePath: "/sse", Handler: r.mcpSSE, Description: "MCP SSE endpoint", Persist: persistDisabled()},
			{Method: "POST", RelativePath: "/sse", Handler: r.mcpMessage, Description: "MCP SSE message endpoint", Persist: persistDisabled()},
			{Method: "POST", RelativePath: "/message", Handler: r.mcpMessage, Description: "MCP SSE message endpoint", Persist: persistDisabled()},
			{Method: "GET", RelativePath: "/tools", Handler: r.listMCPTools, Description: "List available MCP tools"},
		},
	}
	protocolGroup.Register(ginEngine.Group(mcpBaseURL), r.c.APIResource())
}

func (r *router) createMCPServer(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		req types.CreateMCPServerRequest
		err error
	)
	if err = httputils.BindCreateRequest(c, &req); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if err = r.c.Aiops().MCPServer().Create(c, &req); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) updateMCPServer(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		idMeta mcpServerMeta
		req    types.UpdateMCPServerRequest
		err    error
	)
	if err = httputils.ShouldBindAny(c, &req, &idMeta, nil); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	req.Id = idMeta.ServerId
	if err = r.c.Aiops().MCPServer().Update(c, &req); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) deleteMCPServer(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		idMeta mcpServerMeta
		err    error
	)
	if err = httputils.ShouldBindAny(c, nil, &idMeta, nil); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if err = r.c.Aiops().MCPServer().Delete(c, idMeta.ServerId); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) getMCPServer(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		idMeta mcpServerMeta
		err    error
	)
	if err = httputils.ShouldBindAny(c, nil, &idMeta, nil); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if resp.Result, err = r.c.Aiops().MCPServer().Get(c, idMeta.ServerId); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) listMCPServers(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		listOption types.ListOptions
		err        error
	)
	if err = httputils.BindListOptionsWithUser(c, &listOption); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if resp.Result, err = r.c.Aiops().MCPServer().List(c, listOption); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) syncMCPServer(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		idMeta mcpServerMeta
		err    error
	)
	if err = httputils.ShouldBindAny(c, nil, &idMeta, nil); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if resp.Result, err = r.c.Aiops().MCPServer().Sync(c, idMeta.ServerId); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) listMCPServerTools(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		idMeta mcpServerMeta
		err    error
	)
	if err = httputils.ShouldBindAny(c, nil, &idMeta, nil); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if resp.Result, err = r.c.Aiops().MCPServer().ListTools(c, idMeta.ServerId); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) mcpStreamable(c *gin.Context) {
	r.c.Aiops().MCP().StreamableHandler()(c)
}

func (r *router) mcpSSE(c *gin.Context) {
	r.c.Aiops().MCP().SSEHandler()(c)
}

func (r *router) mcpMessage(c *gin.Context) {
	r.c.Aiops().MCP().MessageHandler()(c)
}

func (r *router) listMCPTools(c *gin.Context) {
	resp := httputils.NewResponse()

	descriptors, err := r.c.Aiops().MCP().ToolDescriptors(c)
	if err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	resp.Result = descriptors
	httputils.SetSuccess(c, resp)
}
