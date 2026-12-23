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

// Package devops 管理 DevOps 启用配置（全局单例）：记录 Tekton 安装所在集群与命名空间，
// 供前端在启用后按真实集群名组装 Tekton proxy API。
package devops

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	apierrors "github.com/caoyingjunz/pixiu/api/server/errors"
	controllerutil "github.com/caoyingjunz/pixiu/pkg/controller/util"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/types"
)

// TektonChartName 应用商店中 Tekton Operator chart 名称；安装成功自动记录 DevOps 安装集群。
const TektonChartName = "tekton-operator"

type Getter interface {
	Devops() Interface
}

type Interface interface {
	// GetConfig 读取当前 DevOps 启用配置；未写入时返回 enabled=false 的空配置。
	GetConfig(ctx context.Context) (*types.DevopsConfig, error)
	// UpdateConfig 手动更新 DevOps 配置（root/admin）。
	UpdateConfig(ctx context.Context, req *types.UpdateDevopsConfigRequest) (*types.DevopsConfig, error)
}

type controller struct {
	factory db.ShareDaoFactory
}

var _ Interface = &controller{}

func New(f db.ShareDaoFactory) Interface {
	return &controller{factory: f}
}

func (c *controller) GetConfig(ctx context.Context) (*types.DevopsConfig, error) {
	object, err := c.factory.Devops().Get(ctx)
	if err != nil {
		return nil, apierrors.ErrServerInternal
	}
	if object == nil {
		return &types.DevopsConfig{}, nil
	}
	return &types.DevopsConfig{
		Enabled:   object.Enabled,
		Cluster:   object.Cluster,
		Namespace: object.Namespace,
	}, nil
}

func (c *controller) UpdateConfig(ctx context.Context, req *types.UpdateDevopsConfigRequest) (*types.DevopsConfig, error) {
	if err := controllerutil.CheckAdmin(ctx); err != nil {
		return nil, err
	}

	current, err := c.GetConfig(ctx)
	if err != nil {
		return nil, err
	}
	cluster, namespace, enabled, err := resolveConfig(current, req)
	if err != nil {
		return nil, apierrors.NewError(err, http.StatusBadRequest)
	}
	if cluster != "" && (enabled || req.Cluster != "") {
		if err := c.validateCluster(ctx, cluster); err != nil {
			return nil, err
		}
	}

	saved, err := c.upsert(ctx, cluster, namespace, enabled)
	if err != nil {
		return nil, err
	}
	return saved, nil
}

// resolveConfig 合并既有配置与请求值：请求值优先，缺省沿用当前持久化值；启用时集群与命名空间必填。
func resolveConfig(current *types.DevopsConfig, req *types.UpdateDevopsConfigRequest) (string, string, bool, error) {
	if req == nil {
		return "", "", false, fmt.Errorf("empty devops config request")
	}
	cluster := strings.TrimSpace(req.Cluster)
	if cluster == "" && current != nil {
		cluster = current.Cluster
	}
	namespace := strings.TrimSpace(req.Namespace)
	if namespace == "" && current != nil {
		namespace = current.Namespace
	}
	if req.Enabled && (cluster == "" || namespace == "") {
		return "", "", false, fmt.Errorf("enabled devops requires cluster and namespace")
	}
	return cluster, namespace, req.Enabled, nil
}

func (c *controller) validateCluster(ctx context.Context, cluster string) error {
	object, err := c.factory.Cluster().GetBy(ctx, db.WithName(cluster))
	if err != nil {
		return apierrors.ErrServerInternal
	}
	if object == nil {
		return apierrors.NewError(fmt.Errorf("cluster %s not found", cluster), http.StatusBadRequest)
	}
	return nil
}

func (c *controller) upsert(ctx context.Context, cluster, namespace string, enabled bool) (*types.DevopsConfig, error) {
	object := &model.DevopsConfig{
		ConfigKey: model.DevopsDefaultConfigKey,
		Cluster:   cluster,
		Namespace: namespace,
		Enabled:   enabled,
	}
	if err := c.factory.Devops().Upsert(ctx, object); err != nil {
		return nil, apierrors.ErrServerInternal
	}
	return c.GetConfig(ctx)
}

// RecordInstall 应用商店安装 Tekton chart 成功后自动记录 DevOps 启用集群与命名空间。
func RecordInstall(ctx context.Context, factory db.ShareDaoFactory, cluster, namespace string) error {
	cluster = strings.TrimSpace(cluster)
	namespace = strings.TrimSpace(namespace)
	if cluster == "" || namespace == "" {
		return nil
	}
	_, err := (&controller{factory: factory}).upsert(ctx, cluster, namespace, true)
	return err
}

// RecordUninstall 卸载 Tekton chart 成功后，若配置仍指向该集群命名空间则自动停用。
func RecordUninstall(ctx context.Context, factory db.ShareDaoFactory, cluster, namespace string) error {
	object, err := factory.Devops().Get(ctx)
	if err != nil {
		return err
	}
	if object == nil || object.Cluster != cluster || object.Namespace != namespace {
		return nil
	}
	object.Enabled = false
	return factory.Devops().Upsert(ctx, object)
}
