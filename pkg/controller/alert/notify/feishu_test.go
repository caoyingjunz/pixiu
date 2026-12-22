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
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/db/model/pixiu"
)

func TestFormatNotificationValue(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"86.22489761963331", "86.22"},
		{"99.87083333311602", "99.87"},
		{"6.354747772216797", "6.35"},
		{"85.0000", "85"},
		{"86.20", "86.2"},
		{"0.00123", "0.0012"},
		{"0", "0"},
		{"non-numeric", "non-numeric"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := formatNotificationValue(tc.in); got != tc.want {
			t.Errorf("formatNotificationValue(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestFormatNotificationResourceNoDuplicateNamespace(t *testing.T) {
	got := formatNotificationResource("pod", "prod/api-0", "prod")
	if got != "pod / prod/api-0" {
		t.Fatalf("expected deduplicated namespace, got %q", got)
	}
	ev := &model.AlertEvent{
		ResourceType:      "pod",
		ResourceName:      "prod/api-0",
		ResourceNamespace: "prod",
	}
	if gotEv := formatEventResource(ev); gotEv != "prod/api-0" {
		t.Fatalf("expected deduplicated event resource, got %q", gotEv)
	}
}

func TestDefaultNotificationContentComplete(t *testing.T) {
	fireTime := time.Date(2026, 12, 5, 5, 0, 0, 0, time.Local)
	rule := &model.AlertRule{
		Model:       pixiu.Model{Id: 12},
		Name:        "节点内存使用率过高",
		Description: "节点可用内存不足，请及时排查高内存进程",
		Labels:      `{"env":"prod"}`,
	}
	event := &model.AlertEvent{
		Model:           pixiu.Model{Id: 345, GmtCreate: fireTime},
		RuleId:          12,
		RuleName:        rule.Name,
		Severity:        model.AlertSeverityWarning, // P1
		TriggerValue:    "86.22489761963331",
		TriggerExpr:     `(1 - (node_memory_MemAvailable_bytes / node_memory_MemTotal_bytes)) * 100 > 85`,
		ResourceType:    "instance",
		ResourceName:    "10.0.0.10:9100",
		NotifyCurNumber: 2,
		Labels:          `{"__name__":"node_memory","instance":"10.0.0.10:9100","job":"node-exporter"}`,
		Annotations:     `{"summary":"内存使用率超过85%"}`,
	}

	content := defaultNotificationContent(rule, event, false)
	for _, substr := range []string{
		"[告警触发] 节点内存使用率过高",
		"告警级别: P1",
		"告警对象: instance / 10.0.0.10:9100",
		"当前值: 86.22",
		"触发条件: (1 - (node_memory_MemAvailable_bytes / node_memory_MemTotal_bytes)) * 100 > 85",
		"首次触发: 2026-12-05 05:00:00",
		"(第 2 次通知)",
		"规则说明: 节点可用内存不足，请及时排查高内存进程",
		"env=prod, instance=10.0.0.10:9100, job=node-exporter",
		"附加信息: summary: 内存使用率超过85%",
	} {
		if !strings.Contains(content, substr) {
			t.Errorf("defaultNotificationContent missing %q\nactual:\n%s", substr, content)
		}
	}
	if strings.Contains(content, "__name__") {
		t.Errorf("defaultNotificationContent should omit __name__ label, got:\n%s", content)
	}
}

func TestSendFeishuInteractiveCard(t *testing.T) {
	var received map[string]interface{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Errorf("failed to decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"msg":"success"}`))
	}))
	defer srv.Close()

	fireTime := time.Date(2026, 12, 5, 5, 0, 0, 0, time.Local)
	rule := &model.AlertRule{
		Model:       pixiu.Model{Id: 12},
		Name:        "节点内存使用率过高",
		Description: "节点内存使用率超过阈值",
	}
	event := &model.AlertEvent{
		Model:           pixiu.Model{Id: 345, GmtCreate: fireTime},
		RuleId:          12,
		RuleName:        rule.Name,
		Severity:        model.AlertSeverityInfo, // P0
		TriggerValue:    "97.25507554916805",
		TriggerExpr:     `(1 - (node_memory_MemAvailable_bytes / node_memory_MemTotal_bytes)) * 100 > 85`,
		ResourceType:    "instance",
		ResourceName:    "10.0.0.10:9100",
		NotifyCurNumber: 1,
		Labels:          `{"instance":"10.0.0.10:9100","job":"node-exporter"}`,
	}

	events := []model.AlertEvent{*event}
	cardData := buildFeishuAlertCardData(rule, events, false)
	ext := marshalNotificationExtension(FeishuNotificationExtension{
		Secret: "test-secret",
		Card:   cardData,
	})

	item := &model.AlertNotification{
		EventId:     event.Id,
		RuleId:      rule.Id,
		Channel:     model.AlertNotifyChannelFeishu,
		Receiver:    srv.URL,
		Title:       buildNotificationTitle(rule, event, false),
		Content:     buildNotificationContent(rule, event, false),
		Severity:    event.Severity,
		Labels:      event.Labels,
		ChannelName: "飞书运维群",
		Extension:   ext,
		EventCount:  1,
	}

	if err := sendFeishu(item); err != nil {
		t.Fatalf("sendFeishu failed: %v", err)
	}

	if received["msg_type"] != "interactive" {
		t.Fatalf("expected msg_type=interactive, got %v", received["msg_type"])
	}
	if received["timestamp"] == "" || received["sign"] == "" {
		t.Fatalf("expected timestamp and sign when secret is configured")
	}

	rawCard, err := json.Marshal(received["card"])
	if err != nil {
		t.Fatalf("failed to marshal card: %v", err)
	}
	cardJSON := string(rawCard)
	for _, want := range []string{
		`"schema":"2.0"`,
		`"template":"red"`,
		"告警触发 · 节点内存使用率过高",
		"instance / 10.0.0.10:9100",
		"`97.26`",
		"事件 ID: #345",
		"规则 ID: #12",
		"渠道: 飞书运维群",
	} {
		if !strings.Contains(cardJSON, want) {
			t.Errorf("feishu card JSON missing %q\ncard:\n%s", want, cardJSON)
		}
	}
}

func TestSendFeishuBatchInteractiveCard(t *testing.T) {
	rule := &model.AlertRule{
		Model:       pixiu.Model{Id: 20},
		Name:        "Pod CPU 使用率过高",
		Description: "检查容器 CPU 限流",
	}
	events := []model.AlertEvent{
		{
			Model:             pixiu.Model{Id: 101},
			RuleId:            20,
			RuleName:          rule.Name,
			Severity:          model.AlertSeverityWarning, // P1
			TriggerValue:      "88.4567",
			TriggerExpr:       "cpu > 85",
			ResourceType:      "pod",
			ResourceName:      "prod/api-0",
			ResourceNamespace: "prod",
		},
		{
			Model:             pixiu.Model{Id: 102},
			RuleId:            20,
			RuleName:          rule.Name,
			Severity:          model.AlertSeverityCritical, // P2
			TriggerValue:      "95.1234",
			TriggerExpr:       "cpu > 85",
			ResourceType:      "pod",
			ResourceName:      "prod/api-1",
			ResourceNamespace: "prod",
		},
	}

	cardData := buildFeishuAlertCardData(rule, events, false)
	if cardData == nil || cardData.EventCount != 2 {
		t.Fatalf("expected EventCount=2, got %+v", cardData)
	}
	item := &model.AlertNotification{
		EventId:     101,
		RuleId:      20,
		Channel:     model.AlertNotifyChannelFeishu,
		Title:       buildBatchTitle(rule, events, false),
		Content:     buildBatchContent(rule, events, false),
		Severity:    batchSeverity(events, 0, 0),
		ChannelName: "飞书运维群",
		EventCount:  2,
		Extension: marshalNotificationExtension(FeishuNotificationExtension{
			Card: cardData,
		}),
	}

	payload := buildFeishuWebhookPayload(item, parseFeishuNotificationExtension(item.Extension))
	rawCard, _ := json.Marshal(payload["card"])
	cardJSON := string(rawCard)
	for _, want := range []string{
		"告警触发 · Pod CPU 使用率过高 (2 个实例)",
		`"2 个实例"`,
		"命名空间: prod",
		"事件数: 2",
		"prod/api-0 当前值: 88.46",
		"prod/api-1 当前值: 95.12",
		"检查容器 CPU 限流",
	} {
		if !strings.Contains(cardJSON, want) {
			t.Errorf("batch card JSON missing %q\ncard:\n%s", want, cardJSON)
		}
	}
}

func TestBuildBatchTitleAndContentFormatting(t *testing.T) {
	rule := &model.AlertRule{
		Model: pixiu.Model{Id: 33},
		Name:  "磁盘空间不足",
	}
	events := []model.AlertEvent{
		{
			RuleId:            33,
			RuleName:          rule.Name,
			Severity:          model.AlertSeverityWarning, // P1
			TriggerValue:      "91.5555",
			RecoverValue:      "42.1000",
			TriggerExpr:       "disk > 85",
			ResourceName:      "worker-1:mountpoint=/",
			ResourceNamespace: "",
		},
		{
			RuleId:            33,
			RuleName:          rule.Name,
			Severity:          model.AlertSeverityCritical, // P2
			TriggerValue:      "93.2000",
			RecoverValue:      "38.0000",
			TriggerExpr:       "disk > 85",
			ResourceName:      "worker-1:mountpoint=/data",
			ResourceNamespace: "",
		},
	}

	fireTitle := buildBatchTitle(rule, events, false)
	if fireTitle != "[告警][P2] 磁盘空间不足 (2 个实例)" {
		t.Errorf("unexpected fire batch title: %q", fireTitle)
	}
	recoverTitle := buildBatchTitle(rule, events, true)
	if recoverTitle != "[恢复] 磁盘空间不足 (2 个实例)" {
		t.Errorf("unexpected recover batch title: %q", recoverTitle)
	}
	fireContent := defaultBatchNotificationContent(rule, events, false)
	if !strings.Contains(fireContent, "91.56") || !strings.Contains(fireContent, "93.2") {
		t.Errorf("expected formatted trigger values in batch content, got:\n%s", fireContent)
	}
	recoverContent := defaultBatchNotificationContent(rule, events, true)
	if !strings.Contains(recoverContent, "42.1") || !strings.Contains(recoverContent, "恢复值: 38") {
		t.Errorf("expected formatted recover values in batch content, got:\n%s", recoverContent)
	}
}

func TestSendFeishuFallbackCardWithoutCardExtension(t *testing.T) {
	item := &model.AlertNotification{
		EventId:     99,
		RuleId:      7,
		Title:       "[告警] 旧队列消息",
		Content:     "规则 旧队列消息 触发，当前值: 90",
		Severity:    model.AlertSeverityWarning,
		Labels:      `{"instance":"10.0.0.1"}`,
		ChannelName: "默认飞书群",
		Extension:   `{"secret":""}`,
	}

	payload := buildFeishuWebhookPayload(item, parseFeishuNotificationExtension(item.Extension))
	if payload["msg_type"] != "interactive" {
		t.Fatalf("expected msg_type=interactive, got %v", payload["msg_type"])
	}
	raw, _ := json.Marshal(payload["card"])
	cardJSON := string(raw)
	for _, want := range []string{
		`"schema":"2.0"`,
		"旧队列消息",
		"instance=10.0.0.1",
		"事件 ID: #99",
	} {
		if !strings.Contains(cardJSON, want) {
			t.Errorf("fallback card JSON missing %q\ncard:\n%s", want, cardJSON)
		}
	}
}

func TestPingFeishuChannelInteractiveCard(t *testing.T) {
	var received map[string]interface{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		_ = json.NewDecoder(r.Body).Decode(&received)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"msg":"success"}`))
	}))
	defer srv.Close()

	cfg, _ := json.Marshal(FeishuChannelConfig{WebhookURL: srv.URL})
	if err := pingFeishuChannel(string(cfg)); err != nil {
		t.Fatalf("pingFeishuChannel failed: %v", err)
	}
	if received["msg_type"] != "interactive" {
		t.Fatalf("expected ping msg_type=interactive, got %v", received["msg_type"])
	}
}
