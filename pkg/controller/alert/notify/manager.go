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

	"k8s.io/klog/v2"

	"github.com/caoyingjunz/pixiu/pkg/controller/alert/labelmap"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	utilerrors "github.com/caoyingjunz/pixiu/pkg/util/errors"
)

const maxNotifyRetry = 3

type Manager struct {
	factory db.ShareDaoFactory
}

func NewManager(factory db.ShareDaoFactory) *Manager {
	return &Manager{factory: factory}
}

func (n *Manager) EnqueueForEvent(ctx context.Context, rule *model.AlertRule, event *model.AlertEvent, recovered bool) error {
	channelIDs := parseNotifyChannelIDs(rule.NotifyChannels)
	if len(channelIDs) == 0 {
		klog.V(2).Infof("alert rule(%d:%s): no notify channels configured, skip enqueue", rule.Id, rule.Name)
		return nil
	}

	channels, err := n.factory.Alert().Channel().List(ctx, db.WithIDIn(channelIDs...), db.WithEnabled(true))
	if err != nil {
		klog.Errorf("failed to list channels for rule(%d:%s): %v", rule.Id, rule.Name, err)
		return err
	}

	channelByID := make(map[int64]model.AlertChannel, len(channels))
	for i := range channels {
		channelByID[channels[i].Id] = channels[i]
	}

	now := time.Now()
	for _, channelID := range channelIDs {
		channel, ok := channelByID[channelID]
		if !ok {
			klog.Errorf("skip alert notification for rule(%d): channel(%d) not found or disabled", rule.Id, channelID)
			continue
		}

		receiver, extension, err := resolveNotificationTargetFromChannel(&channel)
		if err != nil {
			klog.Errorf("skip alert notification for rule(%d) channel(%d): %v", rule.Id, channelID, err)
			continue
		}

		groupKey := buildGroupKey(rule, event, recovered, &channel, receiver)
		if err = n.enqueueForGroup(ctx, rule, event, recovered, &channel, receiver, extension, groupKey, now); err != nil {
			klog.Errorf("failed to create or update alert notification for rule(%d:%s) event(%d) channel(%d): %v",
				rule.Id, rule.Name, event.Id, channel.Id, err)
			return err
		}
	}
	return nil
}

// enqueueForGroup 将事件入队到 groupKey 对应的待发送聚合批次：
// 存在 pending 批次时追加事件并重建标题/内容/级别（乐观锁冲突则退回新建批次），否则新建一条 pending 批次。
func (n *Manager) enqueueForGroup(ctx context.Context, rule *model.AlertRule, event *model.AlertEvent, recovered bool, channel *model.AlertChannel, receiver, extension, groupKey string, now time.Time) error {
	pending, err := n.factory.Alert().Notification().GetPendingByGroupKey(ctx, groupKey)
	if err != nil {
		return err
	}
	if pending != nil {
		ids := decodeNotificationEventIDs(pending.EventIds)
		if len(ids) == 0 && pending.EventId > 0 {
			ids = []int64{pending.EventId}
		}
		if containsInt64(ids, event.Id) {
			klog.V(2).Infof("alert notification batch(%d) group(%s) already contains event(%d), skip append", pending.Id, groupKey, event.Id)
			return nil
		}

		newIDs := append(append([]int64(nil), ids...), event.Id)
		events := n.loadBatchEvents(ctx, newIDs, event)
		updates := map[string]interface{}{
			"event_ids":   encodeNotificationEventIDs(newIDs),
			"event_count": len(newIDs),
			"title":       buildBatchTitle(rule, events, recovered),
			"content":     buildBatchContent(rule, events, recovered),
			"severity":    batchSeverity(events, pending.Severity, event.Severity),
		}
		if channel.ChannelType == model.AlertNotifyChannelFeishu {
			updates["extension"] = attachChannelCardExtension(channel, extension, rule, events, recovered)
		}
		updErr := n.factory.Alert().Notification().Update(ctx, pending.Id, pending.ResourceVersion, updates)
		if updErr == nil {
			klog.V(2).Infof("appended event(%d) to alert notification batch(%d) group(%s), event_count=%d",
				event.Id, pending.Id, groupKey, len(newIDs))
			return nil
		}
		if !utilerrors.IsRecordNotFound(updErr) {
			return updErr
		}
		// 批次已被并发 claim 或更新，退回新建一条批次
		klog.V(2).Infof("alert notification batch(%d) group(%s) changed concurrently, creating a new batch", pending.Id, groupKey)
	}

	events := []model.AlertEvent{*event}
	scheduledAt := now.Add(time.Duration(NormalizeGroupWait(rule.NotifyGroupWait)) * time.Second)
	_, err = n.factory.Alert().Notification().Create(ctx, &model.AlertNotification{
		EventId:     event.Id,
		RuleId:      rule.Id,
		Channel:     channel.ChannelType,
		Receiver:    receiver,
		Title:       buildBatchTitle(rule, events, recovered),
		Content:     buildBatchContent(rule, events, recovered),
		Status:      model.AlertNotificationStatusPending,
		Extension:   attachChannelCardExtension(channel, extension, rule, events, recovered),
		Severity:    event.Severity,
		Labels:      labelmap.BuildNotification(rule, event, nil),
		ChannelName: channel.Name,
		GroupKey:    groupKey,
		EventIds:    encodeNotificationEventIDs([]int64{event.Id}),
		EventCount:  1,
		ScheduledAt: &scheduledAt,
	})
	return err
}

