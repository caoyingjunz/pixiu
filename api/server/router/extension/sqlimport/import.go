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

package sqlimport

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"k8s.io/klog/v2"

	apierrors "github.com/caoyingjunz/pixiu/api/server/errors"
	"github.com/caoyingjunz/pixiu/api/server/httputils"
	"github.com/caoyingjunz/pixiu/api/server/router/apiregistry"
	"github.com/caoyingjunz/pixiu/cmd/app/options"
	"github.com/caoyingjunz/pixiu/pkg/audit"
	extensioncontroller "github.com/caoyingjunz/pixiu/pkg/controller/extension"
	importcontroller "github.com/caoyingjunz/pixiu/pkg/controller/extension/sqlimport"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/types"
)

type router struct {
	options *options.Options
	manager *importcontroller.Manager
}

func Register(o *options.Options, group *apiregistry.Group) {
	r := &router{options: o, manager: o.Controller.Extension().SQLImports()}
	group.Entries = append(group.Entries,
		apiregistry.RouteEntry{Method: "GET", RelativePath: "/sql-imports/config", Handler: r.config, Description: "SQL 导入配置"},
		apiregistry.RouteEntry{Method: "POST", RelativePath: "/sql-imports", Handler: r.create, Description: "创建 SQL 导入任务"},
		apiregistry.RouteEntry{Method: "GET", RelativePath: "/sql-imports", Handler: r.latest, Description: "查询最近 SQL 导入任务"},
		apiregistry.RouteEntry{Method: "PUT", RelativePath: "/sql-imports/:id/content", Handler: r.upload, Description: "上传 SQL 脚本"},
		apiregistry.RouteEntry{Method: "GET", RelativePath: "/sql-imports/:id", Handler: r.get, Description: "SQL 导入任务状态"},
		apiregistry.RouteEntry{Method: "GET", RelativePath: "/sql-imports/:id/events", Handler: r.events, Description: "SQL 导入进度"},
		apiregistry.RouteEntry{Method: "DELETE", RelativePath: "/sql-imports/:id", Handler: r.cancel, Description: "取消 SQL 导入任务"},
	)
}

func user(c *gin.Context) (*model.User, error) {
	u, err := httputils.GetUserFromContext(c)
	if err != nil {
		return nil, err
	}
	if u.Role != model.RoleRoot && u.Role != model.RoleAdmin {
		return nil, apierrors.ErrForbidden
	}
	copy := *u
	copy.Password = ""
	return &copy, nil
}

func respond(c *gin.Context, value any, err error) {
	response := httputils.NewResponse()
	if err != nil {
		httputils.SetFailed(c, response, err)
		return
	}
	response.Result = value
	httputils.SetSuccess(c, response)
}

func runner(ctx context.Context, ext extensioncontroller.Interface, request types.SQLImportRequest) (importcontroller.Runner, error) {
	if request.Engine == "mysql" {
		err := ext.Mysql().CheckSQLImport(ctx, request.DatasourceID, request.Database)
		return func(ctx context.Context, script *importcontroller.Script, progress importcontroller.ProgressFunc) (*types.SQLImportResult, error) {
			return ext.Mysql().RunSQLImport(ctx, request.DatasourceID, request.Database, script, progress)
		}, err
	}
	if request.Engine == "postgres" {
		err := ext.Postgres().CheckSQLImport(ctx, request.DatasourceID, request.Database)
		return func(ctx context.Context, script *importcontroller.Script, progress importcontroller.ProgressFunc) (*types.SQLImportResult, error) {
			return ext.Postgres().RunSQLImport(ctx, request.DatasourceID, request.Database, script, progress)
		}, err
	}
	return nil, apierrors.NewError(fmt.Errorf("unsupported SQL import engine"), http.StatusBadRequest)
}

func (r *router) config(c *gin.Context) {
	if _, err := user(c); err != nil {
		respond(c, nil, err)
		return
	}
	o := r.manager.Options()
	respond(c, gin.H{"maxFileBytes": o.MaxFileBytes, "maxStatementBytes": o.MaxStatementBytes}, nil)
}

