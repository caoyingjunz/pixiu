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
	"time"

	"github.com/caoyingjunz/pixiu/pkg/db/model/pixiu"
)

const (
	DiagnosticStatusRunning   = "running"
	DiagnosticStatusSucceeded = "succeeded"
	DiagnosticStatusFailed    = "failed"

	IssueSeverityCritical = "critical"
	IssueSeverityWarning  = "warning"
	IssueSeverityInfo     = "info"

	KbDocumentStatusReady = "ready"
	KbDocumentStatusError = "error"
)

func init() {
	register(&AiopsInspectionReport{}, &AiopsDiagnosticIssue{}, &AiopsKbDocument{}, &AiopsKbChunk{})
}

// AiopsInspectionReport stores one deterministic diagnostic / inspection run
// result for a cluster.
type AiopsInspectionReport struct {
	pixiu.Model

	ClusterId     int64      `gorm:"column:cluster_id;not null;default:0;index:idx_aiops_inspection_reports_cluster_id" json:"cluster_id"`
	ClusterName   string     `gorm:"column:cluster_name;type:varchar(128);not null;index:idx_aiops_inspection_reports_cluster_name" json:"cluster_name"`
	Namespace     string     `gorm:"column:namespace;type:varchar(128)" json:"namespace"`
	Kind          string     `gorm:"column:kind;type:varchar(64)" json:"kind"`
	Name          string     `gorm:"column:name;type:varchar(128)" json:"name"`
	TriggerType   string     `gorm:"column:trigger_type;type:varchar(32);not null;default:'manual'" json:"trigger_type"`
	Status        string     `gorm:"column:status;type:varchar(32);not null;default:'succeeded';index:idx_aiops_inspection_reports_status" json:"status"`
	Summary       string     `gorm:"column:summary;type:text" json:"summary"`
	IssueCount    int        `gorm:"column:issue_count;not null;default:0" json:"issue_count"`
	CriticalCount int        `gorm:"column:critical_count;not null;default:0" json:"critical_count"`
	WarningCount  int        `gorm:"column:warning_count;not null;default:0" json:"warning_count"`
	InfoCount     int        `gorm:"column:info_count;not null;default:0" json:"info_count"`
	ErrorMessage  string     `gorm:"column:error_message;type:text" json:"error_message"`
	Duration      int64      `gorm:"column:duration;type:bigint;default:0" json:"duration"`
	StartedAt     *time.Time `gorm:"column:started_at;type:datetime" json:"started_at"`
	FinishedAt    *time.Time `gorm:"column:finished_at;type:datetime" json:"finished_at"`
	TraceId       string     `gorm:"column:trace_id;type:varchar(64)" json:"trace_id"`
	UserId        int64      `gorm:"column:user_id;not null;default:0;index:idx_aiops_inspection_reports_user_id" json:"user_id"`
	Extension     string     `gorm:"column:extension;type:text" json:"extension"`
}

func (AiopsInspectionReport) TableName() string {
	return "aiops_inspection_reports"
}

// AiopsDiagnosticIssue stores one deterministic finding produced by a
// diagnostic report.
type AiopsDiagnosticIssue struct {
	pixiu.Model

	ReportId    int64  `gorm:"column:report_id;not null;default:0;index:idx_aiops_diagnostic_issues_report_id" json:"report_id"`
	ClusterId   int64  `gorm:"column:cluster_id;not null;default:0" json:"cluster_id"`
	ClusterName string `gorm:"column:cluster_name;type:varchar(128)" json:"cluster_name"`
	Kind        string `gorm:"column:kind;type:varchar(64);not null" json:"kind"`
	Namespace   string `gorm:"column:namespace;type:varchar(128)" json:"namespace"`
	Name        string `gorm:"column:name;type:varchar(256)" json:"name"`
	Reason      string `gorm:"column:reason;type:varchar(128);not null" json:"reason"`
	Severity    string `gorm:"column:severity;type:varchar(16);not null;default:'warning'" json:"severity"`
	Message     string `gorm:"column:message;type:text" json:"message"`
	Evidence    string `gorm:"column:evidence;type:text" json:"evidence"`
	Fingerprint string `gorm:"column:fingerprint;type:varchar(128);index:idx_aiops_diagnostic_issues_fingerprint" json:"fingerprint"`
}

func (AiopsDiagnosticIssue) TableName() string {
	return "aiops_diagnostic_issues"
}

// AiopsKbDocument stores one knowledge base document (runbook / historical
// RCA / Q&A沉淀) with its chunked content metadata.
type AiopsKbDocument struct {
	pixiu.Model

	Title      string `gorm:"column:title;type:varchar(256);not null" json:"title"`
	Category   string `gorm:"column:category;type:varchar(64);index:idx_aiops_kb_documents_category" json:"category"`
	Tags       string `gorm:"column:tags;type:varchar(512)" json:"tags"`
	Source     string `gorm:"column:source;type:varchar(512)" json:"source"`
	Content    string `gorm:"column:content;type:longtext" json:"content"`
	Enabled    bool   `gorm:"column:enabled;not null;default:true;index:idx_aiops_kb_documents_enabled" json:"enabled"`
	ChunkCount int    `gorm:"column:chunk_count;not null;default:0" json:"chunk_count"`
	Status     string `gorm:"column:status;type:varchar(32);not null;default:'ready'" json:"status"`
	UserId     int64  `gorm:"column:user_id;not null;default:0;index:idx_aiops_kb_documents_user_id" json:"user_id"`
	Extension  string `gorm:"column:extension;type:text" json:"extension"`
}

func (AiopsKbDocument) TableName() string {
	return "aiops_kb_documents"
}

// AiopsKbChunk stores one searchable chunk of a knowledge base document.
type AiopsKbChunk struct {
	pixiu.Model

	DocumentId     int64  `gorm:"column:document_id;not null;default:0;index:idx_aiops_kb_chunks_document_id" json:"document_id"`
	Seq            int    `gorm:"column:seq;not null;default:0" json:"seq"`
	Content        string `gorm:"column:content;type:longtext" json:"content"`
	TokenCount     int    `gorm:"column:token_count;not null;default:0" json:"token_count"`
	Embedding      string `gorm:"column:embedding;type:longtext" json:"-"`
	EmbeddingModel string `gorm:"column:embedding_model;type:varchar(128)" json:"embedding_model"`
}

func (AiopsKbChunk) TableName() string {
	return "aiops_kb_chunks"
}
