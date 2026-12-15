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

type CreateKbDocumentRequest struct {
	Title          string `json:"title" binding:"required"`
	Category       string `json:"category"`
	Tags           string `json:"tags"`
	Source         string `json:"source"`
	Content        string `json:"content"`
	Enabled        *bool  `json:"enabled"`
	AccountId      int64  `json:"account_id"`
	EmbeddingModel string `json:"embedding_model"`
}

type UpdateKbDocumentRequest struct {
	PixiuMeta `json:",inline"`

	Title          string `json:"title" binding:"required"`
	Category       string `json:"category"`
	Tags           string `json:"tags"`
	Source         string `json:"source"`
	Content        string `json:"content"`
	Enabled        *bool  `json:"enabled"`
	AccountId      int64  `json:"account_id"`
	EmbeddingModel string `json:"embedding_model"`
}

type AiopsKbDocument struct {
	PixiuMeta `json:",inline"`
	TimeMeta  `json:",inline"`

	Title      string `json:"title"`
	Category   string `json:"category"`
	Tags       string `json:"tags"`
	Source     string `json:"source"`
	Content    string `json:"content"`
	Enabled    bool   `json:"enabled"`
	ChunkCount int    `json:"chunk_count"`
	Status     string `json:"status"`
	UserId     int64  `json:"user_id"`
	Extension  string `json:"extension"`
}