func (r *router) create(c *gin.Context) {
	u, err := user(c)
	if err != nil {
		respond(c, nil, err)
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	var request types.SQLImportRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		respond(c, nil, err)
		return
	}
	run, err := runner(c, r.options.Controller.Extension(), request)
	if err != nil {
		respond(c, nil, err)
		return
	}
	ip := c.ClientIP()
	t, err := r.manager.Create(u, request, run, func(ctx context.Context, task types.SQLImportTask) {
		status, code := model.AuditOpFail, http.StatusBadRequest
		if task.State == "succeeded" {
			status, code = model.AuditOpSuccess, http.StatusOK
		}
		record := &model.Audit{
			RequestId: task.ID, Ip: ip, Action: "POST", Operator: u.Name, OperatorId: u.Id,
			Path: "/pixiu/extension/sql-imports/" + task.ID, Status: status, ResponseCode: code,
			ResourceId: task.DatasourceID, ResourceName: task.Database, Operation: "IMPORT",
			ResourceKind: task.Engine, Detail: fmt.Sprintf("SQL import %s: %d/%d statements; %s", task.State, task.Executed, task.Total, task.Error),
		}
		if task.FinishedAt != nil {
			record.Duration = task.FinishedAt.Sub(task.CreatedAt).Milliseconds()
		}
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if err := audit.Write(ctx, r.options.Factory, record); err != nil {
			klog.ErrorS(err, "Could not write SQL import audit", "task", task.ID)
		}
	})
	if err == nil {
		httputils.ApplySQLAudit(c, false, request.Database, "IMPORT SQL TASK "+t.ID)
	}
	respond(c, t, err)
}

func (r *router) latest(c *gin.Context) {
	u, err := user(c)
	if err != nil {
		respond(c, nil, err)
		return
	}
	id, err := strconv.ParseInt(c.Query("datasourceId"), 10, 64)
	if err != nil || id < 1 {
		respond(c, nil, fmt.Errorf("invalid datasourceId"))
		return
	}
	t, err := r.manager.Latest(u, c.Query("engine"), id, c.Query("database"))
	respond(c, t, err)
}

func (r *router) get(c *gin.Context) {
	u, err := user(c)
	if err != nil {
		respond(c, nil, err)
		return
	}
	t, err := r.manager.Get(u, c.Param("id"))
	respond(c, t, err)
}

func (r *router) cancel(c *gin.Context) {
	u, err := user(c)
	if err != nil {
		respond(c, nil, err)
		return
	}
	t, err := r.manager.Cancel(u, c.Param("id"))
	if err == nil {
		httputils.ApplySQLAudit(c, false, t.Database, "CANCEL SQL IMPORT "+t.ID)
	}
	respond(c, t, err)
}

type idleReader struct {
	io.ReadCloser
	response *http.ResponseController
	idle     time.Duration
	once     sync.Once
	err      error
}

func (r *idleReader) Close() error {
	r.once.Do(func() {
		_ = r.response.SetReadDeadline(time.Now())
		r.err = r.ReadCloser.Close()
	})
	return r.err
}

func (r *idleReader) Read(p []byte) (int, error) {
	_ = r.response.SetReadDeadline(time.Now().Add(r.idle))
	return r.ReadCloser.Read(p)
}

func (r *router) upload(c *gin.Context) {
	u, err := user(c)
	if err != nil {
		respond(c, nil, err)
		return
	}
	if c.ContentType() != "application/octet-stream" {
		respond(c, nil, apierrors.NewError(fmt.Errorf("expected application/octet-stream"), http.StatusUnsupportedMediaType))
		return
	}
	body := &idleReader{ReadCloser: c.Request.Body, response: http.NewResponseController(c.Writer),
		idle: time.Duration(r.manager.Options().UploadIdleSeconds) * time.Second}
	defer func() {
		_ = body.Close()
		_ = body.response.SetReadDeadline(time.Time{})
	}()
	stop := context.AfterFunc(c.Request.Context(), func() { _ = body.Close() })
	defer stop()
	t, err := r.manager.Upload(u, c.Param("id"), body)
	if err == nil {
		httputils.ApplySQLAudit(c, false, t.Database, "UPLOAD SQL IMPORT "+t.ID)
	}
	respond(c, t, err)
}

