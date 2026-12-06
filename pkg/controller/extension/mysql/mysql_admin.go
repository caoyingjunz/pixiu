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

package mysql

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"k8s.io/klog/v2"

	apierrors "github.com/caoyingjunz/pixiu/api/server/errors"
	"github.com/caoyingjunz/pixiu/api/server/httputils"
	"github.com/caoyingjunz/pixiu/pkg/controller/extension/sqlbackup"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/types"
	"github.com/caoyingjunz/pixiu/pkg/util/sqlaudit"
)

const (
	maxSQLBytes          = 65536            // 控制台单条 SQL 长度上限
	defaultQueryLimit    = 500              // SELECT 结果缺省行数上限
	maxQueryLimit        = 10000            // SELECT 结果最大行数上限
	maxCellValueRunes    = 4096             // 结果单元格最大显示长度（rune）
	maxBackupRows        = 1000000          // 备份单表最大行数
	defaultBackupRows    = 10000            // 备份单表缺省行数
	maxSessionListSize   = 1000             // PROCESSLIST 最大返回条数
	maxBatchStatements   = 50               // 批量执行单次最大语句条数
	maxImportStatements  = 200000           // SQL 导入单次最大语句条数
	maxImportResultItems = 500              // SQL 导入响应明细保留上限（保留末尾条目）
	mysqlImportTimeout   = 15 * time.Minute // SQL 导入执行超时上限
	maxExportRows        = 100000           // 单表 CSV 导出最大行数
)

// readOnlyKeywords 只读语句关键字：控制台普通用户仅可执行这类语句
var readOnlyKeywords = map[string]struct{}{
	"SELECT": {}, "SHOW": {}, "DESC": {}, "DESCRIBE": {}, "EXPLAIN": {}, "WITH": {},
}

// forwardKeywords 首关键字命中后仍需检查是否包裹写语句（WITH…DELETE、EXPLAIN ANALYZE DELETE 等）
var forwardKeywords = map[string]struct{}{
	"WITH": {}, "EXPLAIN": {},
}

// allowedPrivileges GRANT 权限白名单（大写归一后匹配）
var allowedPrivileges = map[string]struct{}{
	"ALL PRIVILEGES": {}, "SELECT": {}, "INSERT": {}, "UPDATE": {}, "DELETE": {},
	"CREATE": {}, "DROP": {}, "ALTER": {}, "INDEX": {}, "REFERENCES": {},
	"CREATE TEMPORARY TABLES": {}, "TRIGGER": {}, "LOCK TABLES": {}, "EXECUTE": {},
	"CREATE VIEW": {}, "SHOW VIEW": {}, "CREATE ROUTINE": {}, "ALTER ROUTINE": {},
	"EVENT": {}, "GRANT OPTION": {}, "USAGE": {},
}

var (
	// 用户名：字母数字与 _.$-，最长 32（MySQL user 列上限）
	mysqlUserPattern = regexp.MustCompile(`^[A-Za-z0-9_.$-]{1,32}$`)
	// host：允许主机名/IP/通配符 %，最长 60
	mysqlHostPattern = regexp.MustCompile(`^[A-Za-z0-9._%:/-]{1,60}$`)
)

// ── SQL 语句解析 ─────────────────────────────────────────────

// stripLeadingComments 去掉语句前导注释（-- / # / /* */），用于关键字识别
func stripLeadingComments(s string) string {
	for {
		s = strings.TrimLeft(s, " \t\r\n")
		switch {
		case strings.HasPrefix(s, "--"):
			if i := strings.IndexByte(s, '\n'); i >= 0 {
				s = s[i+1:]
				continue
			}
			return ""
		case strings.HasPrefix(s, "#"):
			if i := strings.IndexByte(s, '\n'); i >= 0 {
				s = s[i+1:]
				continue
			}
			return ""
		case strings.HasPrefix(s, "/*"):
			if i := strings.Index(s, "*/"); i >= 0 {
				s = s[i+2:]
				continue
			}
			return ""
		default:
			return s
		}
	}
}

// firstKeyword 提取语句首个关键字（大写）；括号开头按 SELECT 处理
func firstKeyword(sqlText string) string {
	s := stripLeadingComments(sqlText)
	if strings.HasPrefix(s, "(") {
		return "SELECT"
	}
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return ""
	}
	return strings.ToUpper(fields[0])
}

// isReadOnlyStatement 判定是否只读语句
func isReadOnlyStatement(sqlText string) bool {
	keyword := firstKeyword(sqlText)
	if _, ok := readOnlyKeywords[keyword]; !ok {
		return false
	}
	// WITH/EXPLAIN 可包裹写语句，需确认语句体内不含写操作关键字
	if _, ok := forwardKeywords[keyword]; ok {
		return !sqlaudit.ContainsWriteKeyword(sqlText)
	}
	return true
}

