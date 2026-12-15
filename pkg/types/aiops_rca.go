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

// RunRcaRequest triggers a root cause analysis run for a cluster problem.
type RunRcaRequest struct {
	Cluster      string `json:"cluster" binding:"required"`
	Problem      string `json:"problem"`
	AlertEventId int64  `json:"alert_event_id"`
	RunId        int64  `json:"run_id"`
	AccountId    int64  `json:"account_id"`
}

// AiopsRcaEvidence is one evidence chain entry citing a tool, KB document or event.
type AiopsRcaEvidence struct {
	Source string `json:"source"`
	Ref    string `json:"ref,omitempty"`
	Tool   string `json:"tool,omitempty"`
	Detail string `json:"detail"`
}

type AiopsRcaReport struct {
	PixiuMeta `json:",inline"`
	TimeMeta  `json:",inline"`

	ClusterId     int64              `json:"cluster_id"`
	ClusterName   string             `json:"cluster_name"`
	Problem       string             `json:"problem"`
	AlertEventId  int64              `json:"alert_event_id"`
	SourceRunId   int64              `json:"source_run_id"`
	RunId         int64              `json:"run_id"`
	AgentId       int64              `json:"agent_id"`
	AgentName     string             `json:"agent_name"`
	TraceId       string             `json:"trace_id"`
	Status        string             `json:"status"`
	Conclusion    string             `json:"conclusion"`
	RootCause     string             `json:"root_cause"`
	EvidenceChain []AiopsRcaEvidence `json:"evidence_chain"`
	Timeline      []string           `json:"timeline"`
	Confidence    string             `json:"confidence"`
	Report        string             `json:"report"`
	ErrorMessage  string             `json:"error_message"`
	Model         string             `json:"model"`
	Duration      int64              `json:"duration"`
	StartedAt     *time.Time         `json:"started_at"`
	FinishedAt    *time.Time         `json:"finished_at"`
	UserId        int64              `json:"user_id"`
}
