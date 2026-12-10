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

// Package access 提供用户 API 密钥（AK/SK）的管理面 CRUD，以及基于 AK/SK 的请求签名认证。
// AK/SK 已接入 pixiu API 认证：由 Authentication 中间件对携带 AK 头的请求验签后放行，
// 权限口径与归属用户角色一致（走 ValidAccess），但禁止访问凭据管理 / 登录类接口。
package access

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"k8s.io/klog/v2"

	"github.com/caoyingjunz/pixiu/api/server/errors"
	"github.com/caoyingjunz/pixiu/api/server/httputils"
	"github.com/caoyingjunz/pixiu/cmd/app/config"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/types"
	pixiuutil "github.com/caoyingjunz/pixiu/pkg/util"
	"github.com/caoyingjunz/pixiu/pkg/util/accesssign"
	"github.com/caoyingjunz/pixiu/pkg/util/encryptutil"
	utilerrors "github.com/caoyingjunz/pixiu/pkg/util/errors"
)

// accessKeyEncryptSalt 未配置 encrypt_key 时的回退密钥前缀。
const accessKeyEncryptSalt = "pixiu-access-key:"

// maxAccessKeysPerUser 每个账号可持有的 API 密钥上限（统计全部未删除密钥，含禁用/过期）。
const maxAccessKeysPerUser = 2

type Getter interface {
	Access() Interface
}

type Interface interface {
	Create(ctx context.Context, req *types.CreateAccessRequest) (*types.AccessResponse, error)
	List(ctx context.Context, listOption types.ListOptions) (interface{}, error)
	Update(ctx context.Context, accessKey string, req *types.UpdateAccessRequest) error
	Delete(ctx context.Context, accessKey string) error

	BatchDelete(ctx context.Context, req *types.BatchDeleteAccessRequest) (*types.AccessBatchDeleteResult, error)
	ViewSecret(ctx context.Context, accessKey string, req *types.ViewAccessSecretRequest) (*types.AccessSecretResponse, error)

	// VerifySignature 校验 AK/SK 请求签名，成功返回密钥对象与归属用户。
	// 错误均为 api/server/errors.Error：密钥无效/禁用/过期/验签失败为 401，用户禁用为 403，内部错误为 500。
	VerifySignature(ctx context.Context, accessKey, canonical, signature string) (*model.Access, *model.User, error)
	// TouchLastUsed 更新密钥最近使用时间，失败仅记录日志。
	TouchLastUsed(ctx context.Context, accessKey string)
}

type accessController struct {
	cc      config.Config
	factory db.ShareDaoFactory
}

func NewAccess(cfg config.Config, f db.ShareDaoFactory) Interface {
	return &accessController{
		cc:      cfg,
		factory: f,
	}
}

// accessEncryptSecret 返回 API 密钥加密所使用的原始密钥：
// 优先使用配置 encrypt_key；未配置时回退 sha256("pixiu-access-key:"+jwt_key) 派生，
// 保证任何配置下 SecretKey 都以密文落库。
func accessEncryptSecret(cfg config.Config) string {
	if len(cfg.Default.EncryptKey) != 0 {
		return cfg.Default.EncryptKey
	}
	return accessKeyEncryptSalt + cfg.Default.JWTKey
}

func (a *accessController) encryptKey() []byte {
	return encryptutil.DeriveKey(accessEncryptSecret(a.cc))
}

// canManageOwnerKey 判定 caller 能否管理 owner 的密钥：
// 本人始终可以；Root 可管理任何人；Admin 可管理非 Root 用户；普通用户仅本人。
// 关键约束：Admin 不得对 Root 用户的密钥做创建/启停/删除等操作，避免提权与明文 SK 泄露。
func canManageOwnerKey(callerRole model.UserLevel, callerId, ownerId int64, ownerRole model.UserLevel) bool {
	if callerId == ownerId {
		return true
	}
	if callerRole == model.RoleRoot {
		return true
	}
	if callerRole != model.RoleAdmin {
		return false
	}
	return ownerRole != model.RoleRoot
}

