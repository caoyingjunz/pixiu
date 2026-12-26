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
	"fmt"
	"time"

	"github.com/caoyingjunz/pixiu/pkg/db"
)

const pingSubject = "Pixiu 连通性测试"

func pingContent() string {
	return fmt.Sprintf("通知渠道连通性测试 - %s", time.Now().Format("2006-01-02 15:04:05"))
}

// pingVia 通过渠道实现投递一条测试消息，避免各渠道重复拼装测试内容。
func pingVia(n Notifier, ctx context.Context, cfg ChannelConfig) error {
	msg, err := n.Resolve(cfg)
	if err != nil {
		return err
	}
	msg.Title = pingSubject
	msg.Content = pingContent()
	return n.Send(ctx, msg)
}

// PingChannel 测试渠道连通性。ctx + factory 供邮件渠道查询 SMTP 配置；
// 其他渠道不消费这两个参数，可传 context.Background()/nil。
func PingChannel(ctx context.Context, factory db.ShareDaoFactory, channel Channel, cfg ChannelConfig) error {
	return New(factory).Ping(ctx, channel, cfg)
}
