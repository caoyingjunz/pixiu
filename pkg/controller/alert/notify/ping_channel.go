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

package notify

import (
	"context"

	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	basenotify "github.com/caoyingjunz/pixiu/pkg/notify"
)

// PingChannel 渠道连通性测试，委托统一发送层实现。
// factory 供邮件渠道查询 SMTP 配置；其他渠道忽略。
func PingChannel(ctx context.Context, factory db.ShareDaoFactory, channelType model.AlertNotifyChannel, config string) error {
	return basenotify.PingChannel(ctx, factory, channelType, config)
}
