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

package aiops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-contrib/requestid"
	"github.com/gin-gonic/gin"
	"k8s.io/klog/v2"

	apierrors "github.com/caoyingjunz/pixiu/api/server/errors"
	"github.com/caoyingjunz/pixiu/api/server/httputils"
	agentruntime "github.com/caoyingjunz/pixiu/pkg/aiops/agent"
	"github.com/caoyingjunz/pixiu/pkg/aiops/llm"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/types"
)

const assistantAgentName = "assistant"

// Stream keeps the legacy /pixiu/aiops/respond/stream contract while running
// the request through the shared agent runtime with the builtin assistant
// agent. Conversation history is parsed into protocol-neutral messages and
// persisted back after a successful turn.
func (c *controller) Stream(ctx context.Context, req *types.AiopsRespondRequest, emit func(*types.AiopsStreamEvent) error) (*types.AiopsRespondResponse, error) {
	startTime := time.Now()
	if emit == nil {
		emit = func(*types.AiopsStreamEvent) error { return nil }
	}

	account, provider, err := c.getAccountProvider(ctx, req.AccountId)
	if err != nil {
		return nil, err
	}
	user, err := httputils.GetUserFromContext(ctx)
	if err != nil || user == nil {
		return nil, apierrors.NewError(fmt.Errorf("failed to get current user"), http.StatusUnauthorized)
	}
	conversation, err := c.getConversation(ctx, req.ConversationId)
	if err != nil {
		return nil, err
	}
	if conversation != nil && user.Role != model.RoleRoot && conversation.UserId != user.Id {
		return nil, apierrors.NewError(fmt.Errorf("ai conversation not found"), http.StatusNotFound)
	}

	modelName := account.ModelName
	conversationID := req.ConversationId
	if conversationID == 0 && conversation != nil {
		conversationID = conversation.Id
	}
	agentObj := c.assistantAgent(ctx)

	result, runErr := c.agentRuntime.Run(ctx, &agentruntime.RunRequest{
		Agent:             agentObj,
		Account:           account,
		Provider:          provider,
		Input:             req.Input,
		TriggerType:       "manual",
		RequestId:         getRequestIDFromContext(ctx),
		ConversationId:    conversationID,
		History:           conversationHistoryMessages(conversation),
		User:              user,
		Emit:              emit,
		SkipMessageRecord: true,
	})

	var (
		traceID    string
		agentID    int64
		runID      int64
		tokens     llm.Usage
		text       string
		responseID string
		raw        map[string]any
	)
	if agentObj != nil {
		agentID = agentObj.Id
	}
	if result != nil {
		text = result.Text
		responseID = result.ResponseId
		raw = result.Raw
		tokens = result.Usage
		if result.Model != "" {
			modelName = result.Model
		}
		if result.ConversationId > 0 {
			conversationID = result.ConversationId
		}
		if result.Run != nil {
			runID = result.Run.Id
			traceID = result.Run.TraceId
			agentID = result.Run.AgentId
		}
	}

	if runErr != nil {
		c.recordAssistantMessage(ctx, provider, conversationID, modelName, traceID, agentID, req.Input, text, responseID, tokens, runErr, time.Since(startTime))
		if errors.Is(runErr, agentruntime.ErrQuotaExceeded) {
			return nil, apierrors.NewError(fmt.Errorf("agent run failed: %w", runErr), http.StatusTooManyRequests)
		}
		return nil, runErr
	}

	if persistedConversationID, persistErr := c.persistConversation(ctx, provider, conversation, modelName, req.Input, text, responseID); persistErr != nil {
		klog.Errorf("failed to persist ai conversation after streaming response: %v", persistErr)
		_ = emit(&types.AiopsStreamEvent{
			Type:    "status",
			Stage:   "warning",
			Message: "回复已生成，但本轮会话未成功保存",
		})
	} else {
		conversationID = persistedConversationID
		if runID > 0 && conversationID != req.ConversationId {
			if updErr := c.factory.Aiops().AgentRun().UpdateSilent(ctx, runID, map[string]interface{}{
				"conversation_id": conversationID,
			}); updErr != nil {
				klog.Warningf("failed to bind conversation(%d) to agent run(%d): %v", conversationID, runID, updErr)
			}
		}
		if conversationID > 0 && conversationID != req.ConversationId {
			if bindErr := c.factory.Aiops().Execution().BindConversation(ctx, getRequestIDFromContext(ctx), conversationID); bindErr != nil {
				klog.Warningf("failed to bind conversation(%d) to executions: %v", conversationID, bindErr)
			}
		}
	}

	c.recordAssistantMessage(ctx, provider, conversationID, modelName, traceID, agentID, req.Input, text, responseID, tokens, nil, time.Since(startTime))

	resp := &types.AiopsRespondResponse{
		ConversationId: conversationID,
		ResponseId:     responseID,
		Text:           text,
		Model:          modelName,
		Raw:            raw,
	}
	_ = emit(&types.AiopsStreamEvent{
		Type:           "complete",
		Stage:          "completed",
		Message:        "AI 分析完成",
		Text:           text,
		Model:          modelName,
		ConversationId: conversationID,
		ResponseId:     responseID,
	})
	return resp, nil
}

