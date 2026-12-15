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

import (
	"context"
	"time"

	"gorm.io/gorm"

	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/util/errors"
)

type MCPServerInterface interface {
	Create(ctx context.Context, object *model.AiopsMcpServer) (*model.AiopsMcpServer, error)
	Update(ctx context.Context, id int64, resourceVersion int64, updates map[string]interface{}) error
	Delete(ctx context.Context, id int64) error
	Get(ctx context.Context, id int64) (*model.AiopsMcpServer, error)
	List(ctx context.Context, opts ...Options) ([]model.AiopsMcpServer, error)
	Count(ctx context.Context, opts ...Options) (int64, error)
}

type MCPToolInterface interface {
	Create(ctx context.Context, object *model.AiopsMcpTool) (*model.AiopsMcpTool, error)
	DeleteByServerId(ctx context.Context, serverId int64) error
	ReplaceForServer(ctx context.Context, serverId int64, tools []model.AiopsMcpTool) error
	List(ctx context.Context, opts ...Options) ([]model.AiopsMcpTool, error)
	Count(ctx context.Context, opts ...Options) (int64, error)
}

// WithMCPServerId filters aiops_mcp_tools by server_id.
func WithMCPServerId(serverId int64) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if serverId == 0 {
			return tx
		}
		return tx.Where("server_id = ?", serverId)
	}
}

type mcpServer struct{ db *gorm.DB }

func newMCPServer(db *gorm.DB) MCPServerInterface { return &mcpServer{db: db} }

func (s *mcpServer) Create(ctx context.Context, object *model.AiopsMcpServer) (*model.AiopsMcpServer, error) {
	now := time.Now()
	object.GmtCreate = now
	object.GmtModified = now
	if err := s.db.WithContext(ctx).Create(object).Error; err != nil {
		return nil, err
	}
	return object, nil
}

func (s *mcpServer) Update(ctx context.Context, id int64, resourceVersion int64, updates map[string]interface{}) error {
	updates["gmt_modified"] = time.Now()
	updates["resource_version"] = resourceVersion + 1
	f := s.db.WithContext(ctx).Model(&model.AiopsMcpServer{}).
		Where("id = ? and resource_version = ?", id, resourceVersion).Updates(updates)
	if f.Error != nil {
		return f.Error
	}
	if f.RowsAffected == 0 {
		return errors.ErrRecordNotFound
	}
	return nil
}

func (s *mcpServer) Delete(ctx context.Context, id int64) error {
	f := s.db.WithContext(ctx).Where("id = ?", id).Delete(&model.AiopsMcpServer{})
	if f.Error != nil {
		return f.Error
	}
	if f.RowsAffected == 0 {
		return errors.ErrRecordNotFound
	}
	return nil
}

func (s *mcpServer) Get(ctx context.Context, id int64) (*model.AiopsMcpServer, error) {
	var object model.AiopsMcpServer
	if err := s.db.WithContext(ctx).Where("id = ?", id).First(&object).Error; err != nil {
		if errors.IsRecordNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return &object, nil
}

func (s *mcpServer) List(ctx context.Context, opts ...Options) ([]model.AiopsMcpServer, error) {
	var objects []model.AiopsMcpServer
	tx := s.db.WithContext(ctx)
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Find(&objects).Error; err != nil {
		return nil, err
	}
	return objects, nil
}

func (s *mcpServer) Count(ctx context.Context, opts ...Options) (int64, error) {
	var total int64
	tx := s.db.WithContext(ctx).Model(&model.AiopsMcpServer{})
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Count(&total).Error; err != nil {
		return 0, err
	}
	return total, nil
}

type mcpTool struct{ db *gorm.DB }

func newMCPTool(db *gorm.DB) MCPToolInterface { return &mcpTool{db: db} }

func (t *mcpTool) Create(ctx context.Context, object *model.AiopsMcpTool) (*model.AiopsMcpTool, error) {
	now := time.Now()
	object.GmtCreate = now
	object.GmtModified = now
	if err := t.db.WithContext(ctx).Create(object).Error; err != nil {
		return nil, err
	}
	return object, nil
}

func (t *mcpTool) DeleteByServerId(ctx context.Context, serverId int64) error {
	return t.db.WithContext(ctx).Where("server_id = ?", serverId).Delete(&model.AiopsMcpTool{}).Error
}

func (t *mcpTool) ReplaceForServer(ctx context.Context, serverId int64, tools []model.AiopsMcpTool) error {
	return t.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("server_id = ?", serverId).Delete(&model.AiopsMcpTool{}).Error; err != nil {
			return err
		}
		if len(tools) == 0 {
			return nil
		}
		now := time.Now()
		for i := range tools {
			tools[i].Id = 0
			tools[i].ResourceVersion = 0
			tools[i].ServerId = serverId
			tools[i].GmtCreate = now
			tools[i].GmtModified = now
		}
		return tx.Create(&tools).Error
	})
}

func (t *mcpTool) List(ctx context.Context, opts ...Options) ([]model.AiopsMcpTool, error) {
	var objects []model.AiopsMcpTool
	tx := t.db.WithContext(ctx)
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Find(&objects).Error; err != nil {
		return nil, err
	}
	return objects, nil
}

func (t *mcpTool) Count(ctx context.Context, opts ...Options) (int64, error) {
	var total int64
	tx := t.db.WithContext(ctx).Model(&model.AiopsMcpTool{})
	for _, opt := range opts {
		tx = opt(tx)
	}
	if err := tx.Count(&total).Error; err != nil {
		return 0, err
	}
	return total, nil
}
