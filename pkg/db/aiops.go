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

package db

import "gorm.io/gorm"

// AiopsInterface groups all aiops-related database accessors.
type AiopsInterface interface {
	Provider() AiopsProviderInterface
	Account() AiopsAccountInterface
	Conversation() ConversationInterface
	Execution() ExecutionInterface
	Message() MessageInterface
	MCPServer() MCPServerInterface
	MCPTool() MCPToolInterface
	Agent() AiopsAgentInterface
	AgentRun() AgentRunInterface
	AgentStep() AgentStepInterface
	Approval() ApprovalInterface
	AlertPolicy() AlertPolicyInterface
	InspectionReport() InspectionReportInterface
	DiagnosticIssue() DiagnosticIssueInterface
	KbDocument() KbDocumentInterface
	KbChunk() KbChunkInterface
	RcaReport() RcaReportInterface
	Quota() QuotaInterface
}

type aiops struct {
	db *gorm.DB
}

func newAiops(db *gorm.DB) AiopsInterface {
	return &aiops{db: db}
}

func (a *aiops) Provider() AiopsProviderInterface {
	return newAiopsProvider(a.db)
}

func (a *aiops) Account() AiopsAccountInterface {
	return newAiopsAccount(a.db)
}

func (a *aiops) Conversation() ConversationInterface {
	return newConversation(a.db)
}

func (a *aiops) Execution() ExecutionInterface {
	return newExecution(a.db)
}

func (a *aiops) Message() MessageInterface {
	return newMessage(a.db)
}

func (a *aiops) MCPServer() MCPServerInterface {
	return newMCPServer(a.db)
}

func (a *aiops) MCPTool() MCPToolInterface {
	return newMCPTool(a.db)
}

func (a *aiops) Agent() AiopsAgentInterface {
	return newAiopsAgent(a.db)
}

func (a *aiops) AgentRun() AgentRunInterface {
	return newAgentRun(a.db)
}

func (a *aiops) AgentStep() AgentStepInterface {
	return newAgentStep(a.db)
}

func (a *aiops) Approval() ApprovalInterface {
	return newApproval(a.db)
}

func (a *aiops) AlertPolicy() AlertPolicyInterface {
	return newAlertPolicy(a.db)
}

func (a *aiops) InspectionReport() InspectionReportInterface {
	return newInspectionReport(a.db)
}

func (a *aiops) DiagnosticIssue() DiagnosticIssueInterface {
	return newDiagnosticIssue(a.db)
}

func (a *aiops) KbDocument() KbDocumentInterface {
	return newKbDocument(a.db)
}

func (a *aiops) KbChunk() KbChunkInterface {
	return newKbChunk(a.db)
}

func (a *aiops) RcaReport() RcaReportInterface {
	return newRcaReport(a.db)
}

func (a *aiops) Quota() QuotaInterface {
	return newAiopsQuota(a.db)
}
