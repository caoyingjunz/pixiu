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

// Sender 统一发送器，供告警通知、AIOps 智能体结论、MCP 工具等复用。
// factory 仅用于邮件渠道查询 SMTP 配置；其他渠道为无状态发送。
type Sender struct {
	factory db.ShareDaoFactory
}

func New(factory db.ShareDaoFactory) *Sender {
	return &Sender{factory: factory}
}

// Send 按渠道把中性消息投递出去。
func (s *Sender) Send(ctx context.Context, msg *Message) error {
	if msg == nil {
		return fmt.Errorf("notify message is nil")
	}
	switch msg.Channel {
	case model.AlertNotifyChannelDingTalk:
		return sendDingTalk(msg)
	case model.AlertNotifyChannelWeCom:
		return sendWeCom(msg)
	case model.AlertNotifyChannelFeishu:
		return sendFeishu(msg)
	case model.AlertNotifyChannelWebhook:
		return sendWebhook(msg)
	case model.AlertNotifyChannelEmail:
		return s.sendEmail(ctx, msg)
	default:
		return fmt.Errorf("unsupported notify channel: %d", msg.Channel)
	}
}

// sendEmail 从 emails 表解析 SMTP 配置后逐收件人发送。
// Extension.EmailID > 0 时按 ID 取指定配置，否则取启用的默认配置。
func (s *Sender) sendEmail(ctx context.Context, msg *Message) error {
	if s.factory == nil {
		return fmt.Errorf("email channel requires a dao factory")
	}

	var cfg *model.Email
	var err error
	ext := parseEmailExtension(msg.Extension)
	if ext.EmailID > 0 {
		cfg, err = s.factory.Email().Get(ctx, ext.EmailID)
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
		cfg, err = s.factory.Email().GetBy(ctx,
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
