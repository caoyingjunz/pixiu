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

const kbDocumentsBaseURL = aiopsBaseURL + "/kb/documents"

type kbDocumentMeta struct {
	DocumentId int64 `uri:"documentId"`
}

func (r *router) initKBRoutes(ginEngine *gin.Engine) {
	group := &apiregistry.Group{
		Name:    "AI运维",
		BaseURL: kbDocumentsBaseURL,
		Entries: []apiregistry.RouteEntry{
			{Method: "POST", RelativePath: "", Handler: r.createKbDocument, Description: "Create knowledge base document"},
			{Method: "GET", RelativePath: "", Handler: r.listKbDocuments, Description: "List knowledge base documents"},
			{Method: "GET", RelativePath: "/:documentId", Handler: r.getKbDocument, Description: "Get knowledge base document"},
			{Method: "PUT", RelativePath: "/:documentId", Handler: r.updateKbDocument, Description: "Update knowledge base document"},
			{Method: "DELETE", RelativePath: "/:documentId", Handler: r.deleteKbDocument, Description: "Delete knowledge base document"},
		},
	}
	group.Register(ginEngine.Group(kbDocumentsBaseURL), r.c.APIResource())
}

func (r *router) createKbDocument(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		req types.CreateKbDocumentRequest
		err error
	)
	if err = httputils.ShouldBindAny(c, &req, nil, nil); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if resp.Result, err = r.c.Aiops().KB().Create(c, &req); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) updateKbDocument(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		meta kbDocumentMeta
		req  types.UpdateKbDocumentRequest
		err  error
	)
	if err = httputils.ShouldBindAny(c, &req, &meta, nil); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	req.Id = meta.DocumentId
	if resp.Result, err = r.c.Aiops().KB().Update(c, &req); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) deleteKbDocument(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		meta kbDocumentMeta
		err  error
	)
	if err = httputils.ShouldBindAny(c, nil, &meta, nil); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if err = r.c.Aiops().KB().Delete(c, meta.DocumentId); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) getKbDocument(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		meta kbDocumentMeta
		err  error
	)
	if err = httputils.ShouldBindAny(c, nil, &meta, nil); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if resp.Result, err = r.c.Aiops().KB().Get(c, meta.DocumentId); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}

func (r *router) listKbDocuments(c *gin.Context) {
	resp := httputils.NewResponse()

	var (
		listOption types.ListOptions
		err        error
	)
	if err = httputils.BindListOptionsWithUser(c, &listOption); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if resp.Result, err = r.c.Aiops().KB().List(c, listOption); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	httputils.SetSuccess(c, resp)
}
