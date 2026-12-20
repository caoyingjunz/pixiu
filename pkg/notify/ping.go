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
	"time"

	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
)

const pingSubject = "Pixiu 连通性测试"

func pingContent() string {
	return fmt.Sprintf("通知渠道连通性测试 - %s", time.Now().Format("2006-01-02 15:04:05"))
}

// PingChannel 测试渠道连通性。ctx + factory 用于邮件渠道查询 SMTP 配置；
// 其他渠道不消费这两个参数，可传 context.Background()/nil。
func PingChannel(ctx context.Context, factory db.ShareDaoFactory, channelType model.AlertNotifyChannel, config string) error {
	switch channelType {
	case model.AlertNotifyChannelDingTalk:
		cfg := parseDingTalkChannelConfig(config)
		return sendDingTalk(&Message{Channel: channelType, Receiver: strings.TrimSpace(cfg.WebhookURL),
			Extension: marshalExtension(DingTalkNotificationExtension{Secret: cfg.Secret}), Content: pingContent()})
	case model.AlertNotifyChannelWebhook:
		cfg := parseWebhookChannelConfig(config)
		return sendWebhook(&Message{Channel: channelType, Receiver: strings.TrimSpace(cfg.URL),
			Extension: marshalExtension(WebhookNotificationExtension{Headers: cfg.Headers}), Title: pingSubject, Content: pingContent()})
	case model.AlertNotifyChannelWeCom:
		cfg := parseWeComChannelConfig(config)
		return sendWeCom(&Message{Channel: channelType, Receiver: strings.TrimSpace(cfg.WebhookURL), Content: pingContent()})
	case model.AlertNotifyChannelFeishu:
		cfg := parseFeishuChannelConfig(config)
		return sendFeishu(&Message{Channel: channelType, Receiver: strings.TrimSpace(cfg.WebhookURL),
			Extension: marshalExtension(FeishuNotificationExtension{Secret: cfg.Secret}), Content: pingContent()})
	case model.AlertNotifyChannelEmail:
		cfg := parseEmailChannelConfig(config)
		to := normalizeEmailReceivers(cfg.To)
		if len(to) == 0 {
			return fmt.Errorf("邮件收件人未配置")
		}
		if factory == nil {
			return fmt.Errorf("邮件渠道连通性测试需要 dao factory")
		}
		sender := New(factory)
		return sender.Send(ctx, &Message{Channel: channelType, Receiver: strings.Join(to, ","),
			Extension: marshalExtension(EmailNotificationExtension{EmailID: cfg.EmailID}),
			Title:     pingSubject, Content: pingContent()})
	default:
		return fmt.Errorf("不支持的渠道类型: %d", channelType)
	}
}
