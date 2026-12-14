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

package cluster

import (
	"context"
	"encoding/base64"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"strings"
	"time"

	servererrors "github.com/caoyingjunz/pixiu/api/server/errors"
	"github.com/caoyingjunz/pixiu/api/server/httputils"
	"github.com/caoyingjunz/pixiu/pkg/client"
	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	"k8s.io/klog/v2"

	"github.com/caoyingjunz/pixiu/pkg/controller/util"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/types"
	"github.com/caoyingjunz/pixiu/pkg/util/errors"
)

func (c *cluster) preCreatePermission(ctx context.Context, uid int64, req *types.CreatePermissionRequest) error { // 一个集群只能授权给一个用户一次
	_, err := c.factory.Permission().GetBy(ctx, db.WithUser(uid), db.WithOwnerCluster(req.ClusterId))
	if err == nil {
		return fmt.Errorf("集群已关联到用户")
	}
	if !errors.IsRecordNotFound(err) {
		return fmt.Errorf("创建前检查失败 %v", err)
	}

	return nil
}

// CreatePermission 创建 scoped kubeconfig 并持久化
// TODO 后续优化
func (c *cluster) CreatePermission(ctx context.Context, req *types.CreatePermissionRequest) error {
	user, err := httputils.GetUserFromContext(ctx)
	if err != nil {
		return err
	}
	uid, err := util.EffectiveUserID(ctx, req.UserId)
	if err != nil {
		klog.Errorf("failed to get effective user id: %v", err)
		return errors.ErrInternal
	}
	// 用户 id 和授权集群 ID 必须存在
	if uid == 0 || req.ClusterId == 0 {
		return errors.ErrReqParams
	}
	userObj, err := c.factory.User().Get(ctx, uid)
	if err != nil {
		klog.Errorf("failed to get user(%d) for permission grant: %v", uid, err)
		return errors.ErrInternal
	}
	if userObj == nil {
		klog.Errorf("user(%d) not found for permission grant", uid)
		return servererrors.ErrUserNotFound
	}

	if err = types.ValidatePermissionGrant(user.Role == model.RoleRoot, req.PType, req.Rules, req.TargetNamespaces); err != nil {
		return err
	}

	if err = c.preCreatePermission(ctx, uid, req); err != nil {
		return err
	}

	req.UserId = uid
	req.SetDefaultOptions()

	// 查询待授权 k8s 集群属性
	old, err := c.factory.Cluster().Get(ctx, req.ClusterId)
	if err != nil {
		klog.Errorf("failed to get attributes of master cluster(%d): %v", req.ClusterId, err)
		return err
	}
	if old == nil {
		klog.Errorf("master cluster(%d) not found", req.ClusterId)
		return servererrors.ErrClusterNotFound
	}

	// 授权属于主集群所有者的权限，非主集群 owner 或超管一律 403
	if err = util.CheckResourceOwner(ctx, old.UserId); err != nil {
		klog.Errorf("failed to check master cluster owner: %v", err)
		return err
	}

	clusterSet, err := c.GetClusterSetByName(ctx, old.Name)
	if err != nil {
		return fmt.Errorf("获取集群 %s 配置失败: %w", old.Name, err)
	}

	rulesJSON, err := encodeRules(req.Rules)
	if err != nil {
		return err
	}
	nsJSON, err := encodeStringSlice(req.TargetNamespaces)
	if err != nil {
		return err
	}

	// 待补充目标集群的集群id（区别主集群id）
	p, err := c.factory.Permission().Create(ctx, &model.Permission{
		Name:                  req.Name,
		UserId:                uid,
		UserName:              userObj.Name,
		OwnerClusterId:        req.ClusterId,
		OwnerClusterName:      old.Name,
		OwnerClusterAliasName: old.AliasName,
		ExpirationSeconds:     req.ExpirationSeconds,
		PType:                 model.PermissionPType(req.PType),
		Rules:                 rulesJSON,
		TargetNamespaces:      nsJSON,
		SAName:                req.SAName,
		SANamespace:           req.SANamespace,
		ClusterRoleName:       req.ClusterRoleName,
		RoleBindingName:       req.RoleBindingName,
		Description:           req.Description,
	})
	if err != nil {
		if errors.IsUniqueConstraintError(err) {
			return fmt.Errorf("同一用户在该集群下已存在同名授权")
		}
		klog.Errorf("failed to create permission: %v", err)
		return errors.ErrInternal
	}

	// 下发k8s正式规则
	kubeConfig, err := c.addKubernetesRule(ctx, req, clusterSet)
	if err != nil {
		klog.Errorf("failed to apply kubernetes rules: %v", err)
		_ = c.DeletePermission(ctx, p.Id)
		return err
	}

	newObj, err := c.Create(ctx, &types.CreateClusterRequest{
		UserId:         uid,
		Type:           old.ClusterType,
		KubeConfig:     kubeConfig,
		PermissionId:   p.Id,
		OwnerReference: old.Id,
		// 继承主集群连接模式：隧道集群的授权子集群须走主集群 Agent 会话拨号
		ConnectMode: old.ConnectMode,
	})
	if err != nil {
		_ = c.DeletePermission(ctx, p.Id)
		klog.Errorf("failed to create authorized cluster: %v", err)
		return err
	}

	// 更新权限的子集群id
	// TODO: 内部更新，可忽略 ResourceVersion
	if err = c.factory.Permission().Update(ctx, p.Id, p.ResourceVersion, map[string]interface{}{
		"cluster_id": newObj.Id, "cluster_name": newObj.Name,
	}); err != nil {
		_ = c.DeletePermission(ctx, p.Id)
		klog.Errorf("failed to update permission cluster: %v", err)
		return err
	}

	return nil
}

