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

// Package access 提供平台 HTTP 访问策略（与 Gin/DB 解耦的纯判断）。
package access

import (
	"net/http"

	rbacapi "github.com/caoyingjunz/pixiu/pkg/rbac/api"
)

// Decision HTTP 访问决策。
type Decision int

const (
	// Allow 直接放行（超管、白名单）。
	Allow Decision = iota
	// Proxy 走代理鉴权链路（ValidProxy / kube Permission）。
	Proxy
	// Check 需对照角色 buttons 集合做 METHOD:path 匹配。
	Check
)

const (
	pathUserPermissions = "/pixiu/users/permissions"
	pathAuthLogout      = "/pixiu/auth/logout"
	pathAuthRefresh     = "/pixiu/auth/refresh"
	pathAuditsRecent    = "/pixiu/audits/recent"
	// PathAudits 审计列表路由模板，供权限判定复用（导出以避免路径在多处硬编码）
	PathAudits       = "/pixiu/audits"
	pathAuditsExport = "/pixiu/audits/export"
	pathProxy        = "/pixiu/proxy/:clusterName/*act"
	pathExternal     = "/pixiu/external/*act"

	// API 密钥管理入口（归属校验与 Root/Admin 校验在 controller 完成）
	pathAccess            = "/pixiu/api-keys"
	pathAccessSecret      = "/pixiu/api-keys/:accessKey/secret"
	pathAccessDetail      = "/pixiu/api-keys/:accessKey"
	pathAccessBatchDelete = "/pixiu/api-keys/batch/delete"
)

// Classify 根据角色与请求路由模板分类决策（不含 DB 查询）。
// roleId==0 表示超管。
func Classify(roleId int64, method, fullPath string) Decision {
	if roleId == 0 {
		return Allow
	}
	// 任意已登录用户可拉自身权限，避免菜单初始化死锁
	if method == http.MethodGet && fullPath == pathUserPermissions {
		return Allow
	}
	// 任意已登录用户可登出自身（handler 内按上下文用户撤销对应会话）
	if method == http.MethodPost && fullPath == pathAuthLogout {
		return Allow
	}
	// 任意已登录用户可刷新自身 token（同 logout，避免普通角色未分配该 API 权限时被 403）
	if method == http.MethodPost && fullPath == pathAuthRefresh {
		return Allow
	}
	if method == http.MethodGet && fullPath == pathAuditsRecent {
		return Allow
	}
	// API 密钥管理：所有登录用户可进入管理页，普通用户仅本人、批量删除仅 Root/Admin，
	// 具体归属与管理员校验由 controller 完成（无需 role_apis 授权即可使用）
	if fullPath == pathAccess ||
		(method == http.MethodPost && fullPath == pathAccessSecret) ||
		(method == http.MethodPost && fullPath == pathAccessBatchDelete) ||
		(method == http.MethodPut && fullPath == pathAccessDetail) ||
		(method == http.MethodDelete && fullPath == pathAccessDetail) {
		return Allow
	}
	if fullPath == pathProxy || fullPath == pathExternal {
		return Proxy
	}
	return Check
}

// AllowedBySet 在 Check 决策下，用 buttons 集合判断是否放行。
func AllowedBySet(set map[string]bool, method, fullPath string) bool {
	if rbacapi.Match(set, method, fullPath) {
		return true
	}
	// 能查看审计列表即可导出当前筛选结果
	if method == http.MethodGet && fullPath == pathAuditsExport {
		return rbacapi.Match(set, http.MethodGet, PathAudits)
	}
	return false
}
