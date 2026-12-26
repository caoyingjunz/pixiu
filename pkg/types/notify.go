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

package types

// NotificationChannelConfig 通知渠道投递配置，与告警渠道模型无关。
// 不同渠道按需消费其中字段：
//   - 钉钉/企微/飞书：webhook_url、secret；
//   - Webhook：url、headers；
//   - 邮件：to、email_id（0 表示使用默认 SMTP 配置）。
type NotificationChannelConfig struct {
	WebhookURL string            `json:"webhook_url,omitempty"`
	URL        string            `json:"url,omitempty"`
	Secret     string            `json:"secret,omitempty"`
	Headers    map[string]string `json:"headers,omitempty"`
	To         []string          `json:"to,omitempty"`
	EmailID    int64             `json:"email_id,omitempty"`
}

// NotificationChannelType 通知渠道类型，取值与渠道配置表一致。
type NotificationChannelType int

const (
	NotificationChannelEmail    NotificationChannelType = 1
	NotificationChannelDingTalk NotificationChannelType = 2
	NotificationChannelWeCom    NotificationChannelType = 3
	NotificationChannelWebhook  NotificationChannelType = 4
	NotificationChannelFeishu   NotificationChannelType = 5
)

// NotificationChannel 通知渠道配置。
type NotificationChannel struct {
	PixiuMeta `json:",inline"`
	TimeMeta  `json:",inline"`

	Name        string                  `json:"name"`
	Description string                  `json:"description"`
	ChannelType NotificationChannelType `json:"channel_type"`
	Config      string                  `json:"config"`
	Enabled     bool                    `json:"enabled"`
	CreatedBy   string                  `json:"created_by"`
	Extension   string                  `json:"extension"`
}

// CreateNotificationChannelRequest 创建通知渠道请求。
type CreateNotificationChannelRequest struct {
	Name        string                  `json:"name" binding:"required"`
	Description string                  `json:"description"`
	ChannelType NotificationChannelType `json:"channel_type" binding:"required"`
	Config      string                  `json:"config"`
	Enabled     *bool                   `json:"enabled"`
	Extension   string                  `json:"extension"`
}

// UpdateNotificationChannelRequest 更新通知渠道请求。
type UpdateNotificationChannelRequest struct {
	PixiuMeta `json:",inline"`

	Name        *string                  `json:"name"`
	Description *string                  `json:"description"`
	ChannelType *NotificationChannelType `json:"channel_type"`
	Config      *string                  `json:"config"`
	Enabled     *bool                    `json:"enabled"`
	Extension   *string                  `json:"extension"`
}

// SendNotificationRequest 独立发送通知请求。
type SendNotificationRequest struct {
	Channel string                    `json:"channel" binding:"required"`
	Title   string                    `json:"title"`
	Content string                    `json:"content" binding:"required"`
	Config  NotificationChannelConfig `json:"config"`
}

// PingNotificationChannelRequest 通知渠道连通性测试请求。
type PingNotificationChannelRequest struct {
	Channel string                    `json:"channel" binding:"required"`
	Config  NotificationChannelConfig `json:"config"`
}
