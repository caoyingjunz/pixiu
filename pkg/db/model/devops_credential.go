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
	register(&DevopsCredential{})
}

// DevopsCredential CI/CD 凭据（平台全局配置，不区分集群/命名空间）。
// Password 以 AES-GCM 密文落库，明文仅在同步到集群 Secret 或解析 git 凭据时解密使用。
type DevopsCredential struct {
	pixiu.Model

	Name     string `gorm:"column:name;type:varchar(128);not null;uniqueIndex:uk_devops_credentials_name" json:"name"`
	Type     string `gorm:"column:type;type:varchar(32);not null;default:''" json:"type"`
	Username string `gorm:"column:username;type:varchar(128);not null;default:''" json:"username"`
	Password string `gorm:"column:password;type:longtext;not null" json:"password"`
}

func (*DevopsCredential) TableName() string {
	return "devops_credentials"
}
