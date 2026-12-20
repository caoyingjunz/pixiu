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
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"text/template"
	"time"

	"k8s.io/klog/v2"

	"github.com/caoyingjunz/pixiu/pkg/controller/alert/labelmap"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
)

const notificationTimeLayout = "2006-01-02 15:04:05"

// Matches $name or ${name}. Name follows common Prometheus label naming.
var labelPlaceholderPattern = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}|\$([A-Za-z_][A-Za-z0-9_]*)`)

// NotificationTemplateData is the context for rule.NotifyTemplate (text/template).
type NotificationTemplateData struct {
	RuleId            int64 // 关联的规则id
	RuleName          string
	EventId           int64  // 关联的事件id
	Description       string // 规则描述
	Expr              string // 表达式
	Value             string // 当前值
	Severity          string // 告警级别，如 P0 / P1 / P2
	FireTime          string // 告警首次触发时间（event.gmt_create）
	TriggerTime       string // 本次告警通知发送时间
	Duration          string // 告警持续时长
	NotifyCount       int    // 当前通知次数
	ResourceType      string
	ResourceName      string
	ResourceNamespace string

	// 附加值
	Labels      map[string]string
	Annotations string

	// 恢复相关配置
	IsRecovered  bool
	RecoverValue string
	RecoverTime  string // RecoverTime is when the alert recovered, if any.
}

func buildNotificationTitle(rule *model.AlertRule, event *model.AlertEvent, recovered bool) string {
	ruleName := "未知规则"
	if rule != nil && strings.TrimSpace(rule.Name) != "" {
		ruleName = rule.Name
	} else if event != nil && strings.TrimSpace(event.RuleName) != "" {
		ruleName = event.RuleName
	}
	if recovered {
		return fmt.Sprintf("[恢复] %s", ruleName)
	}
	if event != nil {
		if sev := formatNotificationSeverity(event.Severity); sev != "" {
			return fmt.Sprintf("[告警][%s] %s", sev, ruleName)
		}
	}
	return fmt.Sprintf("[告警] %s", ruleName)
}

// 构造真实通知内容
func buildNotificationContent(rule *model.AlertRule, event *model.AlertEvent, recovered bool) string {
	if rule != nil && strings.TrimSpace(rule.NotifyTemplate) != "" {
		if rendered, err := renderNotifyTemplate(rule.NotifyTemplate, rule, event, recovered); err == nil {
			return rendered
		} else {
			klog.Errorf("failed to render notify template for rule(%d): %v, fallback to default content", rule.Id, err)
		}
	}

	if rule != nil {
		klog.V(4).Infof("no notify template configured for rule(%d), using default notification content", rule.Id)
	}
	return defaultNotificationContent(rule, event, recovered)
}

func defaultNotificationContent(rule *model.AlertRule, event *model.AlertEvent, recovered bool) string {
	data := buildNotificationTemplateData(rule, event, recovered)
	ruleName := data.RuleName
	if ruleName == "" {
		ruleName = "未知规则"
	}

	var lines []string
	if recovered {
		lines = append(lines, fmt.Sprintf("[告警恢复] %s", ruleName))
	} else {
		lines = append(lines, fmt.Sprintf("[告警触发] %s", ruleName))
	}
	if data.Severity != "" {
		lines = append(lines, fmt.Sprintf("告警级别: %s", data.Severity))
	}
	if target := formatNotificationResource(data.ResourceType, data.ResourceName, data.ResourceNamespace); target != "" {
		lines = append(lines, fmt.Sprintf("告警对象: %s", target))
	}
	if recovered {
		recoverVal := formatNotificationValue(data.RecoverValue)
		triggerVal := formatNotificationValue(data.Value)
		if recoverVal != "" && triggerVal != "" {
			lines = append(lines, fmt.Sprintf("恢复值: %s (触发值: %s)", recoverVal, triggerVal))
		} else if recoverVal != "" {
			lines = append(lines, fmt.Sprintf("恢复值: %s", recoverVal))
		}
	} else if val := formatNotificationValue(data.Value); val != "" {
		lines = append(lines, fmt.Sprintf("当前值: %s", val))
	}
	if data.Expr != "" {
		lines = append(lines, fmt.Sprintf("触发条件: %s", data.Expr))
	}
	if data.FireTime != "" {
		lines = append(lines, fmt.Sprintf("首次触发: %s", data.FireTime))
	}
	if recovered {
		if data.RecoverTime != "" {
			if data.Duration != "" {
				lines = append(lines, fmt.Sprintf("恢复时间: %s (持续 %s)", data.RecoverTime, data.Duration))
			} else {
				lines = append(lines, fmt.Sprintf("恢复时间: %s", data.RecoverTime))
			}
		}
	} else if data.TriggerTime != "" {
		suffix := ""
		if data.NotifyCount > 1 {
			suffix = fmt.Sprintf(" (第 %d 次通知)", data.NotifyCount)
		}
		lines = append(lines, fmt.Sprintf("通知时间: %s%s", data.TriggerTime, suffix))
	}
	if desc := strings.TrimSpace(data.Description); desc != "" {
		lines = append(lines, fmt.Sprintf("规则说明: %s", desc))
	}
	if labelLine := formatNotificationLabels(data.Labels); labelLine != "" {
		lines = append(lines, fmt.Sprintf("事件标签: %s", labelLine))
	}
	if annLine := formatNotificationAnnotations(data.Annotations); annLine != "" {
		lines = append(lines, fmt.Sprintf("附加信息: %s", annLine))
	}
	return strings.Join(lines, "\n")
}

func renderNotifyTemplate(tplText string, rule *model.AlertRule, event *model.AlertEvent, recovered bool) (string, error) {
	tpl, err := template.New("alert-notify").Option("missingkey=zero").Parse(tplText)
	if err != nil {
		return "", err
	}

	data := buildNotificationTemplateData(rule, event, recovered)
	var buf bytes.Buffer
	if err = tpl.Execute(&buf, data); err != nil {
		if rule != nil {
			klog.Errorf("failed to render notify template for rule(%d): %v", rule.Id, err)
		}
		return "", err
	}

	return expandLabelPlaceholders(buf.String(), data.Labels), nil
}

func buildNotificationTemplateData(rule *model.AlertRule, event *model.AlertEvent, recovered bool) NotificationTemplateData {
	now := time.Now()
	data := NotificationTemplateData{IsRecovered: recovered, Labels: map[string]string{}}
	if rule != nil {
		data.RuleId = rule.Id
		data.RuleName = rule.Name
		data.Description = strings.TrimSpace(rule.Description)
	}
	if event != nil {
		data.EventId = event.Id
		if data.RuleId == 0 {
			data.RuleId = event.RuleId
		}
		if data.RuleName == "" {
			data.RuleName = event.RuleName
		}
		if data.Severity == "" {
			data.Severity = formatNotificationSeverity(event.Severity)
		}
		data.Value = event.TriggerValue
		data.Expr = event.TriggerExpr
		data.RecoverValue = event.RecoverValue
		data.ResourceType = event.ResourceType
		data.ResourceName = event.ResourceName
		data.ResourceNamespace = event.ResourceNamespace
		data.NotifyCount = event.NotifyCurNumber
		data.Annotations = event.Annotations
		data.FireTime = formatNotificationTime(event.GmtCreate)
		data.TriggerTime = formatNotificationTime(now)
		if event.RecoverTime != nil {
			data.RecoverTime = formatNotificationTime(*event.RecoverTime)
			if !event.GmtCreate.IsZero() && event.RecoverTime.After(event.GmtCreate) {
				data.Duration = formatNotificationDuration(event.RecoverTime.Sub(event.GmtCreate))
			}
		} else if !event.GmtCreate.IsZero() && now.After(event.GmtCreate) {
			if d := now.Sub(event.GmtCreate); d >= time.Second {
				data.Duration = formatNotificationDuration(d)
			}
		}
	}
	ruleLabels := map[string]string{}
	if rule != nil {
		ruleLabels = parseLabelMap(rule.Labels)
	}
	eventLabels := map[string]string{}
	if event != nil {
		eventLabels = parseLabelMap(event.Labels)
	}
	// Priority: notification(none) > event > rule
	data.Labels = labelmap.Merge(ruleLabels, eventLabels)
	if data.FireTime == "" {
		data.FireTime = formatNotificationTime(now)
	}
	if data.TriggerTime == "" {
		data.TriggerTime = formatNotificationTime(now)
	}
	return data
}

// formatNotificationSeverity maps stored severity (1/2/3/…) to P0/P1/P2/…, consistent with UI.
func formatNotificationSeverity(severity model.AlertSeverity) string {
	if severity <= 0 {
		return ""
	}
	return fmt.Sprintf("P%d", int(severity)-1)
}

func formatNotificationTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Local().Format(notificationTimeLayout)
}

// formatNotificationValue formats floating-point metric values cleanly (up to 2 decimals, or 4 for tiny values).
func formatNotificationValue(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return raw
	}
	// Preserve integers without trailing decimals.
	if f == math.Trunc(f) && math.Abs(f) < 1e15 {
		return strconv.FormatInt(int64(f), 10)
	}
	precision := 2
	if math.Abs(f) > 0 && math.Abs(f) < 0.01 {
		precision = 4
	}
	formatted := strconv.FormatFloat(f, 'f', precision, 64)
	formatted = strings.TrimRight(formatted, "0")
	formatted = strings.TrimRight(formatted, ".")
	if formatted == "-0" {
		return "0"
	}
	return formatted
}

func formatNotificationResource(resourceType, resourceName, namespace string) string {
	resourceType = strings.TrimSpace(resourceType)
	resourceName = strings.TrimSpace(resourceName)
	namespace = strings.TrimSpace(namespace)
	if resourceType == "" && resourceName == "" && namespace == "" {
		return ""
	}
	target := resourceName
	if namespace != "" {
		if target != "" {
			if !strings.HasPrefix(target, namespace+"/") {
				target = namespace + "/" + target
			}
		} else {
			target = namespace
		}
	}
	if resourceType != "" && target != "" {
		return fmt.Sprintf("%s / %s", resourceType, target)
	}
	if target != "" {
		return target
	}
	return resourceType
}

func formatNotificationDuration(d time.Duration) string {
	if d < time.Second {
		return ""
	}
	totalSeconds := int64(d.Seconds())
	days := totalSeconds / 86400
	hours := (totalSeconds % 86400) / 3600
	minutes := (totalSeconds % 3600) / 60
	seconds := totalSeconds % 60

	var parts []string
	if days > 0 {
		parts = append(parts, fmt.Sprintf("%d天", days))
	}
	if hours > 0 {
		parts = append(parts, fmt.Sprintf("%d小时", hours))
	}
	if minutes > 0 {
		parts = append(parts, fmt.Sprintf("%d分", minutes))
	}
	if seconds > 0 || len(parts) == 0 {
		parts = append(parts, fmt.Sprintf("%d秒", seconds))
	}
	return strings.Join(parts, "")
}

func sortedDisplayLabelKeys(labels map[string]string) []string {
	if len(labels) == 0 {
		return nil
	}
	keys := make([]string, 0, len(labels))
	for k, v := range labels {
		k = strings.TrimSpace(k)
		if k == "" || k == "__name__" || strings.TrimSpace(v) == "" {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func formatNotificationLabels(labels map[string]string) string {
	keys := sortedDisplayLabelKeys(labels)
	if len(keys) == 0 {
		return ""
	}
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s=%s", k, strings.TrimSpace(labels[k])))
	}
	return strings.Join(parts, ", ")
}

func parseAnnotationsMap(raw string) map[string]string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "{}" {
		return nil
	}
	out := map[string]string{}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func formatNotificationAnnotations(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "{}" {
		return ""
	}
	if m := parseAnnotationsMap(raw); len(m) > 0 {
		keys := make([]string, 0, len(m))
		for k, v := range m {
			if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
				keys = append(keys, k)
			}
		}
		if len(keys) == 0 {
			return ""
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf("%s: %s", k, strings.TrimSpace(m[k])))
		}
		return strings.Join(parts, "; ")
	}
	return raw
}

func parseLabelMap(raw string) map[string]string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return map[string]string{}
	}
	out := map[string]string{}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		klog.V(2).Infof("failed to parse alert event labels json: %v", err)
		return map[string]string{}
	}
	return out
}

// expandLabelPlaceholders replaces $name / ${name} with Labels values; missing keys become empty.
func expandLabelPlaceholders(text string, labels map[string]string) string {
	if text == "" || !strings.Contains(text, "$") {
		return text
	}
	if labels == nil {
		labels = map[string]string{}
	}
	return labelPlaceholderPattern.ReplaceAllStringFunc(text, func(match string) string {
		sub := labelPlaceholderPattern.FindStringSubmatch(match)
		if len(sub) < 3 {
			return ""
		}
		key := sub[1]
		if key == "" {
			key = sub[2]
		}
		return labels[key]
	})
}
