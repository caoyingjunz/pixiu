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

package model

import (
	"strings"
	"time"

	"github.com/caoyingjunz/pixiu/pkg/db/model/pixiu"
)

const (
	QuotaSubjectUser   = "user"
	QuotaSubjectAgent  = "agent"
	QuotaSubjectGlobal = "global"

	QuotaPeriodDaily   = "daily"
	QuotaPeriodMonthly = "monthly"
	// QuotaPeriodOnce 表示不按周期重置的一次性总额度。
	QuotaPeriodOnce = "once"
)

func init() {
	register(&AiopsQuota{})
}

// AiopsQuota stores token quota and accumulated usage for a subject
// (user / agent / global). One row per (subject_type, subject_id); absence of a
// row means unlimited.
type AiopsQuota struct {
	pixiu.Model

	SubjectType string     `gorm:"column:subject_type;type:varchar(16);not null;default:'user';uniqueIndex:uk_aiops_quotas_subject" json:"subject_type"`
	SubjectId   int64      `gorm:"column:subject_id;not null;default:0;uniqueIndex:uk_aiops_quotas_subject" json:"subject_id"`
	Period      string     `gorm:"column:period;type:varchar(16);not null;default:'monthly'" json:"period"`
	TokenLimit  int64      `gorm:"column:token_limit;type:bigint;not null;default:0" json:"token_limit"`
	UsedTokens  int64      `gorm:"column:used_tokens;type:bigint;not null;default:0" json:"used_tokens"`
	Enabled     bool       `gorm:"column:enabled;not null" json:"enabled"`
	ResetAt     *time.Time `gorm:"column:reset_at" json:"reset_at,omitempty"`
	Description string     `gorm:"column:description;type:text" json:"description"`
}

func (AiopsQuota) TableName() string {
	return "aiops_quotas"
}

// NormalizeQuotaSubjectType trims and lowercases a subject type. Unknown values
// return an empty string so callers can reject them.
func NormalizeQuotaSubjectType(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case QuotaSubjectUser:
		return QuotaSubjectUser
	case QuotaSubjectAgent:
		return QuotaSubjectAgent
	case QuotaSubjectGlobal:
		return QuotaSubjectGlobal
	default:
		return ""
	}
}

// NormalizeQuotaPeriod maps period aliases to canonical values; empty defaults
// to monthly and unknown values fall back to monthly.
func NormalizeQuotaPeriod(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case QuotaPeriodDaily, "day":
		return QuotaPeriodDaily
	case QuotaPeriodOnce, "total":
		return QuotaPeriodOnce
	case "", QuotaPeriodMonthly, "month":
		return QuotaPeriodMonthly
	default:
		return QuotaPeriodMonthly
	}
}

// NextQuotaReset returns the next reset boundary for a period relative to now.
// QuotaPeriodOnce never resets and returns nil.
func NextQuotaReset(period string, now time.Time) *time.Time {
	switch NormalizeQuotaPeriod(period) {
	case QuotaPeriodOnce:
		return nil
	case QuotaPeriodMonthly:
		next := time.Date(now.Year(), now.Month()+1, 1, 0, 0, 0, 0, now.Location())
		return &next
	default:
		next := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, now.Location())
		return &next
	}
}
