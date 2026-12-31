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

package devops

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	corev1client "k8s.io/client-go/kubernetes/typed/core/v1"

	apierrors "github.com/caoyingjunz/pixiu/api/server/errors"
	"github.com/caoyingjunz/pixiu/pkg/client"
	clusterctrl "github.com/caoyingjunz/pixiu/pkg/controller/cluster"
	controllerutil "github.com/caoyingjunz/pixiu/pkg/controller/util"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/types"
	utilerrors "github.com/caoyingjunz/pixiu/pkg/util/errors"
)

const (
	credentialTypeGit      = "git"
	credentialTypeRegistry = "registry"

	credentialNameMaxRunes = 64

	// cicdCredentialSecretPrefix 凭据 Secret 名固定前缀，后接凭据 ID，保证与凭据 1:1 映射。
	cicdCredentialSecretPrefix = "pixiu-devops-cred-"
)

// credentialSecretName 由凭据 ID 确定性派生目标集群 Secret 名（小写字母/数字/中划线，合法 K8s 名）。
func credentialSecretName(id int64) string {
	return fmt.Sprintf("%s%d", cicdCredentialSecretPrefix, id)
}

// parseCredentialIDFromSecretName 从 Secret 名解析凭据 ID，仅前缀匹配且 ID>0 时返回 ok=true。
func parseCredentialIDFromSecretName(name string) (int64, bool) {
	if !strings.HasPrefix(name, cicdCredentialSecretPrefix) {
		return 0, false
	}
	id, err := strconv.ParseInt(strings.TrimPrefix(name, cicdCredentialSecretPrefix), 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

func modelToCredentialType(object *model.DevopsCredential) *types.DevopsCredential {
	if object == nil {
		return nil
	}
	return &types.DevopsCredential{
		Id:         object.Id,
		Name:       object.Name,
		SecretName: credentialSecretName(object.Id),
		Type:       object.Type,
		Username:   object.Username,
		GmtCreate:  object.GmtCreate.Format("2006-01-02 15:04:05"),
	}
}

// validateCredentialName 校验凭据展示名：trim 后非空且不超过 64 个字符，不要求 K8s 名称规则。
func validateCredentialName(name string) error {
	if name == "" {
		return apierrors.NewError(fmt.Errorf("凭据名称不能为空"), http.StatusBadRequest)
	}
	if utf8.RuneCountInString(name) > credentialNameMaxRunes {
		return apierrors.NewError(fmt.Errorf("凭据名称长度不能超过 %d 个字符", credentialNameMaxRunes), http.StatusBadRequest)
	}
	return nil
}

func validateCredentialType(typ string) error {
	if typ != credentialTypeGit && typ != credentialTypeRegistry {
		return apierrors.NewError(fmt.Errorf("凭据类型仅支持 git 或 registry"), http.StatusBadRequest)
	}
	return nil
}

func (c *controller) ListCredentials(ctx context.Context) (*types.ListDevopsCredentialsResult, error) {
	objects, err := c.factory.Devops().Credential().List(ctx, db.WithOrderByASC())
	if err != nil {
		return nil, apierrors.ErrServerInternal
	}
	items := make([]types.DevopsCredential, 0, len(objects))
	for i := range objects {
		items = append(items, *modelToCredentialType(&objects[i]))
	}
	return &types.ListDevopsCredentialsResult{Items: items}, nil
}

func (c *controller) CreateCredential(ctx context.Context, req *types.CreateDevopsCredentialRequest) (*types.DevopsCredential, error) {
	if err := controllerutil.CheckAdmin(ctx); err != nil {
		return nil, err
	}
	if req == nil {
		return nil, apierrors.NewError(fmt.Errorf("empty devops credential request"), http.StatusBadRequest)
	}
	name := strings.TrimSpace(req.Name)
	if err := validateCredentialName(name); err != nil {
		return nil, err
	}
	typ := strings.TrimSpace(req.Type)
	if err := validateCredentialType(typ); err != nil {
		return nil, err
	}
	username := strings.TrimSpace(req.Username)
	if username == "" {
		return nil, apierrors.NewError(fmt.Errorf("凭据用户名不能为空"), http.StatusBadRequest)
	}
	if strings.TrimSpace(req.Password) == "" {
		return nil, apierrors.NewError(fmt.Errorf("凭据密码不能为空"), http.StatusBadRequest)
	}
	dup, err := c.factory.Devops().Credential().List(ctx, db.WithName(name))
	if err != nil {
		return nil, apierrors.ErrServerInternal
	}
	if len(dup) > 0 {
		return nil, apierrors.NewError(fmt.Errorf("凭据名称 %s 已存在", name), http.StatusConflict)
	}
	encrypted, err := c.cipher.Encrypt(req.Password)
	if err != nil {
		return nil, apierrors.ErrServerInternal
	}
	object := &model.DevopsCredential{
		Name:     name,
		Type:     typ,
		Username: username,
		Password: encrypted,
	}
	saved, err := c.factory.Devops().Credential().Create(ctx, object)
	if err != nil {
		return nil, apierrors.ErrServerInternal
	}
	return modelToCredentialType(saved), nil
}

func (c *controller) UpdateCredential(ctx context.Context, id int64, req *types.UpdateDevopsCredentialRequest) (*types.DevopsCredential, error) {
	if err := controllerutil.CheckAdmin(ctx); err != nil {
		return nil, err
	}
	if req == nil {
		return nil, apierrors.NewError(fmt.Errorf("empty devops credential request"), http.StatusBadRequest)
	}
	typ := strings.TrimSpace(req.Type)
	if err := validateCredentialType(typ); err != nil {
		return nil, err
	}
	username := strings.TrimSpace(req.Username)
	if username == "" {
		return nil, apierrors.NewError(fmt.Errorf("凭据用户名不能为空"), http.StatusBadRequest)
	}
	existing, err := c.factory.Devops().Credential().Get(ctx, id)
	if err != nil {
		return nil, apierrors.ErrServerInternal
	}
	if existing == nil {
		return nil, apierrors.NewError(fmt.Errorf("凭据不存在"), http.StatusNotFound)
	}
	updates := map[string]interface{}{
		"type":     typ,
		"username": username,
	}
	if strings.TrimSpace(req.Password) != "" {
		encrypted, err := c.cipher.Encrypt(req.Password)
		if err != nil {
			return nil, apierrors.ErrServerInternal
		}
		updates["password"] = encrypted
	}
	if err := c.factory.Devops().Credential().Update(ctx, id, existing.ResourceVersion, updates); err != nil {
		if utilerrors.IsRecordNotFound(err) {
			return nil, apierrors.NewError(fmt.Errorf("凭据已被修改，请刷新后重试"), http.StatusConflict)
		}
		return nil, apierrors.ErrServerInternal
	}
	updated, err := c.factory.Devops().Credential().Get(ctx, id)
	if err != nil {
		return nil, apierrors.ErrServerInternal
	}
	if updated == nil {
		return nil, apierrors.NewError(fmt.Errorf("凭据不存在"), http.StatusNotFound)
	}
	return modelToCredentialType(updated), nil
}

func (c *controller) DeleteCredential(ctx context.Context, id int64) error {
	if err := controllerutil.CheckAdmin(ctx); err != nil {
		return err
	}
	if err := c.factory.Devops().Credential().Delete(ctx, id); err != nil {
		if utilerrors.IsRecordNotFound(err) {
			return apierrors.NewError(fmt.Errorf("凭据不存在"), http.StatusNotFound)
		}
		return apierrors.ErrServerInternal
	}
	return nil
}

func (c *controller) SyncCredentials(ctx context.Context, req *types.SyncDevopsCredentialRequest) (*types.SyncDevopsCredentialsResult, error) {
	if req == nil {
		return nil, apierrors.NewError(fmt.Errorf("empty sync credentials request"), http.StatusBadRequest)
	}
	cluster := strings.TrimSpace(req.Cluster)
	namespace := strings.TrimSpace(req.Namespace)
	if cluster == "" || namespace == "" {
		return nil, apierrors.NewError(fmt.Errorf("cluster and namespace are required"), http.StatusBadRequest)
	}
	clusterObject, err := c.factory.Cluster().GetBy(ctx, db.WithName(cluster))
	if err != nil {
		return nil, apierrors.ErrServerInternal
	}
	if clusterObject == nil {
		return nil, apierrors.NewError(fmt.Errorf("cluster %s not found", cluster), http.StatusBadRequest)
	}
	cs, err := client.NewClusterSetWithOptions(clusterObject.KubeConfig, clusterctrl.ResolveClusterSetOptions(ctx, c.factory, clusterObject))
	if err != nil {
		return nil, apierrors.NewError(fmt.Errorf("failed to build client for cluster %s: %v", cluster, err), http.StatusBadRequest)
	}

	ids := normalizeSyncCredentialIDs(req.CredentialIds)
	items := make([]types.DevopsCredentialSyncResult, 0, len(ids))
	secrets := cs.Client.CoreV1().Secrets(namespace)
	for _, id := range ids {
		name, action, err := c.syncCredential(ctx, secrets, namespace, id)
		if err != nil {
			return nil, err
		}
		items = append(items, types.DevopsCredentialSyncResult{CredentialId: id, Name: name, Action: action})
	}
	return &types.SyncDevopsCredentialsResult{Items: items}, nil
}

// normalizeSyncCredentialIDs 过滤非法 ID（<=0）并保持顺序去重。
func normalizeSyncCredentialIDs(ids []int64) []int64 {
	result := make([]int64, 0, len(ids))
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		result = append(result, id)
	}
	return result
}

// syncCredential 按凭据 ID 查询并将单条凭据同步到目标命名空间 Secret，返回凭据名称与 created/updated/unchanged。
func (c *controller) syncCredential(ctx context.Context, secrets corev1client.SecretInterface, namespace string, credentialID int64) (string, string, error) {
	cred, err := c.factory.Devops().Credential().Get(ctx, credentialID)
	if err != nil {
		return "", "", apierrors.ErrServerInternal
	}
	if cred == nil {
		return "", "", apierrors.NewError(fmt.Errorf("凭据 %d 不存在", credentialID), http.StatusBadRequest)
	}
	password, err := c.cipher.Decrypt(cred.Password)
	if err != nil {
		return "", "", apierrors.ErrServerInternal
	}
	username := []byte(cred.Username)
	passwordBytes := []byte(password)

	secretName := credentialSecretName(cred.Id)
	existing, err := secrets.Get(ctx, secretName, metav1.GetOptions{})
	if err != nil {
		if k8serrors.IsNotFound(err) {
			obj := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      secretName,
					Namespace: namespace,
					Labels:    map[string]string{cicdCredentialLabel: cred.Type},
				},
				Type: corev1.SecretTypeOpaque,
				Data: map[string][]byte{
					"username": username,
					"password": passwordBytes,
				},
			}
			if _, err := secrets.Create(ctx, obj, metav1.CreateOptions{}); err != nil {
				return "", "", apierrors.NewError(fmt.Errorf("同步凭据失败: %v", err), http.StatusBadGateway)
			}
			return cred.Name, "created", nil
		}
		return "", "", apierrors.NewError(fmt.Errorf("获取目标集群 Secret 失败: %v", err), http.StatusBadGateway)
	}

	if existing.Labels[cicdCredentialLabel] == "" {
		return "", "", apierrors.NewError(fmt.Errorf("目标集群已存在同名 Secret %s 且不是平台凭据", secretName), http.StatusBadRequest)
	}
	if existing.Labels[cicdCredentialLabel] == cred.Type &&
		bytes.Equal(existing.Data["username"], username) &&
		bytes.Equal(existing.Data["password"], passwordBytes) {
		return cred.Name, "unchanged", nil
	}

	if existing.Labels == nil {
		existing.Labels = map[string]string{}
	}
	existing.Labels[cicdCredentialLabel] = cred.Type
	if existing.Data == nil {
		existing.Data = map[string][]byte{}
	}
	existing.Data["username"] = username
	existing.Data["password"] = passwordBytes
	if _, err := secrets.Update(ctx, existing, metav1.UpdateOptions{}); err != nil {
		return "", "", apierrors.NewError(fmt.Errorf("同步凭据失败: %v", err), http.StatusBadGateway)
	}
	return cred.Name, "updated", nil
}
