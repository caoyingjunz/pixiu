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

package types

import "time"

type AiopsInspectionTask struct {
	PixiuMeta `json:",inline"`
	TimeMeta  `json:",inline"`

	Name          string     `json:"name"`
	UserId        int64      `json:"user_id"`
	UserName      string     `json:"user_name"`
	ClusterId     int64      `json:"cluster_id"`
	ClusterName   string     `json:"cluster_name"`
	DailyTime     string     `json:"daily_time"`
	Enabled       bool       `json:"enabled"`
	LastRunAt     *time.Time `json:"last_run_at"`
	LastRunStatus string     `json:"last_run_status"`
}

type CreateAiopsInspectionTaskRequest struct {
	Name      string `json:"name" binding:"required"`
	Cluster   string `json:"cluster" binding:"required"`
	DailyTime string `json:"daily_time" binding:"required"`
	Enabled   *bool  `json:"enabled,omitempty"`
}

type UpdateAiopsInspectionTaskRequest struct {
	Name      string `json:"name" binding:"required"`
	Cluster   string `json:"cluster" binding:"required"`
	DailyTime string `json:"daily_time" binding:"required"`
	Enabled   *bool  `json:"enabled,omitempty"`
}
