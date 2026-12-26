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

// Package notify 提供与业务解耦的统一消息发送能力。
// 通知 API 等调用方通过本包向企微/钉钉/飞书/Webhook/邮件渠道投递消息，不依赖告警模块。
package notify

// Channel 通知渠道类型，与告警渠道模型解耦。
type Channel string

const (
	ChannelDingTalk Channel = "dingtalk"
	ChannelWeCom    Channel = "wecom"
	ChannelFeishu   Channel = "feishu"
	ChannelWebhook  Channel = "webhook"
	ChannelEmail    Channel = "email"
)

// Message 是中性的通知消息，不绑定告警规则/事件等告警专属概念。
// 各渠道只消费自己需要的字段：
//   - Receiver 对 Web/机器人渠道是 webhook URL，对邮件渠道是收件人列表（逗号分隔）；
//   - Extension 存渠道附加参数（加签密钥、请求头、邮件配置 ID 等）的 JSON 串。
type Message struct {
	Channel   Channel
	Receiver  string
	Title     string
	Content   string
	Extension string
}