func (c *cluster) GetPermission(ctx context.Context, permissionId int64) (*types.Permission, error) {
	object, err := c.factory.Permission().Get(ctx, permissionId)
	if err != nil {
		klog.Errorf("failed to get permission(%d): %v", permissionId, err)
		return nil, errors.ErrInternal
	}
	if object == nil {
		return nil, errors.ErrPermissionNotFound
	}
	if err = c.authorizeGetPermission(ctx, object); err != nil {
		return nil, err
	}
	return c.permissionModel2Type(object), nil
}

func (c *cluster) ListPermissions(ctx context.Context, listOption types.ListOptions) (interface{}, error) {
	user, err := httputils.GetUserFromContext(ctx)
	if err != nil {
		return nil, err
	}

	listOption.SetDefaultPageOption()

	pageResult := types.PageResult{
		PageRequest: types.PageRequest{
			Page:  listOption.Page,
			Limit: listOption.Limit,
		},
	}

	opts := []db.Options{
		db.WithNameLike(listOption.NameSelector),
	}
	if user.Role != model.RoleRoot {
		ownerIDs, listErr := c.ownedMasterClusterIDs(ctx, user.Id)
		if listErr != nil {
			return nil, listErr
		}
		opts = append(opts, db.WithOwnerClusterIDs(ownerIDs))
	}

	pageResult.Total, err = c.factory.Permission().Count(ctx, opts...)
	if err != nil {
		klog.Errorf("failed to count permissions: %v", err)
		pageResult.Message = err.Error()
	}

	offset := (listOption.Page - 1) * listOption.Limit
	opts = append(opts, []db.Options{
		db.WithModifyOrderByDesc(),
		db.WithOffset(offset),
		db.WithLimit(listOption.Limit),
	}...)

	objects, err := c.factory.Permission().List(ctx, opts...)
	if err != nil {
		klog.Errorf("failed to list permissions: %v", err)
		pageResult.Message = err.Error()
		return nil, errors.ErrInternal
	}

	items := make([]types.Permission, 0)
	for _, o := range objects {
		items = append(items, *c.permissionModel2Type(&o))
	}
	pageResult.Items = items

	return pageResult, nil
}

// 更新前置检查：资源存在
func (c *cluster) preUpdatePermission(ctx context.Context, permissionId int64) (*model.Permission, error) {
	oldP, err := c.factory.Permission().Get(ctx, permissionId)
	if err != nil {
		klog.Errorf("failed to get permission(%d): %v", permissionId, err)
		return nil, errors.ErrInternal
	}
	if oldP == nil {
		klog.Errorf("permission(%d) not found", permissionId)
		return nil, errors.ErrPermissionNotFound
	}
	if err = c.authorizePermissionOwner(ctx, oldP); err != nil {
		return nil, err
	}

	return oldP, nil
}

// 删除前置检查：资源存在 + 撤销授权属于主集群所有者的权限。
// 容错口径：主集群记录已不存在时，无法校验归属，跳过 owner 校验并继续删除数据库记录；
// k8s 清理由调用方统一 best-effort 处理。
// 主集群查询本身报错（数据库故障）仍按错误返回，不吞掉真正的故障。
func (c *cluster) preDeletePermission(ctx context.Context, permissionId int64) (*model.Permission, error) {
	object, err := c.factory.Permission().Get(ctx, permissionId)
	if err != nil {
		klog.Errorf("failed to get permission(%d): %v", permissionId, err)
		return nil, errors.ErrInternal
	}
	if object == nil {
		klog.Errorf("permission(%d) not found", permissionId)
		return nil, errors.ErrPermissionNotFound
	}

	masterCluster, err := c.factory.Cluster().Get(ctx, object.OwnerClusterId)
	if err != nil {
		klog.Errorf("failed to get master cluster(%d): %v", object.OwnerClusterId, err)
		return nil, err
	}
	if masterCluster == nil {
		klog.Warningf("master cluster(%d, %q) of permission(%d) not found, skip owner check",
			object.OwnerClusterId, object.OwnerClusterName, permissionId)
		return object, nil
	}

	if err = util.CheckResourceOwner(ctx, masterCluster.UserId); err != nil {
		klog.Errorf("failed to check resource owner: %v", err)
		return nil, err
	}
	return object, nil
}

func (c *cluster) authorizePermissionOwner(ctx context.Context, object *model.Permission) error {
	masterCluster, err := c.factory.Cluster().Get(ctx, object.OwnerClusterId)
	if err != nil {
		klog.Errorf("failed to get master cluster(%d): %v", object.OwnerClusterId, err)
		return err
	}
	if masterCluster == nil {
		klog.Errorf("master cluster(%d) not found", object.OwnerClusterId)
		return servererrors.ErrClusterNotFound
	}
	if err = util.CheckResourceOwner(ctx, masterCluster.UserId); err != nil {
		klog.Errorf("failed to check resource owner: %v", err)
		return err
	}
	return nil
}

// authorizeGetPermission 校验查看授权的归属：被授权用户本人可查看自己的授权记录；
// 其余场景（主集群 owner / 超管 / 他人）走 authorizePermissionOwner 的 owner 校验。
func (c *cluster) authorizeGetPermission(ctx context.Context, object *model.Permission) error {
	user, err := httputils.GetUserFromContext(ctx)
	if err != nil {
		return err
	}
	// 被授权用户本人可查看自己的授权记录（GetPermission 读场景）
	if user.Id == object.UserId {
		return nil
	}
	return c.authorizePermissionOwner(ctx, object)
}