func (c *controller) assistantAgent(ctx context.Context) *model.AiopsAgent {
	agents, err := c.factory.Aiops().Agent().List(ctx, db.WithName(assistantAgentName))
	if err == nil {
		for i := range agents {
			if agents[i].Builtin || agents[i].Scenario == model.AgentScenarioAssistant {
				return &agents[i]
			}
		}
	} else {
		klog.Warningf("failed to load builtin assistant agent, using in-memory defaults: %v", err)
	}
	return &model.AiopsAgent{
		Name:           assistantAgentName,
		Scenario:       model.AgentScenarioAssistant,
		SystemPrompt:   agentruntime.DefaultSystemPrompt(model.AgentScenarioAssistant),
		MaxIterations:  15,
		Timeout:        300,
		ApprovalPolicy: model.ApprovalPolicyWriteAlways,
		MemoryScope:    "conversation",
		Builtin:        true,
		Enabled:        true,
	}
}

func (c *controller) recordAssistantMessage(
	ctx context.Context,
	provider *model.AiopsProvider,
	conversationID int64,
	modelName string,
	traceID string,
	agentID int64,
	inputText string,
	outputText string,
	responseID string,
	usage llm.Usage,
	runErr error,
	duration time.Duration,
) {
	if provider == nil {
		return
	}
	usage = usage.Normalize()

	recordCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	record := &model.Message{
		RequestId:       getRequestIDFromContext(ctx),
		TraceId:         traceID,
		AgentId:         agentID,
		ProviderId:      provider.Id,
		ConversationId:  conversationID,
		Provider:        provider.Name,
		ModelName:       modelName,
		ResponseId:      responseID,
		InputText:       truncateAuditText(inputText),
		OutputText:      truncateAuditText(outputText),
		Success:         runErr == nil,
		Duration:        duration.Milliseconds(),
		InputTokens:     usage.InputTokens,
		OutputTokens:    usage.OutputTokens,
		TotalTokens:     usage.TotalTokens,
		CachedTokens:    usage.CachedTokens,
		ReasoningTokens: usage.ReasoningTokens,
	}
	if u, err := httputils.GetUserFromContext(ctx); err == nil && u != nil {
		record.UserId = u.Id
		record.UserName = u.Name
	}
	if runErr != nil {
		record.ErrorMessage = truncateAuditText(runErr.Error())
	}
	if _, err := c.factory.Aiops().Message().Create(recordCtx, record); err != nil {
		klog.Errorf("failed to create ai message record for response(%s): %v", responseID, err)
	}
}

func getRequestIDFromContext(ctx context.Context) string {
	ginCtx, ok := ctx.(*gin.Context)
	if !ok {
		return ""
	}
	return requestid.Get(ginCtx)
}

func (c *controller) getAccountProvider(ctx context.Context, accountId int64) (*model.AiopsAccount, *model.AiopsProvider, error) {
	account, err := c.factory.Aiops().Account().Get(ctx, accountId)
	if err != nil {
		klog.Errorf("failed to get ai account(%d): %v", accountId, err)
		return nil, nil, apierrors.ErrServerInternal
	}
	if account == nil {
		return nil, nil, apierrors.NewError(fmt.Errorf("ai account not found"), http.StatusNotFound)
	}
	userId, err := httputils.GetUserIdFromContext(ctx)
	if err != nil {
		return nil, nil, apierrors.NewError(fmt.Errorf("failed to get current user"), http.StatusUnauthorized)
	}
	if account.UserId != userId {
		return nil, nil, apierrors.NewError(fmt.Errorf("ai account not found"), http.StatusNotFound)
	}
	provider, err := c.factory.Aiops().Provider().Get(ctx, account.ProviderId)
	if err != nil {
		klog.Errorf("failed to get ai provider(%d): %v", account.ProviderId, err)
		return nil, nil, apierrors.ErrServerInternal
	}
	if provider == nil {
		return nil, nil, apierrors.NewError(fmt.Errorf("ai provider not found"), http.StatusNotFound)
	}
	return account, provider, nil
}