func buildFeishuAlertCardData(rule *model.AlertRule, events []model.AlertEvent, recovered bool) *FeishuAlertCardData {
	if len(events) == 0 {
		return nil
	}
	if len(events) == 1 {
		data := buildNotificationTemplateData(rule, &events[0], recovered)
		return &FeishuAlertCardData{
			RuleId:            data.RuleId,
			RuleName:          data.RuleName,
			EventId:           data.EventId,
			EventCount:        1,
			Description:       data.Description,
			Severity:          data.Severity,
			IsRecovered:       data.IsRecovered,
			Value:             data.Value,
			RecoverValue:      data.RecoverValue,
			Expr:              data.Expr,
			ResourceType:      data.ResourceType,
			ResourceName:      data.ResourceName,
			ResourceNamespace: data.ResourceNamespace,
			FireTime:          data.FireTime,
			TriggerTime:       data.TriggerTime,
			RecoverTime:       data.RecoverTime,
			Duration:          data.Duration,
			NotifyCount:       data.NotifyCount,
			Labels:            data.Labels,
			Annotations:       data.Annotations,
			CustomTemplate:    rule != nil && strings.TrimSpace(rule.NotifyTemplate) != "",
		}
	}

	ruleID := events[0].RuleId
	ruleName := events[0].RuleName
	description := ""
	if rule != nil {
		if rule.Id != 0 {
			ruleID = rule.Id
		}
		if strings.TrimSpace(rule.Name) != "" {
			ruleName = rule.Name
		}
		description = strings.TrimSpace(rule.Description)
	}
	return &FeishuAlertCardData{
		RuleId:            ruleID,
		RuleName:          ruleName,
		EventCount:        len(events),
		Description:       description,
		Severity:          formatNotificationSeverity(batchSeverity(events, 0, 0)),
		IsRecovered:       recovered,
		ResourceNamespace: events[0].ResourceNamespace,
		CustomTemplate:    rule != nil && strings.TrimSpace(rule.NotifyTemplate) != "",
	}
}

func attachChannelCardExtension(channel *model.AlertChannel, baseExtension string, rule *model.AlertRule, events []model.AlertEvent, recovered bool) string {
	if channel == nil || channel.ChannelType != model.AlertNotifyChannelFeishu {
		return baseExtension
	}
	ext := parseFeishuNotificationExtension(baseExtension)
	ext.Card = buildFeishuAlertCardData(rule, events, recovered)
	return marshalNotificationExtension(ext)
}

