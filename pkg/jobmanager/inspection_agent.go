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
	"time"
)

const (
	defaultInspectionSchedule = "0 2 * * *"
	inspectionAgentPrompt     = "执行一次 Kubernetes 集群每日巡检：检查集群与节点状态、异常 Pod、工作负载副本异常、资源压力与容量风险、近期 Warning 事件、证书与存储异常，并输出结构化巡检报告。"
)

// InspectionAgentFunc runs the builtin inspection agent for a given trigger.
type InspectionAgentFunc func(ctx context.Context, input, triggerRef string) error

// InspectionAgentJob schedules the builtin AIOps inspection agent via cron.
type InspectionAgentJob struct {
	schedule string
	run      InspectionAgentFunc
}

func NewInspectionAgentJob(schedule string, run InspectionAgentFunc) *InspectionAgentJob {
	if schedule == "" {
		schedule = defaultInspectionSchedule
	}
	return &InspectionAgentJob{schedule: schedule, run: run}
}

func (j *InspectionAgentJob) Name() string {
	return "aiops-inspection-agent"
}

func (j *InspectionAgentJob) CronSpec() string {
	return j.schedule
}

func (j *InspectionAgentJob) LogLevel() AccessLogLevel {
	return AccessLogInfo
}

func (j *InspectionAgentJob) Do(ctx *JobContext) error {
	if j.run == nil {
		return nil
	}
	now := time.Now()
	triggerRef := "inspection:" + now.Format("2006-01-02")
	return j.run(ctx.Context, inspectionAgentPrompt, triggerRef)
}
