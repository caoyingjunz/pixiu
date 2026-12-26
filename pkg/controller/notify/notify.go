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
	"net/http"

	"k8s.io/klog/v2"

	apierrors "github.com/caoyingjunz/pixiu/api/server/errors"
	"github.com/caoyingjunz/pixiu/cmd/app/config"
	"github.com/caoyingjunz/pixiu/pkg/controller/util"
	"github.com/caoyingjunz/pixiu/pkg/db"
	basenotify "github.com/caoyingjunz/pixiu/pkg/notify"
	"github.com/caoyingjunz/pixiu/pkg/types"
)

type Getter interface {
	Notify() Interface
}

type Interface interface {
	Channel() ChannelInterface
	Send(ctx context.Context, req *types.SendNotificationRequest) error
	Ping(ctx context.Context, req *types.PingNotificationChannelRequest) error
}

type controller struct {
	cc      config.Config
	factory db.ShareDaoFactory
	channel ChannelInterface
}

func New(cfg config.Config, f db.ShareDaoFactory) Interface {
	return &controller{cc: cfg, factory: f, channel: newChannelController(f)}
}

func (c *controller) Channel() ChannelInterface {
	return c.channel
}

func toChannelConfig(cfg types.NotificationChannelConfig) basenotify.ChannelConfig {
	return basenotify.ChannelConfig{
		WebhookURL: cfg.WebhookURL,
		URL:        cfg.URL,
		Secret:     cfg.Secret,
		Headers:    cfg.Headers,
		To:         cfg.To,
		EmailID:    cfg.EmailID,
	}
}

// Send 按指定渠道直接发送通知，不依赖告警规则或告警渠道配置。
func (c *controller) Send(ctx context.Context, req *types.SendNotificationRequest) error {
	if err := util.CheckAdmin(ctx); err != nil {
		return err
	}
	msg, err := basenotify.ResolveTarget(basenotify.Channel(req.Channel), toChannelConfig(req.Config))
	if err != nil {
		return apierrors.NewError(err, http.StatusBadRequest)
	}
	msg.Title = req.Title
	msg.Content = req.Content
	if err = basenotify.New(c.factory).Send(ctx, msg); err != nil {
		klog.Errorf("failed to send notification via channel %s: %v", req.Channel, err)
		return apierrors.NewError(err, http.StatusBadRequest)
	}
	return nil
}

// Ping 测试指定渠道的连通性。
func (c *controller) Ping(ctx context.Context, req *types.PingNotificationChannelRequest) error {
	if err := util.CheckAdmin(ctx); err != nil {
		return err
	}
	if err := basenotify.PingChannel(ctx, c.factory, basenotify.Channel(req.Channel), toChannelConfig(req.Config)); err != nil {
		klog.Errorf("failed to ping notification channel %s: %v", req.Channel, err)
		return apierrors.NewError(err, http.StatusBadRequest)
	}
	return nil
}
