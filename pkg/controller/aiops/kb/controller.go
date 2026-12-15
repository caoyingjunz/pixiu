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

package kb

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"k8s.io/klog/v2"

	apierrors "github.com/caoyingjunz/pixiu/api/server/errors"
	"github.com/caoyingjunz/pixiu/api/server/httputils"
	"github.com/caoyingjunz/pixiu/cmd/app/config"
	kbpkg "github.com/caoyingjunz/pixiu/pkg/aiops/kb"
	controllerutil "github.com/caoyingjunz/pixiu/pkg/controller/util"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/types"
)

type Interface interface {
	Create(ctx context.Context, req *types.CreateKbDocumentRequest) (*types.AiopsKbDocument, error)
	Update(ctx context.Context, req *types.UpdateKbDocumentRequest) (*types.AiopsKbDocument, error)
	Delete(ctx context.Context, documentId int64) error
	Get(ctx context.Context, documentId int64) (*types.AiopsKbDocument, error)
	List(ctx context.Context, listOption types.ListOptions) (interface{}, error)
}

type controller struct {
	cc      config.Config
	factory db.ShareDaoFactory
	service *kbpkg.Service
}

func New(cfg config.Config, f db.ShareDaoFactory) Interface {
	return &controller{
		cc:      cfg,
		factory: f,
		service: kbpkg.New(f),
	}
}

func (c *controller) Create(ctx context.Context, req *types.CreateKbDocumentRequest) (*types.AiopsKbDocument, error) {
	if err := controllerutil.CheckAdmin(ctx); err != nil {
		return nil, err
	}
	user, err := currentUser(ctx)
	if err != nil {
		return nil, err
	}
	if req == nil || strings.TrimSpace(req.Title) == "" {
		return nil, apierrors.NewError(fmt.Errorf("title is required"), http.StatusBadRequest)
	}
	created, err := c.service.CreateDocument(ctx, &kbpkg.DocumentInput{
		Title:          req.Title,
		Category:       req.Category,
		Tags:           req.Tags,
		Source:         req.Source,
		Content:        req.Content,
		Enabled:        req.Enabled,
		AccountId:      req.AccountId,
		EmbeddingModel: req.EmbeddingModel,
	}, user.Id)
	if err != nil {
		if errors.Is(err, kbpkg.ErrDocumentNotFound) {
			return nil, notFoundError()
		}
		klog.Errorf("failed to create aiops kb document: %v", err)
		return nil, apierrors.ErrServerInternal
	}
	return documentToType(created), nil
}

func (c *controller) Update(ctx context.Context, req *types.UpdateKbDocumentRequest) (*types.AiopsKbDocument, error) {
	if err := controllerutil.CheckAdmin(ctx); err != nil {
		return nil, err
	}
	if req == nil || req.Id <= 0 {
		return nil, apierrors.NewError(fmt.Errorf("document id is required"), http.StatusBadRequest)
	}
	if strings.TrimSpace(req.Title) == "" {
		return nil, apierrors.NewError(fmt.Errorf("title is required"), http.StatusBadRequest)
	}
	updated, err := c.service.UpdateDocument(ctx, req.Id, &kbpkg.DocumentInput{
		Title:          req.Title,
		Category:       req.Category,
		Tags:           req.Tags,
		Source:         req.Source,
		Content:        req.Content,
		Enabled:        req.Enabled,
		AccountId:      req.AccountId,
		EmbeddingModel: req.EmbeddingModel,
	})
	if err != nil {
		if errors.Is(err, kbpkg.ErrDocumentNotFound) {
			return nil, notFoundError()
		}
		klog.Errorf("failed to update aiops kb document(%d): %v", req.Id, err)
		return nil, apierrors.ErrServerInternal
	}
	if updated == nil {
		return nil, notFoundError()
	}
	return documentToType(updated), nil
}

