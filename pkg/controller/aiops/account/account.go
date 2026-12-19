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

package account

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"k8s.io/klog/v2"

	apierrors "github.com/caoyingjunz/pixiu/api/server/errors"
	"github.com/caoyingjunz/pixiu/api/server/httputils"
	"github.com/caoyingjunz/pixiu/cmd/app/config"
	controllerutil "github.com/caoyingjunz/pixiu/pkg/controller/util"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/types"
	"github.com/caoyingjunz/pixiu/pkg/util/encryptutil"
	utilerrors "github.com/caoyingjunz/pixiu/pkg/util/errors"
)

type Interface interface {
	Create(ctx context.Context, req *types.CreateAiopsAccountRequest) error
	Update(ctx context.Context, req *types.UpdateAiopsAccountRequest) error
	Delete(ctx context.Context, id int64) error
	Get(ctx context.Context, id int64) (*types.AiopsAccount, error)
	List(ctx context.Context, listOption types.ListOptions) (interface{}, error)
}

type controller struct {
	cc      config.Config
	factory db.ShareDaoFactory
	cipher  *encryptutil.Cipher
}

func New(cfg config.Config, f db.ShareDaoFactory) Interface {
	return &controller{
		cc:      cfg,
		factory: f,
		cipher:  encryptutil.NewCipher(encryptutil.SaltAIOpsAccount, cfg),
	}
}

func (c *controller) Create(ctx context.Context, req *types.CreateAiopsAccountRequest) error {
	if err := validateAccountFields(req.Name, req.APIKey, req.Model, req.ProviderId, true); err != nil {
		return err
	}
	if err := c.ensureProvider(ctx, req.ProviderId); err != nil {
		return err
	}
	userId, err := httputils.GetUserIdFromContext(ctx)
	if err != nil {
		return apierrors.NewError(fmt.Errorf("failed to get current user"), http.StatusUnauthorized)
	}

	encryptedAPIKey, err := c.cipher.Encrypt(req.APIKey)
	if err != nil {
		klog.Errorf("failed to encrypt ai account api key: %v", err)
		return apierrors.ErrServerInternal
	}

	_, err = c.factory.Aiops().Account().Create(ctx, &model.AiopsAccount{
		UserId:     userId,
		Name:       strings.TrimSpace(req.Name),
		APIKey:     encryptedAPIKey,
		ModelName:  strings.TrimSpace(req.Model),
		ProviderId: req.ProviderId,
	})
	if err != nil {
		klog.Errorf("failed to create ai account: %v", err)
		return apierrors.ErrServerInternal
	}
	return nil
}

// 更新前置检查：字段校验 + provider 关联校验 + 资源存在 + owner 校验
func (c *controller) preUpdate(ctx context.Context, req *types.UpdateAiopsAccountRequest) error {
	if err := validateAccountFields(req.Name, req.APIKey, req.Model, req.ProviderId, false); err != nil {
		return err
	}
	if err := c.ensureProvider(ctx, req.ProviderId); err != nil {
		return err
	}

	old, err := c.factory.Aiops().Account().Get(ctx, req.Id)
	if err != nil {
		klog.Errorf("failed to get ai account(%d): %v", req.Id, err)
		return apierrors.ErrServerInternal
	}
	if old == nil {
		return apierrors.NewError(fmt.Errorf("ai account not found"), http.StatusNotFound)
	}
	if err = ensureAccountOwner(ctx, old); err != nil {
		return err
	}
	return nil
}