func (c *cluster) ownedMasterClusterIDs(ctx context.Context, userId int64) ([]int64, error) {
	clusters, err := c.factory.Cluster().List(ctx, db.WithUser(userId), db.WithPermissionID(0))
	if err != nil {
		klog.Errorf("failed to list owned master clusters for user(%d): %v", userId, err)
		return nil, errors.ErrInternal
	}
	ids := make([]int64, 0, len(clusters))
	for i := range clusters {
		if clusters[i].OwnerReference != 0 {
			continue
		}
		ids = append(ids, clusters[i].Id)
	}
	return ids, nil
}

// UpdatePermission
// 1. 调整权限访问和内容
// 2. 移除缓存客户端，使其立即生效
func (c *cluster) UpdatePermission(ctx context.Context, req *types.UpdatePermissionRequest) error {
	oldP, err := c.preUpdatePermission(ctx, req.Id)
	if err != nil {
		klog.Errorf("pre-update check failed for permission(%d): %v", req.Id, err)
		return err
	}

	user, err := httputils.GetUserFromContext(ctx)
	if err != nil {
		return err
	}
	if err = types.ValidatePermissionGrant(user.Role == model.RoleRoot, int(oldP.PType), req.Rules, req.TargetNamespaces); err != nil {
		return err
	}

	// 计算命名空间是否有变化，新增或者减少，或者不变
	// 如果新增，直接下发最新的规则
	// 如果减少，移除下发的规则
	updates := make(map[string]interface{})
	newNamespaces, err := encodeStringSlice(req.TargetNamespaces)
	if err != nil {
		return err
	}
	if newNamespaces != oldP.TargetNamespaces {
		updates["target_namespaces"] = newNamespaces
	}

	newRules, err := encodeRules(req.Rules)
	if err != nil {
		klog.Errorf("encodeRules failed")
		return err
	}
	if oldP.Rules != newRules {
		updates["rules"] = newRules
	}
	if oldP.ExpirationSeconds != req.ExpirationSeconds {
		updates["expiration_seconds"] = req.ExpirationSeconds
	}

	// 目前只支持规则和scope（ns）和有效期的的修改
	if len(updates) == 0 && !req.Force {
		klog.V(2).Infof("permission(%d): no changes, returning", req.Id)
		return nil
	}

	// 强制重刷
	clusterSet, err := c.GetClusterSetByName(ctx, oldP.OwnerClusterName)
	if err != nil {
		return fmt.Errorf("获取集群 %s 配置失败: %w", oldP.OwnerClusterName, err)
	}

	// 先删后建：删除失败会残留同名 binding，直接中止更新并返回报错
	if err = c.deleteKubernetesRule(ctx, oldP, false); err != nil {
		klog.Errorf("failed to clean up k8s rules for permission(%d): %v", req.Id, err)
		return fmt.Errorf("清理旧 k8s 规则失败，已中止更新: %w", err)
	}

	addRuleReq := &types.CreatePermissionRequest{
		SANamespace:       oldP.SANamespace,
		SAName:            oldP.SAName,
		ClusterRoleName:   oldP.ClusterRoleName,
		RoleBindingName:   oldP.RoleBindingName,
		Rules:             req.Rules,
		TargetNamespaces:  req.TargetNamespaces,
		ExpirationSeconds: req.ExpirationSeconds,
		PType:             int(oldP.PType),
	}
	// 重新下发新规则，请获取新的 kubeconfig
	kubeConfig, err := c.addKubernetesRule(ctx, addRuleReq, clusterSet)
	if err != nil {
		klog.Errorf("failed to re-apply k8s rules for permission(%d): %v", req.Id, err)
		return err
	}

	// 更新 cluster 的kubeconfig 和清理client 缓存
	if err = c.factory.Cluster().InternalUpdate(ctx, oldP.ClusterId, map[string]interface{}{"kube_config": kubeConfig}); err != nil {
		klog.Errorf("failed to update cluster kubeconfig: %v", err)
		return err
	}
	ClusterIndexer.Delete(oldP.ClusterName)

	// 更新 权限
	if err = c.factory.Permission().Update(ctx, req.Id, req.ResourceVersion, updates); err != nil {
		if errors.IsNotUpdated(err) {
			return errors.ErrRecordNotUpdate
		}
		if errors.IsUniqueConstraintError(err) {
			return fmt.Errorf("同一用户在该集群下已存在同名授权")
		}
		klog.Errorf("failed to update permission(%d): %v", req.Id, err)
		return errors.ErrInternal
	}

	return nil
}

// DeletePermission
// 1. 校验权限归属（主集群所有者或超管；主集群记录缺失时跳过校验）
// 2. 移除 k8s 资源（best-effort，任何失败仅告警，不阻塞删除）
// 3. 删除已授权的子集群记录（子集群记录已不存在视为幂等成功；其它错误属于 pixiu 自身逻辑失败，必须返回错误）
// 4. 删除数据库授权记录（核心数据，最后执行，失败则整体失败）
func (c *cluster) DeletePermission(ctx context.Context, permissionId int64) error {
	object, err := c.preDeletePermission(ctx, permissionId)
	if err != nil {
		return err
	}

	if err = c.deleteKubernetesRule(ctx, object, true); err != nil {
		klog.Warningf("failed to clean up k8s rules for permission(%d), continue deleting record: %v", permissionId, err)
	}

	if object.ClusterId != 0 {
		// 删除关联授权集群
		if err = c.Delete(ctx, object.ClusterId, true); err != nil {
			// 如果子集群记录已不存在视为删除成功
			if err == servererrors.ErrClusterNotFound || stderrors.Is(err, errors.ErrClusterNotFound) {
				klog.Infof("authorized cluster(%d) of permission(%d) already gone", object.ClusterId, permissionId)
			} else {
				klog.Errorf("failed to delete authorized cluster(%d) of permission(%d): %v", object.ClusterId, permissionId, err)
				return err
			}
		}
	}

	if _, err = c.factory.Permission().Delete(ctx, permissionId); err != nil {
		klog.Errorf("failed to delete permission(%d): %v", permissionId, err)
		return errors.ErrInternal
	}
	return nil
}

