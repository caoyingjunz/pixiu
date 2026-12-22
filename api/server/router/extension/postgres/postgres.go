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

package postgres

import (
	"context"
	"fmt"
	"io"
	"net/http"

	apierrors "github.com/caoyingjunz/pixiu/api/server/errors"
	"github.com/caoyingjunz/pixiu/api/server/httputils"
	"github.com/caoyingjunz/pixiu/api/server/router/apiregistry"
	"github.com/caoyingjunz/pixiu/api/server/router/extension/sqlbackup"
	"github.com/caoyingjunz/pixiu/api/server/router/extension/sqlimport"
	"github.com/caoyingjunz/pixiu/cmd/app/options"
	"github.com/caoyingjunz/pixiu/pkg/controller"
	"github.com/caoyingjunz/pixiu/pkg/types"
	"github.com/gin-gonic/gin"
)

type router struct{ c controller.PixiuInterface }

type meta struct {
	DatasourceId int64 `uri:"datasourceId"`
}

type opts struct {
	Database string `form:"database"`
	Schema   string `form:"schema"`
}

type sessionOpts struct {
	PID       int64 `form:"pid" binding:"required"`
	Terminate bool  `form:"terminate"`
}

type tableDetailOpts struct {
	Database string `form:"database"`
	Schema   string `form:"schema"`
	Table    string `form:"table"`
}

type userOpts struct {
	Name string `form:"name"`
}

type pingPostgresRequest struct {
	DatasourceId int64 `json:"datasource_id"`
	types.PostgresSourceConfig
}

func RegisterPostgres(o *options.Options, g *apiregistry.Group) {
	r := &router{c: o.Controller}
	g.Entries = append(g.Entries,
		apiregistry.RouteEntry{Method: "POST", RelativePath: "/postgres/ping", Handler: r.pingAdhoc, Description: "PostgreSQL 临时连通性探测"},
		apiregistry.RouteEntry{Method: "GET", RelativePath: "/postgres/:datasourceId/ping", Handler: r.ping, Description: "PostgreSQL 连接探测"},
		apiregistry.RouteEntry{Method: "GET", RelativePath: "/postgres/:datasourceId/info", Handler: r.info, Description: "PostgreSQL 实例概览"},
		apiregistry.RouteEntry{Method: "GET", RelativePath: "/postgres/:datasourceId/databases", Handler: r.databases, Description: "PostgreSQL 数据库列表"},
		apiregistry.RouteEntry{Method: "GET", RelativePath: "/postgres/:datasourceId/schemas", Handler: r.schemas, Description: "PostgreSQL Schema 列表"},
		apiregistry.RouteEntry{Method: "GET", RelativePath: "/postgres/:datasourceId/tables", Handler: r.tables, Description: "PostgreSQL 表列表"},
		apiregistry.RouteEntry{Method: "POST", RelativePath: "/postgres/:datasourceId/query", Handler: r.query, Description: "PostgreSQL SQL 控制台"},
		apiregistry.RouteEntry{Method: "POST", RelativePath: "/postgres/:datasourceId/parameter", Handler: r.setParameter, Description: "PostgreSQL 修改运行参数"},
		apiregistry.RouteEntry{Method: "POST", RelativePath: "/postgres/:datasourceId/batch", Handler: r.batchQuery, Description: "PostgreSQL SQL 批量执行"},
		apiregistry.RouteEntry{Method: "POST", RelativePath: "/postgres/:datasourceId/import", Handler: r.importSQL, Description: "PostgreSQL SQL 脚本批量导入"},
		apiregistry.RouteEntry{Method: "POST", RelativePath: "/postgres/:datasourceId/backup/file", Handler: r.backupFile, Description: "PostgreSQL SQL 文件备份"},
		apiregistry.RouteEntry{Method: "GET", RelativePath: "/postgres/:datasourceId/sessions", Handler: r.sessions, Description: "PostgreSQL 会话列表"},
		apiregistry.RouteEntry{Method: "DELETE", RelativePath: "/postgres/:datasourceId/sessions", Handler: r.cancel, Description: "PostgreSQL 取消或终止会话"},
		apiregistry.RouteEntry{Method: "GET", RelativePath: "/postgres/:datasourceId/table-detail", Handler: r.tableDetail, Description: "PostgreSQL 表详情"},
		apiregistry.RouteEntry{Method: "POST", RelativePath: "/postgres/:datasourceId/create-table", Handler: r.createTable, Description: "PostgreSQL 建表"},
		apiregistry.RouteEntry{Method: "POST", RelativePath: "/postgres/:datasourceId/alter-table", Handler: r.alterTable, Description: "PostgreSQL 编辑表"},
		apiregistry.RouteEntry{Method: "GET", RelativePath: "/postgres/:datasourceId/users", Handler: r.users, Description: "PostgreSQL 用户列表"},
		apiregistry.RouteEntry{Method: "POST", RelativePath: "/postgres/:datasourceId/users", Handler: r.createUser, Description: "PostgreSQL 创建用户"},
		apiregistry.RouteEntry{Method: "DELETE", RelativePath: "/postgres/:datasourceId/users", Handler: r.deleteUser, Description: "PostgreSQL 删除用户"},
		apiregistry.RouteEntry{Method: "POST", RelativePath: "/postgres/:datasourceId/grant", Handler: r.grantRole, Description: "PostgreSQL 用户授权"},
		apiregistry.RouteEntry{Method: "GET", RelativePath: "/postgres/:datasourceId/slow-queries", Handler: r.slowQueries, Description: "PostgreSQL 慢查询分析"})
}

