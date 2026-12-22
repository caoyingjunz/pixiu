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

// Package scenario implements builtin AIOps scenario agents (inspection,
// alert analysis) that are driven by cron jobs and alert engine hooks.
package scenario

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"k8s.io/klog/v2"

	agentruntime "github.com/caoyingjunz/pixiu/pkg/aiops/agent"
	controllerutil "github.com/caoyingjunz/pixiu/pkg/controller/util"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/types"
)

const (
	// alertAnalysisAgentName must match the builtin agent seeded by the agent controller.
	alertAnalysisAgentName = "alert_analysis"

	alertAnalysisCooldown        = 10 * time.Minute
	alertAnalysisTimeout         = 2 * time.Minute
	alertAnalysisMaxFingerprints = 4096
)

var (
	// ErrAlertEventNotFound is returned when manual analysis targets a missing event.
	ErrAlertEventNotFound = errors.New("告警事件不存在")
	// ErrAlertAnalysisInProgress is returned when the same event is already being analyzed.
	ErrAlertAnalysisInProgress = errors.New("该告警正在分析中，请稍候")
)

// BuiltinRunner executes a builtin scenario agent on behalf of the platform.
type BuiltinRunner interface {
	RunBuiltin(ctx context.Context, name, input, triggerType, triggerRef, extraContext string, emit func(*types.AiopsStreamEvent) error) (*agentruntime.RunResult, error)
}

// AlertAnalyzer enriches fired alert events with an AI summary written back
// to alert_events.analysis_result. Same-fingerprint events within the cooldown
// window are skipped to reduce duplicate analysis.
type AlertAnalyzer struct {
	runner  BuiltinRunner
	factory db.ShareDaoFactory

	mu             sync.Mutex
	inflight       map[string]struct{}
	recent         map[string]time.Time
	manualInflight map[int64]struct{}
}

func NewAlertAnalyzer(runner BuiltinRunner, factory db.ShareDaoFactory) *AlertAnalyzer {
	return &AlertAnalyzer{
		runner:         runner,
		factory:        factory,
		inflight:       make(map[string]struct{}),
		recent:         make(map[string]time.Time),
		manualInflight: make(map[int64]struct{}),
	}
}

// AnalyzeEvent is invoked asynchronously by the alert engine after a new
// event is created. It blocks until the analysis finishes or fails.
func (a *AlertAnalyzer) AnalyzeEvent(ctx context.Context, event *model.AlertEvent) error {
	if a == nil || a.runner == nil || a.factory == nil || event == nil {
		return nil
	}
	if event.Id <= 0 || strings.TrimSpace(event.AnalysisResult) != "" {
		return nil
	}
	rule, ruleErr := a.factory.Alert().Rule().Get(ctx, event.RuleId)
	if ruleErr != nil {
		klog.Errorf("failed to load alert rule(%d) for ai analysis: %v", event.RuleId, ruleErr)
		return nil
	}
	if rule == nil || !rule.AiAnalysisEnabled {
		klog.V(2).Infof("skip alert analysis for event(%d): rule %d ai analysis disabled", event.Id, event.RuleId)
		return nil
	}
	cooldown := alertAnalysisCooldown
	policy, err := a.factory.Aiops().AlertPolicy().Get(ctx)
	if err != nil {
		klog.Warningf("failed to load alert policy, using defaults: %v", err)
		policy = nil
	}
	if policy != nil {
		if !policy.Enabled {
			klog.V(2).Infof("skip alert analysis for event(%d): alert AI policy disabled", event.Id)
			return nil
		}
		if policy.CooldownWindow > 0 {
			cooldown = time.Duration(policy.CooldownWindow) * time.Second
		}
	}
	fingerprint := alertFingerprint(event)
	if !a.acquire(fingerprint, cooldown) {
		klog.V(2).Infof("skip alert analysis for event(%d): fingerprint %s in cooldown or inflight", event.Id, fingerprint)
		return nil
	}
	defer a.release(fingerprint, cooldown)

	if _, err := a.executeAnalysis(ctx, event, "alert", nil); err != nil {
		return err
	}
	return nil
}

// AnalyzeEventManual triggers a manual AI analysis for an alert event.
// Unlike the automatic hook it ignores the rule AI switch, global policy,
// cooldown and existing result, and only guards against concurrent runs on
// the same event. The result overwrites alert_events.analysis_result.
func (a *AlertAnalyzer) AnalyzeEventManual(
	ctx context.Context,
	eventID int64,
	emit func(*types.AiopsStreamEvent) error,
) (*agentruntime.RunResult, error) {
	if a == nil || a.runner == nil || a.factory == nil {
		return nil, fmt.Errorf("alert analyzer is not initialized")
	}
	if err := controllerutil.CheckAdmin(ctx); err != nil {
		return nil, err
	}
	event, err := a.factory.Alert().Event().Get(ctx, eventID)
	if err != nil {
		return nil, fmt.Errorf("get alert event(%d): %w", eventID, err)
	}
	if event == nil {
		return nil, ErrAlertEventNotFound
	}
	if !a.acquireManual(eventID) {
		return nil, ErrAlertAnalysisInProgress
	}
	defer a.releaseManual(eventID)
	return a.executeAnalysis(ctx, event, "manual", emit)
}

