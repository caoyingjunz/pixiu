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

package engine

import (
	"context"
	"time"

	"k8s.io/klog/v2"

	"github.com/caoyingjunz/pixiu/pkg/controller/alert/notify"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
)

type Manager struct {
	factory  db.ShareDaoFactory
	provider MetricProvider
	eval     *Evaluator
	trigger  *Trigger
	silence  *SilenceManager
	inhibit  *InhibitionManager
	notify   *notify.Manager
}

func NewManager(factory db.ShareDaoFactory, provider MetricProvider) *Manager {
	notifyManager := notify.NewManager(factory)
	return &Manager{
		factory:  factory,
		provider: provider,
		eval:     NewEvaluator(),
		trigger:  NewTrigger(factory, notifyManager),
		silence:  NewSilenceManager(factory),
		inhibit:  NewInhibitionManager(factory),
		notify:   notifyManager,
	}
}

func (m *Manager) Run(ctx context.Context) error {
	rules, err := m.factory.Alert().Rule().List(ctx, db.WithEnabled(true))
	if err != nil {
		return err
	}

	for i := range rules {
		rule := rules[i]
		if err = m.EvaluateRule(ctx, &rule); err != nil {
			klog.Errorf("failed to evaluate alert rule(%d:%s): %v", rule.Id, rule.Name, err)
		}
	}

	return m.DispatchPending(ctx)
}

func (m *Manager) EvaluateRule(ctx context.Context, rule *model.AlertRule) error {
	// 兜底：worker 快照中的规则可能已被删除或禁用，评估前回查最新状态
	current, err := m.factory.Alert().Rule().Get(ctx, rule.Id)
	if err != nil {
		klog.Errorf("failed to get alert rule(%d:%s): %v", rule.Id, rule.Name, err)
		return err
	}
	if current == nil || !current.Enabled {
		klog.V(2).Infof("skip evaluating alert rule(%d:%s): rule deleted or disabled", rule.Id, rule.Name)
		return nil
	}

	silences, err := m.silence.LoadActive(ctx, time.Now())
	if err != nil {
		klog.Errorf("failed to load active alert silences: %v", err)
	}

	var inhibitions []model.AlertInhibition
	if loaded, lErr := m.inhibit.LoadEnabled(ctx); lErr != nil {
		klog.Errorf("failed to load enabled alert inhibitions: %v", lErr)
	} else {
		inhibitions = loaded
	}

	// 仅配置了启用中的抑制规则时才需要拉取活跃事件作为抑制源
	var activeEvents []model.AlertEvent
	if len(inhibitions) > 0 {
		activeEvents, err = m.factory.Alert().Event().List(ctx,
			db.WithAlertEventStatus(model.AlertEventStatusFiring))
		if err != nil {
			klog.Errorf("failed to list firing alert events for inhibition: %v", err)
			activeEvents = nil
		}
	}
	return m.evaluateRule(ctx, rule, silences, inhibitions, activeEvents)
}

func (m *Manager) DispatchPending(ctx context.Context) error {
	if err := m.notify.DispatchPending(ctx); err != nil {
		klog.Errorf("failed to dispatch pending alert notifications: %v", err)
		return err
	}
	return nil
}

