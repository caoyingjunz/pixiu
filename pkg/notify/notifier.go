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

package notify

import (
	"context"
	"fmt"
	"sync"

	"github.com/caoyingjunz/pixiu/pkg/db"
)

// Notifier 是单个通知渠道的实现接口，各渠道自行负责配置解析、消息投递与连通性测试。
type Notifier interface {
	// Resolve 校验渠道配置并生成待发送消息（填好 Receiver 与 Extension，不含标题与正文）。
	Resolve(cfg ChannelConfig) (*Message, error)
	// Send 投递消息。
	Send(ctx context.Context, msg *Message) error
	// Ping 测试渠道连通性。
	Ping(ctx context.Context, cfg ChannelConfig) error
}

// Registry 按渠道类型索引 Notifier 实现。
type Registry struct {
	mu        sync.RWMutex
	notifiers map[Channel]Notifier
}

func NewRegistry() *Registry {
	return &Registry{notifiers: make(map[Channel]Notifier)}
}

// Register 注册或替换渠道实现。
func (r *Registry) Register(channel Channel, n Notifier) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.notifiers[channel] = n
}

// Get 获取渠道实现，未注册时返回错误。
func (r *Registry) Get(channel Channel) (Notifier, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	n, ok := r.notifiers[channel]
	if !ok {
		return nil, fmt.Errorf("unsupported notify channel: %s", channel)
	}
	return n, nil
}

// NewDefaultRegistry 注册全部内置渠道；factory 仅邮件渠道使用。
func NewDefaultRegistry(factory db.ShareDaoFactory) *Registry {
	r := NewRegistry()
	r.Register(ChannelDingTalk, newDingTalkNotifier())
	r.Register(ChannelWeCom, newWeComNotifier())
	r.Register(ChannelFeishu, newFeishuNotifier())
	r.Register(ChannelWebhook, newWebhookNotifier())
	r.Register(ChannelEmail, newEmailNotifier(factory))
	return r
}
