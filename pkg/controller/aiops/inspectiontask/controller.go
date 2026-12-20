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

package inspectiontask

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"k8s.io/klog/v2"

	apierrors "github.com/caoyingjunz/pixiu/api/server/errors"
	"github.com/caoyingjunz/pixiu/cmd/app/config"
	"github.com/caoyingjunz/pixiu/pkg/aiops/clusteraccess"
	diagnosticctrl "github.com/caoyingjunz/pixiu/pkg/controller/aiops/diagnostic"
	controllerutil "github.com/caoyingjunz/pixiu/pkg/controller/util"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/types"
	utilerrors "github.com/caoyingjunz/pixiu/pkg/util/errors"
)

const maxTaskNameRunes = 100

var dailyTimePattern = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)

// TaskRunner executes one inspection task asynchronously (same execution path
// as the scheduled job).
type TaskRunner func(ctx context.Context, task *model.AiopsInspectionTask) error

type Interface interface {
	Create(ctx context.Context, req *types.CreateAiopsInspectionTaskRequest) (*types.AiopsInspectionTask, error)
	Update(ctx context.Context, id int64, req *types.UpdateAiopsInspectionTaskRequest) (*types.AiopsInspectionTask, error)
	Delete(ctx context.Context, id int64) error
	Get(ctx context.Context, id int64) (*types.AiopsInspectionTask, error)
	List(ctx context.Context, listOption types.ListOptions) (interface{}, error)
	Run(ctx context.Context, id int64) error
}

type controller struct {
	cc       config.Config
	factory  db.ShareDaoFactory
	runner   TaskRunner
	mu       sync.Mutex
	inFlight map[int64]bool
}

func New(cfg config.Config, f db.ShareDaoFactory, runner TaskRunner) Interface {
	return &controller{
		cc:       cfg,
		factory:  f,
		runner:   runner,
		inFlight: make(map[int64]bool),
	}
}

