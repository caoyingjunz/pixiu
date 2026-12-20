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
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/caoyingjunz/pixiu/pkg/db/model"
)

func sendFeishu(item *model.AlertNotification) error {
	webhookURL := strings.TrimSpace(item.Receiver)
	if webhookURL == "" {
		return fmt.Errorf("feishu webhook_url is empty")
	}

	ext := parseFeishuNotificationExtension(item.Extension)
	payload := buildFeishuWebhookPayload(item, ext)

	body, _, err := postJSON(webhookURL, nil, payload)
	if err != nil {
		return err
	}

	var resp feishuResponse
	if err = json.Unmarshal(body, &resp); err != nil {
		return fmt.Errorf("invalid feishu response: %w", err)
	}
	if resp.Code != 0 {
		return fmt.Errorf("feishu api error: code=%d msg=%s", resp.Code, resp.Msg)
	}
	return nil
}

func buildFeishuWebhookPayload(item *model.AlertNotification, ext FeishuNotificationExtension) map[string]interface{} {
	payload := map[string]interface{}{
		"msg_type": "interactive",
		"card":     buildFeishuAlertCard(item, ext.Card),
	}
	attachFeishuSignature(payload, ext.Secret, time.Now())
	return payload
}

func attachFeishuSignature(payload map[string]interface{}, secret string, now time.Time) {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return
	}
	timestamp := strconv.FormatInt(now.Unix(), 10)
	stringToSign := timestamp + "\n" + secret
	mac := hmac.New(sha256.New, []byte(stringToSign))
	sign := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	payload["timestamp"] = timestamp
	payload["sign"] = sign
}

func buildFeishuAlertCard(item *model.AlertNotification, cardData *FeishuAlertCardData) map[string]interface{} {
	isRecovered := false
	severity := ""
	ruleName := ""
	eventCount := 1
	if item != nil {
		ruleName = strings.TrimSpace(item.Title)
		severity = formatNotificationSeverity(item.Severity)
		if item.EventCount > 1 {
			eventCount = item.EventCount
		}
	}
	if cardData != nil {
		isRecovered = cardData.IsRecovered
		if strings.TrimSpace(cardData.Severity) != "" {
			severity = strings.TrimSpace(cardData.Severity)
		}
		if strings.TrimSpace(cardData.RuleName) != "" {
			ruleName = strings.TrimSpace(cardData.RuleName)
		}
		if cardData.EventCount > 1 {
			eventCount = cardData.EventCount
		}
	}
	if ruleName == "" {
		ruleName = "未知规则"
	}

	headerTemplate := feishuHeaderTemplate(severity, isRecovered)
	headerTitle := fmt.Sprintf("告警触发 · %s", ruleName)
	if isRecovered {
		headerTitle = fmt.Sprintf("告警恢复 · %s", ruleName)
	}
	if eventCount > 1 {
		headerTitle = fmt.Sprintf("%s (%d 个实例)", headerTitle, eventCount)
	}

	header := map[string]interface{}{
		"template": headerTemplate,
		"title": map[string]interface{}{
			"tag":     "plain_text",
			"content": headerTitle,
		},
	}

	if cardData != nil {
		if eventCount > 1 {
			if ns := strings.TrimSpace(cardData.ResourceNamespace); ns != "" {
				header["subtitle"] = map[string]interface{}{
					"tag":     "plain_text",
					"content": fmt.Sprintf("命名空间: %s", ns),
				}
			}
		} else if target := formatNotificationResource(cardData.ResourceType, cardData.ResourceName, cardData.ResourceNamespace); target != "" {
			header["subtitle"] = map[string]interface{}{
				"tag":     "plain_text",
				"content": fmt.Sprintf("告警对象: %s", target),
			}
		}
	}

	tags := make([]map[string]interface{}, 0, 3)
	if severity != "" {
		tags = append(tags, feishuTextTag(severity, feishuTagColor(severity, false)))
	}
	if isRecovered {
		tags = append(tags, feishuTextTag("已恢复", "green"))
	} else {
		tags = append(tags, feishuTextTag("告警中", "red"))
	}
	if eventCount > 1 {
		tags = append(tags, feishuTextTag(fmt.Sprintf("%d 个实例", eventCount), "neutral"))
	} else if !isRecovered && cardData != nil && cardData.NotifyCount > 1 {
		tags = append(tags, feishuTextTag(fmt.Sprintf("第 %d 次", cardData.NotifyCount), "neutral"))
	}
	if len(tags) > 0 {
		header["text_tag_list"] = tags
	}

	var elements []map[string]interface{}
	switch {
	case cardData != nil && eventCount > 1:
		elements = buildFeishuBatchCardElements(item, cardData, eventCount)
	case cardData != nil && !cardData.CustomTemplate:
		elements = buildFeishuStructuredCardElements(item, cardData)
	case cardData != nil && cardData.CustomTemplate:
		elements = buildFeishuCustomTemplateElements(item, cardData)
	default:
		elements = buildFeishuFallbackCardElements(item)
	}

	return map[string]interface{}{
		"schema": "2.0",
		"config": map[string]interface{}{
			"update_multi":   true,
			"enable_forward": true,
		},
		"header": header,
		"body": map[string]interface{}{
			"elements": elements,
		},
	}
}