// ensureCanManageKey owner 为空时按对象归属加载；非本人且非 Root/Admin 直接拒绝。
// Root 操作 Root 自己的密钥走 callerId==ownerId 放行；Admin 操作 Root 的密钥被拒。
func (a *accessController) ensureCanManageKey(ctx context.Context, caller *model.User, ownerId int64) error {
	if caller == nil {
		return errors.ErrForbidden
	}
	if ownerId == caller.Id {
		return nil
	}
	// 非管理员（既非 Root 也非 Admin）对他人密钥一律拒绝
	if caller.Role != model.RoleRoot && caller.Role != model.RoleAdmin {
		return errors.ErrForbidden
	}
	owner, err := a.factory.User().Get(ctx, ownerId)
	if err != nil {
		klog.Errorf("failed to get owner user %d for access management: %v", ownerId, err)
		return errors.ErrServerInternal
	}
	if owner == nil {
		return errors.ErrForbidden
	}
	if !canManageOwnerKey(caller.Role, caller.Id, ownerId, owner.Role) {
		return errors.ErrForbidden
	}
	return nil
}

func isAdmin(user *model.User) bool {
	return user != nil && (user.Role == model.RoleRoot || user.Role == model.RoleAdmin)
}

func accessNotFound() error {
	return errors.NewError(fmt.Errorf("API 密钥不存在"), http.StatusNotFound)
}

// validateAccessExpireTime expire 为空表示永久有效；提供时必须晚于 now。
func validateAccessExpireTime(expire *time.Time, now time.Time) error {
	if expire == nil {
		return nil
	}
	if !expire.After(now) {
		return errors.ErrInvalidRequest
	}
	return nil
}

// accessExpired 判断密钥是否已过期（expire 为空视为不过期）。
func accessExpired(expire *time.Time, now time.Time) bool {
	if expire == nil {
		return false
	}
	return !expire.After(now)
}

// canRevealSecret 仅归属用户本人可查看明文 SecretKey（管理员亦不可）。
func canRevealSecret(callerId, ownerId int64) bool {
	return callerId == ownerId
}

func (a *accessController) Create(ctx context.Context, req *types.CreateAccessRequest) (*types.AccessResponse, error) {
	caller, err := httputils.GetUserFromContext(ctx)
	if err != nil || caller == nil {
		return nil, errors.ErrUnauthorized
	}
	if req.UserId < 0 {
		return nil, errors.ErrInvalidRequest
	}

	// user_id 缺省为当前用户；为非本人创建仅 Root/Admin 允许
	targetId := req.UserId
	if targetId == 0 {
		targetId = caller.Id
	}
	if targetId != caller.Id && !isAdmin(caller) {
		return nil, errors.ErrForbidden
	}

	target, err := a.factory.User().Get(ctx, targetId)
	if err != nil {
		klog.Errorf("failed to get user %d for access creation: %v", targetId, err)
		return nil, errors.ErrServerInternal
	}
	if target == nil {
		return nil, errors.ErrUserNotFound
	}
	// Admin 不得为 Root 用户创建密钥（会拿到明文 SK）；Root 可管理任何人，普通用户仅本人。
	if !canManageOwnerKey(caller.Role, caller.Id, target.Id, target.Role) {
		return nil, errors.ErrForbidden
	}

	// 有效期校验：提供时必须晚于当前时间（400）。
	if err = validateAccessExpireTime(req.ExpireTime, time.Now()); err != nil {
		return nil, err
	}

	ak, err := pixiuutil.GenerateAccessKey()
	if err != nil {
		klog.Errorf("failed to generate access key: %v", err)
		return nil, errors.ErrServerInternal
	}
	sk, err := pixiuutil.GenerateSecretKey()
	if err != nil {
		klog.Errorf("failed to generate secret key: %v", err)
		return nil, errors.ErrServerInternal
	}

	encrypted, err := encryptutil.Encrypt([]byte(sk), a.encryptKey())
	if err != nil {
		klog.Errorf("failed to encrypt secret key: %v", err)
		return nil, errors.ErrServerInternal
	}

	object := &model.Access{
		UserId:     target.Id,
		UserName:   target.Name,
		AccessKey:  ak,
		SecretKey:  encrypted,
		Disabled:   false,
		ExpireTime: req.ExpireTime,
	}
	// 配额校验与创建放在同一事务内，并对该用户区间计数加行锁（FOR UPDATE），避免并发 Count 后双插入超限。
	err = a.factory.Transaction(ctx, func(tx db.ShareDaoFactory) error {
		total, err := tx.Access().Count(ctx, db.WithUser(target.Id), db.WithForUpdate())
		if err != nil {
			return err
		}
		if total >= maxAccessKeysPerUser {
			return errors.NewError(fmt.Errorf("每个账号最多创建 %d 个 API 密钥", maxAccessKeysPerUser), http.StatusConflict)
		}
		_, err = tx.Access().Create(ctx, object)
		return err
	})
	if err != nil {
		// 业务错误（400/409）原样返回，其余按内部错误处理。
		if apiErr, ok := err.(errors.Error); ok {
			return nil, apiErr
		}
		klog.Errorf("failed to create access key: %v", err)
		return nil, errors.ErrServerInternal
	}

	// 明文 SecretKey 仅在创建响应中一次性返回
	return &types.AccessResponse{
		AccessKey: ak,
		SecretKey: sk,
	}, nil
}

