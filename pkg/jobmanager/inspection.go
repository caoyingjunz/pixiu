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

package jobmanager

import (
	"context"
	"strings"
	"sync"
	"time"

	"k8s.io/klog/v2"

	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
)

// InspectionTaskRunner executes one due inspection task.
type InspectionTaskRunner func(ctx context.Context, task *model.AiopsInspectionTask) error

// InspectionTaskJob scans enabled inspection tasks every minute and dispatches
// those whose daily_time matches the current minute. Each task runs at most
// once per day (server local time) and runs asynchronously so a long-running
// task does not block later ticks.
type InspectionTaskJob struct {
	dao db.ShareDaoFactory
	run InspectionTaskRunner

	mu       sync.Mutex
	inFlight map[int64]bool
}

func NewInspectionTaskJob(dao db.ShareDaoFactory, run InspectionTaskRunner) *InspectionTaskJob {
	return &InspectionTaskJob{
		dao:      dao,
		run:      run,
		inFlight: make(map[int64]bool),
	}
}

func (j *InspectionTaskJob) Name() string {
	return "aiops-inspection-task-scheduler"
}

func (j *InspectionTaskJob) CronSpec() string {
	return "* * * * *"
}

func (j *InspectionTaskJob) LogLevel() AccessLogLevel {
	return AccessLogInfo
}

// inspectionTaskDue reports whether task should run at now. A task is due when
// it is enabled, its daily_time equals the current HH:MM, and it has not
// already run on the same local calendar day.
func inspectionTaskDue(task *model.AiopsInspectionTask, now time.Time) bool {
	if task == nil || !task.Enabled {
		return false
	}
	if strings.TrimSpace(task.DailyTime) != now.Format("15:04") {
		return false
	}
	if task.LastRunAt != nil && task.LastRunAt.In(now.Location()).Format("2006-01-02") == now.Format("2006-01-02") {
		return false
	}
	return true
}

func (j *InspectionTaskJob) tryAcquire(taskId int64) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.inFlight == nil {
		j.inFlight = make(map[int64]bool)
	}
	if j.inFlight[taskId] {
		return false
	}
	j.inFlight[taskId] = true
	return true
}

func (j *InspectionTaskJob) release(taskId int64) {
	j.mu.Lock()
	defer j.mu.Unlock()
	delete(j.inFlight, taskId)
}

func (j *InspectionTaskJob) Do(ctx *JobContext) error {
	if j == nil || j.dao == nil || j.run == nil {
		return nil
	}
	now := time.Now()
	tasks, err := j.dao.Aiops().InspectionTask().List(ctx, db.WithInspectionTaskEnabled(true))
	if err != nil {
		return err
	}
	launched := 0
	for i := range tasks {
		task := tasks[i]
		if !inspectionTaskDue(&task, now) {
			continue
		}
		if !j.tryAcquire(task.Id) {
			klog.Warningf("inspection task(%d) is still running, skip this tick", task.Id)
			continue
		}
		if err = j.dao.Aiops().InspectionTask().UpdateLastRun(ctx, task.Id, now); err != nil {
			klog.Errorf("failed to mark inspection task(%d) last_run_at: %v", task.Id, err)
			j.release(task.Id)
			continue
		}
		launched++
		go func(task model.AiopsInspectionTask) {
			defer j.release(task.Id)
			runCtx := db.WithDBContext(context.Background())
			if runErr := j.run(runCtx, &task); runErr != nil {
				klog.Errorf("inspection task(%d) run failed: %v", task.Id, runErr)
			}
		}(task)
	}
	if launched > 0 {
		ctx.WithLogFields(map[string]interface{}{"tasks_launched": launched})
	}
	return nil
}