func (c *cluster) addKubernetesRule(ctx context.Context, req *types.CreatePermissionRequest, clusterSet client.ClusterSet) (string, error) {
	kubeClient := clusterSet.Client
	// 任意授权前先同步 pixiu-view（含 services/proxy），保证只读授权可访问集群内 Prometheus 代理
	if err := ensurePixiuViewClusterRole(ctx, kubeClient); err != nil {
		klog.Warningf("ensure pixiu-view ClusterRole: %v", err)
	}

	klog.V(2).Infof("creating ServiceAccount")
	if err := ensureServiceAccount(ctx, req, kubeClient); err != nil {
		return "", fmt.Errorf("创建 SA 失败: %w", err)
	}

	switch req.PType {
	case int(model.PermissionPTypeReadonly):
		// 只读：复用内置 pixiu-view（缺失则幂等补建），并做集群级绑定。
		if err := ensurePixiuViewClusterRole(ctx, kubeClient); err != nil {
			return "", err
		}
		if err := createClusterRoleBinding(ctx, req, kubeClient); err != nil {
			return "", err
		}
	case int(model.PermissionPTypeAdmin):
		// 管理员：复用内置 cluster-admin，仅做集群级绑定。
		if err := createClusterRoleBinding(ctx, req, kubeClient); err != nil {
			return "", err
		}
	case int(model.PermissionPTypeCustom):
		// 自定义：按资源作用域拆分规则。
		// 命名空间级规则走 ClusterRole A + 每 ns RoleBinding；集群级规则（namespaces/nodes 等）
		// 命名空间级绑定无法覆盖，须走独立 ClusterRole B + 单个 ClusterRoleBinding（绑同一 SA）。
		nsRules, clRules := splitRulesByScope(req.Rules, buildResourceScopeResolver(kubeClient))

		if len(nsRules) > 0 {
			klog.Infof("creating ClusterRole(%s) for namespaced rules", req.ClusterRoleName)
			if err := createClusterRole(ctx, kubeClient, req.ClusterRoleName, nsRules); err != nil {
				return "", err
			}
			for _, ns := range req.TargetNamespaces {
				klog.Infof("creating namespace(%s) RoleBinding", ns)
				if err := createRoleBinding(ctx, req, kubeClient, ns); err != nil {
					klog.Errorf("%v", err)
					return "", err
				}
			}
		}

		if len(clRules) > 0 {
			roleName := clusterScopedRoleName(req.ClusterRoleName)
			bindingName := clusterScopedBindingName(req.RoleBindingName)
			klog.Infof("creating ClusterRole(%s) for cluster-scoped rules", roleName)
			if err := createClusterRole(ctx, kubeClient, roleName, clRules); err != nil {
				return "", err
			}
			if err := createClusterRoleBindingTo(ctx, kubeClient, bindingName, roleName, req.SAName, req.SANamespace); err != nil {
				return "", err
			}
		}
		// 两桶皆空的极端场景（validation 要求非空规则，理论不出现）：跳过对象创建，仍签发 token。
	default:
		return "", fmt.Errorf("不支持的 p_type: %d", req.PType)
	}

	expiration := time.Duration(req.ExpirationSeconds) * time.Second
	token, err := createToken(ctx, kubeClient, req.SANamespace, req.SAName, expiration)
	if err != nil {
		return "", fmt.Errorf("创建 token 失败: %w", err)
	}

	var caData []byte
	if clusterSet.Config.TLSClientConfig.CAData != nil {
		caData = clusterSet.Config.TLSClientConfig.CAData
	}
	kubeConfig := buildKubeconfig(req.Name, clusterSet.Config.Host, clusterSet.Config.TLSClientConfig.ServerName, caData, token)
	return kubeConfig, nil
}