func (r *router) pingAdhoc(c *gin.Context) {
	var q pingPostgresRequest
	res := httputils.NewResponse()
	if e := c.ShouldBindJSON(&q); e != nil {
		httputils.SetFailed(c, res, e)
		return
	}
	result, e := r.c.Extension().Postgres().PingAdhoc(c, q.DatasourceId, &q.PostgresSourceConfig)
	if e != nil {
		httputils.SetFailed(c, res, e)
		return
	}
	res.Result = result
	httputils.SetSuccess(c, res)
}

func (r *router) ping(c *gin.Context) {
	var m meta
	res := httputils.NewResponse()
	if e := httputils.ShouldBindAny(c, nil, &m, nil); e != nil {
		httputils.SetFailed(c, res, e)
		return
	}
	result, e := r.c.Extension().Postgres().Ping(c, m.DatasourceId)
	if e != nil {
		httputils.SetFailed(c, res, e)
		return
	}
	res.Result = result
	httputils.SetSuccess(c, res)
}

func (r *router) info(c *gin.Context) {
	var m meta
	res := httputils.NewResponse()
	if e := httputils.ShouldBindAny(c, nil, &m, nil); e != nil {
		httputils.SetFailed(c, res, e)
		return
	}
	result, e := r.c.Extension().Postgres().Info(c, m.DatasourceId)
	if e != nil {
		httputils.SetFailed(c, res, e)
		return
	}
	res.Result = result
	httputils.SetSuccess(c, res)
}

func (r *router) databases(c *gin.Context) {
	var m meta
	res := httputils.NewResponse()
	if e := httputils.ShouldBindAny(c, nil, &m, nil); e != nil {
		httputils.SetFailed(c, res, e)
		return
	}
	var e error
	if c.Query("namesOnly") == "true" {
		res.Result, e = r.c.Extension().Postgres().ListDatabaseNames(c, m.DatasourceId)
	} else {
		res.Result, e = r.c.Extension().Postgres().ListDatabases(c, m.DatasourceId)
	}
	if e != nil {
		httputils.SetFailed(c, res, e)
		return
	}
	httputils.SetSuccess(c, res)
}

func (r *router) schemas(c *gin.Context) {
	var m meta
	var o opts
	res := httputils.NewResponse()
	if e := httputils.ShouldBindAny(c, nil, &m, &o); e != nil {
		httputils.SetFailed(c, res, e)
		return
	}
	result, e := r.c.Extension().Postgres().ListSchemas(c, m.DatasourceId, o.Database)
	if e != nil {
		httputils.SetFailed(c, res, e)
		return
	}
	res.Result = result
	httputils.SetSuccess(c, res)
}

func (r *router) tables(c *gin.Context) {
	var m meta
	var o opts
	res := httputils.NewResponse()
	if e := httputils.ShouldBindAny(c, nil, &m, &o); e != nil {
		httputils.SetFailed(c, res, e)
		return
	}
	var e error
	if c.Query("namesOnly") == "true" {
		res.Result, e = r.c.Extension().Postgres().ListTableNames(c, m.DatasourceId, o.Database, o.Schema)
	} else if c.Request.URL.Query().Has("metadata") {
		var metadata types.TableMetadataOptions
		if e = c.ShouldBindQuery(&metadata); e != nil {
			httputils.SetFailed(c, res, e)
			return
		}
		res.Result, e = r.c.Extension().Postgres().ListTableMetadata(c, m.DatasourceId, o.Database, o.Schema, metadata)
	} else if c.Request.URL.Query().Has("page") {
		var page types.PostgresTablePageOptions
		if e = httputils.ShouldBindAny(c, nil, nil, &page); e != nil {
			httputils.SetFailed(c, res, e)
			return
		}
		res.Result, e = r.c.Extension().Postgres().ListTablePage(c, m.DatasourceId, o.Database, o.Schema, page)
	} else {
		res.Result, e = r.c.Extension().Postgres().ListTables(c, m.DatasourceId, o.Database, o.Schema)
	}
	if e != nil {
		httputils.SetFailed(c, res, e)
		return
	}
	httputils.SetSuccess(c, res)
}