func (c *controller) Update(ctx context.Context, req *types.UpdateAiopsAccountRequest) error {
	if err := c.preUpdate(ctx, req); err != nil {
		klog.Errorf("pre-update check failed for ai account(%d): %v", req.Id, err)
		return err
	}

	updates := map[string]interface{}{
		"name":        strings.TrimSpace(req.Name),
		"model":       strings.TrimSpace(req.Model),
		"provider_id": req.ProviderId,
	}
	if strings.TrimSpace(req.APIKey) != "" {
		encryptedAPIKey, err := c.cipher.Encrypt(req.APIKey)
		if err != nil {
			klog.Errorf("failed to encrypt ai account api key: %v", err)
			return apierrors.ErrServerInternal
		}
		updates["api_key"] = encryptedAPIKey
	}
	if err := c.factory.Aiops().Account().Update(ctx, req.Id, req.ResourceVersion, updates); err != nil {
		if utilerrors.IsRecordNotFound(err) {
			return apierrors.NewError(fmt.Errorf("ai account not found or resource version conflict"), http.StatusConflict)
		}
		klog.Errorf("failed to update ai account(%d): %v", req.Id, err)
		return apierrors.ErrServerInternal
	}
	return nil
}

func (c *controller) Delete(ctx context.Context, id int64) error {
	object, err := c.factory.Aiops().Account().Get(ctx, id)
	if err != nil {
		klog.Errorf("failed to get ai account(%d): %v", id, err)
		return apierrors.ErrServerInternal
	}
	if object == nil {
		return apierrors.NewError(fmt.Errorf("ai account not found"), http.StatusNotFound)
	}
	if err = controllerutil.CheckResourceAccess(ctx, c.factory, object.UserId, types.ResourceTypeAccount, id); err != nil {
		return err
	}
	if err := c.factory.Aiops().Account().Delete(ctx, id); err != nil {
		if utilerrors.IsRecordNotFound(err) {
			return apierrors.NewError(fmt.Errorf("ai account not found"), http.StatusNotFound)
		}
		klog.Errorf("failed to delete ai account(%d): %v", id, err)
		return apierrors.ErrServerInternal
	}
	return nil
}

func (c *controller) Get(ctx context.Context, id int64) (*types.AiopsAccount, error) {
	object, err := c.factory.Aiops().Account().Get(ctx, id)
	if err != nil {
		klog.Errorf("failed to get ai account(%d): %v", id, err)
		return nil, apierrors.ErrServerInternal
	}
	if object == nil {
		return nil, apierrors.NewError(fmt.Errorf("ai account not found"), http.StatusNotFound)
	}
	if err = ensureAccountOwner(ctx, object); err != nil {
		return nil, err
	}
	return modelToType(object, c.cipher), nil
}

func (c *controller) List(ctx context.Context, listOption types.ListOptions) (interface{}, error) {
	listOption.SetDefaultPageOption()
	userId, err := httputils.GetUserIdFromContext(ctx)
	if err != nil {
		return nil, apierrors.NewError(fmt.Errorf("failed to get current user"), http.StatusUnauthorized)
	}
	// 资源级授权：非超管用户叠加 scope 授权的 account id
	authorizedAccountIDs, err := controllerutil.AuthorizedResourceIDs(ctx, c.factory, types.ResourceTypeAccount)
	if err != nil {
		klog.Errorf("failed to list authorized account ids: %v", err)
		return nil, apierrors.ErrServerInternal
	}
	opts := []db.Options{
		db.WithUserOrResourceIDs(userId, authorizedAccountIDs),
		db.WithAiopsProviderId(listOption.ProviderId),
		db.WithNameLike(listOption.NameSelector),
	}

	total, err := c.factory.Aiops().Account().Count(ctx, opts...)
	if err != nil {
		klog.Errorf("failed to count ai accounts: %v", err)
		return nil, apierrors.ErrServerInternal
	}
	offset := (listOption.Page - 1) * listOption.Limit
	opts = append(opts, db.WithModifyOrderByDesc(), db.WithOffset(offset), db.WithLimit(listOption.Limit))
	objects, err := c.factory.Aiops().Account().List(ctx, opts...)
	if err != nil {
		klog.Errorf("failed to list ai accounts: %v", err)
		return nil, apierrors.ErrServerInternal
	}

	items := make([]types.AiopsAccount, 0, len(objects))
	for i := range objects {
		items = append(items, *modelToType(&objects[i], c.cipher))
	}
	return types.PageResult{
		PageRequest: types.PageRequest{Page: listOption.Page, Limit: listOption.Limit},
		Total:       total,
		Items:       items,
	}, nil
}