func (c *controller) Create(ctx context.Context, req *types.CreateAiopsInspectionTaskRequest) (*types.AiopsInspectionTask, error) {
	user, err := controllerutil.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	if req == nil {
		return nil, apierrors.NewError(fmt.Errorf("request is required"), http.StatusBadRequest)
	}
	name, clusterName, dailyTime, err := validateTaskInput(req.Name, req.Cluster, req.DailyTime)
	if err != nil {
		return nil, err
	}
	cluster, err := c.authorizeCluster(ctx, clusterName)
	if err != nil {
		return nil, err
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	object, err := c.factory.Aiops().InspectionTask().Create(ctx, &model.AiopsInspectionTask{
		Name:        name,
		UserId:      user.Id,
		UserName:    user.Name,
		ClusterId:   cluster.Id,
		ClusterName: cluster.Name,
		DailyTime:   dailyTime,
		Enabled:     enabled,
	})
	if err != nil {
		klog.Errorf("failed to create aiops inspection task: %v", err)
		return nil, apierrors.ErrServerInternal
	}
	return modelToType(object), nil
}

func (c *controller) Update(ctx context.Context, id int64, req *types.UpdateAiopsInspectionTaskRequest) (*types.AiopsInspectionTask, error) {
	user, err := controllerutil.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	task, err := c.getManageableTask(ctx, user, id)
	if err != nil {
		return nil, err
	}
	if req == nil {
		return nil, apierrors.NewError(fmt.Errorf("request is required"), http.StatusBadRequest)
	}
	name, clusterName, dailyTime, err := validateTaskInput(req.Name, req.Cluster, req.DailyTime)
	if err != nil {
		return nil, err
	}
	cluster, err := c.authorizeCluster(ctx, clusterName)
	if err != nil {
		return nil, err
	}
	updates := map[string]interface{}{
		"name":         name,
		"cluster_id":   cluster.Id,
		"cluster_name": cluster.Name,
		"daily_time":   dailyTime,
	}
	if req.Enabled != nil {
		updates["enabled"] = *req.Enabled
	}
	if err = c.factory.Aiops().InspectionTask().UpdateWithoutVersion(ctx, task.Id, updates); err != nil {
		klog.Errorf("failed to update aiops inspection task(%d): %v", task.Id, err)
		return nil, apierrors.ErrServerInternal
	}
	updated, err := c.factory.Aiops().InspectionTask().Get(ctx, task.Id)
	if err != nil {
		klog.Errorf("failed to reload aiops inspection task(%d): %v", task.Id, err)
		return nil, apierrors.ErrServerInternal
	}
	if updated == nil {
		return nil, apierrors.NewError(fmt.Errorf("inspection task not found"), http.StatusNotFound)
	}
	result := modelToType(updated)
	c.fillLastRunStatus(ctx, result)
	return result, nil
}

func (c *controller) Delete(ctx context.Context, id int64) error {
	user, err := controllerutil.CurrentUser(ctx)
	if err != nil {
		return err
	}
	task, err := c.getManageableTask(ctx, user, id)
	if err != nil {
		return err
	}
	if err = c.factory.Aiops().InspectionTask().Delete(ctx, task.Id); err != nil {
		if utilerrors.IsRecordNotFound(err) {
			return apierrors.NewError(fmt.Errorf("inspection task not found"), http.StatusNotFound)
		}
		klog.Errorf("failed to delete aiops inspection task(%d): %v", task.Id, err)
		return apierrors.ErrServerInternal
	}
	return nil
}

func (c *controller) Get(ctx context.Context, id int64) (*types.AiopsInspectionTask, error) {
	user, err := controllerutil.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	task, err := c.getManageableTask(ctx, user, id)
	if err != nil {
		return nil, err
	}
	result := modelToType(task)
	c.fillLastRunStatus(ctx, result)
	return result, nil
}

func (c *controller) List(ctx context.Context, listOption types.ListOptions) (interface{}, error) {
	user, err := controllerutil.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	listOption.SetDefaultPageOption()

	opts := []db.Options{
		db.WithInspectionTaskClusterName(strings.TrimSpace(listOption.ClusterName)),
	}
	if listOption.Enabled != nil {
		opts = append(opts, db.WithInspectionTaskEnabled(*listOption.Enabled))
	}
	if user.Role != model.RoleRoot && user.Role != model.RoleAdmin {
		opts = append(opts, db.WithUser(user.Id))
	} else if listOption.UserId != 0 {
		opts = append(opts, db.WithUser(listOption.UserId))
	}
	total, err := c.factory.Aiops().InspectionTask().Count(ctx, opts...)
	if err != nil {
		klog.Errorf("failed to count aiops inspection tasks: %v", err)
		return nil, apierrors.ErrServerInternal
	}
	offset := (listOption.Page - 1) * listOption.Limit
	opts = append(opts, db.WithOrderByDesc(), db.WithOffset(offset), db.WithLimit(listOption.Limit))
	objects, err := c.factory.Aiops().InspectionTask().List(ctx, opts...)
	if err != nil {
		klog.Errorf("failed to list aiops inspection tasks: %v", err)
		return nil, apierrors.ErrServerInternal
	}
	items := make([]types.AiopsInspectionTask, 0, len(objects))
	for i := range objects {
		item := modelToType(&objects[i])
		c.fillLastRunStatus(ctx, item)
		items = append(items, *item)
	}
	return types.PageResult{
		PageRequest: types.PageRequest{Page: listOption.Page, Limit: listOption.Limit},
		Total:       total,
		Items:       items,
	}, nil
}

// Run immediately triggers one inspection task asynchronously using the same
// execution chain as the scheduled job. Disabled tasks are still runnable
// manually; at most one manual run per task may be in flight.
func (c *controller) Run(ctx context.Context, id int64) error {
	user, err := controllerutil.CurrentUser(ctx)
	if err != nil {
		return err
	}
	task, err := c.getManageableTask(ctx, user, id)
	if err != nil {
		return err
	}
	if c.runner == nil {
		klog.Errorf("inspection task(%d) runner is not configured", task.Id)
		return apierrors.ErrServerInternal
	}
	if !c.tryStartRun(task.Id) {
		return apierrors.NewError(fmt.Errorf("inspection task is running"), http.StatusConflict)
	}
	now := time.Now()
	if err = c.factory.Aiops().InspectionTask().UpdateLastRun(ctx, task.Id, now); err != nil {
		c.finishRun(task.Id)
		klog.Errorf("failed to mark inspection task(%d) last_run_at: %v", task.Id, err)
		return apierrors.ErrServerInternal
	}
	taskCopy := *task
	taskCopy.LastRunAt = &now
	go func(task model.AiopsInspectionTask) {
		defer c.finishRun(task.Id)
		runCtx := db.WithDBContext(context.Background())
		if runErr := c.runner(runCtx, &task); runErr != nil {
			klog.Errorf("inspection task(%d) manual run failed: %v", task.Id, runErr)
		}
	}(taskCopy)
	return nil
}

func (c *controller) tryStartRun(taskId int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.inFlight == nil {
		c.inFlight = make(map[int64]bool)
	}
	if c.inFlight[taskId] {
		return false
	}
	c.inFlight[taskId] = true
	return true
}

func (c *controller) finishRun(taskId int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.inFlight, taskId)
}

