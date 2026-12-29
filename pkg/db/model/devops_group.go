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

import "github.com/caoyingjunz/pixiu/pkg/db/model/pixiu"

func init() {
	register(&DevopsPipelineGroup{})
}

// DevopsPipelineGroup 流水线分组（全局元数据，不区分集群/命名空间）。
// 流水线本体由前端直连 Tekton 管理，分组名由前端写入 Pipeline annotation。
type DevopsPipelineGroup struct {
	pixiu.Model

	Name        string `gorm:"column:name;type:varchar(128);not null;uniqueIndex:uk_devops_groups_name" json:"name"`
	Description string `gorm:"column:description;type:varchar(512);not null;default:''" json:"description"`
}

func (*DevopsPipelineGroup) TableName() string {
	return "devops_groups"
}