func buildFeishuBatchCardElements(item *model.AlertNotification, data *FeishuAlertCardData, eventCount int) []map[string]interface{} {
	elements := make([]map[string]interface{}, 0, 4)
	content := ""
	if item != nil {
		content = strings.TrimSpace(normalizeNotifyNewlines(item.Content))
	}
	if content != "" {
		elements = append(elements, feishuMarkdownElement(content))
	}
	if data != nil {
		if desc := strings.TrimSpace(data.Description); desc != "" {
			elements = append(elements, feishuMarkdownElement(
				fmt.Sprintf("**规则说明**\n%s", desc),
			))
		}
	}
	if footer := buildFeishuCardFooter(item, data, eventCount); footer != "" {
		elements = append(elements, map[string]interface{}{"tag": "hr"})
		elements = append(elements, feishuMarkdownElement(footer))
	}
	return elements
}

func buildFeishuStructuredCardElements(item *model.AlertNotification, data *FeishuAlertCardData) []map[string]interface{} {
	elements := make([]map[string]interface{}, 0, 8)

	// Row 1: Current/Recover value + Target resource
	valueLabel := "当前值"
	valueText := formatNotificationValue(data.Value)
	if data.IsRecovered {
		valueLabel = "恢复值"
		recoverVal := formatNotificationValue(data.RecoverValue)
		triggerVal := formatNotificationValue(data.Value)
		if recoverVal != "" && triggerVal != "" {
			valueText = fmt.Sprintf("`%s` (触发时 `%s`)", recoverVal, triggerVal)
		} else if recoverVal != "" {
			valueText = fmt.Sprintf("`%s`", recoverVal)
		} else {
			valueText = "-"
		}
	} else if valueText != "" {
		valueText = fmt.Sprintf("`%s`", valueText)
	} else {
		valueText = "-"
	}

	targetText := formatNotificationResource(data.ResourceType, data.ResourceName, data.ResourceNamespace)
	if targetText == "" {
		targetText = "-"
	}

	elements = append(elements, feishuTwoColumnSet(
		fmt.Sprintf("**%s**\n%s", valueLabel, valueText),
		fmt.Sprintf("**告警对象**\n%s", targetText),
		"grey",
	))

	// Row 2: Fire time + Trigger/Recover time
	fireTime := strings.TrimSpace(data.FireTime)
	if fireTime == "" {
		fireTime = "-"
	}
	rightTimeTitle := "本次通知时间"
	rightTimeValue := strings.TrimSpace(data.TriggerTime)
	if data.IsRecovered {
		rightTimeTitle = "恢复时间"
		rightTimeValue = strings.TrimSpace(data.RecoverTime)
		if rightTimeValue == "" {
			rightTimeValue = strings.TrimSpace(data.TriggerTime)
		}
		if data.Duration != "" && rightTimeValue != "" {
			rightTimeValue = fmt.Sprintf("%s (持续 %s)", rightTimeValue, data.Duration)
		}
	} else if data.Duration != "" && rightTimeValue != "" {
		rightTimeValue = fmt.Sprintf("%s (已持续 %s)", rightTimeValue, data.Duration)
	}
	if rightTimeValue == "" {
		rightTimeValue = "-"
	}

	elements = append(elements, feishuTwoColumnSet(
		fmt.Sprintf("**首次触发时间**\n%s", fireTime),
		fmt.Sprintf("**%s**\n%s", rightTimeTitle, rightTimeValue),
		"default",
	))

	// Trigger expression
	if expr := strings.TrimSpace(data.Expr); expr != "" {
		elements = append(elements, feishuMarkdownElement(
			fmt.Sprintf("**触发条件**\n%s", wrapFeishuInlineCode(expr)),
		))
	}

	// Rule description
	if desc := strings.TrimSpace(data.Description); desc != "" {
		elements = append(elements, feishuMarkdownElement(
			fmt.Sprintf("**规则说明**\n%s", desc),
		))
	}

	// Labels
	labels := data.Labels
	if len(labels) == 0 && item != nil {
		labels = parseLabelMap(item.Labels)
	}
	if labelMD := formatFeishuLabelsMarkdown(labels); labelMD != "" {
		elements = append(elements, feishuMarkdownElement(
			fmt.Sprintf("**事件标签**\n%s", labelMD),
		))
	}

	// Annotations
	if annLine := formatNotificationAnnotations(data.Annotations); annLine != "" {
		elements = append(elements, feishuMarkdownElement(
			fmt.Sprintf("**附加信息**\n%s", annLine),
		))
	}

	// Footer
	if footer := buildFeishuCardFooter(item, data, 1); footer != "" {
		elements = append(elements, map[string]interface{}{"tag": "hr"})
		elements = append(elements, feishuMarkdownElement(footer))
	}
	return elements
}