func (c *cluster) deleteKubernetesRule(ctx context.Context, object *model.Permission, removeSA bool) error {
	// 调用主集群 client 进行清理
	clusterSet, err := c.GetClusterSetByName(ctx, object.OwnerClusterName)
	if err != nil {
		return fmt.Errorf("获取集群 %s 配置失败: %w", object.OwnerClusterName, err)
	}
	clientSet := clusterSet.Client

	saName := object.SAName
	saNamespace := object.SANamespace
	name := object.ClusterRoleName
	bindingName := object.RoleBindingName

	var errs []error
	// 仅删除授权时移除 SA；更新授权保留 SA，避免旧 token 立即失效与重建的 Terminating 竞争
	if removeSA {
		if err = clientSet.CoreV1().ServiceAccounts(saNamespace).Delete(ctx, saName, metav1.DeleteOptions{}); err != nil {
			if !apierrors.IsNotFound(err) {
				klog.Errorf("failed to delete ServiceAccount(%s/%s): %v", saNamespace, saName, err)
				errs = append(errs, err)
			}
		}
	}

	// 自定义规则时，删除 ClusterRoles 和 RoleBindings
	// 管理员和只读规则时，仅删除 RoleBindings
	if object.PType == model.PermissionPTypeCustom {
		// 2. 删除 ClusterRole 自定义的类型需要删除
		klog.Infof("deleting ClusterRole(%s)", name)
		if err = clientSet.RbacV1().ClusterRoles().Delete(ctx, name, metav1.DeleteOptions{}); err != nil {
			if !apierrors.IsNotFound(err) {
				klog.Errorf("failed to delete ClusterRole(%s): %v", name, err)
				errs = append(errs, err)
			}
		}

		// 3. 删除各命名空间的 RoleBinding
		for _, targetNamespace := range decodeStringSlice(object.TargetNamespaces) {
			klog.Infof("deleting RoleBindings %s(%s)", targetNamespace, bindingName)
			if err = clientSet.RbacV1().RoleBindings(targetNamespace).Delete(ctx, bindingName, metav1.DeleteOptions{}); err != nil {
				if !apierrors.IsNotFound(err) {
					klog.Errorf("failed to delete RoleBindings(%s) in namespace(%s): %v", bindingName, targetNamespace, err)
					errs = append(errs, err)
				}
			}
		}

		// 4. 删除集群级 ClusterRole B 与 ClusterRoleBinding B（拆分后新增，名称由已存储名称派生）
		clusterRoleB := clusterScopedRoleName(name)
		bindingB := clusterScopedBindingName(bindingName)
		klog.Infof("deleting cluster-scoped ClusterRoleBinding(%s) for ClusterRole(%s)", bindingB, clusterRoleB)
		if err = clientSet.RbacV1().ClusterRoleBindings().Delete(ctx, bindingB, metav1.DeleteOptions{}); err != nil {
			if !apierrors.IsNotFound(err) {
				klog.Errorf("failed to delete cluster-scoped ClusterRoleBinding(%s): %v", bindingB, err)
				errs = append(errs, err)
			}
		}
		klog.Infof("deleting cluster-scoped ClusterRole(%s)", clusterRoleB)
		if err = clientSet.RbacV1().ClusterRoles().Delete(ctx, clusterRoleB, metav1.DeleteOptions{}); err != nil {
			if !apierrors.IsNotFound(err) {
				klog.Errorf("failed to delete cluster-scoped ClusterRole(%s): %v", clusterRoleB, err)
				errs = append(errs, err)
			}
		}
	} else {
		// 仅删除 ClusterRoleBinding
		klog.Infof("deleting ClusterRoleBindings(%s) for ClusterRole(%s)", bindingName, object.ClusterRoleName)
		if err = clientSet.RbacV1().ClusterRoleBindings().Delete(ctx, bindingName, metav1.DeleteOptions{}); err != nil {
			if !apierrors.IsNotFound(err) {
				klog.Errorf("failed to delete ClusterRoleBindings(%s) for ClusterRole(%s): %v", bindingName, object.ClusterRoleName, err)
				errs = append(errs, err)
			}
		}
	}

	return stderrors.Join(errs...)
}

func (c *cluster) permissionModel2Type(o *model.Permission) *types.Permission {
	// 展示用别名：优先主集群 AliasName；为空时回退主集群 Name，便于授权管理页解析所属主集群。
	// ClusterName 仍为子集群名（scoped），避免被误当成可下载 admin kubeconfig 的主集群。
	alias := o.OwnerClusterAliasName
	if alias == "" {
		alias = o.OwnerClusterName
	}
	return &types.Permission{
		PixiuMeta: types.PixiuMeta{
			Id:              o.Id,
			ResourceVersion: o.ResourceVersion,
		},
		TimeMeta: types.TimeMeta{
			GmtCreate:   o.GmtCreate,
			GmtModified: o.GmtModified,
		},
		Name:              o.Name,
		UserId:            o.UserId,
		UserName:          o.UserName,
		ExpirationSeconds: o.ExpirationSeconds,
		PType:             int(o.PType),
		Rules:             decodeRules(o.Rules),
		SAName:            o.SAName,
		SANamespace:       o.SANamespace,
		ClusterId:         o.ClusterId,
		ClusterName:       o.ClusterName,
		ClusterAliasName:  alias,
		TargetNamespaces:  decodeStringSlice(o.TargetNamespaces),
		Description:       o.Description,
	}
}