func (a *accessController) List(ctx context.Context, listOption types.ListOptions) (interface{}, error) {
	caller, err := httputils.GetUserFromContext(ctx)
	if err != nil || caller == nil {
		return nil, errors.ErrUnauthorized
	}

	listOption.SetDefaultPageOption()
	// 普通用户强制只看本人；Root/Admin 可按 user_id 过滤或查看全部（0=全部）
	if !isAdmin(caller) {
		listOption.UserId = caller.Id
	}

	pageResult := types.PageResult{
		PageRequest: types.PageRequest{
			Page:  listOption.Page,
			Limit: listOption.Limit,
		},
		Items: make([]model.Access, 0),
	}

	opts := []db.Options{
		db.WithUser(listOption.UserId),
		db.WithAccessKeyLike(listOption.NameSelector),
	}
	total, err := a.factory.Access().Count(ctx, opts...)
	if err != nil {
		klog.Errorf("failed to count access keys: %v", err)
		return nil, errors.ErrServerInternal
	}
	pageResult.Total = total

	offset := (listOption.Page - 1) * listOption.Limit
	if total == 0 || int64(offset) >= total {
		return pageResult, nil
	}

	objects, err := a.factory.Access().List(ctx,
		append(opts,
			db.WithOffset(offset),
			db.WithLimit(listOption.Limit),
			db.WithOrderByDesc(),
		)...,
	)
	if err != nil {
		klog.Errorf("failed to list access keys: %v", err)
		return nil, errors.ErrServerInternal
	}
	// 双保险：即使 JSON 标签未来被误改，列表也不携带任何 SecretKey 内容
	for i := range objects {
		objects[i].SecretKey = ""
	}
	pageResult.Items = objects

	return pageResult, nil
}

func (a *accessController) ViewSecret(ctx context.Context, accessKey string, req *types.ViewAccessSecretRequest) (*types.AccessSecretResponse, error) {
	caller, err := httputils.GetUserFromContext(ctx)
	if err != nil || caller == nil {
		return nil, errors.ErrUnauthorized
	}

	object, err := a.factory.Access().Get(ctx, accessKey)
	if err != nil {
		klog.Errorf("failed to get access key %s: %v", accessKey, err)
		return nil, errors.ErrServerInternal
	}
	if object == nil {
		return nil, accessNotFound()
	}
	// 明文 SecretKey 仅归属用户本人可查看，管理员亦不可查看他人密钥。
	if !canRevealSecret(caller.Id, object.UserId) {
		return nil, errors.ErrForbidden
	}

	// 使用当前登录用户的最新密码校验（而非密钥归属用户）
	current, err := a.factory.User().Get(ctx, caller.Id)
	if err != nil {
		klog.Errorf("failed to get current user %d: %v", caller.Id, err)
		return nil, errors.ErrServerInternal
	}
	if current == nil {
		return nil, errors.ErrUserNotFound
	}
	if err = pixiuutil.ValidateUserPassword(current.Password, req.Password); err != nil {
		return nil, errors.ErrInvalidPassword
	}

	plaintext, err := encryptutil.Decrypt(object.SecretKey, a.encryptKey())
	if err != nil {
		klog.Errorf("failed to decrypt access key %s secret: %v", accessKey, err)
		return nil, errors.NewError(fmt.Errorf("解密 SecretKey 失败，请检查 encrypt_key 配置"), http.StatusInternalServerError)
	}
	return &types.AccessSecretResponse{SecretKey: plaintext}, nil
}

