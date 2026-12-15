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

package alertpolicy

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"k8s.io/klog/v2"

	apierrors "github.com/caoyingjunz/pixiu/api/server/errors"
	"github.com/caoyingjunz/pixiu/cmd/app/config"
	controllerutil "github.com/caoyingjunz/pixiu/pkg/controller/util"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/types"
)

const (
	// DefaultCooldownWindow is the default fingerprint cooldown window (seconds).
	DefaultCooldownWindow = 600
	maxCooldownWindow     = 86400
)

type Interface interface {
	Get(ctx context.Context) (*types.AiopsAlertPolicy, error)
	Update(ctx context.Context, req *types.UpdateAlertPolicyRequest) (*types.AiopsAlertPolicy, error)
}

type controller struct {
	cc      config.Config
	factory db.ShareDaoFactory
}

func New(cfg config.Config, f db.ShareDaoFactory) Interface {
	return &controller{cc: cfg, factory: f}
}

func (c *controller) Get(ctx context.Context) (*types.AiopsAlertPolicy, error) {
	object, err := c.factory.Aiops().AlertPolicy().Get(ctx)
	if err != nil {
		klog.Errorf("failed to get aiops alert policy: %v", err)
		return nil, apierrors.ErrServerInternal
	}
	if object == nil {
		return defaultPolicy(), nil
	}
	return modelToType(object), nil
}

func (c *controller) Update(ctx context.Context, req *types.UpdateAlertPolicyRequest) (*types.AiopsAlertPolicy, error) {
	if err := controllerutil.CheckAdmin(ctx); err != nil {
		return nil, err
	}
	if req == nil {
		req = &types.UpdateAlertPolicyRequest{}
	}
	existing, err := c.factory.Aiops().AlertPolicy().Get(ctx)
	if err != nil {
		klog.Errorf("failed to get aiops alert policy: %v", err)
		return nil, apierrors.ErrServerInternal
	}

	enabled := true
	cooldown := DefaultCooldownWindow
	var tokenBudget int64
	description := ""
	if existing != nil {
		enabled = existing.Enabled
		if existing.CooldownWindow > 0 {
			cooldown = existing.CooldownWindow
		}
		tokenBudget = existing.TokenBudget
		description = existing.Description
	}
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	if req.CooldownWindow != nil {
		cooldown = *req.CooldownWindow
	}
	if req.TokenBudget != nil {
		tokenBudget = *req.TokenBudget
	}
	if req.Description != nil {
		description = strings.TrimSpace(*req.Description)
	}
	if cooldown < 1 || cooldown > maxCooldownWindow {
		return nil, apierrors.NewError(
			fmt.Errorf("cooldown_window must be between 1 and %d seconds", maxCooldownWindow),
			http.StatusBadRequest)
	}
	if tokenBudget < 0 {
		return nil, apierrors.NewError(fmt.Errorf("token_budget must not be negative"), http.StatusBadRequest)
	}

	object, err := c.factory.Aiops().AlertPolicy().Upsert(ctx, &model.AiopsAlertPolicy{
		Enabled:        enabled,
		CooldownWindow: cooldown,
		TokenBudget:    tokenBudget,
		Description:    description,
	})
	if err != nil {
		klog.Errorf("failed to update aiops alert policy: %v", err)
		return nil, apierrors.ErrServerInternal
	}
	return modelToType(object), nil
}

func defaultPolicy() *types.AiopsAlertPolicy {
	return &types.AiopsAlertPolicy{
		Enabled:        true,
		CooldownWindow: DefaultCooldownWindow,
	}
}

func modelToType(object *model.AiopsAlertPolicy) *types.AiopsAlertPolicy {
	if object == nil {
		return defaultPolicy()
	}
	cooldown := object.CooldownWindow
	if cooldown <= 0 {
		cooldown = DefaultCooldownWindow
	}
	return &types.AiopsAlertPolicy{
		PixiuMeta: types.PixiuMeta{
			Id:              object.Id,
			ResourceVersion: object.ResourceVersion,
		},
		TimeMeta: types.TimeMeta{
			GmtCreate:   object.GmtCreate,
			GmtModified: object.GmtModified,
		},
		Enabled:        object.Enabled,
		CooldownWindow: cooldown,
		TokenBudget:    object.TokenBudget,
		Description:    object.Description,
	}
}
