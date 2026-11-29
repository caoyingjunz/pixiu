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

package httputils

import (
	"context"

	"github.com/gin-gonic/gin"

	"github.com/caoyingjunz/pixiu/pkg/util/sqlaudit"
)

const (
	auditSkipKey      = "audit_skip"
	auditDetailKey    = "audit_detail"
	auditSQLObjectKey = "audit_sql_object"
)

func ShouldSkipAudit(c *gin.Context) bool {
	return c != nil && c.GetBool(auditSkipKey)
}

func GetAuditDetail(c *gin.Context) string {
	if c == nil {
		return ""
	}
	return c.GetString(auditDetailKey)
}

func GetAuditSQLObject(c *gin.Context) string {
	if c == nil {
		return ""
	}
	return c.GetString(auditSQLObjectKey)
}

// ApplySQLAudit 复用控制器的只读判定和语句拆分结果。
// 仅当控制器判定为只读、且所有语句在引号/注释之外均不含写操作关键字时才跳过审计，
// 作为只读判定疏漏的防御式兜底，避免写语句绕过审计。
func ApplySQLAudit(ctx context.Context, readOnly bool, database string, statements ...string) {
	c, ok := ctx.(*gin.Context)
	if !ok || c == nil {
		return
	}
	if readOnly && !containsWriteKeyword(statements) {
		c.Set(auditSkipKey, true)
		return
	}
	c.Set(auditDetailKey, sqlaudit.Summary(statements...))
	c.Set(auditSQLObjectKey, sqlaudit.Tables(database, statements...))
}

// containsWriteKeyword 判断任一条语句是否含写操作关键字。
func containsWriteKeyword(statements []string) bool {
	for _, statement := range statements {
		if sqlaudit.ContainsWriteKeyword(statement) {
			return true
		}
	}
	return false
}
