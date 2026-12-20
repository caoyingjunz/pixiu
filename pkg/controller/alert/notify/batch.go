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

	"k8s.io/klog/v2"

	"github.com/caoyingjunz/pixiu/pkg/db/model"
)

const (
	DefaultGroupWaitSeconds     = 30
	DefaultGroupIntervalSeconds = 300
)

// NormalizeGroupWait 归一化聚合等待窗口（秒）：<=0 回退默认 30 秒。
func NormalizeGroupWait(seconds int) int {
	if seconds <= 0 {
		return DefaultGroupWaitSeconds
	}
	return seconds
}

// NormalizeGroupInterval 归一化同组通知最小发送间隔（秒）：<=0 回退默认 300 秒。
func NormalizeGroupInterval(seconds int) int {
	if seconds <= 0 {
		return DefaultGroupIntervalSeconds
	}
	return seconds
}

// ResolveGroupWait 解析创建请求中的聚合等待秒数：nil 取默认值。
func ResolveGroupWait(ptr *int) int {
	if ptr == nil {
		return DefaultGroupWaitSeconds
	}
	return NormalizeGroupWait(*ptr)
}

// ResolveGroupInterval 解析创建请求中的同组发送间隔秒数：nil 取默认值。
func ResolveGroupInterval(ptr *int) int {
	if ptr == nil {
		return DefaultGroupIntervalSeconds
	}
	return NormalizeGroupInterval(*ptr)
}

// buildGroupKey 生成通知聚合分组键：同规则、同命名空间、同告警/恢复阶段、同渠道与接收方归为一组。
func buildGroupKey(rule *model.AlertRule, event *model.AlertEvent, recovered bool, channel *model.AlertChannel, receiver string) string {
	namespace := "-"
	if event != nil && strings.TrimSpace(event.ResourceNamespace) != "" {
		namespace = event.ResourceNamespace
	}
	return fmt.Sprintf("rule:%d|ns:%s|rec:%t|ch:%s|rcv:%s", rule.Id, namespace, recovered, channel.Name, receiver)
}

func encodeNotificationEventIDs(ids []int64) string {
	if len(ids) == 0 {
		return ""
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return ""
	}
	return string(raw)
}

func decodeNotificationEventIDs(raw string) []int64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var ids []int64
	if err := json.Unmarshal([]byte(raw), &ids); err != nil {
		klog.V(2).Infof("failed to parse notification event_ids %q: %v", raw, err)
		return nil
	}
	return ids
}

func containsInt64(values []int64, target int64) bool {
	for _, v := range values {
		if v == target {
			return true
		}
	}
	return false
}

// batchSeverity 计算聚合批次的告警级别：取批次内所有事件与原级别的最大值。
func batchSeverity(events []model.AlertEvent, fallback, current model.AlertSeverity) model.AlertSeverity {
	severity := fallback
	if current > severity {
		severity = current
	}
	for i := range events {
		if events[i].Severity > severity {
			severity = events[i].Severity
		}
	}
	return severity
}

func buildBatchTitle(rule *model.AlertRule, events []model.AlertEvent, recovered bool) string {
	if len(events) == 1 {
		return buildNotificationTitle(rule, &events[0], recovered)
	}
	ruleName := "未知规则"
	if rule != nil && strings.TrimSpace(rule.Name) != "" {
		ruleName = rule.Name
	} else if len(events) > 0 && strings.TrimSpace(events[0].RuleName) != "" {
		ruleName = events[0].RuleName
	}
	if len(events) > 1 {
		if recovered {
			return fmt.Sprintf("[恢复] %s (%d 个实例)", ruleName, len(events))
		}
		if sev := formatNotificationSeverity(batchSeverity(events, 0, 0)); sev != "" {
			return fmt.Sprintf("[告警][%s] %s (%d 个实例)", sev, ruleName, len(events))
		}
		return fmt.Sprintf("[告警] %s (%d 个实例)", ruleName, len(events))
	}
	return buildNotificationTitle(rule, nil, recovered)
}

// buildBatchContent 构造通知内容：单事件保持原有文案/模板行为不变，多事件按聚合文案输出。
func buildBatchContent(rule *model.AlertRule, events []model.AlertEvent, recovered bool) string {
	if len(events) == 0 {
		return buildNotificationContent(rule, nil, recovered)
	}
	if len(events) == 1 {
		return buildNotificationContent(rule, &events[0], recovered)
	}
	if rule != nil && strings.TrimSpace(rule.NotifyTemplate) != "" {
		rendered := make([]string, 0, len(events))
		renderOK := true
		for i := range events {
			out, err := renderNotifyTemplate(rule.NotifyTemplate, rule, &events[i], recovered)
			if err != nil {
				klog.Errorf("failed to render notify template for rule(%d): %v, fallback to default batch content", rule.Id, err)
				renderOK = false
				break
			}
			rendered = append(rendered, out)
		}
		if renderOK {
			return strings.Join(rendered, "\n\n")
		}
	}
	return defaultBatchNotificationContent(rule, events, recovered)
}

func defaultBatchNotificationContent(rule *model.AlertRule, events []model.AlertEvent, recovered bool) string {
	ruleName := "未知规则"
	if rule != nil {
		ruleName = rule.Name
	}

	var b strings.Builder
	if recovered {
		b.WriteString(fmt.Sprintf("规则 %s 已恢复，共 %d 个实例：\n", ruleName, len(events)))
		for i := range events {
			b.WriteString(fmt.Sprintf("%d. %s 恢复值: %s", i+1, formatEventResource(&events[i]), formatNotificationValue(events[i].RecoverValue)))
			if i < len(events)-1 {
				b.WriteByte('\n')
			}
		}
		return b.String()
	}

	b.WriteString(fmt.Sprintf("规则 %s 触发，共 %d 个实例：\n", ruleName, len(events)))
	for i := range events {
		b.WriteString(fmt.Sprintf("%d. %s 当前值: %s，条件: %s", i+1, formatEventResource(&events[i]), formatNotificationValue(events[i].TriggerValue), events[i].TriggerExpr))
		if i < len(events)-1 {
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func formatEventResource(event *model.AlertEvent) string {
	if event == nil {
		return ""
	}
	if ns := strings.TrimSpace(event.ResourceNamespace); ns != "" && !strings.HasPrefix(event.ResourceName, ns+"/") {
		return ns + "/" + event.ResourceName
	}
	return event.ResourceName
}
