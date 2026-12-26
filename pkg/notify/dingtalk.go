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
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type dingTalkNotifier struct{}

func newDingTalkNotifier() Notifier {
	return &dingTalkNotifier{}
}

func (n *dingTalkNotifier) Resolve(cfg ChannelConfig) (*Message, error) {
	receiver := strings.TrimSpace(cfg.WebhookURL)
	if receiver == "" {
		return nil, fmt.Errorf("dingtalk webhook_url is empty")
	}
	return &Message{
		Channel:   ChannelDingTalk,
		Receiver:  receiver,
		Extension: marshalExtension(DingTalkNotificationExtension{Secret: cfg.Secret}),
	}, nil
}

func (n *dingTalkNotifier) Send(ctx context.Context, msg *Message) error {
	webhookURL := strings.TrimSpace(msg.Receiver)
	if webhookURL == "" {
		return fmt.Errorf("dingtalk webhook_url is empty")
	}

	ext := parseDingTalkExtension(msg.Extension)
	signedURL, err := signDingTalkWebhookURL(webhookURL, ext.Secret)
	if err != nil {
		return err
	}

	// 使用 text（非 markdown）：钉钉 markdown 会把单个 \n 折叠为空格，多行模板会挤成一行。
	payload := map[string]interface{}{
		"msgtype": "text",
		"text": map[string]string{
			"content": normalizeNewlines(msg.Content),
		},
	}

	body, _, err := PostJSON(signedURL, nil, payload)
	if err != nil {
		return err
	}

	var resp botResponse
	if err = json.Unmarshal(body, &resp); err != nil {
		return fmt.Errorf("invalid dingtalk response: %w", err)
	}
	if resp.ErrCode != 0 {
		return fmt.Errorf("dingtalk api error: code=%d msg=%s", resp.ErrCode, resp.ErrMsg)
	}
	return nil
}

func (n *dingTalkNotifier) Ping(ctx context.Context, cfg ChannelConfig) error {
	return pingVia(n, ctx, cfg)
}

// normalizeNewlines 归一化 CRLF 与模板中的字面量 \n。
func normalizeNewlines(content string) string {
	content = strings.ReplaceAll(content, "\r\n", "\n")
	content = strings.ReplaceAll(content, "\r", "\n")
	content = strings.ReplaceAll(content, `\n`, "\n")
	return content
}

// SignDingTalkWebhookURL 为钉钉 webhook 附加加签参数（secret 为空时原样返回）。
func SignDingTalkWebhookURL(webhookURL, secret string) (string, error) {
	return signDingTalkWebhookURL(webhookURL, secret)
}

func signDingTalkWebhookURL(webhookURL, secret string) (string, error) {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return webhookURL, nil
	}

	timestamp := strconv.FormatInt(time.Now().UnixMilli(), 10)
	stringToSign := timestamp + "\n" + secret
	mac := hmac.New(sha256.New, []byte(secret))
	if _, err := mac.Write([]byte(stringToSign)); err != nil {
		return "", err
	}
	sign := url.QueryEscape(base64.StdEncoding.EncodeToString(mac.Sum(nil)))

	parsed, err := url.Parse(webhookURL)
	if err != nil {
		return "", err
	}
	query := parsed.Query()
	query.Set("timestamp", timestamp)
	query.Set("sign", sign)
	parsed.RawQuery = query.Encode()
	return parsed.String(), nil
}
