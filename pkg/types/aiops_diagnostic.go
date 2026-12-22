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

type CreateDiagnosticRequest struct {
	Cluster   string `json:"cluster" binding:"required"`
	Namespace string `json:"namespace"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
}

type AiopsDiagnosticReport struct {
	PixiuMeta `json:",inline"`
	TimeMeta  `json:",inline"`

	ClusterId     int64      `json:"cluster_id"`
	TaskId        int64      `json:"task_id"`
	ClusterName   string     `json:"cluster_name"`
	Namespace     string     `json:"namespace"`
	Kind          string     `json:"kind"`
	Name          string     `json:"name"`
	TriggerType   string     `json:"trigger_type"`
	Status        string     `json:"status"`
	Summary       string     `json:"summary"`
	IssueCount    int        `json:"issue_count"`
	CriticalCount int        `json:"critical_count"`
	WarningCount  int        `json:"warning_count"`
	InfoCount     int        `json:"info_count"`
	ErrorMessage  string     `json:"error_message"`
	Duration      int64      `json:"duration"`
	StartedAt     *time.Time `json:"started_at"`
	FinishedAt    *time.Time `json:"finished_at"`
	TraceId       string     `json:"trace_id"`
	UserId        int64      `json:"user_id"`
}

type AiopsDiagnosticIssue struct {
	PixiuMeta `json:",inline"`
	TimeMeta  `json:",inline"`

	ReportId    int64  `json:"report_id"`
	ClusterId   int64  `json:"cluster_id"`
	ClusterName string `json:"cluster_name"`
	Kind        string `json:"kind"`
	Namespace   string `json:"namespace"`
	Name        string `json:"name"`
	Reason      string `json:"reason"`
	Severity    string `json:"severity"`
	Message     string `json:"message"`
	Evidence    string `json:"evidence"`
	Fingerprint string `json:"fingerprint"`
}

type AiopsDiagnosticDetail struct {
	Report *AiopsDiagnosticReport `json:"report"`
	Issues []AiopsDiagnosticIssue `json:"issues"`

	// 巡检任务报告会附带匹配到的巡检智能体运行结论（Markdown）。
	AgentRunId  int64  `json:"agent_run_id,omitempty"`
	AgentStatus string `json:"agent_status,omitempty"`
	AgentOutput string `json:"agent_output,omitempty"`
}
