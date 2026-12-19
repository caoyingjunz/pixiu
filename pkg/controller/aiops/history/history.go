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

// Package history 从 messages 表重建会话历史。
//
// 会话历史不再以 JSON blob 冗余存放在 conversations.history，而是以「一轮一条
// 记录」的形式存于 messages 表。本包负责把消息记录转换为 LLM 上下文与前端展示
// 所需的格式。
package history

import (
	"context"
	"encoding/json"
	"strings"

	"k8s.io/klog/v2"

	"github.com/caoyingjunz/pixiu/pkg/aiops/llm"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
)

// turn 是归一化后的一轮对话（一条 messages 记录对应一轮）。
type turn struct {
	role string
	text string
}

// LoadRecentMessages 按 conversation_id 从 messages 表读取全部消息，按 id 升序返回。
// 返回顺序与对话时间顺序一致，供后续转换为上下文 / 展示格式。
func LoadRecentMessages(ctx context.Context, factory db.ShareDaoFactory, conversationID int64) ([]model.Message, error) {
	if conversationID == 0 {
		return nil, nil
	}
	msgs, err := factory.Aiops().Message().List(ctx,
		db.WithConversationId(conversationID),
		db.WithOrderByDesc(),
	)
	if err != nil {
		return nil, err
	}
	// List 按 id 倒序返回，反转为时间正序。
	for i, j := 0, len(msgs)-1; i < j; i, j = i+1, j-1 {
		msgs[i], msgs[j] = msgs[j], msgs[i]
	}
	return msgs, nil
}

// normalizeTurns 把消息记录归一化为有序对话轮次，剥离包装提示词。
// 失败轮次（Success=false）整轮跳过，避免把错误响应喂给模型。
func normalizeTurns(msgs []model.Message) []turn {
	turns := make([]turn, 0, len(msgs)*2)
	for i := range msgs {
		msg := &msgs[i]
		if !msg.Success {
			continue
		}
		if question := stripWrapper(msg.InputText); question != "" {
			turns = append(turns, turn{role: "user", text: question})
		}
		if answer := stripWrapper(strings.TrimSpace(msg.OutputText)); answer != "" {
			turns = append(turns, turn{role: "assistant", text: answer})
		}
	}
	return turns
}

// stripWrapper 剥离前端「连续对话场景」包装提示词，只保留真实用户问题。
func stripWrapper(text string) string {
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "这是一个连续对话场景") {
		if marker := strings.LastIndex(text, "用户问题: "); marker >= 0 {
			text = strings.TrimSpace(text[marker+len("用户问题: "):])
		}
	}
	return text
}

// MessagesToChatMessages 把消息记录转换为协议无关的 LLM 上下文消息。
func MessagesToChatMessages(msgs []model.Message) []llm.ChatMessage {
	turns := normalizeTurns(msgs)
	if len(turns) == 0 {
		return nil
	}
	out := make([]llm.ChatMessage, 0, len(turns))
	for _, t := range turns {
		out = append(out, llm.ChatMessage{Role: llm.Role(t.role), Content: t.text})
	}
	return out
}

// MessagesToHistoryJSON 把消息记录转换为前端会话详情兼容的 history JSON 字符串。
// 格式与旧 blob 一致（role + content 数组），前端无需改动。
func MessagesToHistoryJSON(msgs []model.Message) string {
	turns := normalizeTurns(msgs)
	if len(turns) == 0 {
		return "[]"
	}
	items := make([]map[string]interface{}, 0, len(turns))
	for _, t := range turns {
		kind := "input_text"
		if t.role == "assistant" {
			kind = "output_text"
		}
		items = append(items, map[string]interface{}{
			"role": t.role,
			"content": []map[string]interface{}{
				{"type": kind, "text": t.text},
			},
		})
	}
	data, err := json.Marshal(items)
	if err != nil {
		klog.Warningf("failed to marshal conversation history: %v", err)
		return "[]"
	}
	return string(data)
}