// hasMultipleStatements 检测是否包含多条语句（忽略引号与注释内的分号），控制台禁止多语句
func hasMultipleStatements(sqlText string) bool {
	count := 0
	var quote byte // 当前所在引号：' " ` ；0 表示不在引号内
	for i := 0; i < len(sqlText); i++ {
		ch := sqlText[i]
		if quote != 0 {
			if ch == '\\' && quote != '`' { // 反斜杠转义（反引号内不生效）
				i++
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '\'', '"', '`':
			quote = ch
		case '-':
			if i+1 < len(sqlText) && sqlText[i+1] == '-' { // 行注释
				if j := strings.IndexByte(sqlText[i:], '\n'); j >= 0 {
					i += j
				} else {
					return count > 1
				}
			}
		case '#':
			if j := strings.IndexByte(sqlText[i:], '\n'); j >= 0 {
				i += j
			} else {
				return count > 1
			}
		case '/':
			if i+1 < len(sqlText) && sqlText[i+1] == '*' { // 块注释
				if j := strings.Index(sqlText[i:], "*/"); j >= 0 {
					i += j + 1
				} else {
					return count > 1
				}
			}
		case ';':
			if strings.TrimSpace(sqlText[:i]) != "" || count > 0 {
				count++
			}
			if count > 1 {
				return true
			}
		}
	}
	return false
}

// sqlStatement 拆分出的单条语句及在原始文本中的起始行（1-based）
type sqlStatement struct {
	Text      string
	StartLine int
}

// splitStatements 记录语句起始行，超过上限后提前停止。
func splitStatements(sqlText string, maxStatements int) []sqlStatement {
	var (
		stmts          []sqlStatement
		startIdx       = -1
		startLine      = 1
		line           = 1
		quote          byte // 当前所在引号：' " ` ；0 表示不在引号内
		inLineComment  bool
		inBlockComment bool
	)
	markStart := func(i int) {
		if startIdx < 0 {
			startIdx = i
			startLine = line
		}
	}
	closeStmt := func(endIdx int) {
		if startIdx < 0 {
			return
		}
		if text := strings.TrimSpace(sqlText[startIdx:endIdx]); text != "" {
			stmts = append(stmts, sqlStatement{Text: text, StartLine: startLine})
		}
		startIdx = -1
	}
	for i := 0; i < len(sqlText); i++ {
		ch := sqlText[i]
		if inLineComment {
			if ch == '\n' {
				line++
				inLineComment = false
			}
			continue
		}
		if inBlockComment {
			if ch == '\n' {
				line++
			} else if ch == '*' && i+1 < len(sqlText) && sqlText[i+1] == '/' {
				inBlockComment = false
				i++
			}
			continue
		}
		if quote != 0 {
			if ch == '\\' && quote != '`' && i+1 < len(sqlText) { // 反斜杠转义（反引号内不生效）
				if sqlText[i+1] == '\n' {
					line++
				}
				i++
				continue
			}
			if ch == '\n' {
				line++
			} else if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '\n':
			line++
		case '\'', '"', '`':
			markStart(i)
			quote = ch
		case '-':
			markStart(i)
			if i+1 < len(sqlText) && sqlText[i+1] == '-' { // 行注释
				inLineComment = true
				i++
			}
		case '#':
			markStart(i)
			inLineComment = true
		case '/':
			markStart(i)
			if i+1 < len(sqlText) && sqlText[i+1] == '*' { // 块注释
				inBlockComment = true
				i++
			}
		case ';':
			closeStmt(i)
			if len(stmts) > maxStatements {
				return stmts
			}
		case ' ', '\t', '\r':
			// 空白不启动新语句
		default:
			markStart(i)
		}
	}
	closeStmt(len(sqlText))
	return stmts
}

// ── SQL 控制台 ───────────────────────────────────────────────

// ExecuteSQL 执行单条 SQL：只读语句放行，写/DDL 语句仅管理员可执行。
// 结果按 limit 截断，单元格超长截断保护。
func (c *controller) ExecuteSQL(ctx context.Context, datasourceId int64, req *types.MySQLQueryRequest) (*types.MySQLQueryResult, error) {
	if req == nil || strings.TrimSpace(req.SQL) == "" {
		return nil, apierrors.NewError(fmt.Errorf("sql is required"), http.StatusBadRequest)
	}
	if len(req.SQL) > maxSQLBytes {
		return nil, apierrors.NewError(fmt.Errorf("sql length exceeds limit %d bytes", maxSQLBytes), http.StatusBadRequest)
	}
	if hasMultipleStatements(req.SQL) {
		return nil, apierrors.NewError(fmt.Errorf("only a single statement is allowed per execution"), http.StatusBadRequest)
	}
	if req.Database != "" {
		if err := checkIdentifier("database", req.Database); err != nil {
			return nil, err
		}
	}

	readOnly := isReadOnlyStatement(req.SQL)
	if !readOnly {
		// 写/DDL/管理语句：收敛到管理员
		if err := requireMySQLAdmin(ctx); err != nil {
			return nil, err
		}
	}
	httputils.ApplySQLAudit(ctx, readOnly, req.Database, req.SQL)

	dbConn, _, err := c.connFor(ctx, datasourceId)
	if err != nil {
		return nil, err
	}

	ctx, cancel := queryContext(ctx)
	defer cancel()

	conn, err := dbConn.Conn(ctx)
	if err != nil {
		return nil, wrapMySQLErr(err)
	}
	defer conn.Close()

	// 会话级切库：只影响当前连接，不污染连接池其他连接
	if req.Database != "" {
		if _, err := conn.ExecContext(ctx, "USE "+quoteIdent(req.Database)); err != nil {
			return nil, wrapMySQLErr(err)
		}
	}

	return runStatementOnConn(ctx, conn, req.SQL, req.Limit, readOnly)
}

// ExecuteBatchSQL 批量执行：服务端拆分语句并在同一连接上逐条执行（保持会话状态，
// 如 USE/临时表/变量），遇错即停；失败项携带语句序号与起始行号，供前端定位
func (c *controller) ExecuteBatchSQL(ctx context.Context, datasourceId int64, req *types.MySQLExecuteBatchRequest) (*types.MySQLExecuteBatchResult, error) {
	return c.executeStatementsBatch(ctx, datasourceId, req, maxSQLBytes, maxBatchStatements, mysqlQueryTimeout, false)
}

// ImportSQL 在同一连接上逐条执行，遇错即停。
func (c *controller) ImportSQL(ctx context.Context, datasourceId int64, req *types.MySQLExecuteBatchRequest) (*types.MySQLExecuteBatchResult, error) {
	return c.executeStatementsBatch(ctx, datasourceId, req, types.MySQLImportMaxBytes, maxImportStatements, mysqlImportTimeout, true)
}

func (c *controller) executeStatementsBatch(ctx context.Context, datasourceId int64, req *types.MySQLExecuteBatchRequest, maxBytes, maxStmts int, timeout time.Duration, importing bool) (*types.MySQLExecuteBatchResult, error) {
	if req == nil || strings.TrimSpace(req.SQL) == "" {
		return nil, apierrors.NewError(fmt.Errorf("sql is required"), http.StatusBadRequest)
	}
	if len(req.SQL) > maxBytes {
		code := http.StatusBadRequest
		if importing {
			code = http.StatusRequestEntityTooLarge
		}
		return nil, apierrors.NewError(fmt.Errorf("sql length exceeds limit %d bytes", maxBytes), code)
	}
	sqlText := req.SQL
	if importing {
		sqlText = strings.TrimPrefix(sqlText, "\ufeff")
	}
	statements := splitStatements(sqlText, maxStmts)
	if len(statements) == 0 {
		return nil, apierrors.NewError(fmt.Errorf("no executable statement found"), http.StatusBadRequest)
	}
	if len(statements) > maxStmts {
		return nil, apierrors.NewError(fmt.Errorf("too many statements: limit %d", maxStmts), http.StatusBadRequest)
	}
	if req.Database != "" {
		if err := checkIdentifier("database", req.Database); err != nil {
			return nil, err
		}
	}

	// 写/DDL/管理语句门禁：任一条非只读即要求管理员，与单条执行一致
	mutating := make([]string, 0, len(statements))
	for _, st := range statements {
		if !isReadOnlyStatement(st.Text) {
			mutating = append(mutating, st.Text)
		}
	}
	if len(mutating) > 0 {
		if err := requireMySQLAdmin(ctx); err != nil {
			return nil, err
		}
	}
	httputils.ApplySQLAudit(ctx, len(mutating) == 0, req.Database, mutating...)

	dbConn, _, err := c.connFor(ctx, datasourceId)
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	conn, err := dbConn.Conn(ctx)
	if err != nil {
		return nil, wrapMySQLErr(err)
	}
	defer conn.Close()

	// 会话级切库：整批语句共享同一连接，只需执行一次
	if req.Database != "" {
		if _, err := conn.ExecContext(ctx, "USE "+quoteIdent(req.Database)); err != nil {
			return nil, wrapMySQLErr(err)
		}
	}

	limit := req.Limit
	if importing {
		limit = 1
	}
	itemCap := len(statements)
	if importing && itemCap > maxImportResultItems*2 {
		itemCap = maxImportResultItems * 2
	}
	batch := &types.MySQLExecuteBatchResult{
		Items: make([]types.MySQLExecuteBatchItem, 0, itemCap),
		Total: len(statements),
	}
	executed := 0
	for i, st := range statements {
		executed = i + 1
		item := types.MySQLExecuteBatchItem{Index: i + 1, StartLine: st.StartLine}
		result, err := runStatementOnConn(ctx, conn, st.Text, limit, isReadOnlyStatement(st.Text))
		if err != nil {
			item.Error = err.Error()
			batch.Items = append(batch.Items, item)
			batch.StoppedAt = item.Index
			break
		}
		if importing && result != nil {
			result.Columns = nil
			result.Rows = nil
			result.Truncated = false
		}
		item.Ok = true
		item.Result = result
		batch.Items = append(batch.Items, item)
		// 大规模导入时仅滚动保留最近 maxImportResultItems 条，避免响应 JSON 体积失控
		if importing && len(batch.Items) >= maxImportResultItems*2 {
			copy(batch.Items, batch.Items[len(batch.Items)-maxImportResultItems:])
			batch.Items = batch.Items[:maxImportResultItems]
		}
	}
	batch.Executed = executed
	if importing && len(batch.Items) > maxImportResultItems {
		copy(batch.Items, batch.Items[len(batch.Items)-maxImportResultItems:])
		batch.Items = batch.Items[:maxImportResultItems]
	}
	if importing && executed > len(batch.Items) {
		batch.ItemsOmitted = executed - len(batch.Items)
	}
	return batch, nil
}

// runStatementOnConn 在给定连接上执行单条语句（limit 归一化 + 结果填充），
// ExecuteSQL 与 ExecuteBatchSQL 共用
func runStatementOnConn(ctx context.Context, conn *sql.Conn, sqlText string, limit int64, readOnly bool) (*types.MySQLQueryResult, error) {
	if limit <= 0 {
		limit = defaultQueryLimit
	}
	if limit > maxQueryLimit {
		limit = maxQueryLimit
	}

	result := &types.MySQLQueryResult{Statement: strings.ToLower(firstKeyword(sqlText))}
	start := time.Now()

	if readOnly {
		rows, err := conn.QueryContext(ctx, sqlText)
		if err != nil {
			return nil, wrapMySQLErr(err)
		}
		defer rows.Close()
		if err := fillQueryResult(rows, limit, result); err != nil {
			return nil, wrapMySQLErr(err)
		}
	} else {
		res, err := conn.ExecContext(ctx, sqlText)
		if err != nil {
			return nil, wrapMySQLErr(err)
		}
		if affected, err := res.RowsAffected(); err == nil {
			result.Affected = affected
		}
	}
	result.Duration = time.Since(start).Milliseconds()
	return result, nil
}

// fillQueryResult 通用结果集扫描：行数上限截断 + 单元格长度截断
func fillQueryResult(rows *sql.Rows, limit int64, result *types.MySQLQueryResult) error {
	columns, err := rows.Columns()
	if err != nil {
		return err
	}
	result.Columns = columns

	fetched := int64(0)
	for rows.Next() {
		if fetched >= limit+1 {
			break
		}
		values := make([]interface{}, len(columns))
		ptrs := make([]interface{}, len(columns))
		for i := range values {
			ptrs[i] = &values[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return err
		}
		fetched++
		if fetched > limit { // 多取的一行仅用于判断截断
			break
		}
		row := make([]interface{}, len(columns))
		for i, v := range values {
			row[i] = convertCellValue(v)
		}
		result.Rows = append(result.Rows, row)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	result.Truncated = fetched > limit
	return nil
}

// convertCellValue 驱动返回值转 JSON 友好类型：二进制按 hex，超长文本截断
func convertCellValue(v interface{}) interface{} {
	switch t := v.(type) {
	case nil:
		return nil
	case []byte:
		if utf8.Valid(t) {
			return truncateRunes(string(t))
		}
		return "0x" + hex.EncodeToString(t)
	case time.Time:
		return t.Format("2006-01-02 15:04:05")
	case bool:
		if t {
			return "1"
		}
		return "0"
	default:
		return t
	}
}

func truncateRunes(s string) string {
	if runes := []rune(s); len(runes) > maxCellValueRunes {
		return string(runes[:maxCellValueRunes]) + "...[truncated]"
	}
	return s
}

// ── 用户权限管理 ─────────────────────────────────────────────

// checkUserHost 校验用户名与 host 合法性
func checkUserHost(user, host string) error {
	if !mysqlUserPattern.MatchString(user) {
		return apierrors.NewError(fmt.Errorf("invalid mysql user name: %q", user), http.StatusBadRequest)
	}
	if host == "" {
		host = "%"
	}
	if !mysqlHostPattern.MatchString(host) {
		return apierrors.NewError(fmt.Errorf("invalid mysql user host: %q", host), http.StatusBadRequest)
	}
	return nil
}

// quoteUser 用单引号包裹账号片段并转义
func quoteUser(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
}

// ListUsers 实例用户列表（mysql.user），不含密码散列
func (c *controller) ListUsers(ctx context.Context, datasourceId int64) ([]types.MySQLUser, error) {
	dbConn, _, err := c.connFor(ctx, datasourceId)
	if err != nil {
		return nil, err
	}

	ctx, cancel := opContext(ctx)
	defer cancel()

	rows, err := dbConn.QueryContext(ctx, "SELECT user, host, account_locked, password_expired FROM mysql.user ORDER BY user, host")
	if err != nil {
		return nil, wrapMySQLErr(err)
	}
	defer rows.Close()

	users := make([]types.MySQLUser, 0)
	for rows.Next() {
		var item types.MySQLUser
		var locked, expired string
		if err := rows.Scan(&item.User, &item.Host, &locked, &expired); err != nil {
			return nil, wrapMySQLErr(err)
		}
		item.AccountLocked = locked == "Y"
		item.PasswordExpired = expired == "Y"
		users = append(users, item)
	}
	return users, wrapRowsErr(rows.Err())
}

// parseGrantSpec 解析授权模板 "SELECT,INSERT ON db.*" 为权限列表与授权对象
func parseGrantSpec(spec string) (privileges, object string, err error) {
	idx := strings.Index(strings.ToUpper(spec), " ON ")
	if idx < 0 {
		return "", "", fmt.Errorf("grant spec must be like \"SELECT,INSERT ON db.*\"")
	}
	return strings.TrimSpace(spec[:idx]), strings.TrimSpace(spec[idx+4:]), nil
}

// validateGrantParts 校验权限列表与授权对象（*.* / db.* / db.table），
// 全部走白名单与标识符校验，拼接时不引入任何用户原文
func validateGrantParts(privileges, object string) (string, string, error) {
	privParts := strings.Split(privileges, ",")
	normalized := make([]string, 0, len(privParts))
	for _, p := range privParts {
		key := strings.ToUpper(strings.TrimSpace(p))
		if _, ok := allowedPrivileges[key]; !ok {
			return "", "", fmt.Errorf("privilege not allowed: %s", p)
		}
		normalized = append(normalized, key)
	}

	objParts := strings.Split(object, ".")
	if len(objParts) != 2 {
		return "", "", fmt.Errorf("grant object must be *.* or db.* or db.table")
	}
	quotedParts := make([]string, 0, 2)
	for _, part := range objParts {
		part = strings.TrimSpace(part)
		if part == "*" {
			quotedParts = append(quotedParts, "*")
			continue
		}
		// 允许已带反引号的写法：剥掉后校验再重新包裹
		part = strings.Trim(part, "`")
		if err := checkIdentifier("grant object", part); err != nil {
			return "", "", fmt.Errorf("invalid grant object part: %s", part)
		}
		quotedParts = append(quotedParts, quoteIdent(part))
	}
	return strings.Join(normalized, ", "), strings.Join(quotedParts, "."), nil
}

// CreateUser 创建用户（可选附带授权）；仅管理员可调用
func (c *controller) CreateUser(ctx context.Context, datasourceId int64, req *types.MySQLCreateUserRequest) error {
	if err := requireMySQLAdmin(ctx); err != nil {
		return err
	}
	if req == nil {
		return apierrors.NewError(fmt.Errorf("request is required"), http.StatusBadRequest)
	}
	if req.Host == "" {
		req.Host = "%"
	}
	if err := checkUserHost(req.User, req.Host); err != nil {
		return err
	}
	if len(req.Password) > 128 {
		return apierrors.NewError(fmt.Errorf("password length exceeds limit 128"), http.StatusBadRequest)
	}

	dbConn, _, err := c.connFor(ctx, datasourceId)
	if err != nil {
		return err
	}

	ctx, cancel := opContext(ctx)
	defer cancel()

	stmt := fmt.Sprintf("CREATE USER %s@%s IDENTIFIED BY %s",
		quoteUser(req.User), quoteUser(req.Host), quoteUser(req.Password))
	if _, err := dbConn.ExecContext(ctx, stmt); err != nil {
		return wrapMySQLErr(err)
	}

	if strings.TrimSpace(req.Grant) != "" {
		privileges, object, perr := parseGrantSpec(req.Grant)
		if perr != nil {
			return apierrors.NewError(perr, http.StatusBadRequest)
		}
		normPriv, normObj, verr := validateGrantParts(privileges, object)
		if verr != nil {
			return apierrors.NewError(verr, http.StatusBadRequest)
		}
		grant := fmt.Sprintf("GRANT %s ON %s TO %s@%s",
			normPriv, normObj, quoteUser(req.User), quoteUser(req.Host))
		if _, err := dbConn.ExecContext(ctx, grant); err != nil {
			return wrapMySQLErr(err)
		}
	}
	return nil
}

// DeleteUser 删除用户；仅管理员可调用
func (c *controller) DeleteUser(ctx context.Context, datasourceId int64, user, host string) error {
	if err := requireMySQLAdmin(ctx); err != nil {
		return err
	}
	if host == "" {
		host = "%"
	}
	if err := checkUserHost(user, host); err != nil {
		return err
	}
	dbConn, _, err := c.connFor(ctx, datasourceId)
	if err != nil {
		return err
	}

	ctx, cancel := opContext(ctx)
	defer cancel()

	stmt := fmt.Sprintf("DROP USER %s@%s", quoteUser(user), quoteUser(host))
	if _, err := dbConn.ExecContext(ctx, stmt); err != nil {
		return wrapMySQLErr(err)
	}
	return nil
}

// GrantUser 用户授权；仅管理员可调用
func (c *controller) GrantUser(ctx context.Context, datasourceId int64, req *types.MySQLGrantRequest) error {
	if err := requireMySQLAdmin(ctx); err != nil {
		return err
	}
	if req == nil {
		return apierrors.NewError(fmt.Errorf("request is required"), http.StatusBadRequest)
	}
	if req.Host == "" {
		req.Host = "%"
	}
	if err := checkUserHost(req.User, req.Host); err != nil {
		return err
	}
	normPriv, normObj, err := validateGrantParts(req.Privileges, req.Object)
	if err != nil {
		return apierrors.NewError(err, http.StatusBadRequest)
	}
	dbConn, _, err := c.connFor(ctx, datasourceId)
	if err != nil {
		return err
	}

	ctx, cancel := opContext(ctx)
	defer cancel()

	stmt := fmt.Sprintf("GRANT %s ON %s TO %s@%s",
		normPriv, normObj, quoteUser(req.User), quoteUser(req.Host))
	if _, err := dbConn.ExecContext(ctx, stmt); err != nil {
		return wrapMySQLErr(err)
	}
	return nil
}

// ── 会话管理 ─────────────────────────────────────────────────

// ListSessions SHOW FULL PROCESSLIST，Info 字段截断保护
func (c *controller) ListSessions(ctx context.Context, datasourceId int64) ([]types.MySQLSession, error) {
	dbConn, _, err := c.connFor(ctx, datasourceId)
	if err != nil {
		return nil, err
	}

	ctx, cancel := opContext(ctx)
	defer cancel()

	rows, err := dbConn.QueryContext(ctx, "SHOW FULL PROCESSLIST")
	if err != nil {
		return nil, wrapMySQLErr(err)
	}
	defer rows.Close()

	sessions := make([]types.MySQLSession, 0)
	for rows.Next() {
		var item types.MySQLSession
		var db, info sql.NullString
		if err := rows.Scan(&item.Id, &item.User, &item.Host, &db,
			&item.Command, &item.Time, &item.State, &info); err != nil {
			return nil, wrapMySQLErr(err)
		}
		item.DB = db.String
		item.Info = truncateRunes(info.String)
		if int64(len(sessions)) >= maxSessionListSize {
			break
		}
		sessions = append(sessions, item)
	}
	return sessions, wrapRowsErr(rows.Err())
}

// KillSession 终止指定会话；仅管理员可调用
func (c *controller) KillSession(ctx context.Context, datasourceId int64, id int64) error {
	if err := requireMySQLAdmin(ctx); err != nil {
		return err
	}
	if id <= 0 {
		return apierrors.NewError(fmt.Errorf("invalid session id"), http.StatusBadRequest)
	}
	dbConn, _, err := c.connFor(ctx, datasourceId)
	if err != nil {
		return err
	}

	ctx, cancel := opContext(ctx)
	defer cancel()

	// KILL 不支持占位符，id 已校验为正整数，拼接安全
	if _, err := dbConn.ExecContext(ctx, fmt.Sprintf("KILL %d", id)); err != nil {
		return wrapMySQLErr(err)
	}
	return nil
}

// ── 慢查询 ───────────────────────────────────────────────────

// ListSlowQueries 分页读取 mysql.slow_log（需 slow_query_log=ON 且 log_output 含 TABLE）；
// 未开启表输出时返回空列表并附带慢日志状态，由前端提示原因与开启方式
func (c *controller) ListSlowQueries(ctx context.Context, datasourceId int64, opts types.MySQLSlowQueryOptions) (*types.MySQLSlowQueryList, error) {
	page, pageSize := opts.Page, opts.PageSize
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = defaultSlowPageSize
	}
	if pageSize > maxSlowPageSize {
		pageSize = maxSlowPageSize
	}
	offset := (page - 1) * pageSize
	dbConn, _, err := c.connFor(ctx, datasourceId)
	if err != nil {
		return nil, err
	}

	ctx, cancel := opContext(ctx)
	defer cancel()

	vars, err := scanVars(ctx, dbConn, "slow_query_log", "log_output", "slow_query_log_file", "log_queries_not_using_indexes")
	if err != nil {
		return nil, wrapMySQLErr(err)
	}
	result := &types.MySQLSlowQueryList{
		SlowQueryLog:              vars["slow_query_log"],
		LogOutput:                 vars["log_output"],
		SlowQueryLogFile:          vars["slow_query_log_file"],
		LogQueriesNotUsingIndexes: vars["log_queries_not_using_indexes"],
		Items:                     make([]types.MySQLSlowQuery, 0),
	}
	if !strings.EqualFold(result.SlowQueryLog, "ON") ||
		!strings.Contains(strings.ToUpper(result.LogOutput), "TABLE") {
		return result, nil
	}

	where, order, args := slowQueryCriteria(opts)
	if err := dbConn.QueryRowContext(ctx, "SELECT COUNT(*) FROM mysql.slow_log"+where, args...).Scan(&result.Total); err != nil {
		return nil, wrapMySQLErr(err)
	}
	if result.Total == 0 {
		return result, nil
	}

	rows, err := dbConn.QueryContext(ctx,
		"SELECT start_time, query_time, lock_time, rows_sent, rows_examined, user_host, db, sql_text "+
			"FROM mysql.slow_log"+where+" ORDER BY "+order+" LIMIT ? OFFSET ?", append(args, pageSize, offset)...)
	if err != nil {
		return nil, wrapMySQLErr(err)
	}
	defer rows.Close()

	for rows.Next() {
		var item types.MySQLSlowQuery
		var startTime time.Time
		var queryTime, lockTime, userHost []byte
		var sqlText []byte
		var dbName sql.NullString
		if err := rows.Scan(&startTime, &queryTime, &lockTime,
			&item.RowsSent, &item.RowsExamined, &userHost, &dbName, &sqlText); err != nil {
			return nil, wrapMySQLErr(err)
		}
		item.StartTime = startTime.Format("2006-01-02 15:04:05")
		item.QueryTime = string(queryTime)
		item.LockTime = string(lockTime)
		item.User, item.Host = parseUserHost(string(userHost))
		item.DB = dbName.String
		item.SQLText = truncateRunes(string(sqlText))
		result.Items = append(result.Items, item)
	}
	return result, wrapRowsErr(rows.Err())
}

func slowQueryCriteria(opts types.MySQLSlowQueryOptions) (where, order string, args []any) {
	conditions := make([]string, 0, 3)
	if opts.Database != "" {
		conditions = append(conditions, "BINARY db = ?")
		args = append(args, opts.Database)
	}
	if opts.MinSeconds > 0 {
		conditions = append(conditions, "query_time >= SEC_TO_TIME(?)")
		args = append(args, opts.MinSeconds)
	}
	if keyword := strings.TrimSpace(opts.Keyword); keyword != "" {
		conditions = append(conditions, "LOCATE(LOWER(?), LOWER(CONCAT_WS(' ', db, CAST(user_host AS CHAR), CAST(sql_text AS CHAR)))) > 0")
		args = append(args, keyword)
	}
	if len(conditions) > 0 {
		where = " WHERE " + strings.Join(conditions, " AND ")
	}
	dir := " DESC"
	if strings.EqualFold(opts.OrderDir, "asc") {
		dir = " ASC"
	}
	order = "start_time DESC"
	switch opts.OrderBy {
	case "queryTime":
		order = "query_time" + dir + ", " + order
	case "lockTime":
		order = "lock_time" + dir + ", " + order
	case "rows":
		order = "rows_examined" + dir + ", rows_sent" + dir + ", " + order
	}
	return
}

// parseUserHost 解析 mysql.slow_log.user_host 格式：root[root] @ localhost []
func parseUserHost(raw string) (user, host string) {
	if i := strings.Index(raw, "["); i > 0 {
		user = strings.TrimSpace(raw[:i])
	}
	if i := strings.Index(raw, "] @ "); i >= 0 {
		rest := raw[i+4:]
		if j := strings.Index(rest, " ["); j >= 0 {
			host = strings.TrimSpace(rest[:j])
		} else {
			host = strings.TrimSpace(rest)
		}
	}
	return user, host
}

// ── 备份 ─────────────────────────────────────────────────────

// Backup 生成库/表的 SQL 文本备份（SHOW CREATE TABLE + INSERT），仅管理员可调用。
// 行数与总体积均有上限，超限标记 Truncated。
func (c *controller) Backup(ctx context.Context, datasourceId int64, req *types.MySQLBackupRequest) (*types.MySQLBackupResult, error) {
	var content strings.Builder
	summary, err := c.WriteBackup(ctx, datasourceId, req, &content)
	if err != nil {
		return nil, err
	}
	return &types.MySQLBackupResult{
		Database: req.Database, GeneratedAt: summary.GeneratedAt, TableNum: summary.TableNum,
		Truncated: summary.Truncated, SizeBytes: summary.SizeBytes, Content: content.String(),
	}, nil
}

func (c *controller) WriteBackup(ctx context.Context, datasourceId int64, req *types.MySQLBackupRequest, dst io.Writer) (*types.SQLBackupSummary, error) {
	if err := requireMySQLAdmin(ctx); err != nil {
		return nil, err
	}
	if req == nil || strings.TrimSpace(req.Database) == "" {
		return nil, apierrors.NewError(fmt.Errorf("database is required"), http.StatusBadRequest)
	}
	if err := checkIdentifier("database", req.Database); err != nil {
		return nil, err
	}
	maxRows := req.MaxRows
	if maxRows <= 0 {
		maxRows = defaultBackupRows
	}
	if maxRows > maxBackupRows {
		maxRows = maxBackupRows
	}

	dbConn, _, err := c.connFor(ctx, datasourceId)
	if err != nil {
		return nil, err
	}

	// 备份可能涉及大量读取，使用独立的长超时上下文
	ctx, cancel := context.WithTimeout(ctx, sqlbackup.Timeout)
	defer cancel()

	// 解析目标表：未指定时取整库全部表
	tables := req.Tables
	if len(tables) == 0 {
		rows, err := dbConn.QueryContext(ctx,
			"SELECT TABLE_NAME FROM information_schema.TABLES WHERE TABLE_SCHEMA = ? AND TABLE_TYPE = 'BASE TABLE' ORDER BY TABLE_NAME",
			req.Database)
		if err != nil {
			return nil, wrapMySQLErr(err)
		}
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				rows.Close()
				return nil, wrapMySQLErr(err)
			}
			tables = append(tables, name)
			if len(tables) > sqlbackup.MaxTables {
				break
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, wrapMySQLErr(err)
		}
		rows.Close()
	}
	if len(tables) == 0 {
		return nil, apierrors.NewError(fmt.Errorf("no tables to backup in database %s", req.Database), http.StatusNotFound)
	}
	if len(tables) > sqlbackup.MaxTables {
		return nil, apierrors.NewError(fmt.Errorf("backup tables exceed limit %d", sqlbackup.MaxTables), http.StatusBadRequest)
	}
	for _, t := range tables {
		if err := checkIdentifier("table", t); err != nil {
			return nil, err
		}
	}

	result := &types.SQLBackupSummary{
		GeneratedAt: time.Now().Format("2006-01-02 15:04:05"),
	}
	out := sqlbackup.NewWriter(dst)
	if _, err := out.Statement(fmt.Sprintf("-- Pixiu MySQL Backup\n-- Database: %s\n-- Generated At: %s\n-- Requested tables: %d\n\n"+
		"SET NAMES utf8mb4;\nSET FOREIGN_KEY_CHECKS = 0;\n\n", req.Database, result.GeneratedAt, len(tables))); err != nil {
		return nil, err
	}
	sizeLimited := false
	var ddlDuration, rowDuration time.Duration
	defer func() {
		klog.V(3).InfoS("MySQL SQL backup stages", "ddl", ddlDuration, "dataAndWrite", rowDuration,
			"tables", result.TableNum, "withData", req.WithData)
	}()
	for _, table := range tables {
		fullName := quoteIdent(req.Database) + "." + quoteIdent(table)

		var tableName, ddl string
		started := time.Now()
		err := dbConn.QueryRowContext(ctx, "SHOW CREATE TABLE "+fullName).Scan(&tableName, &ddl)
		ddlDuration += time.Since(started)
		if err != nil {
			return nil, wrapMySQLErr(err)
		}
		ok, err := out.Statement(fmt.Sprintf("-- Table: %s\nDROP TABLE IF EXISTS %s;\n%s;\n\n",
			table, quoteIdent(table), ddl))
		if err != nil {
			return nil, err
		}
		if !ok {
			sizeLimited = true
			break
		}
		result.TableNum++

		if req.WithData {
			started := time.Now()
			truncated, full, err := backupTableData(ctx, dbConn, fullName, quoteIdent(table), maxRows, out)
			rowDuration += time.Since(started)
			if err != nil {
				return nil, err
			}
			result.Truncated = result.Truncated || truncated
			if full {
				sizeLimited = true
				break
			}
			if truncated {
				ok, err := out.Statement("-- Table data truncated: row limit reached.\n\n")
				if err != nil {
					return nil, err
				}
				if !ok {
					sizeLimited = true
					break
				}
			}
		}
	}
	if err := out.Finish(result, "\nSET FOREIGN_KEY_CHECKS = 1;\n", sizeLimited); err != nil {
		return nil, err
	}
	return result, nil
}

func backupTableData(ctx context.Context, dbConn *sql.DB, fullName, quotedTable string, maxRows int64, out *sqlbackup.Writer) (rowLimited, sizeLimited bool, err error) {
	rows, err := dbConn.QueryContext(ctx, fmt.Sprintf("SELECT * FROM %s LIMIT %d", fullName, maxRows+1))
	if err != nil {
		return false, false, wrapMySQLErr(err)
	}
	defer rows.Close()

	cols, err := rows.Columns()
	if err != nil {
		return false, false, wrapMySQLErr(err)
	}

	batch := sqlbackup.NewInserts(out, "INSERT INTO "+quotedTable+" VALUES\n")
	values, ptrs := make([]interface{}, len(cols)), make([]interface{}, len(cols))
	for i := range ptrs {
		ptrs[i] = &values[i]
	}
	rowCount := int64(0)
	tuple := make([]byte, 0, 1024)
	for rows.Next() {
		if rowCount >= maxRows {
			rowLimited = true
			break
		}
		if err := rows.Scan(ptrs...); err != nil {
			return false, false, wrapMySQLErr(err)
		}
		rowCount++
		tuple = tuple[:0]
		tuple = append(tuple, '(')
		for i, v := range values {
			if i > 0 {
				tuple = append(tuple, ',', ' ')
			}
			tuple = appendSQLLiteral(tuple, v)
		}
		tuple = append(tuple, ')')
		if ok, err := batch.RowBytes(tuple); !ok || err != nil {
			return false, !ok, err
		}
	}
	if err := rows.Err(); err != nil {
		return false, false, wrapMySQLErr(err)
	}
	ok, err := batch.Flush()
	return rowLimited, !ok, err
}

func appendSQLLiteral(dst []byte, v interface{}) []byte {
	switch t := v.(type) {
	case nil:
		return append(dst, "NULL"...)
	case []byte:
		if utf8.Valid(t) {
			return appendSQLString(dst, t)
		}
		dst = append(dst, '0', 'x')
		return hex.AppendEncode(dst, t)
	case time.Time:
		dst = append(dst, '\'')
		dst = t.AppendFormat(dst, "2006-01-02 15:04:05")
		return append(dst, '\'')
	case bool:
		if t {
			return append(dst, '1')
		}
		return append(dst, '0')
	case int64:
		return strconv.AppendInt(dst, t, 10)
	case uint64:
		return strconv.AppendUint(dst, t, 10)
	case int:
		return strconv.AppendInt(dst, int64(t), 10)
	case uint:
		return strconv.AppendUint(dst, uint64(t), 10)
	case float32, float64:
		return fmt.Append(dst, t)
	default:
		return appendSQLString(dst, []byte(fmt.Sprint(t)))
	}
}

func appendSQLString(dst, s []byte) []byte {
	dst = append(dst, '\'')
	if bytes.IndexByte(s, '\\') >= 0 || bytes.IndexByte(s, '\'') >= 0 {
		for _, c := range s {
			if c == '\\' || c == '\'' {
				dst = append(dst, '\\')
			}
			dst = append(dst, c)
		}
		return append(dst, '\'')
	}
	dst = append(dst, s...)
	return append(dst, '\'')
}

// 仅管理员可调用
func (c *controller) ExportTableStreaming(ginCtx *gin.Context, datasourceId int64, req *types.MySQLTableExportRequest) error {
	// 参数校验
	if req == nil || strings.TrimSpace(req.Database) == "" {
		return apierrors.NewError(fmt.Errorf("database is required"), http.StatusBadRequest)
	}
	if req.Table == "" {
		return apierrors.NewError(fmt.Errorf("table is required"), http.StatusBadRequest)
	}
	if err := checkIdentifier("database", req.Database); err != nil {
		return err
	}
	if err := checkIdentifier("table", req.Table); err != nil {
		return err
	}

	// 获取用户信息从 Gin Context（认证中间件已设置）
	user, err := httputils.GetUserFromContext(ginCtx)
	if err != nil {
		return err
	}

	// 权限检查：仅管理员可执行导出
	if user.Role != model.RoleRoot && user.Role != model.RoleAdmin {
		return apierrors.ErrForbidden
	}

	// 获取数据库连接池
	dbConn, _, err := c.connFor(ginCtx, datasourceId)
	if err != nil {
		return err
	}

	queryCtx, cancel := queryContext(ginCtx)
	defer cancel()

	// 归一化导出行数上限：未指定或超限时使用上限值
	limit := req.Limit
	if limit <= 0 || limit > maxExportRows {
		limit = maxExportRows
	}

	// 设置 CSV 响应头
	fileName := fmt.Sprintf("%s_%d.csv", req.Table, time.Now().Unix())
	ginCtx.Header("Content-Type", "text/csv; charset=utf-8")
	ginCtx.Header("Content-Disposition", fmt.Sprintf("attachment; filename=%s", fileName))

	// 获取列信息
	colRows, err := dbConn.QueryContext(queryCtx,
		"SELECT COLUMN_NAME FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ? ORDER BY ORDINAL_POSITION",
		req.Database, req.Table)
	if err != nil {
		return wrapMySQLErr(err)
	}
	defer colRows.Close()

	columns := make([]string, 0)
	for colRows.Next() {
		var colName string
		if err := colRows.Scan(&colName); err != nil {
			return wrapMySQLErr(err)
		}
		columns = append(columns, colName)
	}
	if err := colRows.Err(); err != nil {
		return wrapMySQLErr(err)
	}

	// 写入 CSV 表头
	writer := ginCtx.Writer
	buf := make([]byte, 0, 4096)

	for i, col := range columns {
		if i > 0 {
			buf = append(buf, ',')
		}
		buf = append(buf, escapeCSVField(col)...)
	}
	buf = append(buf, '\r', '\n')
	_, _ = writer.Write(buf)
	buf = buf[:0]

	// 构建查询并执行
	fullName := quoteIdent(req.Database) + "." + quoteIdent(req.Table)
	query := fmt.Sprintf("SELECT * FROM %s LIMIT %d", fullName, limit)

	rows, err := dbConn.QueryContext(queryCtx, query)
	if err != nil {
		return wrapMySQLErr(err)
	}
	defer rows.Close()

	// 逐行写入 CSV
	rowCount := int64(0)
	for rows.Next() {
		if rowCount >= limit {
			break
		}

		values := make([]interface{}, len(columns))
		ptrs := make([]interface{}, len(columns))
		for i := range values {
			ptrs[i] = &values[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return wrapMySQLErr(err)
		}

		for i, val := range values {
			if i > 0 {
				buf = append(buf, ',')
			}
			buf = append(buf, formatCSVValue(val)...)
		}
		buf = append(buf, '\r', '\n')

		// 每 500 行或缓冲区满 64KB 时刷新
		if rowCount%500 == 0 && rowCount > 0 || len(buf) > 64*1024 {
			_, _ = writer.Write(buf)
			buf = buf[:0]
		}

		rowCount++
	}

	// 写入最后剩余的缓冲区
	if len(buf) > 0 {
		_, _ = writer.Write(buf)
	}

	return nil
}

// escapeCSVField 按 RFC 4180 转义：引号翻倍，含逗号/引号/换行时整体加引号
func escapeCSVField(s string) string {
	escaped := strings.ReplaceAll(s, `"`, `""`)
	if strings.ContainsAny(escaped, ",\"\r\n") {
		return `"` + escaped + `"`
	}
	return escaped
}

// formatCSVValue 将扫描值格式化为 CSV 字符串
func formatCSVValue(v interface{}) string {
	switch val := v.(type) {
	case nil:
		return ""
	case string:
		return escapeCSVField(val)
	case []byte:
		return escapeCSVField(string(val))
	default:
		return escapeCSVField(fmt.Sprintf("%v", val))
	}
}
