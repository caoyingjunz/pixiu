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

package quota

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"k8s.io/klog/v2"

	apierrors "github.com/caoyingjunz/pixiu/api/server/errors"
	"github.com/caoyingjunz/pixiu/cmd/app/config"
	controllerutil "github.com/caoyingjunz/pixiu/pkg/controller/util"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/types"
)

type Interface interface {
	Get(ctx context.Context, id int64) (*types.AiopsQuota, error)
	List(ctx context.Context, subjectType string) ([]types.AiopsQuota, error)
	Upsert(ctx context.Context, req *types.UpsertAiopsQuotaRequest) (*types.AiopsQuota, error)
}

type controller struct {
	cc      config.Config
	factory db.ShareDaoFactory
}

func New(cfg config.Config, f db.ShareDaoFactory) Interface {
	return &controller{cc: cfg, factory: f}
}

func (c *controller) Get(ctx context.Context, id int64) (*types.AiopsQuota, error) {
	if id <= 0 {
		return nil, apierrors.NewError(fmt.Errorf("invalid quota id"), http.StatusBadRequest)
	}
	object, err := c.factory.Aiops().Quota().Get(ctx, id)
	if err != nil {
		klog.Errorf("failed to get aiops quota(%d): %v", id, err)
		return nil, apierrors.ErrServerInternal
	}
	if object == nil {
		return nil, apierrors.NewError(fmt.Errorf("quota %d not found", id), http.StatusNotFound)
	}
	item := modelToType(object)
	return &item, nil
}

func (c *controller) List(ctx context.Context, subjectType string) ([]types.AiopsQuota, error) {
	var opts []db.Options
	if strings.TrimSpace(subjectType) != "" {
		normalized := model.NormalizeQuotaSubjectType(subjectType)
		if normalized == "" {
			return nil, apierrors.NewError(
				fmt.Errorf("subject_type must be one of user, agent, global"), http.StatusBadRequest)
		}
		opts = append(opts, db.WithAiopsQuotaSubjectType(normalized))
	}
	objects, err := c.factory.Aiops().Quota().List(ctx, opts...)
	if err != nil {
		klog.Errorf("failed to list aiops quotas: %v", err)
		return nil, apierrors.ErrServerInternal
	}
	items := make([]types.AiopsQuota, 0, len(objects))
	for i := range objects {
		items = append(items, modelToType(&objects[i]))
	}
	return items, nil
}

func (c *controller) Upsert(ctx context.Context, req *types.UpsertAiopsQuotaRequest) (*types.AiopsQuota, error) {
	if err := controllerutil.CheckAdmin(ctx); err != nil {
		return nil, err
	}
	if req == nil {
		return nil, apierrors.NewError(fmt.Errorf("request is required"), http.StatusBadRequest)
	}
	subjectType := model.NormalizeQuotaSubjectType(req.SubjectType)
	if subjectType == "" {
		return nil, apierrors.NewError(
			fmt.Errorf("subject_type must be one of user, agent, global"), http.StatusBadRequest)
	}
	subjectId := req.SubjectId
	if subjectType == model.QuotaSubjectGlobal {
		subjectId = 0
	}
	if subjectType != model.QuotaSubjectGlobal && subjectId <= 0 {
		return nil, apierrors.NewError(fmt.Errorf("subject_id must be positive for %s quota", subjectType), http.StatusBadRequest)
	}
	if req.TokenLimit < 0 {
		return nil, apierrors.NewError(fmt.Errorf("token_limit must not be negative"), http.StatusBadRequest)
	}
	period := model.NormalizeQuotaPeriod(req.Period)
	now := time.Now()

	existing, err := c.factory.Aiops().Quota().GetBySubject(ctx, subjectType, subjectId)
	if err != nil {
		klog.Errorf("failed to get aiops quota for %s(%d): %v", subjectType, subjectId, err)
		return nil, apierrors.ErrServerInternal
	}

	enabled := true
	usedTokens := int64(0)
	description := ""
	resetAt := model.NextQuotaReset(period, now)
	if existing != nil {
		existingPeriod := model.NormalizeQuotaPeriod(existing.Period)
		enabled = existing.Enabled
		usedTokens = existing.UsedTokens
		description = existing.Description
		if existingPeriod == period && existing.ResetAt != nil && now.Before(*existing.ResetAt) {
			resetAt = existing.ResetAt
		} else if existingPeriod != period {
			usedTokens = 0
		}
	}
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	if req.UsedTokens != nil {
		if *req.UsedTokens < 0 {
			return nil, apierrors.NewError(fmt.Errorf("used_tokens must not be negative"), http.StatusBadRequest)
		}
		usedTokens = *req.UsedTokens
	}
	if req.Description != nil {
		description = strings.TrimSpace(*req.Description)
	}

	object, err := c.factory.Aiops().Quota().Upsert(ctx, &model.AiopsQuota{
		SubjectType: subjectType,
		SubjectId:   subjectId,
		Period:      period,
		TokenLimit:  req.TokenLimit,
		UsedTokens:  usedTokens,
		Enabled:     enabled,
		ResetAt:     resetAt,
		Description: description,
	})
	if err != nil {
		klog.Errorf("failed to upsert aiops quota for %s(%d): %v", subjectType, subjectId, err)
		return nil, apierrors.ErrServerInternal
	}
	item := modelToType(object)
	return &item, nil
}

func modelToType(object *model.AiopsQuota) types.AiopsQuota {
	if object == nil {
		return types.AiopsQuota{}
	}
	return types.AiopsQuota{
		PixiuMeta: types.PixiuMeta{
			Id:              object.Id,
			ResourceVersion: object.ResourceVersion,
		},
		TimeMeta: types.TimeMeta{
			GmtCreate:   object.GmtCreate,
			GmtModified: object.GmtModified,
		},
		SubjectType: model.NormalizeQuotaSubjectType(object.SubjectType),
		SubjectId:   object.SubjectId,
		Period:      model.NormalizeQuotaPeriod(object.Period),
		TokenLimit:  object.TokenLimit,
		UsedTokens:  object.UsedTokens,
		Enabled:     object.Enabled,
		ResetAt:     object.ResetAt,
		Description: object.Description,
	}
}
