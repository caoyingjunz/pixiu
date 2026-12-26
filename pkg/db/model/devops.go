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
	register(&DevopsCluster{})
}

// DevopsCluster 执行集群：任何安装过 Tekton Operator 的集群都会被自动添加，
// 执行集群表非空即代表 DevOps 已启用（添加即启用）。
type DevopsCluster struct {
	pixiu.Model

	Cluster   string `gorm:"column:cluster;type:varchar(128);not null;uniqueIndex:uk_devops_clusters_cluster" json:"cluster"`
	Namespace string `gorm:"column:namespace;type:varchar(128);not null;default:''" json:"namespace"`
	// Name DevOps 内展示用自定义名称（手动添加可填，非空时全局唯一；自动添加留空）
	Name string `gorm:"column:name;type:varchar(128);not null;default:''" json:"name"`
	// Description 执行集群描述（手动添加可填，非必填）
	Description string `gorm:"column:description;type:varchar(512);not null;default:''" json:"description"`
	// RunNodes 运行节点列表（JSON 数组字符串，手动添加可填，非必填）
	RunNodes string `gorm:"column:run_nodes;type:longtext" json:"run_nodes"`
	// RunNamespace 运行空间（手动添加必填；自动添加留空）
	RunNamespace string `gorm:"column:run_namespace;type:varchar(128);not null;default:''" json:"run_namespace"`
}

func (*DevopsCluster) TableName() string {
	return "devops_clusters"
}