// loadBatchEvents 按事件 ID 顺序加载批次内事件（拉不到的事件跳过，当前事件缺失时用入参兜底）。
func (n *Manager) loadBatchEvents(ctx context.Context, ids []int64, current *model.AlertEvent) []model.AlertEvent {
	if len(ids) == 0 {
		if current == nil {
			return nil
		}
		return []model.AlertEvent{*current}
	}
	rows, err := n.factory.Alert().Event().List(ctx, db.WithIDIn(ids...))
	if err != nil {
		klog.Errorf("failed to load alert events for notification batch: %v", err)
		rows = nil
	}
	byID := make(map[int64]model.AlertEvent, len(rows))
	for i := range rows {
		byID[rows[i].Id] = rows[i]
	}
	events := make([]model.AlertEvent, 0, len(ids))
	for _, id := range ids {
		if ev, ok := byID[id]; ok {
			events = append(events, ev)
			continue
		}
		if current != nil && current.Id == id {
			events = append(events, *current)
		}
	}
	return events
}

func resolveNotificationTargetFromChannel(channel *model.AlertChannel) (receiver, extension string, err error) {
	if channel == nil {
		return "", "", fmt.Errorf("alert channel is nil")
	}
	if !channel.Enabled {
		return "", "", fmt.Errorf("alert channel(%d) is disabled", channel.Id)
	}

	switch channel.ChannelType {
	case model.AlertNotifyChannelDingTalk:
		cfg := parseDingTalkChannelConfig(channel.Config)
		receiver = strings.TrimSpace(cfg.WebhookURL)
		if receiver == "" {
			return "", "", fmt.Errorf("dingtalk webhook_url is not configured in channel(%d)", channel.Id)
		}
		extension = marshalNotificationExtension(DingTalkNotificationExtension{
			Secret: cfg.Secret,
		})
		return receiver, extension, nil
	case model.AlertNotifyChannelWebhook:
		cfg := parseWebhookChannelConfig(channel.Config)
		receiver = strings.TrimSpace(cfg.URL)
		if receiver == "" {
			return "", "", fmt.Errorf("webhook url is not configured in channel(%d)", channel.Id)
		}
		extension = marshalNotificationExtension(WebhookNotificationExtension{
			Headers: cfg.Headers,
		})
		return receiver, extension, nil
	case model.AlertNotifyChannelWeCom:
		cfg := parseWeComChannelConfig(channel.Config)
		receiver = strings.TrimSpace(cfg.WebhookURL)
		if receiver == "" {
			return "", "", fmt.Errorf("wecom webhook_url is not configured in channel(%d)", channel.Id)
		}
		return receiver, "", nil
	case model.AlertNotifyChannelFeishu:
		cfg := parseFeishuChannelConfig(channel.Config)
		receiver = strings.TrimSpace(cfg.WebhookURL)
		if receiver == "" {
			return "", "", fmt.Errorf("feishu webhook_url is not configured in channel(%d)", channel.Id)
		}
		extension = marshalNotificationExtension(FeishuNotificationExtension{
			Secret: cfg.Secret,
		})
		return receiver, extension, nil
	default:
		return "", "", fmt.Errorf("channel type %d is not supported in channel(%d)", channel.ChannelType, channel.Id)
	}
}

