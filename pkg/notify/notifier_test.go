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
	"testing"
)

func TestDefaultRegistryResolve(t *testing.T) {
	s := New(nil)
	cases := []struct {
		channel  Channel
		cfg      ChannelConfig
		receiver string
		wantErr  bool
	}{
		{ChannelDingTalk, ChannelConfig{WebhookURL: "https://oapi.dingtalk.com/robot/send?access_token=abc", Secret: "s"}, "https://oapi.dingtalk.com/robot/send?access_token=abc", false},
		{ChannelWeCom, ChannelConfig{WebhookURL: "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=abc"}, "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=abc", false},
		{ChannelFeishu, ChannelConfig{WebhookURL: "https://open.feishu.cn/open-apis/bot/v2/hook/abc"}, "https://open.feishu.cn/open-apis/bot/v2/hook/abc", false},
		{ChannelWebhook, ChannelConfig{URL: "https://example.com/hook"}, "https://example.com/hook", false},
		{ChannelEmail, ChannelConfig{To: []string{"a@example.com", " ", "b@example.com"}}, "a@example.com,b@example.com", false},
		{ChannelDingTalk, ChannelConfig{}, "", true},
		{ChannelEmail, ChannelConfig{}, "", true},
		{Channel("unknown"), ChannelConfig{}, "", true},
	}
	for _, tc := range cases {
		msg, err := s.ResolveTarget(tc.channel, tc.cfg)
		if (err != nil) != tc.wantErr {
			t.Errorf("ResolveTarget(%s) error = %v, wantErr %v", tc.channel, err, tc.wantErr)
			continue
		}
		if err == nil && msg.Receiver != tc.receiver {
			t.Errorf("ResolveTarget(%s) receiver = %q, want %q", tc.channel, msg.Receiver, tc.receiver)
		}
	}
}

type stubNotifier struct {
	sent string
}

func (n *stubNotifier) Resolve(cfg ChannelConfig) (*Message, error) {
	return &Message{Channel: Channel("stub"), Receiver: cfg.URL}, nil
}

func (n *stubNotifier) Send(ctx context.Context, msg *Message) error {
	n.sent = msg.Content
	return nil
}

func (n *stubNotifier) Ping(ctx context.Context, cfg ChannelConfig) error {
	return pingVia(n, ctx, cfg)
}

func TestRegistryCustomNotifier(t *testing.T) {
	const custom Channel = "stub"
	stub := &stubNotifier{}
	r := NewRegistry()
	r.Register(custom, stub)
	s := NewWithRegistry(r)

	msg, err := s.ResolveTarget(custom, ChannelConfig{URL: "https://example.com"})
	if err != nil {
		t.Fatalf("ResolveTarget failed: %v", err)
	}
	msg.Content = "hello"
	if err := s.Send(context.Background(), msg); err != nil {
		t.Fatalf("Send failed: %v", err)
	}
	if stub.sent != "hello" {
		t.Errorf("sent = %q, want %q", stub.sent, "hello")
	}
	if err := s.Ping(context.Background(), custom, ChannelConfig{URL: "https://example.com"}); err != nil {
		t.Fatalf("Ping failed: %v", err)
	}
	if stub.sent == "hello" {
		t.Error("Ping did not deliver a test message")
	}
}
