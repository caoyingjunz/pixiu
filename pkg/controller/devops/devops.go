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

// Package devops 管理执行集群：任何安装 Tekton 的集群都会被自动添加为执行集群，
// 供前端按所选集群组装 Tekton proxy API。
package devops

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	apierrors "github.com/caoyingjunz/pixiu/api/server/errors"
	controllerutil "github.com/caoyingjunz/pixiu/pkg/controller/util"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/types"
	utilerrors "github.com/caoyingjunz/pixiu/pkg/util/errors"
)

// TektonChartName 应用商店中 Tekton Operator chart 名称；安装成功自动记录执行集群。
const TektonChartName = "tekton-operator"

type Getter interface {
	Devops() Interface
}

type Interface interface {
	// ListClusters 列出全部执行集群（所有登录用户可读，用于流水线集群选择）。
	ListClusters(ctx context.Context) (*types.ListDevopsClustersResult, error)
	// CreateCluster 手动新增执行集群（root/admin）。
	CreateCluster(ctx context.Context, req *types.CreateDevopsClusterRequest) (*types.DevopsCluster, error)
	// DeleteCluster 按 id 删除执行集群（root/admin）。
	DeleteCluster(ctx context.Context, id int64) error
}

type controller struct {
	factory db.ShareDaoFactory
}

var _ Interface = &controller{}

func New(f db.ShareDaoFactory) Interface {
	return &controller{factory: f}
}

// decodeRunNodes 解析落库的 run_nodes JSON 数组；空串或非法内容返回空切片。
func decodeRunNodes(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return []string{}
	}
	var nodes []string
	if err := json.Unmarshal([]byte(raw), &nodes); err != nil || nodes == nil {
		return []string{}
	}
	return nodes
}

// normalizeRunNodes 逐项 trim、丢弃空串并保持顺序去重。
func normalizeRunNodes(nodes []string) []string {
	result := make([]string, 0, len(nodes))
	seen := make(map[string]struct{}, len(nodes))
	for _, node := range nodes {
		node = strings.TrimSpace(node)
		if node == "" {
			continue
		}
		if _, ok := seen[node]; ok {
			continue
		}
		seen[node] = struct{}{}
		result = append(result, node)
	}
	return result
}

func modelToType(object *model.DevopsCluster) *types.DevopsCluster {
	if object == nil {
		return nil
	}
	return &types.DevopsCluster{
		Id:           object.Id,
		Cluster:      object.Cluster,
		Namespace:    object.Namespace,
		Name:         object.Name,
		Description:  object.Description,
		RunNodes:     decodeRunNodes(object.RunNodes),
		RunNamespace: object.RunNamespace,
		GmtCreate:    object.GmtCreate.Format("2006-01-02 15:04:05"),
	}
}

func (c *controller) ListClusters(ctx context.Context) (*types.ListDevopsClustersResult, error) {
	objects, err := c.factory.Devops().List(ctx, db.WithOrderByASC())
	if err != nil {
		return nil, apierrors.ErrServerInternal
	}
	items := make([]types.DevopsCluster, 0, len(objects))
	for i := range objects {
		items = append(items, *modelToType(&objects[i]))
	}
	return &types.ListDevopsClustersResult{Items: items}, nil
}

