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