func (r *router) query(c *gin.Context) {
	var m meta
	var q types.PostgresQueryRequest
	res := httputils.NewResponse()
	if e := httputils.ShouldBindAny(c, &q, &m, nil); e != nil {
		httputils.SetFailed(c, res, e)
		return
	}
	result, e := r.c.Extension().Postgres().ExecuteSQL(c, m.DatasourceId, &q)
	if e != nil {
		httputils.SetFailed(c, res, e)
		return
	}
	res.Result = result
	httputils.SetSuccess(c, res)
}

func (r *router) setParameter(c *gin.Context) {
	var m meta
	var q types.PostgresSetParameterRequest
	res := httputils.NewResponse()
	if e := httputils.ShouldBindAny(c, &q, &m, nil); e != nil {
		httputils.SetFailed(c, res, e)
		return
	}
	result, e := r.c.Extension().Postgres().SetParameter(c, m.DatasourceId, &q)
	if e != nil {
		httputils.SetFailed(c, res, e)
		return
	}
	res.Result = result
	httputils.SetSuccess(c, res)
}

func (r *router) sessions(c *gin.Context) {
	var m meta
	res := httputils.NewResponse()
	if e := httputils.ShouldBindAny(c, nil, &m, nil); e != nil {
		httputils.SetFailed(c, res, e)
		return
	}
	result, e := r.c.Extension().Postgres().ListSessions(c, m.DatasourceId)
	if e != nil {
		httputils.SetFailed(c, res, e)
		return
	}
	res.Result = result
	httputils.SetSuccess(c, res)
}

func (r *router) cancel(c *gin.Context) {
	var m meta
	var o sessionOpts
	res := httputils.NewResponse()
	if e := httputils.ShouldBindAny(c, nil, &m, &o); e != nil {
		httputils.SetFailed(c, res, e)
		return
	}
	if e := r.c.Extension().Postgres().CancelSession(c, m.DatasourceId, o.PID, o.Terminate); e != nil {
		httputils.SetFailed(c, res, e)
		return
	}
	httputils.SetSuccess(c, res)
}

func (r *router) batchQuery(c *gin.Context) {
	var m meta
	var q types.PostgresBatchRequest
	res := httputils.NewResponse()
	if e := httputils.ShouldBindAny(c, &q, &m, nil); e != nil {
		httputils.SetFailed(c, res, e)
		return
	}
	result, e := r.c.Extension().Postgres().ExecuteBatchSQL(c, m.DatasourceId, &q)
	if e != nil {
		httputils.SetFailed(c, res, e)
		return
	}
	res.Result = result
	httputils.SetSuccess(c, res)
}

func (r *router) importSQL(c *gin.Context) {
	var m meta
	res := httputils.NewResponse()
	if err := httputils.ShouldBindAny(c, nil, &m, nil); err != nil {
		httputils.SetFailed(c, res, err)
		return
	}
	if c.ContentType() != "application/octet-stream" {
		httputils.SetFailed(c, res, apierrors.NewError(fmt.Errorf("expected application/octet-stream SQL script"), http.StatusUnsupportedMediaType))
		return
	}

	body := c.Request.Body
	defer body.Close()
	size := c.Request.ContentLength
	if size < 0 {
		size = 0
	}
	result, err := sqlimport.Legacy(c, r.c.Extension(), types.SQLImportRequest{
		Engine: "postgres", DatasourceID: m.DatasourceId, Database: c.Query("database"), SizeBytes: size,
	}, body)
	if err != nil {
		httputils.SetFailed(c, res, err)
		return
	}
	res.Result = result
	httputils.SetSuccess(c, res)
}

func (r *router) backupFile(c *gin.Context) {
	var m meta
	var req struct {
		types.PostgresBackupRequest
		Filename string `json:"filename"`
		Direct   bool   `json:"direct"`
	}
	if err := httputils.ShouldBindAny(c, &req, &m, nil); err != nil {
		httputils.SetFailed(c, httputils.NewResponse(), err)
		return
	}
	if req.Direct {
		user, err := httputils.GetUserFromContext(c)
		if err != nil {
			httputils.SetFailed(c, httputils.NewResponse(), err)
			return
		}
		generate := func(ctx context.Context, dst io.Writer) (*types.SQLBackupSummary, error) {
			ctx = httputils.WithUserContext(ctx, user)
			return r.c.Extension().Postgres().WriteBackup(ctx, m.DatasourceId, &req.PostgresBackupRequest, dst)
		}
		sqlbackup.ServeDirect(c, req.Filename, generate)
		return
	}
	sqlbackup.Serve(c, req.Filename, func(ctx context.Context, dst io.Writer) (*types.SQLBackupSummary, error) {
		return r.c.Extension().Postgres().WriteBackup(ctx, m.DatasourceId, &req.PostgresBackupRequest, dst)
	})
}

