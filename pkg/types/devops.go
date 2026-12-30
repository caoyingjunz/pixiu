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

// DevopsCluster 执行集群：记录已登记的集群与命名空间。
type DevopsCluster struct {
	Id           int64    `json:"id"`
	Cluster      string   `json:"cluster"`
	Namespace    string   `json:"namespace"`
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	RunNodes     []string `json:"run_nodes"`
	RunNamespace string   `json:"run_namespace"`
	GmtCreate    string   `json:"gmt_create"`
}

// ListDevopsClustersResult 执行集群列表。
type ListDevopsClustersResult struct {
	Items []DevopsCluster `json:"items"`
}

// CreateDevopsClusterRequest 新增执行集群请求。
type CreateDevopsClusterRequest struct {
	Cluster      string   `json:"cluster"`
	Namespace    string   `json:"namespace"`
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	RunNodes     []string `json:"run_nodes"`
	RunNamespace string   `json:"run_namespace"`
}

// DevopsGitRefsResult 流水线代码仓库远端分支与 Tag 列表（字典序升序，单类最多 2000 条）。
type DevopsGitRefsResult struct {
	Branches  []string `json:"branches"`
	Tags      []string `json:"tags"`
	Truncated bool     `json:"truncated"`
}
