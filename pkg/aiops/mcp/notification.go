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

package mcp

import (
	"context"
	"fmt"
	"strings"

	"github.com/caoyingjunz/pixiu/api/server/httputils"
	"github.com/caoyingjunz/pixiu/pkg/aiops/guard"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	basenotify "github.com/caoyingjunz/pixiu/pkg/notify"
)

const (
	// maxNotificationContentRunes bounds the message body pushed to any channel.
	maxNotificationContentRunes = 4000
	// maxNotificationTitleRunes bounds the message title/subject.
	maxNotificationTitleRunes = 200
)

// registerNotificationTools 注册通知相关的 MCP 工具：
//   - list_notification_channels（只读）：列出启用的通知渠道，供用户挑选；
//   - send_notification（写）：按用户明确选定的渠道发送一条消息。
//
// 渠道 webhook/SMTP 等敏感配置从不返回给模型；模型只能传 channel_id，
// 系统侧再从渠道配置解析真实接收地址，避免 prompt injection 诱导外发。
func registerNotificationTools(reg *Registry, b *builtin) error {
	tools := []*Tool{
		{
			Name: "list_notification_channels",
			Description: "List enabled notification channels (WeCom, DingTalk, Feishu, Webhook, Email) configured in Pixiu. " +
				"Channel webhook URLs and secrets are never returned. " +
				"ALWAYS call this before send_notification. If more than one channel is returned, present the options to the user " +
				"(id, name, type) and wait for the user to explicitly pick one; NEVER choose a channel on the user's behalf.",
			InputSchema: ObjectSchema(map[string]interface{}{}, nil),
			Risk:        RiskRead,
			Source:      SourceBuiltin,
			Handler:     wrapMapHandler(b.handleListNotificationChannels),
		},
		{
			Name: "send_notification",
			Description: "Send ONE text message through the notification channel chosen by the user (channel_id). " +
				"Before calling, you MUST have called list_notification_channels; when several channels exist you must have asked " +
				"the user which one to use and received an explicit answer. Never invent a channel_id. " +
				"The message content is delivered verbatim after sensitive-data redaction; write a concise, self-contained text.",
			InputSchema: ObjectSchema(map[string]interface{}{
				"channel_id": intProp("The notification channel id the user explicitly selected (from list_notification_channels)."),
				"title":      strProp("Short message title; used as the email subject and message heading. Max 200 chars."),
				"content":    strProp("Full message body text to send. Max 4000 chars; longer text is truncated."),
			}, []string{"channel_id", "title", "content"}),
			Risk:    RiskWrite,
			Source:  SourceBuiltin,
			Handler: wrapMapHandler(b.handleSendNotification),
		},
	}
	for _, tool := range tools {
		if err := reg.Register(*tool); err != nil {
			return err
		}
	}
	return nil
}

// handleListNotificationChannels 返回启用的通知渠道（不含任何配置/密钥）。
func (b *builtin) handleListNotificationChannels(ctx context.Context, args map[string]interface{}) (string, error) {
	if _, err := httputils.GetUserFromContext(ctx); err != nil {
		return "", err
	}
	channels, err := b.factory.Alert().Channel().List(ctx, db.WithEnabled(true), db.WithOrderByDesc())
	if err != nil {
		return "", err
	}
	items := make([]map[string]interface{}, 0, len(channels))
	for i := range channels {
		ch := &channels[i]
		items = append(items, map[string]interface{}{
			"id":          ch.Id,
			"name":        ch.Name,
			"type":        notifyChannelTypeString(ch.ChannelType),
			"description": ch.Description,
		})
	}
	return marshalJSON(map[string]interface{}{
		"count": len(items),
		"items": items,
	})
}

// handleSendNotification 把消息发到用户明确选定的渠道。
// 流程：按 channel_id 取渠道 → 校验启用 → 解析接收目标 → 内容脱敏 → 统一发送层投递。
func (b *builtin) handleSendNotification(ctx context.Context, args map[string]interface{}) (string, error) {
	user, err := httputils.GetUserFromContext(ctx)
	if err != nil || user == nil {
		return "", fmt.Errorf("failed to get current user")
	}
	channelId := int64(intArg(args, "channel_id", 0))
	if channelId <= 0 {
		return "", fmt.Errorf("channel_id is required and must be a positive channel id from list_notification_channels")
	}
	title := truncateRunes(stringArg(args, "title"), maxNotificationTitleRunes)
	if title == "" {
		return "", fmt.Errorf("title is required")
	}
	content := truncateRunes(stringArg(args, "content"), maxNotificationContentRunes)
	if content == "" {
		return "", fmt.Errorf("content is required")
	}

	ch, err := b.factory.Alert().Channel().Get(ctx, channelId)
	if err != nil {
		return "", err
	}
	if ch == nil {
		return "", fmt.Errorf("notification channel(%d) not found; call list_notification_channels first", channelId)
	}
	if !ch.Enabled {
		return "", fmt.Errorf("notification channel(%d) is disabled", channelId)
	}

	receiver, extension, err := basenotify.ResolveTargetFromChannel(ch)
	if err != nil {
		return "", err
	}
	sender := basenotify.New(b.factory)
	msg := &basenotify.Message{
		Channel:   ch.ChannelType,
		Receiver:  receiver,
		Title:     title,
		Content:   guard.Redact(content),
		Extension: extension,
	}
	if err = sender.Send(ctx, msg); err != nil {
		return "", fmt.Errorf("send via channel(%d) failed: %w", channelId, err)
	}
	return marshalJSON(map[string]interface{}{
		"sent": true,
		"channel": map[string]interface{}{
			"id":   ch.Id,
			"name": ch.Name,
			"type": notifyChannelTypeString(ch.ChannelType),
		},
		"title": title,
	})
}

func notifyChannelTypeString(t model.AlertNotifyChannel) string {
	switch t {
	case model.AlertNotifyChannelEmail:
		return "email"
	case model.AlertNotifyChannelDingTalk:
		return "dingtalk"
	case model.AlertNotifyChannelWeCom:
		return "wecom"
	case model.AlertNotifyChannelWebhook:
		return "webhook"
	case model.AlertNotifyChannelFeishu:
		return "feishu"
	default:
		return strings.TrimSpace(fmt.Sprintf("%d", int(t)))
	}
}