func (r *router) tableDetail(c *gin.Context) {
	var m meta
	var o tableDetailOpts
	res := httputils.NewResponse()
	if e := httputils.ShouldBindAny(c, nil, &m, &o); e != nil {
		httputils.SetFailed(c, res, e)
		return
	}
	result, e := r.c.Extension().Postgres().GetTableDetail(c, m.DatasourceId, o.Database, o.Schema, o.Table)
	if e != nil {
		httputils.SetFailed(c, res, e)
		return
	}
	res.Result = result
	httputils.SetSuccess(c, res)
}

func (r *router) createTable(c *gin.Context) {
	var m meta
	var q types.PostgresCreateTableRequest
	res := httputils.NewResponse()
	if e := httputils.ShouldBindAny(c, &q, &m, nil); e != nil {
		httputils.SetFailed(c, res, e)
		return
	}
	if e := r.c.Extension().Postgres().CreateTable(c, m.DatasourceId, &q); e != nil {
		httputils.SetFailed(c, res, e)
		return
	}
	httputils.SetSuccess(c, res)
}

func (r *router) alterTable(c *gin.Context) {
	var m meta
	var q types.PostgresAlterTableRequest
	res := httputils.NewResponse()
	if e := httputils.ShouldBindAny(c, &q, &m, nil); e != nil {
		httputils.SetFailed(c, res, e)
		return
	}
	if e := r.c.Extension().Postgres().AlterTable(c, m.DatasourceId, &q); e != nil {
		httputils.SetFailed(c, res, e)
		return
	}
	httputils.SetSuccess(c, res)
}

func (r *router) users(c *gin.Context) {
	var m meta
	res := httputils.NewResponse()
	if e := httputils.ShouldBindAny(c, nil, &m, nil); e != nil {
		httputils.SetFailed(c, res, e)
		return
	}
	result, e := r.c.Extension().Postgres().ListUsers(c, m.DatasourceId)
	if e != nil {
		httputils.SetFailed(c, res, e)
		return
	}
	res.Result = result
	httputils.SetSuccess(c, res)
}

func (r *router) createUser(c *gin.Context) {
	var m meta
	var q types.PostgresCreateUserRequest
	res := httputils.NewResponse()
	if e := httputils.ShouldBindAny(c, &q, &m, nil); e != nil {
		httputils.SetFailed(c, res, e)
		return
	}
	if e := r.c.Extension().Postgres().CreateUser(c, m.DatasourceId, &q); e != nil {
		httputils.SetFailed(c, res, e)
		return
	}
	httputils.SetSuccess(c, res)
}

func (r *router) deleteUser(c *gin.Context) {
	var m meta
	var o userOpts
	res := httputils.NewResponse()
	if e := httputils.ShouldBindAny(c, nil, &m, &o); e != nil {
		httputils.SetFailed(c, res, e)
		return
	}
	if e := r.c.Extension().Postgres().DeleteUser(c, m.DatasourceId, o.Name); e != nil {
		httputils.SetFailed(c, res, e)
		return
	}
	httputils.SetSuccess(c, res)
}

func (r *router) grantRole(c *gin.Context) {
	var m meta
	var q types.PostgresGrantRequest
	res := httputils.NewResponse()
	if e := httputils.ShouldBindAny(c, &q, &m, nil); e != nil {
		httputils.SetFailed(c, res, e)
		return
	}
	if e := r.c.Extension().Postgres().GrantRole(c, m.DatasourceId, &q); e != nil {
		httputils.SetFailed(c, res, e)
		return
	}
	httputils.SetSuccess(c, res)
}

func (r *router) slowQueries(c *gin.Context) {
	var m meta
	var o types.PostgresSlowQueryOptions
	res := httputils.NewResponse()
	if e := httputils.ShouldBindAny(c, nil, &m, &o); e != nil {
		httputils.SetFailed(c, res, e)
		return
	}
	result, e := r.c.Extension().Postgres().ListSlowQueries(c, m.DatasourceId, o)
	if e != nil {
		httputils.SetFailed(c, res, e)
		return
	}
	res.Result = result
	httputils.SetSuccess(c, res)
}
