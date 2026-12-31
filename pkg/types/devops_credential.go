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

// DevopsCredential CI/CD 凭据（列表/详情响应，绝不包含密码字段）。
type DevopsCredential struct {
	Id         int64  `json:"id"`
	Name       string `json:"name"`
	SecretName string `json:"secret_name"`
	Type       string `json:"type"`
	Username   string `json:"username"`
	GmtCreate  string `json:"gmt_create"`
}

// ListDevopsCredentialsResult CI/CD 凭据列表。
type ListDevopsCredentialsResult struct {
	Items []DevopsCredential `json:"items"`
}

// CreateDevopsCredentialRequest 新增 CI/CD 凭据请求。
type CreateDevopsCredentialRequest struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Username string `json:"username"`
	Password string `json:"password"`
}

// UpdateDevopsCredentialRequest 更新 CI/CD 凭据请求（name 不可改，Password 为空表示保持原密码不变）。
type UpdateDevopsCredentialRequest struct {
	Type     string `json:"type"`
	Username string `json:"username"`
	Password string `json:"password"`
}

// SyncDevopsCredentialRequest 同步凭据到目标集群命名空间 Secret 请求（按凭据 ID）。
type SyncDevopsCredentialRequest struct {
	Cluster       string  `json:"cluster"`
	Namespace     string  `json:"namespace"`
	CredentialIds []int64 `json:"credential_ids"`
}

// DevopsCredentialSyncResult 单条凭据同步结果（action: created/updated/unchanged）。
type DevopsCredentialSyncResult struct {
	CredentialId int64  `json:"credential_id"`
	Name         string `json:"name"`
	// Action 同步动作，仅 created/updated/unchanged。
	Action string `json:"action"`
}

// SyncDevopsCredentialsResult 同步凭据结果列表。
type SyncDevopsCredentialsResult struct {
	Items []DevopsCredentialSyncResult `json:"items"`
}