func (c *controller) Delete(ctx context.Context, documentId int64) error {
	if err := controllerutil.CheckAdmin(ctx); err != nil {
		return err
	}
	if documentId <= 0 {
		return apierrors.NewError(fmt.Errorf("document id is required"), http.StatusBadRequest)
	}
	if err := c.service.DeleteDocument(ctx, documentId); err != nil {
		if errors.Is(err, kbpkg.ErrDocumentNotFound) {
			return notFoundError()
		}
		klog.Errorf("failed to delete aiops kb document(%d): %v", documentId, err)
		return apierrors.ErrServerInternal
	}
	return nil
}

func (c *controller) Get(ctx context.Context, documentId int64) (*types.AiopsKbDocument, error) {
	if _, err := currentUser(ctx); err != nil {
		return nil, err
	}
	if documentId <= 0 {
		return nil, apierrors.NewError(fmt.Errorf("document id is required"), http.StatusBadRequest)
	}
	object, err := c.service.GetDocument(ctx, documentId)
	if err != nil {
		klog.Errorf("failed to get aiops kb document(%d): %v", documentId, err)
		return nil, apierrors.ErrServerInternal
	}
	if object == nil {
		return nil, notFoundError()
	}
	return documentToType(object), nil
}

func (c *controller) List(ctx context.Context, listOption types.ListOptions) (interface{}, error) {
	if _, err := currentUser(ctx); err != nil {
		return nil, err
	}
	listOption.SetDefaultPageOption()

	opts := []db.Options{
		db.WithKbDocumentTitleLike(strings.TrimSpace(listOption.NameSelector)),
		db.WithKbDocumentCategory(strings.TrimSpace(listOption.Category)),
	}
	if listOption.Enabled != nil {
		opts = append(opts, db.WithKbDocumentEnabled(*listOption.Enabled))
	}

	total, err := c.factory.Aiops().KbDocument().Count(ctx, opts...)
	if err != nil {
		klog.Errorf("failed to count aiops kb documents: %v", err)
		return nil, apierrors.ErrServerInternal
	}
	offset := (listOption.Page - 1) * listOption.Limit
	opts = append(opts, db.WithOrderByDesc(), db.WithOffset(offset), db.WithLimit(listOption.Limit))
	objects, err := c.factory.Aiops().KbDocument().List(ctx, opts...)
	if err != nil {
		klog.Errorf("failed to list aiops kb documents: %v", err)
		return nil, apierrors.ErrServerInternal
	}
	items := make([]types.AiopsKbDocument, 0, len(objects))
	for i := range objects {
		items = append(items, *documentToType(&objects[i]))
	}
	return types.PageResult{
		PageRequest: types.PageRequest{Page: listOption.Page, Limit: listOption.Limit},
		Total:       total,
		Items:       items,
	}, nil
}

func currentUser(ctx context.Context) (*model.User, error) {
	user, err := httputils.GetUserFromContext(ctx)
	if err != nil || user == nil {
		return nil, apierrors.NewError(fmt.Errorf("failed to get current user"), http.StatusUnauthorized)
	}
	return user, nil
}

func notFoundError() error {
	return apierrors.NewError(fmt.Errorf("kb document not found"), http.StatusNotFound)
}

func documentToType(object *model.AiopsKbDocument) *types.AiopsKbDocument {
	if object == nil {
		return nil
	}
	return &types.AiopsKbDocument{
		PixiuMeta: types.PixiuMeta{
			Id:              object.Id,
			ResourceVersion: object.ResourceVersion,
		},
		TimeMeta: types.TimeMeta{
			GmtCreate:   object.GmtCreate,
			GmtModified: object.GmtModified,
		},
		Title:      object.Title,
		Category:   object.Category,
		Tags:       object.Tags,
		Source:     object.Source,
		Content:    object.Content,
		Enabled:    object.Enabled,
		ChunkCount: object.ChunkCount,
		Status:     object.Status,
		UserId:     object.UserId,
		Extension:  object.Extension,
	}
}