func encodeRules(rules []rbacv1.PolicyRule) (string, error) {
	if len(rules) == 0 {
		return "", nil
	}
	b, err := json.Marshal(rules)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func encodeStringSlice(items []string) (string, error) {
	if len(items) == 0 {
		return "", nil
	}
	b, err := json.Marshal(items)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func decodeRules(raw string) []rbacv1.PolicyRule {
	if raw == "" {
		return nil
	}
	var rules []rbacv1.PolicyRule
	if err := json.Unmarshal([]byte(raw), &rules); err != nil {
		return nil
	}
	return rules
}

func decodeStringSlice(raw string) []string {
	if raw == "" {
		return nil
	}
	var items []string
	if err := json.Unmarshal([]byte(raw), &items); err != nil {
		return nil
	}
	return items
}

// 创建 ClusterRoleBinding（将 req.ClusterRoleName 绑定到 req.SAName，集群级）
func createClusterRoleBinding(ctx context.Context, req *types.CreatePermissionRequest, clientSet kubernetes.Interface) error {
	return createClusterRoleBindingTo(ctx, clientSet, req.RoleBindingName, req.ClusterRoleName, req.SAName, req.SANamespace)
}

// createClusterRoleBindingTo 将指定 ClusterRole 绑定到指定 ServiceAccount（集群级）。
// 已存在同名绑定则拒绝复用；绑定前校验目标 ClusterRole 存在，避免悬空绑定导致授权用户全部 403。
func createClusterRoleBindingTo(ctx context.Context, clientSet kubernetes.Interface, bindingName, clusterRoleName, saName, saNamespace string) error {
	_, err := clientSet.RbacV1().ClusterRoleBindings().Get(ctx, bindingName, metav1.GetOptions{})
	if err == nil {
		return fmt.Errorf("ClusterRoleBinding(%s) 已存在，拒绝复用", bindingName)
	}
	if !apierrors.IsNotFound(err) {
		return fmt.Errorf("检查 ClusterRoleBinding(%s) 失败: %v", clusterRoleName, err)
	}

	// 绑定前校验目标 ClusterRole 存在，避免悬空绑定导致授权用户全部 403
	if _, err := clientSet.RbacV1().ClusterRoles().Get(ctx, clusterRoleName, metav1.GetOptions{}); err != nil {
		return fmt.Errorf("目标 ClusterRole(%s) 不存在，无法绑定: %w", clusterRoleName, err)
	}

	// 关联不存在，进行关联
	klog.Infof("binding ClusterRole(%s) to %s", clusterRoleName, bindingName)
	binding := &rbacv1.ClusterRoleBinding{
		ObjectMeta: metav1.ObjectMeta{
			Name: bindingName,
			Labels: map[string]string{
				"maintainer": "pixiu",
			},
		},
		Subjects: []rbacv1.Subject{{
			Kind:      "ServiceAccount",
			Name:      saName,
			Namespace: saNamespace,
		}},
		RoleRef: rbacv1.RoleRef{
			Kind:     "ClusterRole",
			Name:     clusterRoleName,
			APIGroup: "rbac.authorization.k8s.io",
		},
	}
	_, err = clientSet.RbacV1().ClusterRoleBindings().Create(ctx, binding, metav1.CreateOptions{})
	if err != nil {
		return fmt.Errorf("创建 ClusterRoleBinding 失败: %v", err)
	}

	return nil
}

// 创建 RoleBinding（将 ClusterRole 绑定到 ServiceAccount，限定在指定命名空间）
func createRoleBinding(ctx context.Context, req *types.CreatePermissionRequest, clientSet *kubernetes.Clientset, namespace string) error {
	bindingName := req.RoleBindingName
	saName := req.SAName
	saNamespace := req.SANamespace
	clusterRoleName := req.ClusterRoleName

	_, err := clientSet.RbacV1().RoleBindings(namespace).Get(ctx, bindingName, metav1.GetOptions{})
	if err == nil {
		return fmt.Errorf("RoleBinding(%s/%s) 已存在，拒绝复用", namespace, bindingName)
	}
	if !apierrors.IsNotFound(err) {
		return fmt.Errorf("检查 RoleBinding 失败: %v", err)
	}

	roleBinding := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{
			Name: bindingName,
		},
		Subjects: []rbacv1.Subject{
			{
				Kind:      "ServiceAccount",
				Name:      saName,
				Namespace: saNamespace,
			},
		},
		RoleRef: rbacv1.RoleRef{
			Kind:     "ClusterRole",
			Name:     clusterRoleName,
			APIGroup: "rbac.authorization.k8s.io",
		},
	}
	_, err = clientSet.RbacV1().RoleBindings(namespace).Create(ctx, roleBinding, metav1.CreateOptions{})
	if err != nil {
		return fmt.Errorf("创建 RoleBinding 失败: %v", err)
	}
	return nil
}

// ensurePixiuViewClusterRole 幂等确保目标集群存在 pixiu-view ClusterRole（只读授权复用，避免悬空绑定）。
// 已存在则覆盖为当前期望规则（含 services/proxy），保证存量授权也能访问监控代理。
func ensurePixiuViewClusterRole(ctx context.Context, clientSet kubernetes.Interface) error {
	name := types.PixiuViewClusterRole
	viewRole, err := clientSet.RbacV1().ClusterRoles().Get(ctx, "view", metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("获取内置 ClusterRoles view 失败: %w", err)
	}
	desired := buildPixiuViewClusterRole(viewRole)

	existing, err := clientSet.RbacV1().ClusterRoles().Get(ctx, name, metav1.GetOptions{})
	if err == nil {
		existing.Rules = desired.Rules
		if _, err = clientSet.RbacV1().ClusterRoles().Update(ctx, existing, metav1.UpdateOptions{}); err != nil {
			return fmt.Errorf("更新 ClusterRole(%s) 失败: %w", name, err)
		}
		return nil
	}
	if !apierrors.IsNotFound(err) {
		return fmt.Errorf("检查 ClusterRole(%s) 失败: %w", name, err)
	}

	if _, err = clientSet.RbacV1().ClusterRoles().Create(ctx, desired, metav1.CreateOptions{}); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return nil
		}
		return fmt.Errorf("创建 ClusterRole(%s) 失败: %w", name, err)
	}
	return nil
}

// createClusterRole 创建名为 name 的 ClusterRole（rules 为空时跳过，不建空角色）。
// 自定义授权按作用域拆分后，A（命名空间级）与 B（集群级）各调用一次。
// 已存在同名 ClusterRole 则拒绝复用，避免误用他人角色。
func createClusterRole(ctx context.Context, clientSet kubernetes.Interface, name string, rules []rbacv1.PolicyRule) error {
	if len(rules) == 0 {
		return nil
	}

	_, err := clientSet.RbacV1().ClusterRoles().Get(ctx, name, metav1.GetOptions{})
	if err == nil {
		return fmt.Errorf("ClusterRole(%s) 已存在，拒绝复用", name)
	}

	clusterRole := &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{
			Name: name,
			Labels: map[string]string{
				"maintainer": "pixiu",
			},
		},
		Rules: rules,
	}
	_, err = clientSet.RbacV1().ClusterRoles().Create(ctx, clusterRole, metav1.CreateOptions{})
	if err != nil {
		return fmt.Errorf("创建 ClusterRole 失败: %v", err)
	}
	return nil
}

