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

package db

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/util/labels"
)

type Options func(*gorm.DB) *gorm.DB

func WithColumns(columns ...string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		return tx.Select(columns)
	}
}

// WithId 按主键 id 精确过滤（如非管理员用户列表仅查自身）。
func WithId(id int64) Options {
	return func(tx *gorm.DB) *gorm.DB {
		return tx.Where("id = ?", id)
	}
}

func WithIDBefore(id int64) Options {
	return func(tx *gorm.DB) *gorm.DB {
		return tx.Where("id < ?", id)
	}
}

func WithOrderByASC() Options {
	return func(tx *gorm.DB) *gorm.DB {
		return tx.Order("id ASC")
	}
}

func WithOrderByDesc() Options {
	return func(tx *gorm.DB) *gorm.DB {
		return tx.Order("id DESC")
	}
}

func WithOffset(offset int) Options {
	return func(tx *gorm.DB) *gorm.DB {
		return tx.Offset(offset)
	}
}

func WithCreatedBefore(t time.Time) Options {
	return func(tx *gorm.DB) *gorm.DB {
		return tx.Where("gmt_create < ?", t)
	}
}

func WithModifyOrderByDesc() Options {
	return func(tx *gorm.DB) *gorm.DB {
		return tx.Order("gmt_modified DESC")
	}
}

func WithLimit(limit int) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if limit == 0 {
			// `LIMIT 0` statement will return 0 rows, it's meaningless.
			return tx
		}
		return tx.Limit(limit)
	}
}

func WithIDIn(ids ...int64) Options {
	return func(tx *gorm.DB) *gorm.DB {
		// e.g. `WHERE id IN (1, 2, 3)`
		return tx.Where("id IN ?", ids)
	}
}

func WithAliasNameLike(name string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if name == "" {
			return tx
		}
		return tx.Where("alias_name like ?", "%"+name+"%")
	}
}

func WithNameLike(name string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if name == "" {
			return tx
		}
		return tx.Where("name like ?", "%"+name+"%")
	}
}

func WithTitleLike(title string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if title == "" {
			return tx
		}
		return tx.Where("title like ?", "%"+title+"%")
	}
}

func WithName(name string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if name == "" {
			return tx
		}
		return tx.Where("name = ?", name)
	}
}

func WithAgentToken(token string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if token == "" {
			return tx
		}
		return tx.Where("agent_token = ?", token)
	}
}

func WithClusterStatus(status int) Options {
	return func(tx *gorm.DB) *gorm.DB {
		return tx.Where("status = ?", status)
	}
}

func WithConnectMode(mode int) Options {
	return func(tx *gorm.DB) *gorm.DB {
		return tx.Where("connect_mode = ?", mode)
	}
}

func WithPhoneLike(phone string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if phone == "" {
			return tx
		}
		return tx.Where("phone like ?", "%"+phone+"%")
	}
}

func WithEmailLike(email string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if email == "" {
			return tx
		}
		return tx.Where("email like ?", "%"+email+"%")
	}
}

func WithEmail(email string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if email == "" {
			return tx
		}
		return tx.Where("LOWER(email) = ?", email)
	}
}

func WithCodeHash(codeHash string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if codeHash == "" {
			return tx
		}
		return tx.Where("code_hash = ?", codeHash)
	}
}

func WithNullUsedAt() Options {
	return func(tx *gorm.DB) *gorm.DB {
		return tx.Where("used_at IS NULL")
	}
}

// WithScene 按验证码场景过滤（register/forgot）
func WithScene(scene string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if scene == "" {
			return tx
		}
		return tx.Where("scene = ?", scene)
	}
}

func WithForUpdate() Options {
	return func(tx *gorm.DB) *gorm.DB {
		return tx.Clauses(clause.Locking{Strength: "UPDATE"})
	}
}

func WithUserStatus(status int) Options {
	return func(tx *gorm.DB) *gorm.DB {
		return tx.Where("status = ?", status)
	}
}

func WithAuditAction(action string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if action == "" {
			return tx
		}
		return tx.Where("action = ?", action)
	}
}

func WithAuditStatus(status uint8) Options {
	return func(tx *gorm.DB) *gorm.DB {
		return tx.Where("status = ?", status)
	}
}

func WithAuditCreatedAfter(t time.Time) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if t.IsZero() {
			return tx
		}
		return tx.Where("gmt_create >= ?", t)
	}
}

func WithAuditCluster(cluster string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		return tx.Where("cluster = ?", cluster)
	}
}

