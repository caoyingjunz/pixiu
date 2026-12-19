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

	"github.com/caoyingjunz/pixiu/pkg/db/model"
)

type DingTalkChannelConfig struct {
	WebhookURL string `json:"webhook_url"`
	Secret     string `json:"secret"`
}

type WebhookChannelConfig struct {
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers"`
}

type WeComChannelConfig struct {
	WebhookURL string `json:"webhook_url"`
}

type FeishuChannelConfig struct {
	WebhookURL string `json:"webhook_url"`
	Secret     string `json:"secret"`
}

// EmailChannelConfig 邮件渠道配置。
// To 为收件人列表；EmailID 指向 emails 表中的 SMTP 配置，0 表示使用默认配置。
type EmailChannelConfig struct {
	To      []string `json:"to"`
	EmailID int64    `json:"email_id"`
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

func parseDingTalkChannelConfig(raw string) DingTalkChannelConfig {
	cfg := DingTalkChannelConfig{}
	if raw = strings.TrimSpace(raw); raw != "" {
		_ = json.Unmarshal([]byte(raw), &cfg)
	}
	return cfg
}

func parseWebhookChannelConfig(raw string) WebhookChannelConfig {
	cfg := WebhookChannelConfig{}
	if raw = strings.TrimSpace(raw); raw != "" {
		_ = json.Unmarshal([]byte(raw), &cfg)
	}
	return cfg
}

func parseWeComChannelConfig(raw string) WeComChannelConfig {
	cfg := WeComChannelConfig{}
	if raw = strings.TrimSpace(raw); raw != "" {
		_ = json.Unmarshal([]byte(raw), &cfg)
	}
	return cfg
}

func parseFeishuChannelConfig(raw string) FeishuChannelConfig {
	cfg := FeishuChannelConfig{}
	if raw = strings.TrimSpace(raw); raw != "" {
		_ = json.Unmarshal([]byte(raw), &cfg)
	}
	return cfg
}

func parseEmailChannelConfig(raw string) EmailChannelConfig {
	cfg := EmailChannelConfig{}
	if raw = strings.TrimSpace(raw); raw != "" {
		_ = json.Unmarshal([]byte(raw), &cfg)
	}
	return cfg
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

// ResolveTargetFromChannel 把通用渠道配置解析为中性消息的 Receiver + Extension。
// 告警编排层与 MCP/AIOps 均可复用，避免各自重复解析渠道配置。
func ResolveTargetFromChannel(channel *model.AlertChannel) (receiver, extension string, err error) {
	if channel == nil {
		return "", "", fmt.Errorf("notify channel is nil")
	}
	if !channel.Enabled {
		return "", "", fmt.Errorf("notify channel(%d) is disabled", channel.Id)
	}

	switch channel.ChannelType {
	case model.AlertNotifyChannelDingTalk:
		cfg := parseDingTalkChannelConfig(channel.Config)
		receiver = strings.TrimSpace(cfg.WebhookURL)
		if receiver == "" {
			return "", "", fmt.Errorf("dingtalk webhook_url is not configured in channel(%d)", channel.Id)
		}
		extension = marshalExtension(DingTalkNotificationExtension{Secret: cfg.Secret})
		return receiver, extension, nil
	case model.AlertNotifyChannelWebhook:
		cfg := parseWebhookChannelConfig(channel.Config)
		receiver = strings.TrimSpace(cfg.URL)
		if receiver == "" {
			return "", "", fmt.Errorf("webhook url is not configured in channel(%d)", channel.Id)
		}
		extension = marshalExtension(WebhookNotificationExtension{Headers: cfg.Headers})
		return receiver, extension, nil
	case model.AlertNotifyChannelWeCom:
		cfg := parseWeComChannelConfig(channel.Config)
		receiver = strings.TrimSpace(cfg.WebhookURL)
		if receiver == "" {
			return "", "", fmt.Errorf("wecom webhook_url is not configured in channel(%d)", channel.Id)
		}
		return receiver, "", nil
	case model.AlertNotifyChannelFeishu:
		cfg := parseFeishuChannelConfig(channel.Config)
		receiver = strings.TrimSpace(cfg.WebhookURL)
		if receiver == "" {
			return "", "", fmt.Errorf("feishu webhook_url is not configured in channel(%d)", channel.Id)
		}
		extension = marshalExtension(FeishuNotificationExtension{Secret: cfg.Secret})
		return receiver, extension, nil
	case model.AlertNotifyChannelEmail:
		cfg := parseEmailChannelConfig(channel.Config)
		to := normalizeEmailReceivers(cfg.To)
		if len(to) == 0 {
			return "", "", fmt.Errorf("email recipients are not configured in channel(%d)", channel.Id)
		}
		receiver = strings.Join(to, ",")
		extension = marshalExtension(EmailNotificationExtension{EmailID: cfg.EmailID})
		return receiver, extension, nil
	default:
		return "", "", fmt.Errorf("channel type %d is not supported in channel(%d)", channel.ChannelType, channel.Id)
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
