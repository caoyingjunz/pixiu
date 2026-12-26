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
	"encoding/json"
	"fmt"
	"strings"
)

// ChannelConfig 通知渠道投递配置，与告警渠道模型完全解耦。
// 不同渠道按需消费其中字段：
//   - 钉钉/企微/飞书：WebhookURL、Secret；
//   - Webhook：URL、Headers；
//   - 邮件：To、EmailID（0 表示使用默认 SMTP 配置）。
type ChannelConfig struct {
	WebhookURL string            `json:"webhook_url,omitempty"`
	URL        string            `json:"url,omitempty"`
	Secret     string            `json:"secret,omitempty"`
	Headers    map[string]string `json:"headers,omitempty"`
	To         []string          `json:"to,omitempty"`
	EmailID    int64             `json:"email_id,omitempty"`
}

type DingTalkNotificationExtension struct {
	Secret string `json:"secret"`
}

type WebhookNotificationExtension struct {
	Headers map[string]string `json:"headers"`
}

type FeishuNotificationExtension struct {
	Secret string `json:"secret"`
}

// EmailNotificationExtension 邮件渠道发送期附加参数。
type EmailNotificationExtension struct {
	EmailID int64 `json:"email_id"`
}

func parseDingTalkExtension(raw string) DingTalkNotificationExtension {
	ext := DingTalkNotificationExtension{}
	if raw = strings.TrimSpace(raw); raw != "" {
		_ = json.Unmarshal([]byte(raw), &ext)
	}
	return ext
}

func parseWebhookExtension(raw string) WebhookNotificationExtension {
	ext := WebhookNotificationExtension{}
	if raw = strings.TrimSpace(raw); raw != "" {
		_ = json.Unmarshal([]byte(raw), &ext)
	}
	return ext
}

func parseFeishuExtension(raw string) FeishuNotificationExtension {
	ext := FeishuNotificationExtension{}
	if raw = strings.TrimSpace(raw); raw != "" {
		_ = json.Unmarshal([]byte(raw), &ext)
	}
	return ext
}

func parseEmailExtension(raw string) EmailNotificationExtension {
	ext := EmailNotificationExtension{}
	if raw = strings.TrimSpace(raw); raw != "" {
		_ = json.Unmarshal([]byte(raw), &ext)
	}
	return ext
}

func marshalExtension(v interface{}) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(raw)
}

// ResolveTarget 根据渠道类型与投递配置生成中性消息，并校验必填参数。
func ResolveTarget(channel Channel, cfg ChannelConfig) (*Message, error) {
	msg := &Message{Channel: channel}
	switch channel {
	case ChannelDingTalk:
		receiver := strings.TrimSpace(cfg.WebhookURL)
		if receiver == "" {
			return nil, fmt.Errorf("dingtalk webhook_url is empty")
		}
		msg.Receiver = receiver
		msg.Extension = marshalExtension(DingTalkNotificationExtension{Secret: cfg.Secret})
		return msg, nil
	case ChannelWebhook:
		receiver := strings.TrimSpace(cfg.URL)
		if receiver == "" {
			return nil, fmt.Errorf("webhook url is empty")
		}
		msg.Receiver = receiver
		msg.Extension = marshalExtension(WebhookNotificationExtension{Headers: cfg.Headers})
		return msg, nil
	case ChannelWeCom:
		receiver := strings.TrimSpace(cfg.WebhookURL)
		if receiver == "" {
			return nil, fmt.Errorf("wecom webhook_url is empty")
		}
		msg.Receiver = receiver
		return msg, nil
	case ChannelFeishu:
		receiver := strings.TrimSpace(cfg.WebhookURL)
		if receiver == "" {
			return nil, fmt.Errorf("feishu webhook_url is empty")
		}
		msg.Receiver = receiver
		msg.Extension = marshalExtension(FeishuNotificationExtension{Secret: cfg.Secret})
		return msg, nil
	case ChannelEmail:
		to := normalizeEmailReceivers(cfg.To)
		if len(to) == 0 {
			return nil, fmt.Errorf("email recipients are empty")
		}
		msg.Receiver = strings.Join(to, ",")
		msg.Extension = marshalExtension(EmailNotificationExtension{EmailID: cfg.EmailID})
		return msg, nil
	default:
		return nil, fmt.Errorf("unsupported notify channel: %s", channel)
	}
}

func normalizeEmailReceivers(to []string) []string {
	out := make([]string, 0, len(to))
	for _, addr := range to {
		addr = strings.TrimSpace(addr)
		if addr != "" {
			out = append(out, addr)
		}
	}
	return out
}