func (a *AlertAnalyzer) executeAnalysis(
	ctx context.Context,
	event *model.AlertEvent,
	triggerType string,
	emit func(*types.AiopsStreamEvent) error,
) (*agentruntime.RunResult, error) {
	runCtx, cancel := context.WithTimeout(ctx, alertAnalysisTimeout)
	defer cancel()

	result, err := a.runner.RunBuiltin(
		runCtx,
		alertAnalysisAgentName,
		buildAlertAnalysisInput(event),
		triggerType,
		fmt.Sprintf("alert_event:%d", event.Id),
		"",
		emit,
	)
	if err != nil {
		return result, fmt.Errorf("run alert analysis agent for event(%d): %w", event.Id, err)
	}
	if result == nil {
		return nil, fmt.Errorf("alert analysis agent returned empty result for event(%d)", event.Id)
	}
	summary := strings.TrimSpace(result.Text)
	if summary == "" {
		klog.Warningf("alert analysis agent returned empty text for event(%d)", event.Id)
		if triggerType == "manual" {
			return result, fmt.Errorf("alert analysis agent returned empty result for event(%d)", event.Id)
		}
		return result, nil
	}
	if err = a.factory.Alert().Event().UpdateWithoutVersion(runCtx, event.Id, map[string]interface{}{
		"analysis_result": summary,
	}); err != nil {
		return result, fmt.Errorf("save ai summary for event(%d): %w", event.Id, err)
	}
	klog.V(2).Infof("saved ai summary for alert event(%d)", event.Id)
	return result, nil
}

func (a *AlertAnalyzer) acquire(fingerprint string, cooldown time.Duration) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.inflight[fingerprint]; ok {
		return false
	}
	if last, ok := a.recent[fingerprint]; ok && time.Since(last) < cooldown {
		return false
	}
	a.inflight[fingerprint] = struct{}{}
	return true
}

func (a *AlertAnalyzer) release(fingerprint string, cooldown time.Duration) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.inflight, fingerprint)
	a.recent[fingerprint] = time.Now()
	a.pruneLocked(cooldown)
}

func (a *AlertAnalyzer) acquireManual(eventID int64) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.manualInflight[eventID]; ok {
		return false
	}
	a.manualInflight[eventID] = struct{}{}
	return true
}

func (a *AlertAnalyzer) releaseManual(eventID int64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.manualInflight, eventID)
}

func (a *AlertAnalyzer) pruneLocked(cooldown time.Duration) {
	if len(a.recent) <= alertAnalysisMaxFingerprints {
		return
	}
	now := time.Now()
	for key, last := range a.recent {
		if now.Sub(last) >= cooldown {
			delete(a.recent, key)
		}
	}
	if len(a.recent) <= alertAnalysisMaxFingerprints {
		return
	}
	var oldestKey string
	var oldestTime time.Time
	first := true
	for key, last := range a.recent {
		if first || last.Before(oldestTime) {
			oldestKey = key
			oldestTime = last
			first = false
		}
	}
	if oldestKey != "" {
		delete(a.recent, oldestKey)
	}
}

func alertFingerprint(event *model.AlertEvent) string {
	return fmt.Sprintf("%d|%d|%s|%s|%s",
		event.RuleId,
		event.ClusterId,
		event.ResourceType,
		event.ResourceNamespace,
		event.ResourceName,
	)
}

func buildAlertAnalysisInput(event *model.AlertEvent) string {
	var b strings.Builder
	b.WriteString("告警事件已触发，请分析该告警并输出排查建议。\n")
	fmt.Fprintf(&b, "- 事件ID: %d\n", event.Id)
	fmt.Fprintf(&b, "- 规则: %s (ID=%d)\n", event.RuleName, event.RuleId)
	fmt.Fprintf(&b, "- 严重级别: %s\n", alertSeverityLabel(event.Severity))
	fmt.Fprintf(&b, "- 资源类型: %s\n", event.ResourceType)
	fmt.Fprintf(&b, "- 资源命名空间: %s\n", event.ResourceNamespace)
	fmt.Fprintf(&b, "- 资源名称: %s\n", event.ResourceName)
	fmt.Fprintf(&b, "- 集群ID: %d\n", event.ClusterId)
	fmt.Fprintf(&b, "- 触发值: %s\n", event.TriggerValue)
	if expr := strings.TrimSpace(event.TriggerExpr); expr != "" {
		fmt.Fprintf(&b, "- 触发表达式: %s\n", expr)
	}
	if labels := strings.TrimSpace(event.Labels); labels != "" {
		fmt.Fprintf(&b, "- 标签: %s\n", labels)
	}
	if annotations := strings.TrimSpace(event.Annotations); annotations != "" {
		fmt.Fprintf(&b, "- 注解: %s\n", annotations)
	}
	return b.String()
}

func alertSeverityLabel(severity model.AlertSeverity) string {
	switch severity {
	case model.AlertSeverityInfo:
		return "info"
	case model.AlertSeverityWarning:
		return "warning"
	case model.AlertSeverityCritical:
		return "critical"
	case model.AlertSeverityEmergency:
		return "emergency"
	default:
		return fmt.Sprintf("unknown(%d)", severity)
	}
}
