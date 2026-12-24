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

// DevopsDefaultConfigKey DevOps 全局配置的唯一键（单例记录）。
const DevopsDefaultConfigKey = "default"

func init() {
	register(&DevopsConfig{})
	register(&DevopsView{})
}

// DevopsConfig DevOps 启用配置（全局单例，记录 Tekton 安装所在集群与命名空间）。
type DevopsConfig struct {
	pixiu.Model

	ConfigKey string `gorm:"column:config_key;type:varchar(64);not null;uniqueIndex:uk_devops_config_key" json:"config_key"`
	Cluster   string `gorm:"column:cluster;type:varchar(128);not null" json:"cluster"`
	Namespace string `gorm:"column:namespace;type:varchar(128);not null" json:"namespace"`
	Enabled   bool   `gorm:"column:enabled;not null;default:false" json:"enabled"`
}

func (*DevopsConfig) TableName() string {
	return "devops_configs"
}

// DevopsView DevOps 视图（语义对齐 Jenkins View）：对流水线进行分类分组展示。
// Pipelines 保存勾选的 Pipeline 名称（JSON 数组），Pattern 保存正则匹配规则，二者取并集。
type DevopsView struct {
	pixiu.Model

	Name        string `gorm:"column:name;type:varchar(128);not null;uniqueIndex:uk_devops_views_name" json:"name"`
	Description string `gorm:"column:description;type:varchar(512);not null;default:''" json:"description"`
	ViewType    string `gorm:"column:view_type;type:varchar(64);not null;default:'list'" json:"view_type"`
	Cluster     string `gorm:"column:cluster;type:varchar(128);not null;default:''" json:"cluster"`
	Namespace   string `gorm:"column:namespace;type:varchar(128);not null;default:''" json:"namespace"`
	Pipelines   string `gorm:"column:pipelines;type:longtext" json:"pipelines"`
	Pattern     string `gorm:"column:pattern;type:varchar(512);not null;default:''" json:"pattern"`
	IsDefault   bool   `gorm:"column:is_default;not null;default:false" json:"is_default"`
}

func (*DevopsView) TableName() string {
	return "devops_views"
}