func (c *controller) getConversation(ctx context.Context, conversationId int64) (*model.Conversation, error) {
	if conversationId == 0 {
		return nil, nil
	}

	object, err := c.factory.Aiops().Conversation().Get(ctx, conversationId)
	if err != nil {
		klog.Errorf("failed to get ai conversation(%d): %v", conversationId, err)
		return nil, apierrors.ErrServerInternal
	}
	if object == nil {
		return nil, apierrors.NewError(fmt.Errorf("ai conversation not found"), http.StatusNotFound)
	}
	return object, nil
}

func (c *controller) persistConversation(
	ctx context.Context,
	provider *model.AiopsProvider,
	conversation *model.Conversation,
	modelName string,
	input string,
	outputText string,
	responseID string,
) (int64, error) {
	history, err := appendConversationHistory(conversation, input, outputText)
	if err != nil {
		return 0, apierrors.ErrServerInternal
	}

	userID := int64(0)
	if u, err := httputils.GetUserFromContext(ctx); err == nil && u != nil {
		userID = u.Id
	}

	if conversation == nil {
		title := strings.TrimSpace(input)
		if len(title) > 120 {
			title = title[:120]
		}
		object, err := c.factory.Aiops().Conversation().Create(ctx, &model.Conversation{
			UserId:             userID,
			ProviderId:         provider.Id,
			Provider:           provider.Name,
			ModelName:          modelName,
			Title:              title,
			PreviousResponseId: responseID,
			History:            history,
		})
		if err != nil {
			klog.Errorf("failed to create ai conversation: %v", err)
			return 0, apierrors.ErrServerInternal
		}
		// 新会话设为当前会话，best-effort：失败仅记录，不影响回答返回
		if err = c.factory.Aiops().Conversation().SetCurrent(ctx, userID, object.Id); err != nil {
			klog.Warningf("failed to set current ai conversation(%d): %v", object.Id, err)
		}
		return object.Id, nil
	}

	updates := map[string]interface{}{
		"provider_id":          provider.Id,
		"provider":             provider.Name,
		"model":                modelName,
		"previous_response_id": responseID,
		"history":              history,
	}
	if err := c.factory.Aiops().Conversation().Update(ctx, conversation.Id, conversation.ResourceVersion, updates); err != nil {
		klog.Errorf("failed to update ai conversation(%d): %v", conversation.Id, err)
		return 0, apierrors.ErrServerInternal
	}
	return conversation.Id, nil
}

func appendConversationHistory(conversation *model.Conversation, input, outputText string) (string, error) {
	items := make([]map[string]interface{}, 0)
	if conversation != nil && strings.TrimSpace(conversation.History) != "" {
		if err := json.Unmarshal([]byte(conversation.History), &items); err != nil {
			return "", err
		}
	}

	items = append(items, map[string]interface{}{
		"role": "user",
		"content": []map[string]interface{}{
			{
				"type": "input_text",
				"text": input,
			},
		},
	})
	if strings.TrimSpace(outputText) != "" {
		items = append(items, map[string]interface{}{
			"role": "assistant",
			"content": []map[string]interface{}{
				{
					"type": "output_text",
					"text": outputText,
				},
			},
		})
	}

	data, err := json.Marshal(items)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func conversationHistoryMessages(conversation *model.Conversation) []llm.ChatMessage {
	if conversation == nil || strings.TrimSpace(conversation.History) == "" {
		return nil
	}
	var items []map[string]interface{}
	if err := json.Unmarshal([]byte(conversation.History), &items); err != nil {
		klog.Warningf("failed to parse conversation history: %v", err)
		return nil
	}
	messages := make([]llm.ChatMessage, 0, len(items))
	for _, item := range items {
		role, _ := item["role"].(string)
		role = strings.TrimSpace(role)
		text := conversationContentText(item["content"])
		if role == "" || strings.TrimSpace(text) == "" {
			continue
		}
		messages = append(messages, llm.ChatMessage{Role: role, Content: text})
	}
	return messages
}

func conversationContentText(content interface{}) string {
	switch value := content.(type) {
	case string:
		return value
	case []interface{}:
		parts := make([]string, 0, len(value))
		for _, part := range value {
			obj, ok := part.(map[string]interface{})
			if !ok {
				continue
			}
			if text, _ := obj["text"].(string); strings.TrimSpace(text) != "" {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, "\n")
	default:
		return ""
	}
}

func truncateAuditText(text string) string {
	text = strings.TrimSpace(text)
	if len(text) <= 8000 {
		return text
	}
	return text[:8000]
}
