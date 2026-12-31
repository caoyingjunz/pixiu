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

// Package devops 管理执行集群：仅具备 Tekton API 的集群可被添加为执行集群，
// 供前端按所选集群组装 Tekton proxy API。
package devops

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/discovery"

	apierrors "github.com/caoyingjunz/pixiu/api/server/errors"
	"github.com/caoyingjunz/pixiu/cmd/app/config"
	"github.com/caoyingjunz/pixiu/pkg/client"
	clusterctrl "github.com/caoyingjunz/pixiu/pkg/controller/cluster"
	controllerutil "github.com/caoyingjunz/pixiu/pkg/controller/util"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/types"
	"github.com/caoyingjunz/pixiu/pkg/util/encryptutil"
	utilerrors "github.com/caoyingjunz/pixiu/pkg/util/errors"
)

// tektonAPIGroupVersion 探测执行集群 Tekton API 的 GroupVersion。
const tektonAPIGroupVersion = "tekton.dev/v1"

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

	// ListGroups 列出全部分组（所有登录用户可读）。
	ListGroups(ctx context.Context) (*types.ListDevopsGroupsResult, error)
	// CreateGroup 新增分组（root/admin）。
	CreateGroup(ctx context.Context, req *types.CreateDevopsGroupRequest) (*types.DevopsGroup, error)
	// UpdateGroup 更新分组的名称与描述（root/admin）。
	UpdateGroup(ctx context.Context, id int64, req *types.UpdateDevopsGroupRequest) (*types.DevopsGroup, error)
	// DeleteGroup 按 id 删除分组（root/admin）。
	DeleteGroup(ctx context.Context, id int64) error

	// ListCredentials 列出全部 CI/CD 凭据（所有登录用户可读，不返回密码）。
	ListCredentials(ctx context.Context) (*types.ListDevopsCredentialsResult, error)
	// CreateCredential 新增 CI/CD 凭据（root/admin）。
	CreateCredential(ctx context.Context, req *types.CreateDevopsCredentialRequest) (*types.DevopsCredential, error)
	// UpdateCredential 更新 CI/CD 凭据（root/admin）。
	UpdateCredential(ctx context.Context, id int64, req *types.UpdateDevopsCredentialRequest) (*types.DevopsCredential, error)
	// DeleteCredential 按 id 删除 CI/CD 凭据（root/admin）。
	DeleteCredential(ctx context.Context, id int64) error
	// SyncCredentials 将凭据同步到目标集群命名空间 Secret（所有登录用户可调）。
	SyncCredentials(ctx context.Context, req *types.SyncDevopsCredentialRequest) (*types.SyncDevopsCredentialsResult, error)

	// ListGitRefs 读取集群内 Pipeline CR 的代码仓库配置，通过 git 协议 ls-remote
	// 返回远端分支与 Tag 列表（仓库地址与凭据均来自集群内资源，不信任前端入参）。
	ListGitRefs(ctx context.Context, cluster, namespace, name string) (*types.DevopsGitRefsResult, error)
}

type controller struct {
	cc      config.Config
	factory db.ShareDaoFactory
	cipher  *encryptutil.Cipher
}

var _ Interface = &controller{}

func New(cfg config.Config, f db.ShareDaoFactory) Interface {
	return &controller{
		cc:      cfg,
		factory: f,
		cipher:  encryptutil.NewCipher(encryptutil.SaltDevopsCredential, cfg),
	}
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
	if err := c.validateTektonAPI(ctx, cluster); err != nil {
		return nil, err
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

// validateTektonAPI 校验集群具备 Tekton API（tekton.dev/v1），仅具备时才允许登记为执行集群。
func (c *controller) validateTektonAPI(ctx context.Context, cluster string) error {
	hasTekton, err := HasTektonAPI(ctx, c.factory, cluster)
	if err != nil {
		return apierrors.NewError(fmt.Errorf("failed to probe tekton API on cluster %s: %v", cluster, err), http.StatusBadRequest)
	}
	if !hasTekton {
		return apierrors.NewError(fmt.Errorf("cluster %s does not have tekton API (tekton.dev/v1)", cluster), http.StatusBadRequest)
	}
	return nil
}

// probeTektonAPI 探测 discovery 是否提供 Tekton API（tekton.dev/v1）。
func probeTektonAPI(d discovery.DiscoveryInterface) (bool, error) {
	if _, err := d.ServerResourcesForGroupVersion(tektonAPIGroupVersion); err != nil {
		if k8serrors.IsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// HasTektonAPI 探测集群是否具备 Tekton API（tekton.dev/v1）。
// (true, nil)=存在；(false, nil)=明确不存在（API 404）；其它错误（集群不存在/不可达/认证权限失败）返回 err，调用方不应据此判定不存在。
func HasTektonAPI(ctx context.Context, factory db.ShareDaoFactory, cluster string) (bool, error) {
	object, err := factory.Cluster().GetBy(ctx, db.WithName(cluster))
	if err != nil {
		return false, err
	}
	if object == nil {
		return false, fmt.Errorf("cluster %s not found", cluster)
	}
	opts := clusterctrl.ResolveClusterSetOptions(ctx, factory, object)
	cs, err := client.NewClusterSetWithOptions(object.KubeConfig, opts)
	if err != nil {
		return false, err
	}
	return probeTektonAPI(cs.Client.Discovery())
}
