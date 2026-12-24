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
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	apierrors "github.com/caoyingjunz/pixiu/api/server/errors"
	controllerutil "github.com/caoyingjunz/pixiu/pkg/controller/util"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/types"
	utilerrors "github.com/caoyingjunz/pixiu/pkg/util/errors"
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

	// 视图 CRUD（语义对齐 Jenkins View：对流水线做分类分组展示）。
	CreateView(ctx context.Context, req *types.CreateDevopsViewRequest) (*types.DevopsView, error)
	UpdateView(ctx context.Context, id int64, req *types.UpdateDevopsViewRequest) (*types.DevopsView, error)
	DeleteView(ctx context.Context, id int64) error
	GetView(ctx context.Context, id int64) (*types.DevopsView, error)
	ListViews(ctx context.Context, opts types.ListOptions) (*types.ListDevopsViewsResult, error)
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

// 支持的 DevOps 视图类型（对齐 Jenkins View 的列表/流水线/看板视图）。
var allowedViewTypes = map[string]struct{}{
	"list":      {},
	"pipeline":  {},
	"dashboard": {},
}

func marshalViewPipelines(pipelines []string) (string, error) {
	if len(pipelines) == 0 {
		return "[]", nil
	}
	data, err := json.Marshal(pipelines)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func unmarshalViewPipelines(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return []string{}
	}
	var pipelines []string
	if err := json.Unmarshal([]byte(raw), &pipelines); err != nil {
		return []string{}
	}
	if pipelines == nil {
		return []string{}
	}
	return pipelines
}

func convertView(object *model.DevopsView) *types.DevopsView {
	if object == nil {
		return nil
	}
	return &types.DevopsView{
		Id:              object.Id,
		Name:            object.Name,
		Description:     object.Description,
		ViewType:        object.ViewType,
		Cluster:         object.Cluster,
		Namespace:       object.Namespace,
		Pipelines:       unmarshalViewPipelines(object.Pipelines),
		Pattern:         object.Pattern,
		IsDefault:       object.IsDefault,
		ResourceVersion: object.ResourceVersion,
		GmtCreate:       object.GmtCreate.Format("2006-01-02 15:04:05"),
		GmtModified:     object.GmtModified.Format("2006-01-02 15:04:05"),
	}
}

func validateViewFields(name, viewType, pattern string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("view name is required")
	}
	if viewType == "" {
		viewType = "list"
	}
	if _, ok := allowedViewTypes[viewType]; !ok {
		return fmt.Errorf("unsupported view type %q", viewType)
	}
	if strings.TrimSpace(pattern) != "" {
		if _, err := regexp.Compile(pattern); err != nil {
			return fmt.Errorf("invalid view pattern: %v", err)
		}
	}
	return nil
}

func (c *controller) validateViewCluster(ctx context.Context, cluster string) error {
	if strings.TrimSpace(cluster) == "" {
		return nil
	}
	return c.validateCluster(ctx, cluster)
}

func (c *controller) CreateView(ctx context.Context, req *types.CreateDevopsViewRequest) (*types.DevopsView, error) {
	if err := controllerutil.CheckAdmin(ctx); err != nil {
		return nil, err
	}
	if req == nil {
		return nil, apierrors.NewError(fmt.Errorf("empty devops view request"), http.StatusBadRequest)
	}
	name := strings.TrimSpace(req.Name)
	viewType := strings.TrimSpace(req.ViewType)
	if viewType == "" {
		viewType = "list"
	}
	pattern := strings.TrimSpace(req.Pattern)
	if err := validateViewFields(name, viewType, pattern); err != nil {
		return nil, apierrors.NewError(err, http.StatusBadRequest)
	}
	if err := c.validateViewCluster(ctx, req.Cluster); err != nil {
		return nil, err
	}

	existing, err := c.factory.Devops().View().List(ctx, db.WithName(name))
	if err != nil {
		return nil, apierrors.ErrServerInternal
	}
	if len(existing) > 0 {
		return nil, apierrors.NewError(fmt.Errorf("devops view %s already exists", name), http.StatusConflict)
	}

	pipelines, err := marshalViewPipelines(req.Pipelines)
	if err != nil {
		return nil, apierrors.ErrServerInternal
	}
	object := &model.DevopsView{
		Name:        name,
		Description: strings.TrimSpace(req.Description),
		ViewType:    viewType,
		Cluster:     strings.TrimSpace(req.Cluster),
		Namespace:   strings.TrimSpace(req.Namespace),
		Pipelines:   pipelines,
		Pattern:     pattern,
		IsDefault:   req.IsDefault,
	}
	if req.IsDefault {
		if err := c.factory.Devops().View().ClearDefault(ctx, 0); err != nil {
			return nil, apierrors.ErrServerInternal
		}
	}
	created, err := c.factory.Devops().View().Create(ctx, object)
	if err != nil {
		return nil, apierrors.ErrServerInternal
	}
	return convertView(created), nil
}

