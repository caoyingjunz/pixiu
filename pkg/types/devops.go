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

// DevopsConfig DevOps 启用配置（全局单例）：记录 Tekton 安装所在集群与命名空间。
type DevopsConfig struct {
	Enabled   bool   `json:"enabled"`
	Cluster   string `json:"cluster"`
	Namespace string `json:"namespace"`
}

// UpdateDevopsConfigRequest 更新 DevOps 启用配置请求。
// cluster / namespace 为空时沿用当前持久化值（用于仅切换 enabled）。
type UpdateDevopsConfigRequest struct {
	Enabled   bool   `json:"enabled"`
	Cluster   string `json:"cluster"`
	Namespace string `json:"namespace"`
}
