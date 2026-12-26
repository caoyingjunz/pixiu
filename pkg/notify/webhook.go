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
)

type webhookPayload struct {
	Title     string `json:"title"`
	Content   string `json:"content"`
	Channel   string `json:"channel"`
	Timestamp string `json:"timestamp"`
}

type webhookNotifier struct{}

func newWebhookNotifier() Notifier {
	return &webhookNotifier{}
}

func (n *webhookNotifier) Resolve(cfg ChannelConfig) (*Message, error) {
	receiver := strings.TrimSpace(cfg.URL)
	if receiver == "" {
		return nil, fmt.Errorf("webhook url is empty")
	}
	return &Message{
		Channel:   ChannelWebhook,
		Receiver:  receiver,
		Extension: marshalExtension(WebhookNotificationExtension{Headers: cfg.Headers}),
	}, nil
}

func (n *webhookNotifier) Send(ctx context.Context, msg *Message) error {
	targetURL := strings.TrimSpace(msg.Receiver)
	if targetURL == "" {
		return fmt.Errorf("webhook url is empty")
	}

	ext := parseWebhookExtension(msg.Extension)
	payload := webhookPayload{
		Title:     msg.Title,
		Content:   msg.Content,
		Channel:   "webhook",
		Timestamp: time.Now().Format(time.RFC3339),
	}

	_, _, err := PostJSON(targetURL, ext.Headers, payload)
	return err
}

func (n *webhookNotifier) Ping(ctx context.Context, cfg ChannelConfig) error {
	return pingVia(n, ctx, cfg)
}
