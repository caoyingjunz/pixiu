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

const inspectionTasksBaseURL = aiopsBaseURL + "/inspection-tasks"

type inspectionTaskMeta struct {
	TaskId int64 `uri:"taskId"`
}

func (r *router) initInspectionTaskRoutes(ginEngine *gin.Engine) {
	group := &apiregistry.Group{
		Name:    "AI运维",
		BaseURL: inspectionTasksBaseURL,
		Entries: []apiregistry.RouteEntry{
			{Method: "POST", RelativePath: "", Handler: r.createInspectionTask, Description: "Create aiops inspection task"},
			{Method: "GET", RelativePath: "", Handler: r.listInspectionTasks, Description: "List aiops inspection tasks"},
			{Method: "GET", RelativePath: "/:taskId", Handler: r.getInspectionTask, Description: "Get aiops inspection task"},
			{Method: "PUT", RelativePath: "/:taskId", Handler: r.updateInspectionTask, Description: "Update aiops inspection task"},
			{Method: "DELETE", RelativePath: "/:taskId", Handler: r.deleteInspectionTask, Description: "Delete aiops inspection task"},
			{Method: "POST", RelativePath: "/:taskId/run", Handler: r.runInspectionTask, Description: "Run aiops inspection task immediately"},
		},
	}
	group.Register(ginEngine.Group(inspectionTasksBaseURL), r.c.APIResource())
}

func (r *router) createInspectionTask(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		req types.CreateAiopsInspectionTaskRequest
		err error
	)
	if err = httputils.ShouldBindAny(c, &req, nil, nil); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if resp.Result, err = r.c.Aiops().InspectionTask().Create(c, &req); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) listInspectionTasks(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		listOption types.ListOptions
		err        error
	)
	if err = httputils.BindListOptionsWithUser(c, &listOption); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if resp.Result, err = r.c.Aiops().InspectionTask().List(c, listOption); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) getInspectionTask(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		meta inspectionTaskMeta
		err  error
	)
	if err = httputils.ShouldBindAny(c, nil, &meta, nil); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if resp.Result, err = r.c.Aiops().InspectionTask().Get(c, meta.TaskId); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) updateInspectionTask(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		meta inspectionTaskMeta
		req  types.UpdateAiopsInspectionTaskRequest
		err  error
	)
	if err = httputils.ShouldBindAny(c, &req, &meta, nil); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if resp.Result, err = r.c.Aiops().InspectionTask().Update(c, meta.TaskId, &req); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) deleteInspectionTask(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		meta inspectionTaskMeta
		err  error
	)
	if err = httputils.ShouldBindAny(c, nil, &meta, nil); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if err = r.c.Aiops().InspectionTask().Delete(c, meta.TaskId); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) runInspectionTask(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		meta inspectionTaskMeta
		err  error
	)
	if err = httputils.ShouldBindAny(c, nil, &meta, nil); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if err = r.c.Aiops().InspectionTask().Run(c, meta.TaskId); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}
