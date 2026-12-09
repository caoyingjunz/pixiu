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
	register(&Access{})
}

// Access 用户 API 密钥（AK/SK 管理面）。
// SecretKey 始终以 AES-GCM 密文落库，列表/详情接口不返回任何 SK 信息。
type Access struct {
	pixiu.Model

	UserId   int64  `gorm:"column:user_id;type:bigint;not null;index:idx_accesses_user_id" json:"user_id"`
	UserName string `gorm:"column:user_name;type:varchar(100)" json:"user_name"`

	AccessKey string `gorm:"column:access_key;type:varchar(255);uniqueIndex:uk_access_key" json:"access_key"`
	SecretKey string `gorm:"column:secret_key;type:text" json:"-"`
	// SecretEncrypted 标记 SecretKey 是否为密文（兼容人工导入的明文存量数据）。
	SecretEncrypted bool `gorm:"column:secret_encrypted;not null;default:false" json:"-"`

	Disabled   bool       `gorm:"column:disabled;not null;default:false" json:"disabled"`
	ExpireTime *time.Time `gorm:"column:expire_time;type:datetime" json:"expire_time"`
}

func (Access) TableName() string {
	return "accesses"
}