func (c *controller) CreateCluster(ctx context.Context, req *types.CreateDevopsClusterRequest) (*types.DevopsCluster, error) {
	if err := controllerutil.CheckAdmin(ctx); err != nil {
		return nil, err
	}
	if req == nil {
		return nil, apierrors.NewError(fmt.Errorf("empty devops cluster request"), http.StatusBadRequest)
	}
	cluster := strings.TrimSpace(req.Cluster)
	namespace := strings.TrimSpace(req.Namespace)
	name := strings.TrimSpace(req.Name)
	description := strings.TrimSpace(req.Description)
	runNodes := normalizeRunNodes(req.RunNodes)
	runNamespace := strings.TrimSpace(req.RunNamespace)
	if cluster == "" || namespace == "" {
		return nil, apierrors.NewError(fmt.Errorf("cluster and namespace are required"), http.StatusBadRequest)
	}
	if runNamespace == "" {
		return nil, apierrors.NewError(fmt.Errorf("run_namespace is required"), http.StatusBadRequest)
	}
	if err := c.validateCluster(ctx, cluster); err != nil {
		return nil, err
	}
	existing, err := c.factory.Devops().List(ctx, db.WithDevopsCluster(cluster))
	if err != nil {
		return nil, apierrors.ErrServerInternal
	}
	if len(existing) > 0 {
		return nil, apierrors.NewError(fmt.Errorf("devops cluster %s already exists", cluster), http.StatusConflict)
	}
	if name != "" {
		if utf8.RuneCountInString(name) > 128 {
			return nil, apierrors.NewError(fmt.Errorf("devops cluster name is too long (max 128)"), http.StatusBadRequest)
		}
		dup, err := c.factory.Devops().List(ctx, db.WithName(name))
		if err != nil {
			return nil, apierrors.ErrServerInternal
		}
		if len(dup) > 0 {
			return nil, apierrors.NewError(fmt.Errorf("devops cluster name %s already exists", name), http.StatusConflict)
		}
	}
	if utf8.RuneCountInString(description) > 512 {
		return nil, apierrors.NewError(fmt.Errorf("devops cluster description is too long (max 512)"), http.StatusBadRequest)
	}
	if utf8.RuneCountInString(runNamespace) > 128 {
		return nil, apierrors.NewError(fmt.Errorf("devops cluster run_namespace is too long (max 128)"), http.StatusBadRequest)
	}
	if len(runNodes) > 64 {
		return nil, apierrors.NewError(fmt.Errorf("too many run nodes (max 64)"), http.StatusBadRequest)
	}
	for _, node := range runNodes {
		if utf8.RuneCountInString(node) > 128 {
			return nil, apierrors.NewError(fmt.Errorf("devops cluster run node is too long (max 128)"), http.StatusBadRequest)
		}
	}
	rawRunNodes, err := json.Marshal(runNodes)
	if err != nil {
		return nil, apierrors.ErrServerInternal
	}
	object := &model.DevopsCluster{
		Cluster:      cluster,
		Namespace:    namespace,
		Name:         name,
		Description:  description,
		RunNodes:     string(rawRunNodes),
		RunNamespace: runNamespace,
	}
	saved, err := c.factory.Devops().Create(ctx, object)
	if err != nil {
		return nil, apierrors.ErrServerInternal
	}
	return modelToType(saved), nil
}

func (c *controller) DeleteCluster(ctx context.Context, id int64) error {
	if err := controllerutil.CheckAdmin(ctx); err != nil {
		return err
	}
	if err := c.factory.Devops().Delete(ctx, id); err != nil {
		if utilerrors.IsRecordNotFound(err) {
			return apierrors.NewError(fmt.Errorf("devops cluster not found"), http.StatusNotFound)
		}
		return apierrors.ErrServerInternal
	}
	return nil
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

// RecordInstall 应用商店安装 Tekton chart 成功后自动添加执行集群与命名空间（幂等 upsert）。
func RecordInstall(ctx context.Context, factory db.ShareDaoFactory, cluster, namespace string) error {
	cluster = strings.TrimSpace(cluster)
	namespace = strings.TrimSpace(namespace)
	if cluster == "" || namespace == "" {
		return nil
	}
	existing, err := factory.Devops().List(ctx, db.WithDevopsCluster(cluster))
	if err != nil {
		return err
	}
	if len(existing) > 0 {
		return factory.Devops().Update(ctx, existing[0].Id, existing[0].ResourceVersion, map[string]interface{}{
			"namespace": namespace,
		})
	}
	_, err = factory.Devops().Create(ctx, &model.DevopsCluster{Cluster: cluster, Namespace: namespace})
	return err
}

// RecordUninstall 卸载 Tekton chart 成功后移除对应集群命名空间的执行集群（幂等）。
func RecordUninstall(ctx context.Context, factory db.ShareDaoFactory, cluster, namespace string) error {
	cluster = strings.TrimSpace(cluster)
	namespace = strings.TrimSpace(namespace)
	if cluster == "" || namespace == "" {
		return nil
	}
	objects, err := factory.Devops().List(ctx, db.WithDevopsCluster(cluster), db.WithNamespace(namespace))
	if err != nil {
		return err
	}
	for i := range objects {
		if err := factory.Devops().Delete(ctx, objects[i].Id); err != nil && !utilerrors.IsRecordNotFound(err) {
			return err
		}
	}
	return nil
}
