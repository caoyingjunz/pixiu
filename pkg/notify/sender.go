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

	"github.com/caoyingjunz/pixiu/pkg/db"
)

// Sender 统一发送入口，按渠道从注册表获取对应 Notifier 实现。
type Sender struct {
	registry *Registry
}

func New(factory db.ShareDaoFactory) *Sender {
	return NewWithRegistry(NewDefaultRegistry(factory))
}

func NewWithRegistry(registry *Registry) *Sender {
	return &Sender{registry: registry}
}

// ResolveTarget 按渠道解析配置并生成中性消息。
func (s *Sender) ResolveTarget(channel Channel, cfg ChannelConfig) (*Message, error) {
	n, err := s.registry.Get(channel)
	if err != nil {
		return nil, err
	}
	return n.Resolve(cfg)
}

// Send 按渠道把中性消息投递出去。
func (s *Sender) Send(ctx context.Context, msg *Message) error {
	if msg == nil {
		return fmt.Errorf("notify message is nil")
	}
	n, err := s.registry.Get(msg.Channel)
	if err != nil {
		return err
	}
	return n.Send(ctx, msg)
}

// Ping 按渠道测试连通性。
func (s *Sender) Ping(ctx context.Context, channel Channel, cfg ChannelConfig) error {
	n, err := s.registry.Get(channel)
	if err != nil {
		return err
	}
	return n.Ping(ctx, cfg)
}

// ResolveTarget 按渠道解析配置并生成中性消息（便捷函数）。
func ResolveTarget(channel Channel, cfg ChannelConfig) (*Message, error) {
	return New(nil).ResolveTarget(channel, cfg)
}