func WithAuditOperator(operator string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if operator == "" {
			return tx
		}
		return tx.Where("operator = ?", operator)
	}
}

func WithAuditOperation(operation string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if operation == "" {
			return tx
		}
		return tx.Where("operation = ?", operation)
	}
}

func WithAuditObjectTypes(types []string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if len(types) == 0 {
			return tx
		}
		return tx.Where("resource_type IN ?", types)
	}
}

func WithNameIn(names []string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if len(names) == 0 {
			return tx.Where("1 = 0")
		}
		return tx.Where("name IN ?", names)
	}
}

func WithAuditExcludeK8sReviews() Options {
	return func(tx *gorm.DB) *gorm.DB {
		return tx.Where("path NOT REGEXP ?", model.K8sAuditReviewPathPattern)
	}
}

func WithAuditScope(userID int64, userName string, clusterNames []string, resourceIDs []int64) Options {
	return func(tx *gorm.DB) *gorm.DB {
		scope := tx.Session(&gorm.Session{NewDB: true}).
			Where("operator_id = ?", userID).
			Or("operator_id = 0 AND operator = ? AND action <> ?", userName, model.AuditActionSystem)
		if len(clusterNames) > 0 {
			scope = scope.Or("cluster IN ?", clusterNames)
		}
		if len(resourceIDs) > 0 {
			scope = scope.Or("resource_id IN ? AND resource_type IN ?", resourceIDs, model.AuditDatasourceTypes)
		}
		return tx.Where(scope).Where("resource_type NOT IN ?", []model.ObjectType{
			model.ObjectUser, model.ObjectAuth, model.ObjectTenant,
		})
	}
}

func WithPlan(pid int64) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if pid == 0 {
			return tx
		}
		return tx.Where("plan_id = ?", pid)
	}
}

func WithPlanIdEq(pid int64) Options {
	return func(tx *gorm.DB) *gorm.DB {
		return tx.Where("plan_id = ?", pid)
	}
}

// WithPlanTypeEq 按计划类型过滤（0=普通部署计划，1=集群扩容计划）。
func WithPlanTypeEq(planType int) Options {
	return func(tx *gorm.DB) *gorm.DB {
		return tx.Where("type = ?", planType)
	}
}

// WithPlanClusterIdEq 按扩容计划关联的目标集群过滤。
func WithPlanClusterIdEq(clusterId int64) Options {
	return func(tx *gorm.DB) *gorm.DB {
		return tx.Where("cluster_id = ?", clusterId)
	}
}

// WithPlanIn 按 plan_id 集合过滤（plan_id = 0 的记录不匹配任何 IN 条件，天然排除）。
func WithPlanIn(pids []int64) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if len(pids) == 0 {
			return tx
		}
		return tx.Where("plan_id in ?", pids)
	}
}

// WithIdIn 按主键 id 集合过滤。
func WithIdIn(ids []int64) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if len(ids) == 0 {
			return tx
		}
		return tx.Where("id in ?", ids)
	}
}

func WithStatus(status model.AgentStatus) Options {
	return func(tx *gorm.DB) *gorm.DB {
		return tx.Where("status = ?", status)
	}
}

func WithUser(userId int64) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if userId == 0 {
			return tx
		}

		return tx.Where("user_id = ?", userId)
	}
}

// WithUserOrResourceIDs 用户所属 + 被 scope 授权资源，生成 (user_id = ? OR id IN (?))
func WithUserOrResourceIDs(userId int64, resourceIDs []int64) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if userId == 0 && len(resourceIDs) == 0 {
			return tx
		}
		if userId != 0 && len(resourceIDs) == 0 {
			return tx.Where("user_id = ?", userId)
		}
		if userId == 0 && len(resourceIDs) > 0 {
			return tx.Where("id IN (?)", resourceIDs)
		}
		return tx.Where("(user_id = ? OR id IN (?))", userId, resourceIDs)
	}
}

func WithEngineImage(image string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if len(image) == 0 {
			return tx
		}
		return tx.Where("engine_image = ?", image)
	}
}

func WithTenantId(tenantId int64) Options {
	return func(tx *gorm.DB) *gorm.DB {
		return tx.Where("tenant_id = ?", tenantId)
	}
}

func WithMethod(method string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if method == "" {
			return tx
		}
		return tx.Where("method = ?", method)
	}
}

func WithPathLike(path string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if path == "" {
			return tx
		}
		return tx.Where("path like ?", "%"+path+"%")
	}
}

func WithAPIGroup(group string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if group == "" {
			return tx
		}
		return tx.Where("api_group = ?", group)
	}
}