func (a *accessController) Update(ctx context.Context, accessKey string, req *types.UpdateAccessRequest) error {
	caller, err := httputils.GetUserFromContext(ctx)
	if err != nil || caller == nil {
		return errors.ErrUnauthorized
	}

	object, err := a.factory.Access().Get(ctx, accessKey)
	if err != nil {
		klog.Errorf("failed to get access key %s: %v", accessKey, err)
		return errors.ErrServerInternal
	}
	if object == nil {
		return accessNotFound()
	}
	if err = a.ensureCanManageKey(ctx, caller, object.UserId); err != nil {
		return err
	}

	// 启用动作（disabled=false）不允许作用于已过期密钥。
	if req.Disabled != nil && !*req.Disabled && accessExpired(object.ExpireTime, time.Now()) {
		return errors.NewError(fmt.Errorf("API 密钥已过期，无法启用"), http.StatusConflict)
	}

	// 以读取到的 resource_version 做乐观锁更新
	err = a.factory.Access().Update(ctx, accessKey, object.ResourceVersion, map[string]interface{}{
		"disabled": *req.Disabled,
	})
	if err != nil {
		if utilerrors.IsNotUpdated(err) {
			return errors.NewError(fmt.Errorf("API 密钥已被更新，请刷新后重试"), http.StatusConflict)
		}
		klog.Errorf("failed to update access key %s: %v", accessKey, err)
		return errors.ErrServerInternal
	}
	return nil
}

func (a *accessController) Delete(ctx context.Context, accessKey string) error {
	caller, err := httputils.GetUserFromContext(ctx)
	if err != nil || caller == nil {
		return errors.ErrUnauthorized
	}

	object, err := a.factory.Access().Get(ctx, accessKey)
	if err != nil {
		klog.Errorf("failed to get access key %s: %v", accessKey, err)
		return errors.ErrServerInternal
	}
	if object == nil {
		return accessNotFound()
	}
	if err = a.ensureCanManageKey(ctx, caller, object.UserId); err != nil {
		return err
	}

	if err = a.factory.Access().Delete(ctx, accessKey); err != nil {
		klog.Errorf("failed to delete access key %s: %v", accessKey, err)
		return errors.ErrServerInternal
	}
	return nil
}

func (a *accessController) BatchDelete(ctx context.Context, req *types.BatchDeleteAccessRequest) (*types.AccessBatchDeleteResult, error) {
	caller, err := httputils.GetUserFromContext(ctx)
	if err != nil || caller == nil {
		return nil, errors.ErrUnauthorized
	}
	// 批量删除仅 Root/Admin
	if !isAdmin(caller) {
		return nil, errors.ErrForbidden
	}

	result := types.NewAccessBatchDeleteResult()
	if len(req.AccessKeys) == 0 {
		return result, nil
	}

	// 一次查询判定存在性，避免逐条 Get；删除仍逐条执行以保留逐条失败明细
	objects, err := a.factory.Access().List(ctx, db.WithAccessKeyIn(req.AccessKeys...))
	if err != nil {
		klog.Errorf("failed to list access keys for batch delete: %v", err)
		for _, key := range req.AccessKeys {
			result.Failed = append(result.Failed, types.AccessBatchFailure{Key: key, Reason: "查询 API 密钥失败"})
		}
		return result, nil
	}

	exists := make(map[string]*model.Access, len(objects))
	for i := range objects {
		exists[objects[i].AccessKey] = &objects[i]
	}

	for _, key := range req.AccessKeys {
		object, ok := exists[key]
		if !ok {
			result.Failed = append(result.Failed, types.AccessBatchFailure{Key: key, Reason: "API 密钥不存在"})
			continue
		}
		// 逐条归属校验：Admin 不得批量删除 Root 用户的密钥，普通用户仅本人（此处已被 isAdmin 前置拦截）。
		if err = a.ensureCanManageKey(ctx, caller, object.UserId); err != nil {
			result.Failed = append(result.Failed, types.AccessBatchFailure{Key: key, Reason: "无权删除该密钥"})
			continue
		}
		if err = a.factory.Access().Delete(ctx, key); err != nil {
			klog.Errorf("failed to batch delete access key %s: %v", key, err)
			result.Failed = append(result.Failed, types.AccessBatchFailure{Key: key, Reason: "删除失败"})
			continue
		}
		// 入参重复出现同一 AK 时，后者按「不存在」处理
		delete(exists, key)
		result.Succeeded = append(result.Succeeded, key)
	}

	return result, nil
}

