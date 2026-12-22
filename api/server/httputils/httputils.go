/*
Copyright 2021 The Pixiu Authors.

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

package httputils

import (
	"context"
	goerrors "errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/caoyingjunz/pixiu/pkg/types"
	"github.com/gin-gonic/gin"
	"github.com/go-playground/validator/v10"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/caoyingjunz/pixiu/api/server/errors"
	validatorutil "github.com/caoyingjunz/pixiu/api/server/validator"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
)

type Response struct {
	Code    int         `json:"code"`              // 返回的状态码
	Result  interface{} `json:"result,omitempty"`  // 正常返回时的数据，可以为任意数据结构
	Message string      `json:"message,omitempty"` // 异常返回时的错误信息
}

func (r *Response) SetCode(c int) {
	r.Code = c
}

func (r *Response) SetMessage(m interface{}) {
	switch msg := m.(type) {
	case error:
		r.Message = msg.Error()
	case string:
		r.Message = msg
	}
}

func (r *Response) SetMessageWithCode(m interface{}, c int) {
	r.SetCode(c)
	r.SetMessage(m)
}

func (r *Response) Error() string {
	return r.Message
}

func (r *Response) String() string {
	//data, _ := json.Marshal(r)
	//return string(data)
	return ""
}

// NewResponse 构造 http 返回值
// SetSuccess 时设置 code 为 200 并追加 success 的标识
// SetFailed 时设置 code 为 400，也可以自定义设置错误码，并追加报错信息
func NewResponse() *Response {
	return &Response{}
}

// SetSuccess 设置成功返回值
func SetSuccess(c *gin.Context, r *Response) {
	_ = contextBind(c).withResponseCode(http.StatusOK)
	r.SetMessageWithCode("success", http.StatusOK)
	c.JSON(http.StatusOK, r)
}

// SetFailed 设置错误返回值
func SetFailed(c *gin.Context, r *Response, err error) {
	switch e := err.(type) {
	case errors.Error:
		setFailedWithCode(c, r, e.Code, e)
	case validator.ValidationErrors:
		setFailedWithValidationError(c, r, validatorutil.TranslateError(e))
	default:
		setFailedWithCode(c, r, http.StatusBadRequest, err)
	}
}

// SetFailedWithCode 设置错误返回值
func setFailedWithCode(c *gin.Context, r *Response, code int, err error) {
	_ = contextBind(c).withResponseCode(code).withRawError(err)
	r.SetMessageWithCode(err, code)
	c.JSON(http.StatusOK, r)
}

func setFailedWithValidationError(c *gin.Context, r *Response, e string) {
	_ = contextBind(c).withResponseCode(http.StatusBadRequest).withRawError(goerrors.New(e))
	r.SetMessageWithCode(e, http.StatusBadRequest)
	c.JSON(http.StatusOK, r)
}

// AbortFailedWithCode 设置错误，code 返回值并终止请求
func AbortFailedWithCode(c *gin.Context, code int, err error) {
	r := NewResponse()
	_ = contextBind(c).withResponseCode(code).withRawError(err)
	r.SetMessageWithCode(err, code)
	c.JSON(http.StatusOK, r)
	c.Abort()
}

func ShouldBindAny(c *gin.Context, jsonObject interface{}, uriObject interface{}, queryObject interface{}) error {
	var err error
	if jsonObject != nil {
		if err = c.ShouldBindJSON(jsonObject); err != nil {
			return err
		}
	}
	if uriObject != nil {
		if err = c.ShouldBindUri(uriObject); err != nil {
			return err
		}
	}
	if queryObject != nil {
		if err = c.ShouldBindQuery(queryObject); err != nil {
			return err
		}
	}
	return nil
}

func BindListOptionsWithUser(c *gin.Context, o *types.ListOptions) error {
	if err := ShouldBindAny(c, nil, nil, o); err != nil {
		return err
	}
	user, err := GetUserFromContext(c)
	if err != nil {
		return err
	}
	o.SetUserOption(user)
	return nil
}

// BindCreateRequest 绑定创建请求 JSON；若请求实现了 types.UserIDSetter，
// 则将当前登录用户设置为资源归属（不允许客户端指定，也不支持代建）。
func BindCreateRequest(c *gin.Context, req any) error {
	if err := c.ShouldBindJSON(req); err != nil {
		return err
	}
	if u, ok := req.(types.UserIDSetter); ok {
		user, err := GetUserFromContext(c)
		if err != nil {
			return err
		}
		u.SetUserID(user.Id)
	}
	return nil
}

const userKey = "user"

func GetUserFromContext(ctx context.Context) (*model.User, error) {
	val := ctx.Value(userKey)
	if val == nil {
		return nil, fmt.Errorf("get nil user")
	}

	user, ok := val.(*model.User)
	if !ok {
		return nil, fmt.Errorf("failed to assert user")
	}
	return user, nil
}

func GetUserIdFromContext(ctx context.Context) (int64, error) {
	user, err := GetUserFromContext(ctx)
	if err != nil {
		return 0, err
	}
	return user.Id, nil
}

// CheckRootUser 要求当前登录用户为超级管理员；未登录返回 GetUserFromContext 的错误，非超管返回 403。
func CheckRootUser(ctx context.Context) (*model.User, error) {
	user, err := GetUserFromContext(ctx)
	if err != nil {
		return nil, err
	}
	if user.Role != model.RoleRoot {
		return nil, errors.ErrForbidden
	}
	return user, nil
}

func SetUserToContext(c *gin.Context, user *model.User) {
	c.Set(userKey, user)
}

// WithUserContext returns a copy of ctx carrying the authenticated user, so
// standard net/http handlers (for example MCP transports) can read it from
// r.Context() via GetUserFromContext.
func WithUserContext(ctx context.Context, user *model.User) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if user == nil {
		return ctx
	}
	return context.WithValue(ctx, userKey, user)
}

const auditOperatorKey = "audit_operator"

// SetAuditOperator 设置审计操作人（用于登录等未认证请求的场景）。
func SetAuditOperator(c *gin.Context, name string) {
	if name == "" {
		return
	}
	c.Set(auditOperatorKey, name)
}

func GetAuditOperator(ctx context.Context) (string, error) {
	val := ctx.Value(auditOperatorKey)
	if val == nil {
		return "", fmt.Errorf("get nil audit operator")
	}

	name, ok := val.(string)
	if !ok || name == "" {
		return "", fmt.Errorf("failed to assert audit operator")
	}
	return name, nil
}

const kubeAccessClusterKey = "kube_access_cluster"

// SetKubeAccessClusterToContext 记录 Access Token 绑定的集群 name。
func SetKubeAccessClusterToContext(c *gin.Context, clusterName string) {
	c.Set(kubeAccessClusterKey, clusterName)
}

func GetKubeAccessClusterFromContext(ctx context.Context) (string, error) {
	val := ctx.Value(kubeAccessClusterKey)
	if val == nil {
		return "", fmt.Errorf("get nil kube access cluster")
	}
	name, ok := val.(string)
	if !ok || name == "" {
		return "", fmt.Errorf("invalid kube access cluster")
	}
	return name, nil
}

func GetObjectFromRequest(c *gin.Context) (string, string, bool) {
	return getObjectFromRequest(c.Request.URL.Path)
}

// getObjectFromRequest cuts and returns the object from the request path.
// e.g. /pixiu/clusters/1 -> "clusters" "1" true
func getObjectFromRequest(path string) (obj, sid string, ok bool) {
	// must start with /
	l := len(path)
	if l == 0 || path[0] != '/' {
		return
	}
	subs := strings.Split(path[1:l], "/")
	l = len(subs)
	if l < 2 || subs[0] != "pixiu" {
		return
	}
	if l == 2 {
		// e.g. /pixiu/clusters -> "clusters" "" true
		return subs[1], "", subs[1] != ""
	}
	return subs[1], subs[2], subs[1] != "" && subs[2] != ""
}

const (
	ResponseCodeKey = "response_code"
	RawErrorKey     = "raw_error"
)

type ctxBind struct {
	*gin.Context
}

func contextBind(c *gin.Context) *ctxBind {
	return &ctxBind{c}
}

// withResponseCode puts the response code into the HTTP context.
func (cb *ctxBind) withResponseCode(code int) *ctxBind {
	cb.Set(ResponseCodeKey, code)
	return cb
}

// withRawError puts the raw error into the HTTP context.
func (cb *ctxBind) withRawError(err error) *ctxBind {
	cb.Set(RawErrorKey, err)
	return cb
}

// GetResponseCode gets the response code from the HTTP context.
func GetResponseCode(ctx context.Context) (code int) {
	val := ctx.Value(ResponseCodeKey)
	if val == nil {
		return
	}

	code = val.(int)
	return
}

// GetRawError gets the raw error from the HTTP context.
func GetRawError(ctx context.Context) (err error) {
	val := ctx.Value(RawErrorKey)
	if val == nil {
		return
	}

	err = val.(error)
	return
}

// WriteKubeError 以 K8s Status 格式响应网关错误（供 /k8s 代理路径使用）。
func WriteKubeError(c *gin.Context, code int, reason metav1.StatusReason, message string) {
	c.Header("WWW-Authenticate", `Bearer realm="pixiu"`)
	c.AbortWithStatusJSON(code, metav1.Status{
		TypeMeta: metav1.TypeMeta{
			Kind:       "Status",
			APIVersion: "v1",
		},
		Status:  metav1.StatusFailure,
		Message: message,
		Reason:  reason,
		Code:    int32(code),
	})
}