func WithOwnerCluster(clusterId int64) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if clusterId == 0 {
			return tx
		}
		return tx.Where("owner_cluster_id = ?", clusterId)
	}
}

// WithOwnerClusterIDs 按主集群 id 过滤授权记录。空列表必须匹配 0 行，避免漏掉 WHERE 导致全表可见。
func WithOwnerClusterIDs(ids []int64) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if len(ids) == 0 {
			return tx.Where("1 = 0")
		}
		return tx.Where("owner_cluster_id IN ?", ids)
	}
}

func WithPermissionID(pid int64) Options {
	return func(tx *gorm.DB) *gorm.DB {
		return tx.Where("permission_id = ?", pid)
	}
}

func WithOwnerReference(clusterId int64) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if clusterId == 0 {
			return tx
		}
		return tx.Where("owner_reference = ?", clusterId)
	}
}

func WithClusterName(clusterName string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if clusterName == "" {
			return tx
		}
		return tx.Where("cluster_name = ?", clusterName)
	}
}

func WithCronHpaStatus(status model.CronHpaStatus) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if status == "" {
			return tx
		}
		return tx.Where("status = ?", status)
	}
}

func WithNamespace(namespace string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if namespace == "" {
			return tx
		}
		return tx.Where("namespace = ?", namespace)
	}
}

func WithDatasourceType(datasourceType model.DatasourceType) Options {
	return func(tx *gorm.DB) *gorm.DB {
		return tx.Where("type = ?", datasourceType)
	}
}

func WithDatasourceSubType(subType model.DatasourceSubType) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if subType == "" {
			return tx
		}
		return tx.Where("sub_type = ?", subType)
	}
}

// WithIsDefault 按 is_default 布尔标志过滤（通用，email 等复用）。
func WithIsDefault(isDefault bool) Options {
	return func(tx *gorm.DB) *gorm.DB {
		return tx.Where("is_default = ?", isDefault)
	}
}

func WithProvider(provider string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if provider == "" {
			return tx
		}
		return tx.Where("provider = ?", provider)
	}
}

func WithEnabled(enabled bool) Options {
	return func(tx *gorm.DB) *gorm.DB {
		return tx.Where("enabled = ?", enabled)
	}
}

func WithConversationId(conversationId int64) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if conversationId == 0 {
			return tx
		}
		return tx.Where("conversation_id = ?", conversationId)
	}
}

func WithAlertRuleId(ruleId int64) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if ruleId == 0 {
			return tx
		}
		return tx.Where("rule_id = ?", ruleId)
	}
}

func WithAlertEventId(eventId int64) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if eventId == 0 {
			return tx
		}
		return tx.Where("event_id = ?", eventId)
	}
}

func WithAlertEventStatus(status model.AlertEventStatus) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if status == 0 {
			return tx
		}
		return tx.Where("status = ?", status)
	}
}

func WithAlertSeverity(severity model.AlertSeverity) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if severity == 0 {
			return tx
		}
		return tx.Where("severity = ?", severity)
	}
}

func WithAlertClusterId(clusterId int64) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if clusterId == 0 {
			return tx
		}
		return tx.Where("cluster_id = ?", clusterId)
	}
}

func WithAlertChannelType(channelType model.AlertNotifyChannel) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if channelType == 0 {
			return tx
		}
		return tx.Where("channel_type = ?", channelType)
	}
}

func WithClusterId(clusterId int64) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if clusterId == 0 {
			return tx
		}
		return tx.Where("cluster_id = ?", clusterId)
	}
}

// WithClusterIdEq 按 cluster_id 精确过滤（包含 0，用于查询未绑定集群的主机）。
func WithClusterIdEq(clusterId int64) Options {
	return func(tx *gorm.DB) *gorm.DB {
		return tx.Where("cluster_id = ?", clusterId)
	}
}

// WithNodeStatus 按节点扩容状态过滤。
func WithNodeStatus(status model.NodeStatus) Options {
	return func(tx *gorm.DB) *gorm.DB {
		return tx.Where("status = ?", status)
	}
}

// WithTaskStatus 按任务状态过滤（plans / plan_tasks 等复用 TaskStatus 的表）。
func WithTaskStatus(status model.TaskStatus) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if status == "" {
			return tx
		}
		return tx.Where("status = ?", status)
	}
}

func WithJTI(jti string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if jti == "" {
			return tx
		}
		return tx.Where("jti = ?", jti)
	}
}