func buildFeishuCustomTemplateElements(item *model.AlertNotification, data *FeishuAlertCardData) []map[string]interface{} {
	elements := make([]map[string]interface{}, 0, 4)
	content := ""
	if item != nil {
		content = strings.TrimSpace(normalizeNotifyNewlines(item.Content))
	}
	if content != "" {
		elements = append(elements, feishuMarkdownElement(content))
	}
	if footer := buildFeishuCardFooter(item, data, 1); footer != "" {
		elements = append(elements, map[string]interface{}{"tag": "hr"})
		elements = append(elements, feishuMarkdownElement(footer))
	}
	return elements
}

func buildFeishuFallbackCardElements(item *model.AlertNotification) []map[string]interface{} {
	elements := make([]map[string]interface{}, 0, 4)
	content := ""
	if item != nil {
		content = strings.TrimSpace(normalizeNotifyNewlines(item.Content))
	}
	if content != "" {
		elements = append(elements, feishuMarkdownElement(content))
	}
	if item != nil {
		if labelMD := formatFeishuLabelsMarkdown(parseLabelMap(item.Labels)); labelMD != "" {
			elements = append(elements, feishuMarkdownElement(fmt.Sprintf("**事件标签**\n%s", labelMD)))
		}
	}
	eventCount := 1
	if item != nil && item.EventCount > 1 {
		eventCount = item.EventCount
	}
	if footer := buildFeishuCardFooter(item, nil, eventCount); footer != "" {
		elements = append(elements, map[string]interface{}{"tag": "hr"})
		elements = append(elements, feishuMarkdownElement(footer))
	}
	return elements
}

