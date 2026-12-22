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

// Package menu 提供集中式菜单权限目录与解析。
// 菜单码与 API 码分离：menus 控制侧栏/路由可见性，buttons(METHOD:path) 控制接口与按钮。
package menu

// Definition 菜单目录项（配置中心化的代码实现；后续可迁到 DB/配置服务）。
type Definition struct {
	Code         string   `json:"code"`
	ParentCode   string   `json:"parent_code,omitempty"`
	Title        string   `json:"title"`
	Path         string   `json:"path,omitempty"`
	Kind         string   `json:"kind"` // directory | menu
	Public       bool     `json:"public,omitempty"`
	AdminOnly    bool     `json:"admin_only,omitempty"`
	RequiredAPIs []string `json:"required_apis,omitempty"` // 任一命中即可（兼容从 API 推导菜单）
}

const (
	KindDirectory = "directory"
	KindMenu      = "menu"
)

// Catalog 全量菜单目录（父子关系 + 默认 API 映射）。
// Title 与前端侧栏 menus.* / 路由 meta.title 展示名保持一致。
func Catalog() []Definition {
	return []Definition{
		{Code: "dashboard", Title: "仪表盘", Path: "/dashboard", Kind: KindDirectory},
		{Code: "dashboard.console", ParentCode: "dashboard", Title: "工作台", Path: "/dashboard/console", Kind: KindMenu, AdminOnly: true},

		{Code: "container", Title: "容器服务", Path: "/container", Kind: KindDirectory},
		{Code: "container.cluster", ParentCode: "container", Title: "集群", Path: "/container/cluster", Kind: KindMenu, RequiredAPIs: []string{"GET:/pixiu/clusters"}},
		{Code: "container.plan", ParentCode: "container", Title: "部署", Path: "/container/plan", Kind: KindMenu, RequiredAPIs: []string{"GET:/pixiu/plans"}},
		{Code: "container.agent", ParentCode: "container", Title: "Agent", Path: "/container/agent", Kind: KindMenu, RequiredAPIs: []string{"GET:/pixiu/agents"}},

		{Code: "middleware", Title: "中间件", Path: "/middleware", Kind: KindDirectory},
		{Code: "middleware.elasticsearch", ParentCode: "middleware", Title: "Elasticsearch", Path: "/middleware/elasticsearch", Kind: KindMenu, AdminOnly: true},
		{Code: "middleware.redis", ParentCode: "middleware", Title: "Redis", Path: "/middleware/redis", Kind: KindMenu, AdminOnly: true},
		{Code: "middleware.nacos", ParentCode: "middleware", Title: "Nacos", Path: "/middleware/nacos", Kind: KindMenu, AdminOnly: true},
		{Code: "middleware.mysql", ParentCode: "middleware", Title: "MySQL", Path: "/middleware/mysql", Kind: KindMenu, AdminOnly: true},
		{Code: "middleware.rabbitmq", ParentCode: "middleware", Title: "RabbitMQ", Path: "/middleware/rabbitmq", Kind: KindMenu, AdminOnly: true},
		{Code: "middleware.postgres", ParentCode: "middleware", Title: "PostgreSQL", Path: "/middleware/postgres", Kind: KindMenu, AdminOnly: true},
		{Code: "middleware.storage", ParentCode: "middleware", Title: "对象存储", Path: "/storage/instances", Kind: KindMenu, AdminOnly: true},

		{Code: "monitor", Title: "监控告警", Path: "/monitor", Kind: KindDirectory},
		{Code: "monitor.realtime", ParentCode: "monitor", Title: "实时查询", Path: "/monitor/realtime-query", Kind: KindMenu, RequiredAPIs: []string{"GET:/pixiu/datasources"}},
		{Code: "monitor.logs", ParentCode: "monitor", Title: "日志", Path: "/monitor/logs", Kind: KindMenu, RequiredAPIs: []string{"GET:/pixiu/datasources"}},
		{Code: "monitor.alert", ParentCode: "monitor", Title: "告警中心", Path: "/monitor/alert-config", Kind: KindMenu, RequiredAPIs: []string{"GET:/pixiu/alerts/rules"}},
		// 数据源独立为顶级菜单，与「监控告警」同级；菜单码保持不变，兼容既有 role_menus 绑定
		{Code: "monitor.datasource", Title: "数据源", Path: "/datasource", Kind: KindMenu, RequiredAPIs: []string{"GET:/pixiu/datasources"}},

		// DevOps：CI/CD 流水线编排 + Tekton 资源只读列表子菜单（数据经通用 kube 代理直连集群，仅管理员可见）
		// 该分组不新增后端控制面与 API，仅注册菜单目录供角色授权与侧栏展示。
		{Code: "devops", Title: "DevOps", Path: "/devops", Kind: KindDirectory},
		{Code: "devops.cicd", ParentCode: "devops", Title: "CI/CD 流水线", Path: "/devops/cicd", Kind: KindMenu, AdminOnly: true},
		{Code: "devops.pipelines", ParentCode: "devops", Title: "Pipelines", Path: "/devops/pipelines", Kind: KindMenu, AdminOnly: true},
		{Code: "devops.pipelineruns", ParentCode: "devops", Title: "PipelineRuns", Path: "/devops/pipelineruns", Kind: KindMenu, AdminOnly: true},
		{Code: "devops.pipelineresources", ParentCode: "devops", Title: "PipelineResources", Path: "/devops/pipelineresources", Kind: KindMenu, AdminOnly: true},
		{Code: "devops.tasks", ParentCode: "devops", Title: "Tasks", Path: "/devops/tasks", Kind: KindMenu, AdminOnly: true},
		{Code: "devops.clustertasks", ParentCode: "devops", Title: "ClusterTasks", Path: "/devops/clustertasks", Kind: KindMenu, AdminOnly: true},
		{Code: "devops.taskruns", ParentCode: "devops", Title: "TaskRuns", Path: "/devops/taskruns", Kind: KindMenu, AdminOnly: true},
		{Code: "devops.conditions", ParentCode: "devops", Title: "Conditions", Path: "/devops/conditions", Kind: KindMenu, AdminOnly: true},
		{Code: "devops.eventlisteners", ParentCode: "devops", Title: "EventListeners", Path: "/devops/eventlisteners", Kind: KindMenu, AdminOnly: true},
		{Code: "devops.triggerbindings", ParentCode: "devops", Title: "TriggerBindings", Path: "/devops/triggerbindings", Kind: KindMenu, AdminOnly: true},
		{Code: "devops.clustertriggerbindings", ParentCode: "devops", Title: "ClusterTriggerBindings", Path: "/devops/clustertriggerbindings", Kind: KindMenu, AdminOnly: true},
		{Code: "devops.triggertemplates", ParentCode: "devops", Title: "TriggerTemplates", Path: "/devops/triggertemplates", Kind: KindMenu, AdminOnly: true},

		{Code: "aiops", Title: "AI 运维", Path: "/aiops", Kind: KindDirectory},
		{Code: "aiops.account", ParentCode: "aiops", Title: "模型配置", Path: "/aiops/account", Kind: KindMenu, RequiredAPIs: []string{"GET:/pixiu/aiops/accounts"}},
		{Code: "aiops.agents", ParentCode: "aiops", Title: "智能体", Path: "/aiops/agents", Kind: KindMenu, RequiredAPIs: []string{"GET:/pixiu/aiops/agents"}},
		{Code: "aiops.mcpServers", ParentCode: "aiops", Title: "MCP 服务", Path: "/aiops/mcp-servers", Kind: KindMenu, RequiredAPIs: []string{"GET:/pixiu/aiops/mcp-servers"}},
		{Code: "aiops.approvals", ParentCode: "aiops", Title: "审批中心", Path: "/aiops/approvals", Kind: KindMenu, RequiredAPIs: []string{"GET:/pixiu/aiops/approvals"}},
		{Code: "aiops.diagnostics", ParentCode: "aiops", Title: "智能诊断", Path: "/aiops/diagnostics", Kind: KindMenu, RequiredAPIs: []string{"GET:/pixiu/aiops/diagnostics"}},
		{Code: "aiops.inspectionTasks", ParentCode: "aiops", Title: "智能巡检", Path: "/aiops/inspection-tasks", Kind: KindMenu, RequiredAPIs: []string{"GET:/pixiu/aiops/inspection-tasks"}},
		{Code: "aiops.rca", ParentCode: "aiops", Title: "根因分析", Path: "/aiops/rca", Kind: KindMenu, RequiredAPIs: []string{"GET:/pixiu/aiops/rca"}},
		{Code: "aiops.conversations", ParentCode: "aiops", Title: "对话记录", Path: "/aiops/conversations", Kind: KindMenu, RequiredAPIs: []string{"GET:/pixiu/aiops/conversations"}},

		{Code: "safeguard", Title: "运维管理", Path: "/safeguard", Kind: KindDirectory},
		{Code: "safeguard.runner", ParentCode: "safeguard", Title: "Runner", Path: "/safeguard/runner", Kind: KindMenu, RequiredAPIs: []string{"GET:/pixiu/runners"}},
		{Code: "safeguard.host", ParentCode: "safeguard", Title: "主机管理", Path: "/safeguard/host", Kind: KindMenu, RequiredAPIs: []string{"GET:/pixiu/nodes"}},
		{Code: "backup", Title: "备份恢复", Path: "/backup", Kind: KindDirectory},
		{Code: "backup.plans", ParentCode: "backup", Title: "备份计划", Path: "/backup/plans", Kind: KindMenu, RequiredAPIs: []string{"GET:/pixiu/backup/plans"}},
		{Code: "backup.restores", ParentCode: "backup", Title: "恢复任务", Path: "/backup/restores", Kind: KindMenu, RequiredAPIs: []string{"GET:/pixiu/backup/restores"}},

		// 应用商店为普通菜单（普通用户可见）；用自身 Chart 列表接口推导，避免仅有集群查看权就带出无关菜单
		// 导入 / 删除仍在 controller 用 CheckRoot 守卫，普通用户仅可浏览与安装
		{Code: "appstore", Title: "应用商店", Path: "/appstore", Kind: KindMenu, RequiredAPIs: []string{"GET:/pixiu/apps/charts"}},

		{Code: "system", Title: "安全管理", Path: "/system", Kind: KindDirectory},
		{Code: "system.role", ParentCode: "system", Title: "角色", Path: "/system/role", Kind: KindMenu, RequiredAPIs: []string{"GET:/pixiu/roles"}},
		{Code: "system.permission", ParentCode: "system", Title: "授权", Path: "/system/permission", Kind: KindMenu, RequiredAPIs: []string{"GET:/pixiu/clusters/permissions"}},
		{Code: "system.audit", ParentCode: "system", Title: "审计", Path: "/system/audit", Kind: KindMenu, RequiredAPIs: []string{"GET:/pixiu/audits"}},
		{Code: "system.api-key", ParentCode: "system", Title: "API密钥", Path: "/system/api-key", Kind: KindMenu, RequiredAPIs: []string{"GET:/pixiu/api-keys"}},
		{Code: "system.user-center", ParentCode: "system", Title: "个人中心", Path: "/system/user-center", Kind: KindMenu, Public: true},

		{Code: "system-mgr", Title: "系统管理", Path: "/system-mgr", Kind: KindDirectory},
		{Code: "system.user", ParentCode: "system-mgr", Title: "用户", Path: "/system-mgr/user", Kind: KindMenu, RequiredAPIs: []string{"GET:/pixiu/users"}},
		{Code: "system.tenant", ParentCode: "system-mgr", Title: "租户", Path: "/system-mgr/tenant", Kind: KindMenu, RequiredAPIs: []string{"GET:/pixiu/tenants"}},
		{Code: "system.api", ParentCode: "system-mgr", Title: "API", Path: "/system-mgr/api", Kind: KindMenu, RequiredAPIs: []string{"GET:/pixiu/apis"}},
		{Code: "system.email", ParentCode: "system-mgr", Title: "系统邮件", Path: "/system/email", Kind: KindMenu, AdminOnly: true},
	}
}

// ByCode 返回 code -> Definition 映射。
func ByCode() map[string]Definition {
	items := Catalog()
	out := make(map[string]Definition, len(items))
	for _, d := range items {
		out[d.Code] = d
	}
	return out
}

// ValidCodes 返回目录中全部合法菜单码。
func ValidCodes() map[string]struct{} {
	items := Catalog()
	out := make(map[string]struct{}, len(items))
	for _, d := range items {
		out[d.Code] = struct{}{}
	}
	return out
}
