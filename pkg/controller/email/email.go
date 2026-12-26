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

package email

import (
	"context"
	"fmt"
	"net/http"

	"k8s.io/klog/v2"

	apierrors "github.com/caoyingjunz/pixiu/api/server/errors"
	"github.com/caoyingjunz/pixiu/api/server/httputils"
	"github.com/caoyingjunz/pixiu/cmd/app/config"
	"github.com/caoyingjunz/pixiu/pkg/controller/util"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	basenotify "github.com/caoyingjunz/pixiu/pkg/notify"
	"github.com/caoyingjunz/pixiu/pkg/types"
	utilerrors "github.com/caoyingjunz/pixiu/pkg/util/errors"
)

type Getter interface {
	Email() Interface
}

type Interface interface {
	Create(ctx context.Context, req *types.CreateEmailRequest) error
	Update(ctx context.Context, req *types.UpdateEmailRequest) error
	Delete(ctx context.Context, id int64) error
	Get(ctx context.Context, id int64) (*types.Email, error)
	List(ctx context.Context, listOption types.ListOptions) (interface{}, error)

	TestSend(ctx context.Context, id int64, req *types.TestSendEmailRequest) error
	TestSendDirect(ctx context.Context, req *types.TestSendEmailRequest) error
	Send(ctx context.Context, to, subject, body string) error
}

type controller struct {
	cc      config.Config
	factory db.ShareDaoFactory
}

func New(cfg config.Config, f db.ShareDaoFactory) Interface {
	return &controller{cc: cfg, factory: f}
}

func (c *controller) Create(ctx context.Context, req *types.CreateEmailRequest) error {
	if err := util.CheckAdmin(ctx); err != nil {
		return err
	}
	user, err := httputils.GetUserFromContext(ctx)
	if err != nil {
		return apierrors.ErrUnauthorized
	}

	object := &model.Email{
		Name:        req.Name,
		SmtpHost:    req.SmtpHost,
		SmtpPort:    req.SmtpPort,
		Username:    req.Username,
		Password:    req.Password, // 明文落库
		FromEmail:   req.FromEmail,
		FromName:    req.FromName,
		Encryption:  req.Encryption,
		Enabled:     req.Enabled,
		IsDefault:   req.IsDefault,
		Description: req.Description,
		CreatedBy:   user.Id,
	}

	if req.IsDefault {
		if err = c.factory.Email().ClearDefaultExcept(ctx, 0); err != nil {
			klog.Errorf("failed to clear default email before create: %v", err)
			return apierrors.ErrServerInternal
		}
	}

	if _, err = c.factory.Email().Create(ctx, object); err != nil {
		klog.Errorf("failed to create email %s: %v", req.Name, err)
		return apierrors.ErrServerInternal
	}
	return nil
}

func (c *controller) preUpdate(ctx context.Context, id int64) (*model.Email, error) {
	old, err := c.factory.Email().Get(ctx, id)
	if err != nil {
		klog.Errorf("failed to get email(%d): %v", id, err)
		return nil, apierrors.ErrServerInternal
	}
	if old == nil {
		return nil, apierrors.NewError(fmt.Errorf("email not found"), http.StatusNotFound)
	}
	return old, nil
}

func (c *controller) Update(ctx context.Context, req *types.UpdateEmailRequest) error {
	if err := util.CheckAdmin(ctx); err != nil {
		return err
	}
	old, err := c.preUpdate(ctx, req.Id)
	if err != nil {
		klog.Errorf("pre-update check failed for email(%d): %v", req.Id, err)
		return err
	}

	updates := make(map[string]interface{})
	if req.Name != old.Name {
		updates["name"] = req.Name
	}
	if req.SmtpHost != old.SmtpHost {
		updates["smtp_host"] = req.SmtpHost
	}
	if req.SmtpPort != old.SmtpPort {
		updates["smtp_port"] = req.SmtpPort
	}
	if req.Username != old.Username {
		updates["username"] = req.Username
	}
	if req.FromEmail != old.FromEmail {
		updates["from_email"] = req.FromEmail
	}
	if req.FromName != old.FromName {
		updates["from_name"] = req.FromName
	}
	if req.Encryption != old.Encryption {
		updates["encryption"] = req.Encryption
	}
	if req.Enabled != old.Enabled {
		updates["enabled"] = req.Enabled
	}
	if req.Description != old.Description {
		updates["description"] = req.Description
	}
	// 密码留空表示保持原密码不变；传入新密码时明文更新
	if req.Password != "" {
		updates["password"] = req.Password
	}
	if req.IsDefault && !old.IsDefault {
		if err = c.factory.Email().ClearDefaultExcept(ctx, req.Id); err != nil {
			klog.Errorf("failed to clear default email before update(%d): %v", req.Id, err)
			return apierrors.ErrServerInternal
		}
	}
	if req.IsDefault != old.IsDefault {
		updates["is_default"] = req.IsDefault
	}

	if len(updates) == 0 {
		klog.V(2).Infof("email(%d): no fields to update", req.Id)
		return nil
	}
	if err = c.factory.Email().Update(ctx, req.Id, req.ResourceVersion, updates); err != nil {
		if utilerrors.IsNotUpdated(err) {
			return apierrors.NewError(
				fmt.Errorf("email not found or resource version conflict"),
				http.StatusConflict,
			)
		}
		klog.Errorf("failed to update email %d: %v", req.Id, err)
		return apierrors.ErrServerInternal
	}
	return nil
}

