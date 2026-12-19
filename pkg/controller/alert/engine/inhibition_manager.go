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
	"encoding/json"
	"strconv"
	"strings"

	"github.com/caoyingjunz/pixiu/pkg/controller/alert/labelmap"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
)

type InhibitionManager struct {
	factory db.ShareDaoFactory
}

func NewInhibitionManager(factory db.ShareDaoFactory) *InhibitionManager {
	return &InhibitionManager{factory: factory}
}

func (i *InhibitionManager) LoadEnabled(ctx context.Context) ([]model.AlertInhibition, error) {
	return i.factory.Alert().Inhibition().List(ctx, db.WithEnabled(true))
}

// BuildTargetLabels 构造告警目标（规则 + 样本）的标签集合；静默与抑制规则共用同一口径。
func BuildTargetLabels(rule *model.AlertRule, sample MetricSample) map[string]string {
	labels := map[string]string{
		"resource_type": sample.ResourceType,
		"resource_name": sample.ResourceName,
		"namespace":     sample.Namespace,
	}
	if rule != nil {
		labels["rule_id"] = strconv.FormatInt(rule.Id, 10)
		labels["rule_name"] = rule.Name
		if promQl := GetRulePromQl(rule); promQl != "" {
			labels["prom_ql"] = promQl
		}
	}
	for key, value := range sample.Labels {
		labels[key] = value
	}
	return labels
}

// BuildInhibitionEventLabels 构造活跃事件（抑制源）的标签集合，用于匹配抑制规则的 source_match_labels。
// 说明：provider.go 中已有 BuildEventLabels(rule, sampleLabels) 用于构建事件标签字符串，此处命名避让。
func BuildInhibitionEventLabels(event *model.AlertEvent) map[string]string {
	labels := map[string]string{}
	if event == nil {
		return labels
	}
	labels["rule_id"] = strconv.FormatInt(event.RuleId, 10)
	labels["rule_name"] = event.RuleName
	labels["resource_type"] = event.ResourceType
	labels["resource_name"] = event.ResourceName
	labels["namespace"] = event.ResourceNamespace
	for key, value := range labelmap.Decode(event.Labels) {
		labels[key] = value
	}
	return labels
}

// MatchInhibition 判断源事件标签与目标标签是否命中抑制规则：
// source_match_labels / target_match_labels 必须是非空 JSON 对象且全部 key=value 命中；
// equal_labels 中的每个标签在源/目标两侧都必须非空且相等。
func MatchInhibition(inh *model.AlertInhibition, sourceLabels, targetLabels map[string]string) bool {
	if inh == nil || !inh.Enabled {
		return false
	}
	sourceMatch, ok := parseInhibitionMatchLabels(inh.SourceMatchLabels)
	if !ok {
		return false
	}
	targetMatch, ok := parseInhibitionMatchLabels(inh.TargetMatchLabels)
	if !ok {
		return false
	}

	for key, expected := range sourceMatch {
		if sourceLabels[key] != expected {
			return false
		}
	}
	for key, expected := range targetMatch {
		if targetLabels[key] != expected {
			return false
		}
	}
	for _, key := range splitInhibitionEqualLabels(inh.EqualLabels) {
		sourceValue := sourceLabels[key]
		targetValue := targetLabels[key]
		if sourceValue == "" || targetValue == "" || sourceValue != targetValue {
			return false
		}
	}
	return true
}

// IsInhibited 遍历当前 firing 的活跃事件作为抑制源，跳过目标自身，命中任一条抑制规则即返回规则名。
func (i *InhibitionManager) IsInhibited(inhibitions []model.AlertInhibition, activeEvents []model.AlertEvent, targetLabels map[string]string, targetRuleID int64, targetResourceType, targetResourceName string) (string, bool) {
	if len(inhibitions) == 0 || len(activeEvents) == 0 {
		return "", false
	}
	for j := range activeEvents {
		event := &activeEvents[j]
		// 跳过告警自身，避免自己抑制自己
		if event.RuleId == targetRuleID &&
			event.ResourceType == targetResourceType &&
			event.ResourceName == targetResourceName {
			continue
		}
		sourceLabels := BuildInhibitionEventLabels(event)
		for k := range inhibitions {
			if MatchInhibition(&inhibitions[k], sourceLabels, targetLabels) {
				return inhibitions[k].Name, true
			}
		}
	}
	return "", false
}

// parseInhibitionMatchLabels 解析匹配标签 JSON；空串、非法 JSON、空对象均视为无效，避免误抑制。
func parseInhibitionMatchLabels(raw string) (map[string]string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, false
	}
	values := map[string]string{}
	if err := json.Unmarshal([]byte(raw), &values); err != nil {
		return nil, false
	}
	if len(values) == 0 {
		return nil, false
	}
	return values, true
}

// splitInhibitionEqualLabels 按逗号切分 equal_labels 并去除空白项。
func splitInhibitionEqualLabels(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		out = append(out, part)
	}
	return out
}