func (m *Manager) evaluateRule(ctx context.Context, rule *model.AlertRule, silences []model.AlertSilence, inhibitions []model.AlertInhibition, activeEvents []model.AlertEvent) error {
	// 查到之后按哪几档规则判、判出来算多严重
	triggers := ListAlertTriggers(rule)
	if len(triggers) == 0 {
		klog.V(2).Infof("skip evaluating alert rule(%d:%s): no valid triggers in rule_config", rule.Id, rule.Name)
		return nil
	}

	samples, err := m.provider.Query(ctx, rule)
	if err != nil {
		klog.Errorf("failed to query metrics for rule(%d:%s): %v", rule.Id, rule.Name, err)
		return err
	}
	if len(samples) == 0 {
		klog.V(2).Infof("alert rule(%d:%s): query returned no samples (datasource=%d rule_type=%d), checking firing events for recovery",
			rule.Id, rule.Name, rule.DatasourceId, rule.RuleType)
	}

	// 恢复宽限只受 duration 影响：取所有 trigger 中最大的 duration，其余字段用首个 trigger 即可
	recoveryTrigger := triggers[0]
	for _, trigger := range triggers {
		if trigger.Duration > recoveryTrigger.Duration {
			recoveryTrigger.Duration = trigger.Duration
		}
	}

	klog.V(4).Infof("evaluating alert rule(%d:%s): triggers=%d samples=%d", rule.Id, rule.Name, len(triggers), len(samples))

	now := time.Now()
	activeKeys := make(map[string]struct{})
	allSampleKeys := make(map[string]struct{})
	sampleMatched := make([]bool, len(samples))

	for _, trigger := range triggers {
		ruleCopy := *rule
		ruleCopy.Duration = trigger.Duration

		for i, sample := range samples {
			resourceType, resourceName := resolveResource(sample, trigger)
			key := alertResourceKey(resourceType, resourceName)
			allSampleKeys[key] = struct{}{}

			matched := m.eval.MatchExpr(ruleCopy.RuleType, trigger.Condition, sample.Value)
			if !matched {
				continue
			}
			// 命中任一 trigger 的样本即视为条件仍成立（含被静默/非生效时间/抑制跳过的样本），
			// 后续不做未匹配恢复；多档条件时不再因其他档不匹配而误恢复。
			sampleMatched[i] = true
			activeKeys[key] = struct{}{}

			// 静默告警，则忽略
			if m.silence.IsSilenced(silences, &ruleCopy, sample) {
				klog.Infof("skip firing alert rule(%d:%s) by silence", rule.Id, rule.Name)
				continue
			}
			// 不在指定时间周期内则忽略
			if !IsWithinEffectiveTime(&ruleCopy, now) {
				klog.Infof("skip firing alert rule(%d:%s) value(%s): outside effective time window", rule.Id, rule.Name, sample.Value)
				continue
			}
			// 抑制规则：命中抑制时跳过本次触发/通知；样本已计入 activeKeys，
			// 抑制期间既有 firing 事件不会被恢复（保持 firing，也不产生 repeat 通知），
			// 即抑制语义仅作用于新触发与通知，不关闭已存在事件。
			if len(inhibitions) > 0 {
				targetLabels := BuildTargetLabels(&ruleCopy, sample)
				if name, inhibited := m.inhibit.IsInhibited(inhibitions, activeEvents, targetLabels, rule.Id, resourceType, resourceName); inhibited {
					klog.Infof("skip firing alert rule(%d:%s) resource(%s/%s): inhibited by %s",
						rule.Id, rule.Name, resourceType, resourceName, name)
					continue
				}
			}
			klog.V(2).Infof("firing alert rule(%d:%s) value(%s) condition(%s) severity(%d)", rule.Id, rule.Name, sample.Value, formatTriggerExpr(trigger), trigger.Severity)
			// 告警和推送入库
			if err = m.trigger.Fire(ctx, &ruleCopy, sample, trigger); err != nil {
				return err
			}
		}
	}

	// 未被任何 trigger 命中的样本，按最大 duration 的 trigger 做一次恢复判定
	for i, sample := range samples {
		if sampleMatched[i] {
			continue
		}
		klog.V(2).Infof("alert rule(%d:%s) value(%s) does not match any condition, attempting recovery", rule.Id, rule.Name, sample.Value)
		if err = m.trigger.Recover(ctx, rule, sample, recoveryTrigger); err != nil {
			return err
		}
	}

	// 序列消失恢复：PromQL 自带阈值（如 `... > 0`）时，条件恢复后序列会直接从结果集中消失，
	// 不会进入上面的未匹配样本分支，因此需要反查当前 firing 事件做恢复。
	firingEvents, err := m.factory.Alert().Event().List(ctx,
		db.WithAlertRuleId(rule.Id),
		db.WithAlertEventStatus(model.AlertEventStatusFiring))
	if err != nil {
		klog.Errorf("failed to list firing alert events for rule(%d:%s): %v", rule.Id, rule.Name, err)
		return err
	}
	for i := range firingEvents {
		event := &firingEvents[i]
		resourceType := event.ResourceType
		if resourceType == "" {
			resourceType = "metric"
		}
		if _, ok := allSampleKeys[alertResourceKey(resourceType, event.ResourceName)]; ok {
			continue
		}
		klog.V(1).Infof("alert rule(%d:%s) resource(%s/%s): series disappeared from query result, attempting recovery for event(%d)",
			rule.Id, rule.Name, resourceType, event.ResourceName, event.Id)
		sample := MetricSample{
			ResourceType: event.ResourceType,
			ResourceName: event.ResourceName,
			Namespace:    event.ResourceNamespace,
		}
		if err = m.trigger.Recover(ctx, rule, sample, recoveryTrigger); err != nil {
			return err
		}
	}

	klog.V(4).Infof("alert rule(%d:%s): active keys=%d, sample keys=%d", rule.Id, rule.Name, len(activeKeys), len(allSampleKeys))
	return nil
}
