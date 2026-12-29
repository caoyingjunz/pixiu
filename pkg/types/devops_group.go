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

// DevopsGroup 流水线分组。
type DevopsGroup struct {
	Id          int64  `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	GmtCreate   string `json:"gmt_create"`
}

// ListDevopsGroupsResult 流水线分组列表。
type ListDevopsGroupsResult struct {
	Items []DevopsGroup `json:"items"`
}

// CreateDevopsGroupRequest 新增流水线分组请求。
type CreateDevopsGroupRequest struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// UpdateDevopsGroupRequest 更新流水线分组请求。
type UpdateDevopsGroupRequest struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}