func WithTokenHash(hash string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if hash == "" {
			return tx
		}
		return tx.Where("token_hash = ?", hash)
	}
}

// WithUpgradeStatus 按升级状态集合过滤。空列表必须匹配 0 行，避免漏掉 WHERE 条件导致误更新。
func WithUpgradeStatus(statuses ...int) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if len(statuses) == 0 {
			return tx.Where("1 = 0")
		}
		return tx.Where("status IN ?", statuses)
	}
}

// WithUpgradeID 按 upgrade_id（升级执行者标识）过滤。空 id 必须匹配 0 行，避免误匹配空标识记录。
func WithUpgradeID(id string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if id == "" {
			return tx.Where("1 = 0")
		}
		return tx.Where("upgrade_id = ?", id)
	}
}

// WithUpgradeVersionTag 按目标版本 tag 过滤。空版本必须匹配 0 行，避免误匹配未写入版本的记录。
func WithUpgradeVersionTag(versionTag string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if versionTag == "" {
			return tx.Where("1 = 0")
		}
		return tx.Where("version_tag = ?", versionTag)
	}
}

// WithUpgradeCommitID 按目标 commit id 过滤。空 commit 必须匹配 0 行，避免误匹配未写入 commit 的记录。
func WithUpgradeCommitID(commitID string) Options {
	return func(tx *gorm.DB) *gorm.DB {
		if commitID == "" {
			return tx.Where("1 = 0")
		}
		return tx.Where("commit_id = ?", commitID)
	}
}

// WithUpgradeIsCurrent 按是否当前使用版本过滤。
func WithUpgradeIsCurrent(current bool) Options {
	return func(tx *gorm.DB) *gorm.DB {
		return tx.Where("is_current = ?", current)
	}
}

// WithUpgradeTargetReady 仅匹配已具备目标镜像与版本、可执行升级的记录。
func WithUpgradeTargetReady() Options {
	return func(tx *gorm.DB) *gorm.DB {
		return tx.Where("image <> '' AND version_tag <> ''")
	}
}

// WithLabelSelector 基于关联表 resource_labels 过滤主表，适用于所有资源：
// 每个条件生成一条 EXISTS / NOT EXISTS 相关子查询，条件间为 AND，可与任意 Options 组合。
// resourceType 复用 types.ResourceTypeXxx；tableName 须为 model 常量（非用户输入）。
func WithLabelSelector(selector, resourceType, tableName string) (Options, error) {
	requirements, err := labels.Parse(strings.TrimSpace(selector))
	if err != nil {
		return nil, err
	}
	if len(requirements) == 0 {
		return func(tx *gorm.DB) *gorm.DB { return tx }, nil
	}

	const field = "JSON_EXTRACT(`rl`.`labels`, ?)"
	var exprs []clause.Expression
	for _, req := range requirements {
		path := "$." + strconv.Quote(req.Key) // Validate 已排除 JSON-path 元字符
		var cond string
		var vars []any
		notExists := false
		switch req.Operator {
		case labels.Equals, labels.In, labels.NotEquals, labels.NotIn:
			if len(req.Values) == 0 {
				return nil, fmt.Errorf("empty values for label %q", req.Key)
			}
			cond = "CAST(JSON_UNQUOTE(" + field + ") AS BINARY) IN (" +
				strings.TrimRight(strings.Repeat("?,", len(req.Values)), ",") + ")"
			vars = append(vars, path)
			for _, value := range req.Values {
				vars = append(vars, value)
			}
			// 值不相等 / notin 等价于「不存在值相等的那一行」，天然覆盖 key 不存在的情况
			notExists = req.Operator == labels.NotEquals || req.Operator == labels.NotIn
		case labels.Exists, labels.DoesNotExist:
			cond = field + " IS NOT NULL"
			vars = append(vars, path)
			// key 不存在等价于「不存在 key 存在的那一行」，关联表无行也命中
			notExists = req.Operator == labels.DoesNotExist
		default:
			return nil, fmt.Errorf("unsupported label selector operator %q", req.Operator)
		}

		prefix := ""
		if notExists {
			prefix = "NOT "
		}
		sql := prefix + "EXISTS (SELECT 1 FROM `resource_labels` rl " +
			"WHERE rl.resource_type = ? AND rl.resource_id = `" + tableName + "`.`id` AND " + cond + ")"
		exprs = append(exprs, clause.Expr{SQL: sql, Vars: append([]any{resourceType}, vars...)})
	}

	where := clause.And(exprs...)
	return func(tx *gorm.DB) *gorm.DB { return tx.Where(where) }, nil
}
