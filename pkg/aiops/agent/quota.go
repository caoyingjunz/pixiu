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

package agent

import (
	"context"
	"fmt"
	"time"

	"k8s.io/klog/v2"

	"github.com/caoyingjunz/pixiu/pkg/db/model"
)

// loadRunQuotas loads enabled token quotas applicable to one run: the user's
// own quota, the agent's quota and the global quota. Subjects without a quota
// row are unlimited.
func (r *Runtime) loadRunQuotas(ctx context.Context, userId, agentId int64) []*model.AiopsQuota {
	quotaDAO := r.factory.Aiops().Quota()
	if quotaDAO == nil {
		return nil
	}
	subjects := []struct {
		subjectType string
		subjectId   int64
	}{
		{model.QuotaSubjectUser, userId},
		{model.QuotaSubjectAgent, agentId},
		{model.QuotaSubjectGlobal, 0},
	}
	now := time.Now()
	quotas := make([]*model.AiopsQuota, 0, len(subjects))
	for _, subject := range subjects {
		if subject.subjectId <= 0 && subject.subjectType != model.QuotaSubjectGlobal {
			continue
		}
		quota, err := quotaDAO.GetBySubject(ctx, subject.subjectType, subject.subjectId)
		if err != nil {
			klog.Errorf("failed to load aiops quota for %s(%d): %v", subject.subjectType, subject.subjectId, err)
			continue
		}
		if quota == nil || !quota.Enabled || quota.TokenLimit <= 0 {
			continue
		}
		r.refreshQuotaPeriod(ctx, quota, now)
		quotas = append(quotas, quota)
	}
	return quotas
}

// checkQuotasBeforeCall refreshes due periods and rejects calls once any quota
// has reached its limit.
func (r *Runtime) checkQuotasBeforeCall(ctx context.Context, quotas []*model.AiopsQuota) error {
	now := time.Now()
	for _, quota := range quotas {
		if quota == nil {
			continue
		}
		r.refreshQuotaPeriod(ctx, quota, now)
		if quota.TokenLimit > 0 && quota.UsedTokens >= quota.TokenLimit {
			return quotaExceededError(quota)
		}
	}
	return nil
}

// recordQuotaUsage accumulates usage into every applicable quota and returns a
// quota error when a limit has been exceeded by this call.
func (r *Runtime) recordQuotaUsage(ctx context.Context, quotas []*model.AiopsQuota, tokens int64) error {
	if tokens <= 0 {
		return nil
	}
	quotaDAO := r.factory.Aiops().Quota()
	var exceeded error
	for _, quota := range quotas {
		if quota == nil {
			continue
		}
		quota.UsedTokens += tokens
		if quotaDAO != nil && quota.Id > 0 {
			if err := quotaDAO.AddUsage(ctx, quota.Id, tokens); err != nil {
				klog.Errorf("failed to add aiops quota(%d) usage %d: %v", quota.Id, tokens, err)
			}
		}
		if quota.TokenLimit > 0 && quota.UsedTokens > quota.TokenLimit && exceeded == nil {
			exceeded = quotaExceededError(quota)
		}
	}
	return exceeded
}

// refreshQuotaPeriod lazily resets used_tokens when the current period has
// elapsed. One-time quotas (period=once) never reset.
func (r *Runtime) refreshQuotaPeriod(ctx context.Context, quota *model.AiopsQuota, now time.Time) {
	if quota == nil {
		return
	}
	period := model.NormalizeQuotaPeriod(quota.Period)
	if period == model.QuotaPeriodOnce {
		return
	}
	if quota.ResetAt != nil && now.Before(*quota.ResetAt) {
		return
	}
	next := model.NextQuotaReset(period, now)
	if quotaDAO := r.factory.Aiops().Quota(); quotaDAO != nil && quota.Id > 0 {
		if err := quotaDAO.ResetUsage(ctx, quota.Id, next); err != nil {
			klog.Errorf("failed to reset aiops quota(%d) usage: %v", quota.Id, err)
		}
	}
	quota.UsedTokens = 0
	quota.ResetAt = next
}

func quotaExceededError(quota *model.AiopsQuota) error {
	return fmt.Errorf("%w: %s/%d token quota exceeded (used %d, limit %d, period %s)",
		ErrQuotaExceeded, quota.SubjectType, quota.SubjectId, quota.UsedTokens, quota.TokenLimit,
		model.NormalizeQuotaPeriod(quota.Period))
}