func (c *controller) getManageableTask(ctx context.Context, user *model.User, id int64) (*model.AiopsInspectionTask, error) {
	task, err := c.factory.Aiops().InspectionTask().Get(ctx, id)
	if err != nil {
		klog.Errorf("failed to get aiops inspection task(%d): %v", id, err)
		return nil, apierrors.ErrServerInternal
	}
	if task == nil || !canManageTask(user, task) {
		return nil, apierrors.NewError(fmt.Errorf("inspection task not found"), http.StatusNotFound)
	}
	return task, nil
}

func canManageTask(user *model.User, task *model.AiopsInspectionTask) bool {
	if user == nil || task == nil {
		return false
	}
	if user.Role == model.RoleRoot || user.Role == model.RoleAdmin {
		return true
	}
	return task.UserId == user.Id
}

func validateTaskInput(name, cluster, dailyTime string) (string, string, string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", "", "", apierrors.NewError(fmt.Errorf("name is required"), http.StatusBadRequest)
	}
	if utf8.RuneCountInString(name) > maxTaskNameRunes {
		return "", "", "", apierrors.NewError(fmt.Errorf("name must be at most %d characters", maxTaskNameRunes), http.StatusBadRequest)
	}
	cluster = strings.TrimSpace(cluster)
	if cluster == "" {
		return "", "", "", apierrors.NewError(fmt.Errorf("cluster is required"), http.StatusBadRequest)
	}
	dailyTime = strings.TrimSpace(dailyTime)
	if !dailyTimePattern.MatchString(dailyTime) {
		return "", "", "", apierrors.NewError(fmt.Errorf("daily_time must be in HH:MM format"), http.StatusBadRequest)
	}
	return name, cluster, dailyTime, nil
}

func (c *controller) authorizeCluster(ctx context.Context, clusterName string) (*model.Cluster, error) {
	cluster, err := clusteraccess.Authorize(ctx, c.factory, clusterName)
	if err != nil {
		if errors.Is(err, apierrors.ErrForbidden) {
			return nil, apierrors.NewError(err, http.StatusForbidden)
		}
		var apiErr apierrors.Error
		if errors.As(err, &apiErr) {
			return nil, apiErr
		}
		if strings.Contains(err.Error(), "not found") {
			return nil, apierrors.NewError(err, http.StatusNotFound)
		}
		klog.Errorf("failed to authorize cluster %q: %v", clusterName, err)
		return nil, apierrors.NewError(err, http.StatusBadRequest)
	}
	if strings.TrimSpace(cluster.KubeConfig) == "" {
		return nil, apierrors.NewError(fmt.Errorf("cluster %q kubeconfig is empty", clusterName), http.StatusBadRequest)
	}
	return cluster, nil
}