// clusterScopedRoleName 返回集群级 ClusterRole B 的名称（由已存储的 ClusterRoleName 派生）。
// UpdatePermission 重建 CreatePermissionRequest 时不带 UserId，故只能从已存储名称派生，保证增删改一致。
func clusterScopedRoleName(clusterRoleName string) string {
	return clusterRoleName + "-cluster"
}

// clusterScopedBindingName 返回集群级 ClusterRoleBinding B 的名称（由已存储的 RoleBindingName 派生）。
func clusterScopedBindingName(rbName string) string {
	return rbName + "-cluster"
}

// buildResourceScopeResolver 借助集群 discovery 构建「资源是否命名空间级」解析器。
// 核心组 v1 归入 group ""，其余按 group/version 解析；跳过含 "/" 的子资源。
// 分组发现失败（含 ErrGroupDiscoveryFailed 部分失败）时使用可用部分数据并告警；
// 未发现的 group/resource 返回 (true, false) 交回退，由调用方保守按命名空间级处理。
func buildResourceScopeResolver(client kubernetes.Interface) func(apiGroup, resource string) (bool, bool) {
	scope := make(map[string]map[string]bool) // group -> resource -> namespaced
	if client != nil {
		lists, err := client.Discovery().ServerPreferredResources()
		if err != nil {
			var groupErr *discovery.ErrGroupDiscoveryFailed
			if stderrors.As(err, &groupErr) {
				klog.Warningf("discovery 部分分组失败，使用已发现的作用域数据: %v", err)
			} else {
				klog.Warningf("discovery 失败，集群级规则将保守回退为命名空间级: %v", err)
			}
		}
		for _, list := range lists {
			if list == nil {
				continue
			}
			gv, gvErr := schema.ParseGroupVersion(list.GroupVersion)
			if gvErr != nil {
				continue
			}
			resources := scope[gv.Group]
			if resources == nil {
				resources = make(map[string]bool)
				scope[gv.Group] = resources
			}
			for _, r := range list.APIResources {
				if strings.Contains(r.Name, "/") {
					continue // 跳过子资源，只记录顶级资源作用域
				}
				resources[r.Name] = r.Namespaced
			}
		}
	}

	return func(apiGroup, resource string) (bool, bool) {
		if resources, ok := scope[apiGroup]; ok {
			if namespaced, ok := resources[resource]; ok {
				return namespaced, true
			}
		}
		return true, false
	}
}

// splitRulesByScope 按 K8s 资源作用域把自定义规则拆分为两桶：
//   - namespacedRules：命名空间级资源（含通配 "*" 与 discovery 未知资源，保守归入），
//     通过 ClusterRole A + 每命名空间 RoleBinding 下发；
//   - clusterRules：集群级资源与非资源 URL，命名空间级绑定无法覆盖，须通过独立
//     ClusterRole B + 单个 ClusterRoleBinding（绑同一 SA）下发。
//
// resolve 返回 (namespaced, known)；known=false 表示 discovery 未发现该资源，
// 保守按命名空间级处理，绝不误放开到集群级。规则按 (桶, apiGroup) 聚合并保留首次出现顺序，
// 避免跨 group 的作用域泄漏；Verbs 与 ResourceNames 原样保留。
func splitRulesByScope(rules []rbacv1.PolicyRule,
	resolve func(apiGroup, resource string) (namespaced bool, known bool),
) (namespacedRules, clusterRules []rbacv1.PolicyRule) {
	type bucketKey struct {
		namespaced bool
		group      string
	}

	for _, rule := range rules {
		// 非资源 URL 只能集群级绑定（validation 已禁止通配 *）
		if len(rule.NonResourceURLs) > 0 {
			clusterRules = append(clusterRules, rbacv1.PolicyRule{
				Verbs:           rule.Verbs,
				NonResourceURLs: rule.NonResourceURLs,
			})
			continue
		}

		bucketResources := make(map[bucketKey][]string)
		var keys []bucketKey // 保持 (桶, group) 首次出现顺序
		for _, group := range rule.APIGroups {
			for _, resource := range rule.Resources {
				base := resource
				if idx := strings.IndexByte(base, '/'); idx >= 0 {
					base = base[:idx] // 去掉子资源，用顶级资源判定作用域
				}
				namespaced := true
				if base != "*" {
					if ns, known := resolve(group, base); known {
						namespaced = ns
					}
					// known 为假时保守归 namespaced
				}
				key := bucketKey{namespaced: namespaced, group: group}
				if _, ok := bucketResources[key]; !ok {
					keys = append(keys, key)
				}
				bucketResources[key] = append(bucketResources[key], resource)
			}
		}

		for _, key := range keys {
			pr := rbacv1.PolicyRule{
				APIGroups:     []string{key.group},
				Resources:     bucketResources[key],
				Verbs:         rule.Verbs,
				ResourceNames: rule.ResourceNames,
			}
			if key.namespaced {
				namespacedRules = append(namespacedRules, pr)
			} else {
				clusterRules = append(clusterRules, pr)
			}
		}
	}

	return namespacedRules, clusterRules
}