func (n *Manager) DispatchPending(ctx context.Context) error {
	now := time.Now()
	items, err := n.factory.Alert().Notification().ListPendingDue(ctx, now, 100)
	if err != nil {
		klog.Errorf("failed to list pending notifications: %v", err)
		return err
	}
	if len(items) == 0 {
		klog.V(1).Infof("no pending alert notifications to dispatch")
		return nil
	}

	// 一次性查询所有关联规则，避免逐条查库；规则不存在或已禁用时不再发送
	ruleIDs := make([]int64, 0, len(items))
	seen := make(map[int64]struct{}, len(items))
	for i := range items {
		ruleID := items[i].RuleId
		if _, ok := seen[ruleID]; ok {
			continue
		}
		seen[ruleID] = struct{}{}
		ruleIDs = append(ruleIDs, ruleID)
	}

	rules, err := n.factory.Alert().Rule().List(ctx, db.WithIDIn(ruleIDs...))
	if err != nil {
		klog.Errorf("failed to list alert rules for pending notifications: %v", err)
		return err
	}
	ruleByID := make(map[int64]model.AlertRule, len(rules))
	for i := range rules {
		ruleByID[rules[i].Id] = rules[i]
	}

	for i := range items {
		item := items[i]
		rule, ok := ruleByID[item.RuleId]
		if !ok || !rule.Enabled {
			if err = n.factory.Alert().Notification().Update(ctx, item.Id, item.ResourceVersion, map[string]interface{}{
				"status":    model.AlertNotificationStatusFailed,
				"error_msg": "alert rule disabled or deleted",
			}); err != nil {
				klog.Errorf("failed to mark alert notification(%d) as failed: %v", item.Id, err)
			}
			continue
		}

		// 聚合批次按规则 notify_group_interval 节流：距上次成功发送不足间隔则保持 pending，等待下轮调度再判
		if item.GroupKey != "" {
			interval := NormalizeGroupInterval(rule.NotifyGroupInterval)
			latest, latestErr := n.factory.Alert().Notification().GetLatestSentByGroupKey(ctx, item.GroupKey)
			if latestErr != nil {
				klog.Errorf("failed to get latest sent notification for group(%s): %v", item.GroupKey, latestErr)
			}
			if latest != nil && latest.SentAt != nil && now.Sub(*latest.SentAt) < time.Duration(interval)*time.Second {
				klog.V(2).Infof("skip dispatching alert notification(%d) group(%s): within group interval %ds (last sent at %s)",
					item.Id, item.GroupKey, interval, latest.SentAt.Format(notificationTimeLayout))
				continue
			}
		}

		if err = n.dispatchOne(ctx, &item); err != nil {
			klog.Errorf("failed to dispatch alert notification(%d): %v", item.Id, err)
		}
	}
	return nil
}

func (n *Manager) dispatchOne(ctx context.Context, item *model.AlertNotification) error {
	// Atomically claim this notification to prevent concurrent duplicate sends.
	// The optimistic-lock update increments resource_version; if another
	// dispatcher already claimed it, RowsAffected is 0 and we skip.
	if err := n.factory.Alert().Notification().Update(ctx, item.Id, item.ResourceVersion, map[string]interface{}{
		"retry_count": item.RetryCount + 1,
	}); err != nil {
		return nil
	}

	sendErr := sendByChannel(item)
	if sendErr != nil {
		klog.Errorf("failed to send notification(%d) via channel type %d: %v", item.Id, item.Channel, sendErr)
	}

	updates := map[string]interface{}{}
	if sendErr == nil {
		updates["status"] = model.AlertNotificationStatusSuccess
		updates["error_msg"] = ""
		updates["sent_at"] = time.Now()
	} else {
		updates["error_msg"] = sendErr.Error()
		if item.RetryCount+1 >= maxNotifyRetry {
			updates["status"] = model.AlertNotificationStatusFailed
		}
	}
	// Use item.ResourceVersion+1 because the claim update already incremented it (optimistic lock).
	return n.factory.Alert().Notification().Update(ctx, item.Id, item.ResourceVersion+1, updates)
}

func sendByChannel(item *model.AlertNotification) error {
	switch item.Channel {
	case model.AlertNotifyChannelEmail:
		return sendEmail(item)
	case model.AlertNotifyChannelDingTalk:
		return sendDingTalk(item)
	case model.AlertNotifyChannelWeCom:
		return sendWeCom(item)
	case model.AlertNotifyChannelWebhook:
		return sendWebhook(item)
	case model.AlertNotifyChannelFeishu:
		return sendFeishu(item)
	default:
		return fmt.Errorf("unsupported notify channel: %d", item.Channel)
	}
}

func sendEmail(item *model.AlertNotification) error {
	_ = item
	return fmt.Errorf("email notification is not implemented")
}
