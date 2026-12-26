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
	"strings"

	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
)

type emailNotifier struct {
	factory db.ShareDaoFactory
}

func newEmailNotifier(factory db.ShareDaoFactory) Notifier {
	return &emailNotifier{factory: factory}
}

func (n *emailNotifier) Resolve(cfg ChannelConfig) (*Message, error) {
	to := normalizeEmailReceivers(cfg.To)
	if len(to) == 0 {
		return nil, fmt.Errorf("email recipients are empty")
	}
	return &Message{
		Channel:   ChannelEmail,
		Receiver:  strings.Join(to, ","),
		Extension: marshalExtension(EmailNotificationExtension{EmailID: cfg.EmailID}),
	}, nil
}

// Send 从 emails 表解析 SMTP 配置后逐收件人发送。
// Extension.EmailID > 0 时按 ID 取指定配置，否则取启用的默认配置。
func (n *emailNotifier) Send(ctx context.Context, msg *Message) error {
	if n.factory == nil {
		return fmt.Errorf("email channel requires a dao factory")
	}

	var cfg *model.Email
	var err error
	ext := parseEmailExtension(msg.Extension)
	if ext.EmailID > 0 {
		cfg, err = n.factory.Email().Get(ctx, ext.EmailID)
		if err != nil {
			return err
		}
		if cfg == nil {
			return fmt.Errorf("email config(%d) not found", ext.EmailID)
		}
		if !cfg.Enabled {
			return fmt.Errorf("email config(%d) is disabled", ext.EmailID)
		}
	} else {
		cfg, err = n.factory.Email().GetBy(ctx,
			db.WithEnabled(true), db.WithIsDefault(true), db.WithOrderByDesc())
		if err != nil {
			return err
		}
		if cfg == nil {
			return fmt.Errorf("default email configuration not found")
		}
	}

	toList := normalizeEmailReceivers(strings.Split(msg.Receiver, ","))
	if len(toList) == 0 {
		return fmt.Errorf("email recipient is empty")
	}
	// 消息标题即邮件主题；内容即正文。逐收件人发送，任一失败即返回错误交由上层重试。
	for _, to := range toList {
		if err = SendMail(cfg, cfg.Password, to, msg.Title, msg.Content); err != nil {
			return err
		}
	}
	return nil
}

func (n *emailNotifier) Ping(ctx context.Context, cfg ChannelConfig) error {
	if n.factory == nil {
		return fmt.Errorf("邮件渠道连通性测试需要 dao factory")
	}
	return pingVia(n, ctx, cfg)
}
