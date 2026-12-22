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

type SQLImportRequest struct {
	Engine       string `json:"engine" binding:"required,oneof=mysql postgres"`
	DatasourceID int64  `json:"datasourceId" binding:"required,min=1"`
	Database     string `json:"database" binding:"required,max=128"`
	Filename     string `json:"filename" binding:"max=255"`
	SizeBytes    int64  `json:"sizeBytes" binding:"min=0"`
}

type SQLImportResultItem struct {
	Index     int                       `json:"index"`
	StartLine int                       `json:"startLine"`
	Ok        bool                      `json:"ok"`
	Error     string                    `json:"error,omitempty"`
	Result    *SQLImportStatementResult `json:"result,omitempty"`
}

type SQLImportStatementResult struct {
	AffectedRows int64  `json:"affectedRows"`
	DurationMs   int64  `json:"durationMs"`
	Statement    string `json:"statement"`
}

type SQLImportResult struct {
	Total        int                   `json:"total"`
	Executed     int                   `json:"executed"`
	StoppedAt    int                   `json:"stoppedAt"`
	ItemsOmitted int                   `json:"itemsOmitted"`
	Items        []SQLImportResultItem `json:"items"`
}

type SQLImportProgress struct {
	Executed      int   `json:"executed"`
	ExecutedBytes int64 `json:"executedBytes"`
}

type SQLImportTask struct {
	ID string `json:"id"`
	SQLImportRequest
	State         string           `json:"state"`
	UploadedBytes int64            `json:"uploadedBytes"`
	Total         int              `json:"total"`
	Executed      int              `json:"executed"`
	ExecutedBytes int64            `json:"executedBytes"`
	CreatedAt     time.Time        `json:"createdAt"`
	UpdatedAt     time.Time        `json:"updatedAt"`
	FinishedAt    *time.Time       `json:"finishedAt,omitempty"`
	Error         string           `json:"error,omitempty"`
	Result        *SQLImportResult `json:"result,omitempty"`
}