func modelToType(object *model.AiopsInspectionTask) *types.AiopsInspectionTask {
	if object == nil {
		return nil
	}
	return &types.AiopsInspectionTask{
		PixiuMeta: types.PixiuMeta{
			Id:              object.Id,
			ResourceVersion: object.ResourceVersion,
		},
		TimeMeta: types.TimeMeta{
			GmtCreate:   object.GmtCreate,
			GmtModified: object.GmtModified,
		},
		Name:        object.Name,
		UserId:      object.UserId,
		UserName:    object.UserName,
		ClusterId:   object.ClusterId,
		ClusterName: object.ClusterName,
		DailyTime:   object.DailyTime,
		Enabled:     object.Enabled,
		LastRunAt:   object.LastRunAt,
	}
}

const (
	LastRunStatusRunning   = "running"
	LastRunStatusSucceeded = "succeeded"
	LastRunStatusFailed    = "failed"
)

// summarizeLastRunStatus derives the last inspection status from the latest
// diagnostic report and its matched inspection agent run. Diagnostic failure
// takes precedence; a running/pending agent run (or report) reports running;
// failed/cancelled runs report failed; otherwise a succeeded report reports
// succeeded. An absent report means the task has never run.
func summarizeLastRunStatus(report *model.AiopsInspectionReport, run *model.AiopsAgentRun) string {
	if report == nil {
		return ""
	}
	switch report.Status {
	case model.DiagnosticStatusFailed:
		return LastRunStatusFailed
	case model.DiagnosticStatusRunning:
		return LastRunStatusRunning
	}
	if run != nil {
		switch run.Status {
		case model.RunStatusPending, model.RunStatusRunning, model.RunStatusWaitingApproval:
			return LastRunStatusRunning
		case model.RunStatusFailed, model.RunStatusCancelled:
			return LastRunStatusFailed
		}
	}
	switch report.Status {
	case model.DiagnosticStatusSucceeded:
		return LastRunStatusSucceeded
	case model.DiagnosticStatusFailed:
		return LastRunStatusFailed
	case model.DiagnosticStatusRunning:
		return LastRunStatusRunning
	}
	return ""
}

// fillLastRunStatus loads the latest diagnostic report for the task and its
// nearest inspection agent run to populate LastRunStatus. Errors are logged
// and leave the status empty so list/detail requests are never failed by it.
func (c *controller) fillLastRunStatus(ctx context.Context, result *types.AiopsInspectionTask) {
	if result == nil || result.Id <= 0 || c.factory == nil {
		return
	}
	reports, err := c.factory.Aiops().InspectionReport().List(ctx,
		db.WithAiopsReportTaskId(result.Id),
		db.WithOrderByDesc(),
		db.WithLimit(1),
	)
	if err != nil {
		klog.Warningf("failed to load latest inspection report for task(%d): %v", result.Id, err)
		return
	}
	if len(reports) == 0 {
		return
	}
	report := &reports[0]
	var run *model.AiopsAgentRun
	if strings.TrimSpace(report.TraceId) != "" {
		runs, runErr := c.factory.Aiops().AgentRun().List(ctx,
			db.WithAiopsRunTriggerRef(report.TraceId),
			db.WithAiopsAgentScenario(model.AgentScenarioInspection),
			db.WithOrderByDesc(),
			db.WithLimit(50),
		)
		if runErr != nil {
			klog.Warningf("failed to load inspection agent runs for task(%d) report(%d): %v", result.Id, report.Id, runErr)
		} else {
			run = diagnosticctrl.PickAgentRunForReport(runs, report)
		}
	}
	result.LastRunStatus = summarizeLastRunStatus(report, run)
}