func buildFeishuCardFooter(item *model.AlertNotification, data *FeishuAlertCardData, eventCount int) string {
	var parts []string
	var eventID, ruleID int64
	var channelName string
	if item != nil {
		eventID = item.EventId
		ruleID = item.RuleId
		channelName = strings.TrimSpace(item.ChannelName)
	}
	if data != nil {
		if eventID == 0 {
			eventID = data.EventId
		}
		if ruleID == 0 {
			ruleID = data.RuleId
		}
	}
	if eventCount > 1 {
		parts = append(parts, fmt.Sprintf("事件数: %d", eventCount))
	} else if eventID > 0 {
		parts = append(parts, fmt.Sprintf("事件 ID: #%d", eventID))
	}
	if ruleID > 0 {
		parts = append(parts, fmt.Sprintf("规则 ID: #%d", ruleID))
	}
	if channelName != "" {
		parts = append(parts, fmt.Sprintf("渠道: %s", channelName))
	}
	if len(parts) == 0 {
		return ""
	}
	return fmt.Sprintf("<font color='grey'>%s</font>", strings.Join(parts, " · "))
}

func buildFeishuPingCard(now time.Time) map[string]interface{} {
	return map[string]interface{}{
		"schema": "2.0",
		"config": map[string]interface{}{
			"update_multi":   true,
			"enable_forward": true,
		},
		"header": map[string]interface{}{
			"template": "blue",
			"title": map[string]interface{}{
				"tag":     "plain_text",
				"content": "Pixiu 通知渠道连通性测试",
			},
			"text_tag_list": []map[string]interface{}{
				feishuTextTag("测试消息", "blue"),
			},
		},
		"body": map[string]interface{}{
			"elements": []map[string]interface{}{
				feishuMarkdownElement(fmt.Sprintf("飞书告警通知渠道连通性测试成功。\n\n**发送时间**：%s", now.Local().Format(notificationTimeLayout))),
				{"tag": "hr"},
				feishuMarkdownElement("<font color='grey'>来源: Pixiu 告警中心</font>"),
			},
		},
	}
}

func feishuHeaderTemplate(severity string, recovered bool) string {
	if recovered {
		return "green"
	}
	switch strings.ToUpper(strings.TrimSpace(severity)) {
	case "P0":
		return "red"
	case "P1":
		return "orange"
	case "P2":
		return "yellow"
	case "P3":
		return "blue"
	default:
		return "red"
	}
}

func feishuTagColor(severity string, recovered bool) string {
	if recovered {
		return "green"
	}
	switch strings.ToUpper(strings.TrimSpace(severity)) {
	case "P0":
		return "red"
	case "P1":
		return "orange"
	case "P2":
		return "yellow"
	case "P3":
		return "blue"
	default:
		return "red"
	}
}

func feishuTextTag(content, color string) map[string]interface{} {
	return map[string]interface{}{
		"tag": "text_tag",
		"text": map[string]interface{}{
			"tag":     "plain_text",
			"content": content,
		},
		"color": color,
	}
}

func feishuMarkdownElement(content string) map[string]interface{} {
	return map[string]interface{}{
		"tag":     "markdown",
		"content": content,
	}
}

func feishuTwoColumnSet(leftMD, rightMD, bgStyle string) map[string]interface{} {
	colSet := map[string]interface{}{
		"tag":       "column_set",
		"flex_mode": "stretch",
		"columns": []map[string]interface{}{
			{
				"tag":      "column",
				"width":    "weighted",
				"weight":   1,
				"elements": []map[string]interface{}{feishuMarkdownElement(leftMD)},
			},
			{
				"tag":      "column",
				"width":    "weighted",
				"weight":   1,
				"elements": []map[string]interface{}{feishuMarkdownElement(rightMD)},
			},
		},
	}
	if bgStyle != "" && bgStyle != "default" {
		colSet["background_style"] = bgStyle
	}
	return colSet
}

func formatFeishuLabelsMarkdown(labels map[string]string) string {
	keys := sortedDisplayLabelKeys(labels)
	if len(keys) == 0 {
		return ""
	}
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, wrapFeishuInlineCode(fmt.Sprintf("%s=%s", k, strings.TrimSpace(labels[k]))))
	}
	return strings.Join(parts, " ")
}

func wrapFeishuInlineCode(text string) string {
	if !strings.Contains(text, "`") {
		return "`" + text + "`"
	}
	return "`` " + text + " ``"
}