// ensureServiceAccount 确保目标集群存在被授权用户专属的 ServiceAccount。
//
// pixiu 授权模型：为每个被授权用户在主集群创建专属 SA（pixiu-sa-{userId}，位于 pixiu-system），
// 通过 ClusterRoleBinding/RoleBinding 绑定只读/管理员/自定义角色，并以该 SA 的 token 签发 scoped kubeconfig。
// 该 SA 是被授权用户在目标集群中的 k8s 身份标识（按 userId 命名，便于运维识别与回收），并非凭据本身——
// 真正的凭据 token 不在此对象内，也不通过权限 API 暴露。
// 已存在则复用：更新授权保留 SA（身份不变，仅重建绑定并重新签发 token），仅删除授权时才删除 SA。
func ensureServiceAccount(ctx context.Context, req *types.CreatePermissionRequest, client kubernetes.Interface) error {
	ns := req.SANamespace
	name := req.SAName

	saClient := client.CoreV1().ServiceAccounts(ns)
	_, err := saClient.Get(ctx, name, metav1.GetOptions{})
	if err == nil {
		return nil // 已存在则复用（更新授权保留 SA 场景）
	}
	if !apierrors.IsNotFound(err) {
		return err
	}
	_, err = saClient.Create(ctx, &corev1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: ns,
			Labels: map[string]string{
				"maintainer": "pixiu",
			}},
	}, metav1.CreateOptions{})
	if apierrors.IsAlreadyExists(err) {
		return nil
	}
	return err
}

// createToken 为 ServiceAccount 签发 token：
// 优先使用 TokenRequest API（k8s >= 1.20 提供）；老集群（< 1.20）无该子资源，回退到传统 ServiceAccount token Secret（legacy SA token）。
func createToken(ctx context.Context, client kubernetes.Interface, ns, name string, duration time.Duration) (string, error) {
	tr, err := client.CoreV1().ServiceAccounts(ns).CreateToken(ctx, name,
		&authenticationv1.TokenRequest{
			Spec: authenticationv1.TokenRequestSpec{
				ExpirationSeconds: ptrInt64(int64(duration.Seconds())),
			},
		}, metav1.CreateOptions{})
	if err == nil {
		return tr.Status.Token, nil
	}
	// TokenRequest 子资源不可用（老集群 404 "could not find the requested resource"），回退 legacy
	if apierrors.IsNotFound(err) {
		klog.Warningf("TokenRequest API 不可用（可能是 k8s < 1.20），回退到 legacy ServiceAccount token Secret: %v", err)
		return createLegacyToken(ctx, client, ns, name)
	}
	return "", err
}

// legacyTokenPollTimes / legacyTokenPollInterval 等待 token controller 填充 legacy token 的轮询参数
const (
	legacyTokenPollTimes    = 10
	legacyTokenPollInterval = 500 * time.Millisecond
)

// createLegacyToken 通过传统 ServiceAccount token Secret 获取 token（k8s < 1.24 的兼容路径）。
// 优先复用已存在的 legacy token Secret；否则新建并轮询等待 token controller 填充。
func createLegacyToken(ctx context.Context, client kubernetes.Interface, ns, name string) (string, error) {
	secretClient := client.CoreV1().Secrets(ns)

	// 1. 复用已存在且已填充的 legacy token Secret
	existing, err := secretClient.List(ctx, metav1.ListOptions{})
	if err != nil {
		return "", fmt.Errorf("获取 SA token Secret 列表失败: %w", err)
	}
	for i := range existing.Items {
		sec := &existing.Items[i]
		if sec.Type == corev1.SecretTypeServiceAccountToken &&
			sec.Annotations[corev1.ServiceAccountNameKey] == name {
			if token := sec.Data[corev1.ServiceAccountTokenKey]; len(token) > 0 {
				return string(token), nil
			}
		}
	}

	// 2. 新建 legacy token Secret（token controller 会异步填充 token 字段）
	secret, err := secretClient.Create(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			GenerateName: name + "-token-",
			Namespace:    ns,
			Annotations: map[string]string{
				corev1.ServiceAccountNameKey: name,
			},
		},
		Type: corev1.SecretTypeServiceAccountToken,
	}, metav1.CreateOptions{})
	if err != nil {
		return "", fmt.Errorf("创建 SA token Secret 失败: %w", err)
	}

	// 3. 轮询等待 token 字段被填充
	for i := 0; i < legacyTokenPollTimes; i++ {
		got, err := secretClient.Get(ctx, secret.Name, metav1.GetOptions{})
		if err != nil {
			return "", fmt.Errorf("获取 SA token Secret(%s) 失败: %w", secret.Name, err)
		}
		if token := got.Data[corev1.ServiceAccountTokenKey]; len(token) > 0 {
			return string(token), nil
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(legacyTokenPollInterval):
		}
	}
	return "", fmt.Errorf("等待 SA(%s/%s) token 生成超时", ns, name)
}

func buildKubeconfig(name, server, tlsServerName string, caData []byte, token string) string {
	config := clientcmdapi.Config{
		Kind:       "Config",
		APIVersion: "v1",
		Clusters: map[string]*clientcmdapi.Cluster{
			name: {
				Server:                   server,
				TLSServerName:            tlsServerName,
				CertificateAuthorityData: caData,
			},
		},
		AuthInfos: map[string]*clientcmdapi.AuthInfo{
			name: {Token: token},
		},
		Contexts: map[string]*clientcmdapi.Context{
			name: {Cluster: name, AuthInfo: name},
		},
		CurrentContext: name,
	}
	if len(caData) == 0 {
		config.Clusters[name].InsecureSkipTLSVerify = true
	}

	b, _ := clientcmd.Write(config)
	return base64.StdEncoding.EncodeToString(b)
}

func ptrInt64(v int64) *int64 { return &v }
