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

package types

import "time"

type AiopsQuota struct {
	PixiuMeta `json:",inline"`
	TimeMeta  `json:",inline"`

	SubjectType string     `json:"subject_type"`
	SubjectId   int64      `json:"subject_id"`
	Period      string     `json:"period"`
	TokenLimit  int64      `json:"token_limit"`
	UsedTokens  int64      `json:"used_tokens"`
	Enabled     bool       `json:"enabled"`
	ResetAt     *time.Time `json:"reset_at,omitempty"`
	Description string     `json:"description"`
}

type UpsertAiopsQuotaRequest struct {
	SubjectType string  `json:"subject_type" binding:"required"`
	SubjectId   int64   `json:"subject_id"`
	Period      string  `json:"period"`
	TokenLimit  int64   `json:"token_limit"`
	UsedTokens  *int64  `json:"used_tokens"`
	Enabled     *bool   `json:"enabled"`
	Description *string `json:"description"`
}