func (r *router) events(c *gin.Context) {
	u, err := user(c)
	if err != nil {
		respond(c, nil, err)
		return
	}
	t, err := r.manager.Get(u, c.Param("id"))
	if err != nil {
		respond(c, nil, err)
		return
	}
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-store")
	c.Header("X-Accel-Buffering", "no")
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	lastSent := time.Time{}
	lastHeartbeat := time.Time{}
	for {
		if t.UpdatedAt != lastSent {
			data, err := json.Marshal(t)
			if err != nil {
				return
			}
			if _, err := fmt.Fprintf(c.Writer, "data: %s\n\n", data); err != nil {
				return
			}
			c.Writer.Flush()
			lastSent = t.UpdatedAt
			lastHeartbeat = time.Now()
		} else if lastHeartbeat.IsZero() || time.Since(lastHeartbeat) >= 15*time.Second {
			if _, err := io.WriteString(c.Writer, ": heartbeat\n\n"); err != nil {
				return
			}
			c.Writer.Flush()
			lastHeartbeat = time.Now()
		}
		if importcontroller.Terminal(t.State) {
			return
		}
		select {
		case <-c.Request.Context().Done():
			return
		case <-ticker.C:
			t, err = r.manager.Get(u, c.Param("id"))
			if err != nil {
				return
			}
		}
	}
}

// Legacy keeps existing synchronous API clients working through the same task manager.
func Legacy(c *gin.Context, ext extensioncontroller.Interface, request types.SQLImportRequest, body io.ReadCloser) (any, error) {
	u, err := user(c)
	if err != nil {
		return nil, err
	}
	if request.SizeBytes < 0 {
		return nil, fmt.Errorf("SQL content length must not be negative")
	}
	run, err := runner(c, ext, request)
	if err != nil {
		return nil, err
	}
	manager := ext.SQLImports()
	t, err := manager.Create(u, request, run, nil)
	if err != nil {
		return nil, err
	}
	httputils.ApplySQLAudit(c, false, request.Database, "IMPORT SQL "+t.ID)
	body = &idleReader{ReadCloser: body, response: http.NewResponseController(c.Writer),
		idle: time.Duration(manager.Options().UploadIdleSeconds) * time.Second}
	defer func() {
		_ = body.Close()
		_ = http.NewResponseController(c.Writer).SetReadDeadline(time.Time{})
	}()
	stop := context.AfterFunc(c.Request.Context(), func() { _ = body.Close() })
	defer stop()
	t, err = manager.Upload(u, t.ID, body)
	if err != nil {
		return nil, err
	}
	_ = http.NewResponseController(c.Writer).SetReadDeadline(time.Time{})
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for !importcontroller.Terminal(t.State) {
		select {
		case <-c.Request.Context().Done():
			_, _ = manager.Cancel(u, t.ID)
			return nil, c.Request.Context().Err()
		case <-ticker.C:
			t, err = manager.Get(u, t.ID)
			if err != nil {
				return nil, err
			}
		}
	}
	if t.Result == nil {
		return nil, fmt.Errorf("%s", t.Error)
	}
	if request.Engine != "mysql" {
		return t.Result, nil
	}
	batch := &types.MySQLExecuteBatchResult{Total: t.Result.Total, Executed: t.Result.Executed,
		StoppedAt: t.Result.StoppedAt, ItemsOmitted: t.Result.ItemsOmitted, Items: make([]types.MySQLExecuteBatchItem, 0, len(t.Result.Items))}
	for _, st := range t.Result.Items {
		item := types.MySQLExecuteBatchItem{Index: st.Index, StartLine: st.StartLine, Ok: st.Ok, Error: st.Error}
		if st.Result != nil {
			item.Result = &types.MySQLQueryResult{Affected: st.Result.AffectedRows, Duration: st.Result.DurationMs, Statement: st.Result.Statement}
		}
		batch.Items = append(batch.Items, item)
	}
	return batch, nil
}