func (c *controller) Delete(ctx context.Context, id int64) error {
	if err := util.CheckAdmin(ctx); err != nil {
		return err
	}
	object, err := c.factory.Email().Get(ctx, id)
	if err != nil {
		klog.Errorf("failed to get email(%d): %v", id, err)
		return apierrors.ErrServerInternal
	}
	if object == nil {
		return apierrors.NewError(fmt.Errorf("email not found"), http.StatusNotFound)
	}
	if _, err = c.factory.Email().Delete(ctx, id); err != nil {
		klog.Errorf("failed to delete email %d: %v", id, err)
		return apierrors.ErrServerInternal
	}
	return nil
}

func (c *controller) Get(ctx context.Context, id int64) (*types.Email, error) {
	if err := util.CheckAdmin(ctx); err != nil {
		return nil, err
	}
	object, err := c.factory.Email().Get(ctx, id)
	if err != nil {
		klog.Errorf("failed to get email(%d): %v", id, err)
		return nil, apierrors.ErrServerInternal
	}
	if object == nil {
		return nil, apierrors.NewError(fmt.Errorf("email not found"), http.StatusNotFound)
	}
	return modelToType(object), nil
}

func (c *controller) List(ctx context.Context, listOption types.ListOptions) (interface{}, error) {
	if err := util.CheckAdmin(ctx); err != nil {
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

	var err error
	pageResult.Total, err = c.factory.Email().Count(ctx, opts...)
	if err != nil {
		klog.Errorf("failed to count emails: %v", err)
		pageResult.Message = err.Error()
	}

	offset := (listOption.Page - 1) * listOption.Limit
	opts = append(opts, []db.Options{
		db.WithOrderByDesc(),
		db.WithOffset(offset),
		db.WithLimit(listOption.Limit),
	}...)

	objects, err := c.factory.Email().List(ctx, opts...)
	if err != nil {
		klog.Errorf("failed to list emails: %v", err)
		pageResult.Message = err.Error()
		return nil, apierrors.ErrServerInternal
	}

	items := make([]types.Email, 0)
	for i := range objects {
		items = append(items, *modelToType(&objects[i]))
	}
	pageResult.Items = items

	return pageResult, nil
}

// TestSend 使用指定配置向目标邮箱发送测试邮件，验证 SMTP 配置是否可用。
func (c *controller) TestSend(ctx context.Context, id int64, req *types.TestSendEmailRequest) error {
	if err := util.CheckAdmin(ctx); err != nil {
		return err
	}
	object, err := c.factory.Email().Get(ctx, id)
	if err != nil {
		klog.Errorf("failed to get email(%d): %v", id, err)
		return apierrors.ErrServerInternal
	}
	if object == nil {
		return apierrors.NewError(fmt.Errorf("email not found"), http.StatusNotFound)
	}

	if err = basenotify.SendMail(object, object.Password, req.To, "Pixiu 邮件配置测试", buildTestBody()); err != nil {
		klog.Errorf("failed to send test email via email(%d) to %s: %v", id, req.To, err)
		return apierrors.NewError(fmt.Errorf("test send email failed: %v", err), http.StatusBadRequest)
	}
	return nil
}

// TestSendDirect 使用请求内联配置直接发送测试邮件（不落库），用于新建配置前验证 SMTP 可用性。
func (c *controller) TestSendDirect(ctx context.Context, req *types.TestSendEmailRequest) error {
	if err := util.CheckAdmin(ctx); err != nil {
		return err
	}
	if req.SmtpHost == "" || req.SmtpPort == 0 || req.FromEmail == "" {
		return apierrors.NewError(fmt.Errorf("smtp_host, smtp_port and from_email are required for direct test"), http.StatusBadRequest)
	}
	cfg := &model.Email{
		SmtpHost:   req.SmtpHost,
		SmtpPort:   req.SmtpPort,
		Username:   req.Username,
		Password:   req.Password,
		FromEmail:  req.FromEmail,
		FromName:   req.FromName,
		Encryption: req.Encryption,
	}
	if err := basenotify.SendMail(cfg, cfg.Password, req.To, "Pixiu 邮件配置测试", buildTestBody()); err != nil {
		klog.Errorf("failed to send direct test email to %s: %v", req.To, err)
		return apierrors.NewError(fmt.Errorf("test send email failed: %v", err), http.StatusBadRequest)
	}
	return nil
}

// Send 使用启用的默认系统邮件配置发送平台邮件。
func (c *controller) Send(ctx context.Context, to, subject, body string) error {
	object, err := c.factory.Email().GetBy(ctx,
		db.WithEnabled(true), db.WithIsDefault(true), db.WithOrderByDesc())
	if err != nil {
		return err
	}
	if object == nil {
		return fmt.Errorf("default email configuration not found")
	}
	return basenotify.SendMail(object, object.Password, to, subject, body)
}

func modelToType(object *model.Email) *types.Email {
	return &types.Email{
		PixiuMeta: types.PixiuMeta{
			Id:              object.Id,
			ResourceVersion: object.ResourceVersion,
		},
		TimeMeta: types.TimeMeta{
			GmtCreate:   object.GmtCreate,
			GmtModified: object.GmtModified,
		},
		Name:        object.Name,
		SmtpHost:    object.SmtpHost,
		SmtpPort:    object.SmtpPort,
		Username:    object.Username,
		PasswordSet: object.Password != "",
		FromEmail:   object.FromEmail,
		FromName:    object.FromName,
		Encryption:  object.Encryption,
		Enabled:     object.Enabled,
		IsDefault:   object.IsDefault,
		Description: object.Description,
		CreatedBy:   object.CreatedBy,
	}
}

// buildTestBody 返回邮件配置连通性测试的正文。
func buildTestBody() string {
	return "Pixiu 平台邮件服务配置测试：\r\n\r\n如果收到本邮件，说明 SMTP 配置正确可用。"
}
