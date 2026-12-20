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

package model

import (
	"time"

	"github.com/caoyingjunz/pixiu/pkg/db/model/pixiu"
)

func init() {
	register(&AiopsInspectionTask{})
}

// AiopsInspectionTask defines one scheduled daily inspection for a single
// cluster, owned by a user. The scheduler triggers it once per day at
// DailyTime (server local time, HH:MM).
type AiopsInspectionTask struct {
	pixiu.Model

	Name        string     `gorm:"column:name;type:varchar(128);not null" json:"name"`
	UserId      int64      `gorm:"column:user_id;not null;default:0;index:idx_aiops_inspection_tasks_user_id" json:"user_id"`
	UserName    string     `gorm:"column:user_name;type:varchar(100)" json:"user_name"`
	ClusterId   int64      `gorm:"column:cluster_id;not null;default:0;index:idx_aiops_inspection_tasks_cluster_id" json:"cluster_id"`
	ClusterName string     `gorm:"column:cluster_name;type:varchar(128);not null;index:idx_aiops_inspection_tasks_cluster_name" json:"cluster_name"`
	DailyTime   string     `gorm:"column:daily_time;type:varchar(5);not null;default:'02:00'" json:"daily_time"`
	Enabled     bool       `gorm:"column:enabled;not null;index:idx_aiops_inspection_tasks_enabled" json:"enabled"`
	LastRunAt   *time.Time `gorm:"column:last_run_at;type:datetime" json:"last_run_at"`
}

func (AiopsInspectionTask) TableName() string {
	return "aiops_inspection_tasks"
}