func (c *controller) ensureProvider(ctx context.Context, providerId int64) error {
	provider, err := c.factory.Aiops().Provider().Get(ctx, providerId)
	if err != nil {
		klog.Errorf("failed to get ai provider(%d): %v", providerId, err)
		return apierrors.ErrServerInternal
	}
	if provider == nil {
		return apierrors.NewError(fmt.Errorf("ai provider not found"), http.StatusBadRequest)
	}
	return nil
}

func modelToType(object *model.AiopsAccount, cipher *encryptutil.Cipher) *types.AiopsAccount {
	// 先解密再掩码：库里存的是密文，需还原出真实 api_key 才能展示其前缀；
	// 解密失败时原样返回（兼容存量明文），掩码逻辑保证不泄露完整密钥。
	plaintextAPIKey, err := cipher.DecryptOrPlain(object.APIKey)
	if err != nil {
		klog.Errorf("failed to decrypt ai account(%d) api key: %v", object.Id, err)
		plaintextAPIKey = ""
	}
	result := &types.AiopsAccount{
		PixiuMeta:  types.PixiuMeta{Id: object.Id, ResourceVersion: object.ResourceVersion},
		TimeMeta:   types.TimeMeta{GmtCreate: object.GmtCreate, GmtModified: object.GmtModified},
		Name:       object.Name,
		APIKey:     maskAPIKey(plaintextAPIKey),
		Model:      object.ModelName,
		ProviderId: object.ProviderId,
		UserId:     object.UserId,
	}
	if object.Provider != nil {
		result.Provider = &types.AiopsProvider{
			PixiuMeta:   types.PixiuMeta{Id: object.Provider.Id, ResourceVersion: object.Provider.ResourceVersion},
			TimeMeta:    types.TimeMeta{GmtCreate: object.Provider.GmtCreate, GmtModified: object.Provider.GmtModified},
			Name:        object.Provider.Name,
			BaseURL:     object.Provider.BaseURL,
			Protocol:    string(object.Provider.Protocol),
			Description: object.Provider.Description,
			MaxTokens:   object.Provider.MaxTokens,
		}
	}
	return result
}

func ensureAccountOwner(ctx context.Context, object *model.AiopsAccount) error {
	userId, err := httputils.GetUserIdFromContext(ctx)
	if err != nil {
		return apierrors.NewError(fmt.Errorf("failed to get current user"), http.StatusUnauthorized)
	}
	if object == nil || object.UserId != userId {
		return apierrors.NewError(fmt.Errorf("ai account not found"), http.StatusNotFound)
	}
	return nil
}

// maskAPIKey 对 AI 账号 api_key 做返回侧脱敏：
// 仅保留前 4 位可见，其余字符一律以固定数量的星号代替。
// 使用固定长度掩码，避免通过掩码长度推断密钥的真实长度；
// 存储侧仍保留明文，兼容存量数据，仅影响对外接口的返回值。
func maskAPIKey(apiKey string) string {
	const (
		visiblePrefix = 4
		maskedSuffix  = "********"
	)
	apiKey = strings.TrimSpace(apiKey)
	// 过短的密钥不暴露任何明文字符，防止被反推。
	if len(apiKey) <= visiblePrefix {
		return maskedSuffix
	}
	return apiKey[:visiblePrefix] + maskedSuffix
}

func validateAccountFields(name, apiKey, model string, providerId int64, requireAPIKey bool) error {
	if strings.TrimSpace(name) == "" {
		return apierrors.NewError(fmt.Errorf("name is required"), http.StatusBadRequest)
	}
	if requireAPIKey && strings.TrimSpace(apiKey) == "" {
		return apierrors.NewError(fmt.Errorf("api_key is required"), http.StatusBadRequest)
	}
	if strings.TrimSpace(model) == "" {
		return apierrors.NewError(fmt.Errorf("model is required"), http.StatusBadRequest)
	}
	if providerId <= 0 {
		return apierrors.NewError(fmt.Errorf("provider_id is required"), http.StatusBadRequest)
	}
	return nil
}
