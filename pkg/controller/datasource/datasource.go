/*
Copyright 2024 The Pixiu Authors.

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

package datasource

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"k8s.io/klog/v2"

	apierrors "github.com/caoyingjunz/pixiu/api/server/errors"
	"github.com/caoyingjunz/pixiu/api/server/httputils"
	"github.com/caoyingjunz/pixiu/cmd/app/config"
	controllerutil "github.com/caoyingjunz/pixiu/pkg/controller/util"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/types"
	utilerrors "github.com/caoyingjunz/pixiu/pkg/util/errors"
)

type Getter interface {
	Datasource() Interface
}

type Interface interface {
	Create(ctx context.Context, req *types.CreateDatasourceRequest) (*types.Datasource, error)
	Update(ctx context.Context, req *types.UpdateDatasourceRequest) error
	Delete(ctx context.Context, datasourceId int64) error
	Get(ctx context.Context, datasourceId int64, options ...GetOption) (*types.Datasource, error)
	List(ctx context.Context, listOption types.ListOptions) (interface{}, error)
}

type GetOption func(*getOptions)

type getOptions struct {
	redact bool
	// proxyCluster 非空表示集群代理代答场景（/pixiu/proxy/{cluster}/.../services/.../proxy）：
	// 跳过数据源级资源校验，改为校验数据源归属集群，见 Get 内注释。
	proxyCluster string
}

func WithCredentials() GetOption {
	return func(options *getOptions) {
		options.redact = false
	}
}

// WithProxyCluster 声明本次 Get 来自集群代理路径，仅用于按被代理集群解析数据源凭证。
func WithProxyCluster(clusterName string) GetOption {
	return func(options *getOptions) {
		options.proxyCluster = clusterName
	}
}

type controller struct {
	cc      config.Config
	factory db.ShareDaoFactory
}

func New(cfg config.Config, f db.ShareDaoFactory) Interface {
	return &controller{cc: cfg, factory: f}
}

func externalPrometheusCluster(external bool, typ model.DatasourceType, subType model.DatasourceSubType, clusterName string) string {
	if external && typ == model.DatasourceTypeAlert && subType == model.DatasourceSubTypePrometheus {
		return clusterName
	}
	return ""
}

func lockPrometheusClusters(ctx context.Context, factory db.ShareDaoFactory, previous, next string) error {
	names := []string{previous}
	if previous != next {
		names = append(names, next)
	}
	// Moves between two clusters must acquire their locks in a consistent order.
	sort.Strings(names)
	for _, name := range names {
		if name == "" {
			continue
		}
		cluster, err := factory.Cluster().GetBy(ctx, db.WithName(name), db.WithForUpdate())
		if err != nil {
			klog.Errorf("failed to get Prometheus binding cluster %q: %v", name, err)
			return apierrors.ErrServerInternal
		}
		if cluster == nil && name != next {
			// Only an administrator may clear an orphaned binding.
			if _, err := httputils.CheckRootUser(ctx); err != nil {
				return err
			}
			continue
		}
		if cluster == nil || (name == next && (cluster.OwnerReference != 0 || cluster.PermissionId != 0)) {
			return apierrors.NewError(fmt.Errorf("invalid primary cluster %q for Prometheus binding", name), http.StatusBadRequest)
		}
		if err := controllerutil.CheckResourceOwner(ctx, cluster.UserId); err != nil {
			return err
		}
	}
	return nil
}

func (c *controller) writePrometheusBinding(
	ctx context.Context, previous, next string, keepID int64, expected []types.PrometheusBindingVersion,
	write func(db.ShareDaoFactory) error,
) error {
	if len(expected) != 0 && next == "" {
		return apierrors.NewError(fmt.Errorf("替换关联时必须指定目标集群"), http.StatusBadRequest)
	}
	if previous == next && len(expected) == 0 {
		return write(c.factory)
	}
	err := c.factory.Transaction(ctx, func(tx db.ShareDaoFactory) error {
		if err := lockPrometheusClusters(ctx, tx, previous, next); err != nil {
			return err
		}
		if next != "" {
			if err := detachReplacedPrometheus(ctx, tx, next, keepID, expected); err != nil {
				return err
			}
		}
		return write(tx)
	})
	if err != nil {
		if _, ok := err.(apierrors.Error); ok {
			return err
		}
		klog.Errorf("failed to write external Prometheus binding: %v", err)
		return apierrors.ErrServerInternal
	}
	return nil
}

func detachReplacedPrometheus(
	ctx context.Context, tx db.ShareDaoFactory, clusterName string, keepID int64, expected []types.PrometheusBindingVersion,
) error {
	dao := tx.Datasource()
	bindings, err := dao.List(ctx,
		db.WithClusterName(clusterName),
		db.WithDatasourceType(model.DatasourceTypeAlert),
		db.WithDatasourceSubType(model.DatasourceSubTypePrometheus),
	)
	if err != nil {
		return err
	}
	displaced := make([]model.Datasource, 0, len(bindings))
	for _, binding := range bindings {
		if binding.External && binding.Id != keepID {
			displaced = append(displaced, binding)
		}
	}
	conflict := apierrors.NewError(fmt.Errorf("目标集群的外部 Prometheus 关联已存在或已变化，请重新确认后保存"), http.StatusConflict)
	versions := make(map[int64]int64, len(expected))
	for _, binding := range expected {
		versions[binding.Id] = binding.ResourceVersion
	}
	if len(expected) != len(versions) || len(versions) != len(displaced) {
		return conflict
	}
	for _, binding := range displaced {
		if version, ok := versions[binding.Id]; !ok || version != binding.ResourceVersion {
			return conflict
		}
		if err := controllerutil.CheckResourceAccess(ctx, tx, binding.UserId, types.ResourceTypeDatasource, binding.Id); err != nil {
			return err
		}
	}
	for _, binding := range displaced {
		if err := dao.Update(ctx, binding.Id, binding.ResourceVersion, map[string]interface{}{"cluster_name": ""}); err != nil {
			if utilerrors.IsRecordNotFound(err) {
				return conflict
			}
			return err
		}
	}
	return nil
}

func preCreate(ctx context.Context, factory db.ShareDaoFactory, req *types.CreateDatasourceRequest) error {
	datasources, err := factory.Datasource().List(
		ctx,
		db.WithClusterName(req.ClusterName),
		db.WithDatasourceType(req.Type),
	)
	if err != nil {
		klog.Errorf(
			"failed to list datasources for validation cluster=%s type=%d sub_type=%s name=%s: %v",
			req.ClusterName,
			req.Type,
			req.SubType,
			req.Name,
			err,
		)
		return apierrors.ErrServerInternal
	}

	for _, datasource := range datasources {
		if datasource.Name == req.Name {
			return apierrors.NewError(
				fmt.Errorf("datasource already exists: cluster=%s type=%d name=%s",
					req.ClusterName, req.Type, req.Name),
				http.StatusConflict,
			)
		}
	}

	return nil
}

func (c *controller) Create(ctx context.Context, req *types.CreateDatasourceRequest) (*types.Datasource, error) {
	if err := validateRedisConstraint(req); err != nil {
		return nil, err
	}
	if err := validatePostgresConstraint(req); err != nil {
		return nil, err
	}
	if err := validateStorageConstraint(req, true); err != nil {
		return nil, err
	}
	if !req.External && req.ClusterName == "" {
		return nil, apierrors.NewError(
			fmt.Errorf("cluster_name is required when datasource is not external"),
			http.StatusBadRequest,
		)
	}
	if req.Config == nil {
		return nil, apierrors.NewError(fmt.Errorf("datasource config is required"), http.StatusBadRequest)
	}

	// 对配置进行简化，移除不必要的配置
	req.Config.Clean(req.Type, req.SubType)
	cfg, err := req.Config.Marshal()
	if err != nil {
		return nil, apierrors.NewError(fmt.Errorf("invalid datasource config: %v", err), http.StatusBadRequest)
	}

	next := externalPrometheusCluster(req.External, req.Type, req.SubType, req.ClusterName)
	var created *types.Datasource
	err = c.writePrometheusBinding(ctx, "", next, 0, req.ReplacePrometheusBindings, func(tx db.ShareDaoFactory) error {
		if err := preCreate(ctx, tx, req); err != nil {
			return err
		}
		object, err := tx.Datasource().Create(ctx, &model.Datasource{
			UserId:      req.UserId,
			ClusterName: req.ClusterName,
			Name:        req.Name,
			Type:        req.Type,
			SubType:     req.SubType,
			Config:      cfg,
			External:    req.External,
			Description: req.Description,
		})
		if err != nil {
			klog.Errorf("failed to create datasource %s: %v", req.Name, err)
			return apierrors.ErrServerInternal
		}
		created, err = modelToTypeWithRedaction(object, true)
		if err != nil {
			return apierrors.ErrServerInternal
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return created, nil
}

// validateRedisConstraint 校验 Redis 数据源的约束：
// 1. type 与 sub_type 必须配对（redis 可搭配缓存/中间件类型）；2. 仅支持外部直连；3. 必须提供连接地址
func validateRedisConstraint(req *types.CreateDatasourceRequest) error {
	isRedisType := req.Type == model.DatasourceTypeRedis
	isRedisSubType := req.SubType == model.DatasourceSubTypeRedis
	// 缓存类型仅与 redis 配对
	if isRedisType && !isRedisSubType {
		return apierrors.NewError(
			fmt.Errorf("cache datasource requires sub_type=%s", model.DatasourceSubTypeRedis),
			http.StatusBadRequest,
		)
	}
	// redis 允许搭配缓存（存量）或中间件类型
	if isRedisSubType && !isRedisType && req.Type != model.DatasourceTypeMiddleware {
		return apierrors.NewError(
			fmt.Errorf("redis datasource requires type=%d or type=%d", model.DatasourceTypeRedis, model.DatasourceTypeMiddleware),
			http.StatusBadRequest,
		)
	}
	if !isRedisSubType {
		return nil
	}
	if !req.External {
		return apierrors.NewError(
			fmt.Errorf("redis datasource only supports external direct connection, please enable external"),
			http.StatusBadRequest,
		)
	}
	if req.Config == nil || req.Config.Redis == nil {
		return apierrors.NewError(
			fmt.Errorf("redis datasource requires config.redis"),
			http.StatusBadRequest,
		)
	}

	redisCfg := req.Config.Redis
	// 归一化模式并按模式校验连接配置
	redisCfg.Mode = redisCfg.NormalizeMode()
	switch redisCfg.Mode {
	case types.RedisModeSentinel:
		if strings.TrimSpace(redisCfg.MasterName) == "" || len(redisCfg.Addresses) == 0 {
			return apierrors.NewError(
				fmt.Errorf("redis sentinel mode requires master_name and addresses"),
				http.StatusBadRequest,
			)
		}
	case types.RedisModeCluster:
		if len(redisCfg.Addresses) == 0 {
			return apierrors.NewError(
				fmt.Errorf("redis cluster mode requires addresses"),
				http.StatusBadRequest,
			)
		}
		redisCfg.DB = 0 // Redis Cluster 仅支持 db 0
	default:
		if strings.TrimSpace(redisCfg.Address) == "" {
			return apierrors.NewError(
				fmt.Errorf("redis standalone mode requires address (host:port)"),
				http.StatusBadRequest,
			)
		}
	}
	return nil
}

func validatePostgresConstraint(req *types.CreateDatasourceRequest) error {
	if req.SubType != model.DatasourceSubTypePostgres {
		return nil
	}
	if req.Type != model.DatasourceTypeMiddleware || !req.External {
		return apierrors.NewError(fmt.Errorf("postgres datasource requires middleware type and external direct connection"), http.StatusBadRequest)
	}
	if req.Config == nil || req.Config.Postgres == nil {
		return apierrors.NewError(fmt.Errorf("postgres datasource requires config.postgres"), http.StatusBadRequest)
	}
	cfg := req.Config.Postgres
	if strings.TrimSpace(cfg.Host) == "" || strings.TrimSpace(cfg.UserName) == "" {
		return apierrors.NewError(fmt.Errorf("postgres datasource requires host and user_name"), http.StatusBadRequest)
	}
	if cfg.Port <= 0 {
		cfg.Port = 5432
	}
	if strings.TrimSpace(cfg.Database) == "" {
		cfg.Database = "postgres"
	}
	if strings.TrimSpace(cfg.SSLMode) == "" {
		cfg.SSLMode = "prefer"
	}
	return nil
}

// validateStorageConstraint 校验对象存储数据源只能通过外部 HTTP 地址访问。
// 对象存储服务不对应 Pixiu 集群内的 Service，因此不支持内部数据源模式。
//
// 地址与 Access Key 也在这里前移校验：否则「创建成功、进对象管理才报错」的体验很差
// （storage.clientFor 在使用时才兜底，报错时机太晚）。
// requireSecret 为 false 时跳过 Secret Key 校验，供 Update 使用——编辑表单留空表示不修改。
func validateStorageConstraint(req *types.CreateDatasourceRequest, requireSecret bool) error {
	if req.SubType != model.DatasourceSubTypeStorage {
		return nil
	}
	if req.Type != model.DatasourceTypeMiddleware {
		return apierrors.NewError(
			fmt.Errorf("storage datasource requires type=%d", model.DatasourceTypeMiddleware),
			http.StatusBadRequest,
		)
	}
	if !req.External {
		return apierrors.NewError(
			fmt.Errorf("storage datasource only supports external direct connection, please enable external"),
			http.StatusBadRequest,
		)
	}
	if req.Config == nil || req.Config.Storage == nil {
		return apierrors.NewError(
			fmt.Errorf("storage datasource requires config.storage"),
			http.StatusBadRequest,
		)
	}

	sc := req.Config.Storage
	endpoint := strings.TrimSpace(sc.Endpoint)
	if endpoint == "" && req.Config.Log != nil {
		// 兼容存量数据：地址与凭据曾统一落在通用 log 配置里（clientFor 有同款回退）
		endpoint = strings.TrimSpace(req.Config.Log.URL)
	}
	if endpoint == "" {
		return apierrors.NewError(fmt.Errorf("storage endpoint is required"), http.StatusBadRequest)
	}
	if !strings.HasPrefix(endpoint, "http://") && !strings.HasPrefix(endpoint, "https://") {
		return apierrors.NewError(
			fmt.Errorf("storage endpoint must start with http:// or https://"),
			http.StatusBadRequest,
		)
	}

	accessKey := strings.TrimSpace(sc.AccessKeyID)
	if accessKey == "" && req.Config.Log != nil {
		accessKey = strings.TrimSpace(req.Config.Log.UserName)
	}
	if accessKey == "" {
		return apierrors.NewError(fmt.Errorf("storage access key is required"), http.StatusBadRequest)
	}
	if requireSecret && strings.TrimSpace(sc.SecretAccessKey) == "" {
		if req.Config.Log == nil || req.Config.Log.Password == "" {
			return apierrors.NewError(fmt.Errorf("storage secret key is required"), http.StatusBadRequest)
		}
	}
	return nil
}

// 更新前置检查：资源存在
func (c *controller) preUpdate(ctx context.Context, id int64) (*model.Datasource, error) {
	old, err := c.factory.Datasource().Get(ctx, id)
	if err != nil {
		klog.Errorf("failed to get datasource(%d): %v", id, err)
		return nil, apierrors.ErrServerInternal
	}
	if old == nil {
		return nil, apierrors.NewError(fmt.Errorf("datasource not found"), http.StatusNotFound)
	}
	return old, nil
}

func (c *controller) Update(ctx context.Context, req *types.UpdateDatasourceRequest) error {
	if err := validateRedisConstraint(&req.CreateDatasourceRequest); err != nil {
		return err
	}
	if err := validatePostgresConstraint(&req.CreateDatasourceRequest); err != nil {
		return err
	}
	if err := validateStorageConstraint(&req.CreateDatasourceRequest, false); err != nil {
		return err
	}
	old, err := c.preUpdate(ctx, req.Id)
	if err != nil {
		klog.Errorf("pre-update check failed for datasource(%d): %v", req.Id, err)
		return err
	}

	// 资源级授权校验：超管放行 → 资源 owner 放行 → 角色 scope 命中放行
	if err = controllerutil.CheckResourceAccess(ctx, c.factory, old.UserId, types.ResourceTypeDatasource, req.Id); err != nil {
		return err
	}
	previous := externalPrometheusCluster(old.External, old.Type, old.SubType, old.ClusterName)
	next := externalPrometheusCluster(req.External, req.Type, req.SubType, req.ClusterName)
	updates := make(map[string]interface{})

	if req.Config != nil {
		if err = preserveDatasourcePasswords(req.Config, old.Config); err != nil {
			klog.Errorf("failed to preserve datasource(%d) credentials: %v", req.Id, err)
			return apierrors.ErrServerInternal
		}
		req.Config.Clean(req.Type, req.SubType)
		cfg, err := req.Config.Marshal()
		if err != nil {
			return err
		}
		if cfg != old.Config {
			updates["config"] = cfg
		}
	} else if req.Type != old.Type || req.SubType != old.SubType || req.External != old.External {
		return apierrors.NewError(fmt.Errorf("datasource config is required when changing type or source"), http.StatusBadRequest)
	}

	if req.Name != old.Name {
		updates["name"] = req.Name
	}
	if req.ClusterName != old.ClusterName {
		updates["cluster_name"] = req.ClusterName
	}
	if req.Type != old.Type {
		updates["type"] = req.Type
	}
	if req.SubType != old.SubType {
		updates["sub_type"] = req.SubType
	}
	if req.External != old.External {
		updates["external"] = req.External
	}
	if req.Description != old.Description {
		updates["description"] = req.Description
	}

	if len(updates) == 0 && len(req.ReplacePrometheusBindings) == 0 {
		klog.V(2).Infof("datasource(%d): no fields to update", req.Id)
		return nil
	}
	return c.writePrometheusBinding(ctx, previous, next, req.Id, req.ReplacePrometheusBindings, func(tx db.ShareDaoFactory) error {
		if err := tx.Datasource().Update(ctx, req.Id, req.ResourceVersion, updates); err != nil {
			if utilerrors.IsRecordNotFound(err) {
				return apierrors.NewError(
					fmt.Errorf("datasource not found or resource version conflict"),
					http.StatusConflict,
				)
			}
			klog.Errorf("failed to update datasource %d: %v", req.Id, err)
			return apierrors.ErrServerInternal
		}
		return nil
	})
}

func (c *controller) Delete(ctx context.Context, datasourceId int64) error {
	object, err := c.factory.Datasource().Get(ctx, datasourceId)
	if err != nil {
		klog.Errorf("failed to get datasource(%d): %v", datasourceId, err)
		return apierrors.ErrServerInternal
	}
	if object == nil {
		return apierrors.NewError(fmt.Errorf("datasource not found"), http.StatusNotFound)
	}
	if err = controllerutil.CheckResourceAccess(ctx, c.factory, object.UserId, types.ResourceTypeDatasource, datasourceId); err != nil {
		return err
	}
	if err := c.factory.Datasource().Delete(ctx, datasourceId); err != nil {
		if utilerrors.IsRecordNotFound(err) {
			return apierrors.NewError(fmt.Errorf("datasource not found"), http.StatusNotFound)
		}
		klog.Errorf("failed to delete datasource %d: %v", datasourceId, err)
		return apierrors.ErrServerInternal
	}
	return nil
}

func (c *controller) Get(ctx context.Context, datasourceId int64, options ...GetOption) (*types.Datasource, error) {
	getOptions := getOptions{redact: true}
	for _, option := range options {
		option(&getOptions)
	}

	object, err := c.factory.Datasource().Get(ctx, datasourceId)
	if err != nil {
		klog.Errorf("failed to get datasource(%d): %v", datasourceId, err)
		return nil, apierrors.ErrServerInternal
	}
	if object == nil {
		return nil, apierrors.NewError(fmt.Errorf("datasource not found"), http.StatusNotFound)
	}
	if getOptions.proxyCluster != "" {
		// 集群代理代答：调用方已经 AuthorizeClusterAccessByName 完成被代理集群的访问鉴权
		// （主集群名访问时回落到授权子集群 scoped kubeconfig，不会放行 admin 凭证）。
		// 数据源在此仅用于向上游注入凭证，且路由层已通过 validateInternalDatasourceTarget
		// 将数据源地址与请求目标 Service/namespace/port 强绑定；若再套数据源级 owner 校验，
		// 仅有集群级权限的被授权人（数据源 owner 是主集群管理员）会 403，导致监控指标全部无数据。
		// 这里只放行「内部数据源且归属被代理集群（或其主集群）」，防止跨集群挪用数据源凭证。
		allowed, belongsErr := c.belongsToProxyCluster(ctx, object.ClusterName, getOptions.proxyCluster)
		if belongsErr != nil {
			return nil, belongsErr
		}
		if object.External || !allowed {
			return nil, apierrors.NewError(
				fmt.Errorf("datasource %d does not belong to cluster %s", datasourceId, getOptions.proxyCluster),
				http.StatusForbidden,
			)
		}
	} else if err = controllerutil.CheckResourceAccess(ctx, c.factory, object.UserId, types.ResourceTypeDatasource, datasourceId); err != nil {
		return nil, err
	}
	ds, err := modelToTypeWithRedaction(object, getOptions.redact)
	if err != nil {
		return nil, apierrors.ErrServerInternal
	}
	return ds, nil
}

func (c *controller) List(ctx context.Context, listOption types.ListOptions) (interface{}, error) {
	listOption.SetDefaultPageOption()

	pageResult := types.PageResult{
		PageRequest: types.PageRequest{
			Page:  listOption.Page,
			Limit: listOption.Limit,
		},
	}

	// 资源级授权：非超管用户叠加 scope 授权的 datasource id（超管走 listOption.UserId 现状即可）
	authorizedDatasourceIDs, err := controllerutil.AuthorizedResourceIDs(ctx, c.factory, types.ResourceTypeDatasource)
	if err != nil {
		return nil, err
	}

	opts := []db.Options{
		db.WithNameLike(listOption.NameSelector),
	}

	// 集群数据源可见性：请求指定集群时，解析被授权集群（子集群）→ 主集群并校验集群访问权；
	// 否则走通用过滤（用户所属 + datasource scope 授权）
	if listOption.ClusterName != "" {
		clusterObj, err := c.factory.Cluster().GetBy(ctx, db.WithName(listOption.ClusterName))
		if err != nil {
			klog.Errorf("failed to get cluster %s for datasource list: %v", listOption.ClusterName, err)
			return nil, apierrors.ErrServerInternal
		}
		// 集群不存在或无访问权：返回空列表，避免泄露其他集群数据源
		if clusterObj == nil {
			return pageResult, nil
		}
		if err = controllerutil.CheckResourceAccess(ctx, c.factory, clusterObj.UserId, types.ResourceTypeCluster, clusterObj.Id); err != nil {
			return pageResult, nil
		}
		// 被授权集群是主集群的子集群，其监控数据源挂在主集群名下；列表仍返回主集群名（数据源归属真相）。
		// 代理权限由 AuthorizeClusterAccessByName 在主集群名下回落到子集群 scoped kubeconfig 解决。
		if clusterObj.OwnerReference != 0 {
			master, err := c.factory.Cluster().Get(ctx, clusterObj.OwnerReference)
			if err != nil || master == nil {
				klog.Warningf("cluster %s: master cluster(%d) not found, skipping datasource",
					listOption.ClusterName, clusterObj.OwnerReference)
				return pageResult, nil
			}
			listOption.ClusterName = master.Name
		}
		opts = append(opts, db.WithClusterName(listOption.ClusterName))
	} else {
		opts = append(opts, db.WithUserOrResourceIDs(listOption.UserId, authorizedDatasourceIDs))
	}
	if listOption.DatasourceType != nil {
		opts = append(opts, db.WithDatasourceType(*listOption.DatasourceType))
	}
	if listOption.SubType != "" {
		opts = append(opts, db.WithDatasourceSubType(listOption.SubType))
	}

	pageResult.Total, err = c.factory.Datasource().Count(ctx, opts...)
	if err != nil {
		klog.Errorf("failed to count dataSources: %v", err)
		pageResult.Message = err.Error()
	}

	offset := (listOption.Page - 1) * listOption.Limit
	opts = append(opts, []db.Options{
		db.WithModifyOrderByDesc(),
		db.WithOffset(offset),
		db.WithLimit(listOption.Limit),
	}...)

	objects, err := c.factory.Datasource().List(ctx, opts...)
	if err != nil {
		klog.Errorf("failed to list datasources: %v", err)
		pageResult.Message = err.Error()
		return nil, apierrors.ErrServerInternal
	}

	items := make([]types.Datasource, 0)
	for i := range objects {
		t, convErr := modelToTypeWithRedaction(&objects[i], true)
		if convErr != nil {
			return nil, apierrors.ErrServerInternal
		}
		items = append(items, *t)
	}
	pageResult.Items = items

	return pageResult, nil
}

// proxyClusterResolver 仅暴露据以判断数据源归属所需的集群读取能力，便于单测注入。
type proxyClusterResolver interface {
	GetBy(ctx context.Context, opts ...db.Options) (*model.Cluster, error)
	Get(ctx context.Context, cid int64, opts ...db.Options) (*model.Cluster, error)
}

// belongsToProxyCluster 判断（内部）数据源是否归属被代理集群：
// 直接同名放行；被代理名是授权子集群时，回落到其主集群名比较（监控数据源挂在主集群名下）。
// 集群读取失败时返回内部错误，避免把服务端异常伪装成权限拒绝。
func (c *controller) belongsToProxyCluster(ctx context.Context, datasourceCluster, proxyCluster string) (bool, error) {
	return proxyClusterOwnsDatasource(ctx, c.factory.Cluster(), datasourceCluster, proxyCluster)
}

func proxyClusterOwnsDatasource(ctx context.Context, clusters proxyClusterResolver, datasourceCluster, proxyCluster string) (bool, error) {
	if datasourceCluster == proxyCluster {
		return true, nil
	}
	child, err := clusters.GetBy(ctx, db.WithName(proxyCluster))
	if err != nil {
		klog.Errorf("failed to get cluster %s for datasource proxy check: %v", proxyCluster, err)
		return false, apierrors.ErrServerInternal
	}
	if child == nil || child.OwnerReference == 0 {
		return false, nil
	}
	master, err := clusters.Get(ctx, child.OwnerReference)
	if err != nil {
		klog.Errorf("failed to get master cluster(%d) for datasource proxy check: %v", child.OwnerReference, err)
		return false, apierrors.ErrServerInternal
	}
	if master == nil {
		return false, nil
	}
	return master.Name == datasourceCluster, nil
}

func modelToTypeWithRedaction(object *model.Datasource, redact bool) (*types.Datasource, error) {
	var cfg types.DatasourceConfig
	if err := cfg.Unmarshal(object.Config); err != nil {
		return nil, err
	}
	if redact {
		redactDatasourceConfig(&cfg)
	}
	return &types.Datasource{
		PixiuMeta: types.PixiuMeta{
			Id:              object.Id,
			ResourceVersion: object.ResourceVersion,
		},
		TimeMeta: types.TimeMeta{
			GmtCreate:   object.GmtCreate,
			GmtModified: object.GmtModified,
		},
		UserId:      object.UserId,
		ClusterName: object.ClusterName,
		Name:        object.Name,
		Type:        object.Type,
		SubType:     object.SubType,
		Config:      cfg,
		External:    object.External,
		Description: object.Description,
	}, nil
}

// redactDatasourceConfig removes credentials before a datasource is returned by an API.
// The database keeps the original configuration for connection and update workflows.
func redactDatasourceConfig(cfg *types.DatasourceConfig) {
	if cfg == nil {
		return
	}
	if cfg.Log != nil {
		cfg.Log.Password = ""
	}
	if cfg.Alert != nil {
		cfg.Alert.Password = ""
	}
	if cfg.Redis != nil {
		cfg.Redis.Password = ""
		cfg.Redis.SentinelPassword = ""
	}
	if cfg.Mysql != nil {
		cfg.Mysql.Password = ""
	}
	if cfg.Postgres != nil {
		cfg.Postgres.Password = ""
	}
	if cfg.Storage != nil {
		cfg.Storage.SecretAccessKey = ""
		cfg.Storage.SessionToken = ""
	}
}

// preserveDatasourcePasswords keeps existing credentials when an update omits them.
// Datasource API responses redact secrets, so an unchanged frontend form submits empty values.
func preserveDatasourcePasswords(cfg *types.DatasourceConfig, oldConfig string) error {
	if cfg == nil {
		return nil
	}
	var old types.DatasourceConfig
	if err := old.Unmarshal(oldConfig); err != nil {
		return err
	}
	if cfg.Log != nil && old.Log != nil && cfg.Log.Password == "" {
		cfg.Log.Password = old.Log.Password
	}
	if cfg.Alert != nil && old.Alert != nil && cfg.Alert.Password == "" {
		cfg.Alert.Password = old.Alert.Password
	}
	if cfg.Redis != nil && old.Redis != nil {
		if cfg.Redis.Password == "" {
			cfg.Redis.Password = old.Redis.Password
		}
		if cfg.Redis.SentinelPassword == "" {
			cfg.Redis.SentinelPassword = old.Redis.SentinelPassword
		}
	}
	if cfg.Mysql != nil && old.Mysql != nil && cfg.Mysql.Password == "" {
		cfg.Mysql.Password = old.Mysql.Password
	}
	if cfg.Postgres != nil && old.Postgres != nil && cfg.Postgres.Password == "" {
		cfg.Postgres.Password = old.Postgres.Password
	}
	if cfg.Storage != nil && old.Storage != nil {
		if cfg.Storage.AccessKeyID == "" {
			cfg.Storage.AccessKeyID = old.Storage.AccessKeyID
		}
		if cfg.Storage.SecretAccessKey == "" {
			cfg.Storage.SecretAccessKey = old.Storage.SecretAccessKey
		}
		if cfg.Storage.SessionToken == "" {
			cfg.Storage.SessionToken = old.Storage.SessionToken
		}
	}
	return nil
}