func (c *controller) UpdateView(ctx context.Context, id int64, req *types.UpdateDevopsViewRequest) (*types.DevopsView, error) {
	if err := controllerutil.CheckAdmin(ctx); err != nil {
		return nil, err
	}
	if req == nil {
		return nil, apierrors.NewError(fmt.Errorf("empty devops view request"), http.StatusBadRequest)
	}
	current, err := c.factory.Devops().View().Get(ctx, id)
	if err != nil {
		return nil, apierrors.ErrServerInternal
	}
	if current == nil {
		return nil, apierrors.NewError(fmt.Errorf("devops view not found"), http.StatusNotFound)
	}
	name := strings.TrimSpace(req.Name)
	viewType := strings.TrimSpace(req.ViewType)
	if viewType == "" {
		viewType = current.ViewType
	}
	pattern := strings.TrimSpace(req.Pattern)
	if err := validateViewFields(name, viewType, pattern); err != nil {
		return nil, apierrors.NewError(err, http.StatusBadRequest)
	}
	if err := c.validateViewCluster(ctx, req.Cluster); err != nil {
		return nil, err
	}
	if name != current.Name {
		duplicated, err := c.factory.Devops().View().List(ctx, db.WithName(name))
		if err != nil {
			return nil, apierrors.ErrServerInternal
		}
		if len(duplicated) > 0 {
			return nil, apierrors.NewError(fmt.Errorf("devops view %s already exists", name), http.StatusConflict)
		}
	}

	pipelines, err := marshalViewPipelines(req.Pipelines)
	if err != nil {
		return nil, apierrors.ErrServerInternal
	}
	version := current.ResourceVersion
	if req.ResourceVersion > 0 {
		version = req.ResourceVersion
	}
	updates := map[string]interface{}{
		"name":        name,
		"description": strings.TrimSpace(req.Description),
		"view_type":   viewType,
		"cluster":     strings.TrimSpace(req.Cluster),
		"namespace":   strings.TrimSpace(req.Namespace),
		"pipelines":   pipelines,
		"pattern":     pattern,
		"is_default":  req.IsDefault,
	}
	if req.IsDefault {
		if err := c.factory.Devops().View().ClearDefault(ctx, id); err != nil {
			return nil, apierrors.ErrServerInternal
		}
	}
	if err := c.factory.Devops().View().Update(ctx, id, version, updates); err != nil {
		if utilerrors.IsRecordNotFound(err) {
			return nil, apierrors.NewError(fmt.Errorf("devops view not found"), http.StatusNotFound)
		}
		return nil, apierrors.ErrServerInternal
	}
	return c.GetView(ctx, id)
}

func (c *controller) DeleteView(ctx context.Context, id int64) error {
	if err := controllerutil.CheckAdmin(ctx); err != nil {
		return err
	}
	if err := c.factory.Devops().View().Delete(ctx, id); err != nil {
		if utilerrors.IsRecordNotFound(err) {
			return apierrors.NewError(fmt.Errorf("devops view not found"), http.StatusNotFound)
		}
		return apierrors.ErrServerInternal
	}
	return nil
}

func (c *controller) GetView(ctx context.Context, id int64) (*types.DevopsView, error) {
	object, err := c.factory.Devops().View().Get(ctx, id)
	if err != nil {
		return nil, apierrors.ErrServerInternal
	}
	if object == nil {
		return nil, apierrors.NewError(fmt.Errorf("devops view not found"), http.StatusNotFound)
	}
	return convertView(object), nil
}

func (c *controller) ListViews(ctx context.Context, opts types.ListOptions) (*types.ListDevopsViewsResult, error) {
	opts.SetDefaultPageOption()
	filterOpts := []db.Options{db.WithNameLike(opts.NameSelector)}
	total, err := c.factory.Devops().View().Count(ctx, filterOpts...)
	if err != nil {
		return nil, apierrors.ErrServerInternal
	}
	offset := (opts.Page - 1) * opts.Limit
	listOpts := append(filterOpts, db.WithOffset(offset), db.WithLimit(opts.Limit))
	objects, err := c.factory.Devops().View().List(ctx, listOpts...)
	if err != nil {
		return nil, apierrors.ErrServerInternal
	}
	items := make([]types.DevopsView, 0, len(objects))
	for i := range objects {
		items = append(items, *convertView(&objects[i]))
	}
	return &types.ListDevopsViewsResult{Items: items, Total: total}, nil
}