// accessAuthFailed 统一的认证失败文案：未知 AK 与签名不匹配共用，避免仅凭 AK 探测密钥状态（禁用/过期）。
func accessAuthFailed() error {
	return errors.NewError(fmt.Errorf("认证失败：AccessKey 无效或签名不匹配"), http.StatusUnauthorized)
}

// VerifySignature 校验 AK/SK 请求签名并返回密钥对象与归属用户。
// 防探测口径：先解密并验签，验签通过后才暴露禁用/过期等状态；
// 未知 AK 与签名不匹配统一返回同一文案，避免 oracle。
func (a *accessController) VerifySignature(ctx context.Context, accessKey, canonical, signature string) (*model.Access, *model.User, error) {
	object, err := a.factory.Access().Get(ctx, accessKey)
	if err != nil {
		klog.Errorf("failed to get access key %s: %v", accessKey, err)
		return nil, nil, errors.ErrServerInternal
	}
	if object == nil {
		return nil, nil, accessAuthFailed()
	}

	// 先解密再验签：禁用/过期的密钥也执行解密+验签（成本很小），确保状态判定在验签之后。
	sk, err := encryptutil.Decrypt(object.SecretKey, a.encryptKey())
	if err != nil {
		klog.Errorf("failed to decrypt access key %s secret: %v", accessKey, err)
		return nil, nil, errors.NewError(fmt.Errorf("解密 SecretKey 失败，请检查 encrypt_key 配置"), http.StatusInternalServerError)
	}
	if !accesssign.Verify(sk, canonical, signature) {
		return nil, nil, accessAuthFailed()
	}

	// 验签通过后再暴露密钥状态，避免仅凭 AK 探测禁用/过期。
	if object.Disabled {
		return nil, nil, errors.NewError(fmt.Errorf("API 密钥已被禁用"), http.StatusUnauthorized)
	}
	if accessExpired(object.ExpireTime, time.Now()) {
		return nil, nil, errors.NewError(fmt.Errorf("API 密钥已过期"), http.StatusUnauthorized)
	}

	user, err := a.factory.User().Get(ctx, object.UserId)
	if err != nil {
		klog.Errorf("failed to get user %d for access key %s: %v", object.UserId, accessKey, err)
		return nil, nil, errors.ErrServerInternal
	}
	if user == nil {
		return nil, nil, accessAuthFailed()
	}
	if user.Status == model.UserStatusForbidden {
		return nil, nil, errors.NewError(fmt.Errorf("用户已被禁用"), http.StatusForbidden)
	}

	return object, user, nil
}

// TouchLastUsed 更新密钥最近使用时间，失败仅记录日志（不影响主流程）。
func (a *accessController) TouchLastUsed(ctx context.Context, accessKey string) {
	if err := a.factory.Access().TouchLastUsed(ctx, accessKey, time.Now()); err != nil {
		klog.Errorf("failed to touch last_used_at for access key %s: %v", accessKey, err)
	}
}
