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

package postgres

import (
	"context"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"k8s.io/klog/v2"

	apierrors "github.com/caoyingjunz/pixiu/api/server/errors"
	"github.com/caoyingjunz/pixiu/api/server/httputils"
	"github.com/caoyingjunz/pixiu/pkg/controller/extension/sqlbackup"
	"github.com/caoyingjunz/pixiu/pkg/types"
	"github.com/caoyingjunz/pixiu/pkg/util/sqlaudit"
)

const (
	maxConsoleSQLBytes           = 64 << 10 // 控制台请求 SQL 长度上限，导入使用独立上限
	defaultQueryLimit            = 500      // SELECT 结果缺省行数上限
	maxQueryLimit                = 10000    // SELECT 结果最大行数上限
	maxCellValueRunes            = 4096     // 结果单元格最大显示长度（rune）
	maxBatchStatements           = 50       // 批量执行单次最大语句条数
	maxSlowPageSize              = 100      // 慢查询分页单页上限
	defaultSlowPageSize          = 20       // 慢查询缺省页大小
	pgOpTimeout                  = 10 * time.Second
	pgQueryTimeout               = 30 * time.Second
	pgConsoleQueryTimeoutDefault = 60 * time.Second // SQL 控制台查询默认超时（请求可传 timeout_seconds 覆盖）
	pgConsoleQueryTimeoutMax     = 15 * time.Minute // SQL 控制台查询可配置的最大超时
	maxBackupRows                = 10000
)

var readOnlyKeywords = map[string]struct{}{
	"SELECT": {}, "WITH": {}, "EXPLAIN": {}, "ANALYZE": {}, "SHOW": {},
}

// pgForwardKeywords 首关键字命中后仍需检查是否包裹写语句（WITH…DELETE、EXPLAIN ANALYZE DELETE 等）
var pgForwardKeywords = map[string]struct{}{
	"WITH": {}, "EXPLAIN": {}, "ANALYZE": {},
}

// allowedPrivileges PG GRANT 权限白名单
var allowedPrivileges = map[string]struct{}{
	"SELECT": {}, "INSERT": {}, "UPDATE": {}, "DELETE": {}, "TRUNCATE": {},
	"REFERENCES": {}, "TRIGGER": {}, "ALL": {}, "ALL PRIVILEGES": {},
	"CREATE": {}, "CONNECT": {}, "USAGE": {}, "EXECUTE": {},
}

var (
	pgIdentPattern     = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_$-]{0,62}$`)
	pgParameterPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
)

func pgStripComments(s string) string {
	for {
		s = strings.TrimLeft(s, " \t\r\n")
		switch {
		case strings.HasPrefix(s, "--"):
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

func pgFirstKeyword(sqlText string) string {
	s := pgStripComments(sqlText)
	if strings.HasPrefix(s, "(") {
		return "SELECT"
	}
	for word := range strings.FieldsSeq(s) {
		return strings.ToUpper(word)
	}
	return ""
}

func pgIsReadOnly(sqlText string) bool {
	keyword := pgFirstKeyword(sqlText)
	if _, ok := readOnlyKeywords[keyword]; !ok {
		return false
	}
	// WITH/EXPLAIN/ANALYZE 可包裹写语句，需确认语句体内不含写操作关键字
	if _, ok := pgForwardKeywords[keyword]; ok {
		return !sqlaudit.ContainsWriteKeyword(sqlText)
	}
	return true
}

func pgHasMultipleStatements(sqlText string) bool {
	count := 0
	var quote byte
	var inLineComment, inBlockComment bool
	for i := 0; i < len(sqlText); i++ {
		ch := sqlText[i]
		if inLineComment {
			if ch == '\n' {
				inLineComment = false
			}
			continue
		}
		if inBlockComment {
			if ch == '*' && i+1 < len(sqlText) && sqlText[i+1] == '/' {
				inBlockComment = false
				i++
			}
			continue
		}
		if quote != 0 {
			if ch == '\\' && i+1 < len(sqlText) {
				i++
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '\'':
			quote = ch
		case '-':
			if i+1 < len(sqlText) && sqlText[i+1] == '-' {
				inLineComment = true
				i++
			}
		case '/':
			if i+1 < len(sqlText) && sqlText[i+1] == '*' {
				inBlockComment = true
				i++
			}
		case ';':
			if strings.TrimSpace(sqlText[:i]) != "" || count > 0 {
				count++
				if count > 1 {
					return true
				}
			}
		}
	}
	return false
}

type pgStatement struct {
	Text      string
	StartLine int
}

func pgSplitStatements(sqlText string, maxStatements int) []pgStatement {
	var (
		stmts          []pgStatement
		startIdx       = -1
		startLine      = 1
		line           = 1
		quote          byte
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
		if text := strings.TrimSpace(sqlText[startIdx:endIdx]); pgStripComments(text) != "" {
			stmts = append(stmts, pgStatement{Text: text, StartLine: startLine})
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
		case '\'':
			markStart(i)
			quote = ch
		case '-':
			markStart(i)
			if i+1 < len(sqlText) && sqlText[i+1] == '-' {
				inLineComment = true
				i++
			}
		case '/':
			markStart(i)
			if i+1 < len(sqlText) && sqlText[i+1] == '*' {
				inBlockComment = true
				i++
			}
		case ';':
			closeStmt(i)
			if len(stmts) > maxStatements {
				return stmts
			}
		case ' ', '\t', '\r':
		default:
			markStart(i)
		}
	}
	closeStmt(len(sqlText))
	return stmts
}

func pgQuoteIdent(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

func pgCheckIdent(kind, s string) error {
	if s == "" || len(s) > 63 {
		return apierrors.NewError(fmt.Errorf("invalid %s name: %q", kind, s), http.StatusBadRequest)
	}
	if !pgIdentPattern.MatchString(s) {
		return apierrors.NewError(fmt.Errorf("invalid %s name: %q", kind, s), http.StatusBadRequest)
	}
	return nil
}

func pgConvertCellValue(v interface{}) interface{} {
	switch t := v.(type) {
	case nil:
		return nil
	case []byte:
		if utf8.Valid(t) {
			return pgTruncateRunes(string(t))
		}
		return "0x" + hex.EncodeToString(t)
	case time.Time:
		return t.Format("2006-01-02 15:04:05")
	case bool:
		if t {
			return "true"
		}
		return "false"
	default:
		return t
	}
}

func pgTruncateRunes(s string) string {
	// 字节长度不超过上限时，rune 数一定不超过上限：绝大多数单元格走零分配快速路径
	if len(s) <= maxCellValueRunes {
		return s
	}
	count := 0
	for offset := range s {
		if count == maxCellValueRunes {
			prefix := s[:offset]
			if !utf8.ValidString(prefix) {
				prefix = string([]rune(prefix))
			}
			return prefix + "...[truncated]"
		}
		count++
	}
	return s
}

func pgFillQueryResult(rows *sql.Rows, limit int64, result *types.PostgresQueryResult) error {
	columns, err := rows.Columns()
	if err != nil {
		return err
	}
	result.Columns = columns

	ptrs := make([]interface{}, len(columns))
	fetched := int64(0)
	result.Rows = make([][]interface{}, 0, limit)
	for rows.Next() {
		if fetched >= limit {
			result.Truncated = true
			break
		}
		values := make([]interface{}, len(columns))
		for i := range values {
			ptrs[i] = &values[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return err
		}
		fetched++
		for i, v := range values {
			values[i] = pgConvertCellValue(v)
		}
		result.Rows = append(result.Rows, values)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return nil
}

func pgRunOnConn(ctx context.Context, conn *sql.Conn, sqlText string, limit int64, readOnly bool) (*types.PostgresQueryResult, error) {
	if limit <= 0 {
		limit = defaultQueryLimit
	}
	if limit > maxQueryLimit {
		limit = maxQueryLimit
	}

	result := &types.PostgresQueryResult{Statement: strings.ToLower(pgFirstKeyword(sqlText))}
	start := time.Now()

	if readOnly {
		rows, err := conn.QueryContext(ctx, sqlText)
		if err != nil {
			return nil, wrapPgErr(err)
		}
		defer rows.Close()
		if err := pgFillQueryResult(rows, limit, result); err != nil {
			return nil, wrapPgErr(err)
		}
	} else {
		res, err := conn.ExecContext(ctx, sqlText)
		if err != nil {
			return nil, wrapPgErr(err)
		}
		if affected, err := res.RowsAffected(); err == nil {
			result.Affected = affected
		}
	}
	result.Duration = time.Since(start).Milliseconds()
	return result, nil
}

func wrapPgErr(err error) error {
	if err == nil {
		return nil
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "password") || strings.Contains(msg, "authentication"):
		return apierrors.NewError(fmt.Errorf("postgres authentication failed: %v", err), http.StatusUnauthorized)
	case strings.Contains(msg, "permission denied") || strings.Contains(msg, "access denied"):
		return apierrors.NewError(fmt.Errorf("postgres permission denied: %v", err), http.StatusForbidden)
	case strings.Contains(msg, "connection refused") || strings.Contains(msg, "timeout") ||
		strings.Contains(msg, "no such host") || strings.Contains(msg, "network is unreachable"):
		return apierrors.NewError(fmt.Errorf("postgres connection failed: %v", err), http.StatusBadGateway)
	default:
		return apierrors.NewError(fmt.Errorf("postgres error: %v", err), http.StatusBadGateway)
	}
}

func pgQueryContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, pgQueryTimeout)
}

// pgConsoleTimeout SQL 控制台查询超时：未传按默认 60 秒，0 表示不限制，超过上限按上限收敛
func pgConsoleTimeout(seconds *int) time.Duration {
	if seconds == nil {
		return pgConsoleQueryTimeoutDefault
	}
	if *seconds <= 0 {
		return 0
	}
	if *seconds >= int(pgConsoleQueryTimeoutMax/time.Second) {
		return pgConsoleQueryTimeoutMax
	}
	return time.Duration(*seconds) * time.Second
}

func pgConsoleQueryContext(ctx context.Context, seconds *int) (context.Context, context.CancelFunc) {
	timeout := pgConsoleTimeout(seconds)
	if timeout <= 0 {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, timeout)
}

func pgOpContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, pgOpTimeout)
}

// parsePgVersionNum 解析 server_version_num（如 "101900" -> 101900）
// PG13 = 130000, PG12 = 120000, PG10 = 100000
func parsePgVersionNum(s string) int {
	var v int
	fmt.Sscanf(strings.TrimSpace(s), "%d", &v)
	return v
}

func pgParameterSQL(name, value string) (string, error) {
	if !pgParameterPattern.MatchString(name) || len(value) > 4096 || strings.ContainsRune(value, 0) {
		return "", fmt.Errorf("invalid parameter name or value")
	}
	escaped := strings.ReplaceAll(strings.ReplaceAll(value, `\`, `\\`), `'`, `''`)
	return "ALTER SYSTEM SET " + pgQuoteIdent(name) + " = E'" + escaped + "'", nil
}

func (c *controller) SetParameter(ctx context.Context, id int64, req *types.PostgresSetParameterRequest) (*types.PostgresSetParameterResult, error) {
	if err := requireAdmin(ctx); err != nil {
		return nil, err
	}
	if req == nil {
		return nil, apierrors.NewError(fmt.Errorf("invalid parameter name or value"), http.StatusBadRequest)
	}
	statement, err := pgParameterSQL(req.Name, req.Value)
	if err != nil {
		return nil, apierrors.NewError(err, http.StatusBadRequest)
	}
	db, _, err := c.connTo(ctx, id, "")
	if err != nil {
		return nil, err
	}
	ctx, cancel := pgQueryContext(ctx)
	defer cancel()
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, wrapPgErr(err)
	}
	defer conn.Close()
	var parameterContext string
	if err := conn.QueryRowContext(ctx, "SELECT context FROM pg_catalog.pg_settings WHERE name = $1", req.Name).Scan(&parameterContext); err != nil {
		return nil, wrapPgErr(err)
	}
	if parameterContext != "sighup" && parameterContext != "superuser" && parameterContext != "user" {
		return nil, apierrors.NewError(fmt.Errorf("parameter cannot be changed by configuration reload"), http.StatusBadRequest)
	}
	if _, err := conn.ExecContext(ctx, statement); err != nil {
		return nil, wrapPgErr(err)
	}
	result := &types.PostgresSetParameterResult{}
	if err := conn.QueryRowContext(ctx, "SELECT pg_catalog.pg_reload_conf()").Scan(&result.Reloaded); err != nil {
		result.Warning = "参数已写入配置，但重载失败：" + err.Error()
	} else if !result.Reloaded {
		result.Warning = "参数已写入配置，但重载请求未被接受"
	}
	return result, nil
}

func (c *controller) ExecuteSQL(ctx context.Context, id int64, q *types.PostgresQueryRequest) (*types.PostgresQueryResult, error) {
	if q == nil || strings.TrimSpace(q.SQL) == "" {
		return nil, apierrors.NewError(fmt.Errorf("sql is required"), http.StatusBadRequest)
	}
	if len(q.SQL) > maxConsoleSQLBytes {
		return nil, apierrors.NewError(fmt.Errorf("sql length exceeds limit %d bytes", maxConsoleSQLBytes), http.StatusBadRequest)
	}
	if pgHasMultipleStatements(q.SQL) {
		return nil, apierrors.NewError(fmt.Errorf("only a single statement is allowed, use batch execution for multiple statements"), http.StatusBadRequest)
	}

	readOnly := pgIsReadOnly(q.SQL)
	if !readOnly {
		if err := requireAdmin(ctx); err != nil {
			return nil, err
		}
	}
	httputils.ApplySQLAudit(ctx, readOnly, q.Database, q.SQL)

	dbConn, _, err := c.connTo(ctx, id, q.Database)
	if err != nil {
		return nil, err
	}

	ctx, cancel := pgConsoleQueryContext(ctx, q.TimeoutSeconds)
	defer cancel()

	conn, err := dbConn.Conn(ctx)
	if err != nil {
		return nil, wrapPgErr(err)
	}
	defer conn.Close()

	// Schema 切换
	if q.Schema != "" {
		if _, err := conn.ExecContext(ctx, "SET search_path TO "+pgQuoteIdent(q.Schema)); err != nil {
			return nil, wrapPgErr(err)
		}
	}

	return pgRunOnConn(ctx, conn, q.SQL, q.Limit, readOnly)
}

func (c *controller) ExecuteBatchSQL(ctx context.Context, id int64, req *types.PostgresBatchRequest) (*types.PostgresBatchResult, error) {
	if req == nil || strings.TrimSpace(req.SQL) == "" {
		return nil, apierrors.NewError(fmt.Errorf("sql is required"), http.StatusBadRequest)
	}
	if len(req.SQL) > maxConsoleSQLBytes {
		return nil, apierrors.NewError(fmt.Errorf("sql length exceeds limit %d bytes", maxConsoleSQLBytes), http.StatusBadRequest)
	}
	statements := pgSplitStatements(req.SQL, maxBatchStatements)
	if len(statements) == 0 {
		return nil, apierrors.NewError(fmt.Errorf("no executable statement found"), http.StatusBadRequest)
	}
	if len(statements) > maxBatchStatements {
		return nil, apierrors.NewError(fmt.Errorf("too many statements: limit %d", maxBatchStatements), http.StatusBadRequest)
	}

	// 写语句门禁
	mutating := make([]string, 0, len(statements))
	for _, st := range statements {
		if !pgIsReadOnly(st.Text) {
			mutating = append(mutating, st.Text)
		}
	}
	if len(mutating) > 0 {
		if err := requireAdmin(ctx); err != nil {
			return nil, err
		}
	}
	httputils.ApplySQLAudit(ctx, len(mutating) == 0, req.Database, mutating...)

	dbConn, _, err := c.connTo(ctx, id, req.Database)
	if err != nil {
		return nil, err
	}

	ctx, cancel := pgConsoleQueryContext(ctx, req.TimeoutSeconds)
	defer cancel()

	conn, err := dbConn.Conn(ctx)
	if err != nil {
		return nil, wrapPgErr(err)
	}
	defer conn.Close()

	if req.Schema != "" {
		if _, err := conn.ExecContext(ctx, "SET search_path TO "+pgQuoteIdent(req.Schema)); err != nil {
			return nil, wrapPgErr(err)
		}
	}

	batch := &types.PostgresBatchResult{
		Items: make([]types.PostgresBatchItem, 0, len(statements)),
		Total: len(statements),
	}
	for i, st := range statements {
		item := types.PostgresBatchItem{Index: i + 1, StartLine: st.StartLine}
		result, err := pgRunOnConn(ctx, conn, st.Text, req.Limit, pgIsReadOnly(st.Text))
		if err != nil {
			item.Error = err.Error()
			batch.Items = append(batch.Items, item)
			batch.StoppedAt = item.Index
			break
		}
		item.Ok = true
		item.Result = result
		batch.Items = append(batch.Items, item)
	}
	return batch, nil
}

func (c *controller) GetTableDetail(ctx context.Context, id int64, database, schema, table string) (*types.PostgresTableDetail, error) {
	if err := pgCheckIdent("schema", schema); err != nil {
		return nil, err
	}
	if err := pgCheckIdent("table", table); err != nil {
		return nil, err
	}

	dbConn, _, err := c.connTo(ctx, id, database)
	if err != nil {
		return nil, err
	}

	return getPgTableDetail(ctx, dbConn, schema, table)
}

func getPgTableDetail(ctx context.Context, dbConn *sql.DB, schema, table string) (*types.PostgresTableDetail, error) {
	ctx, cancel := pgOpContext(ctx)
	defer cancel()

	detail := &types.PostgresTableDetail{Name: table, Schema: schema}

	var (
		wg          sync.WaitGroup
		colErr      error
		idxErr      error
		fkErr       error
		viewDDL     string
		columns     []types.PostgresColumn
		indexes     []types.PostgresIndex
		foreignKeys []types.PostgresForeignKey
	)

	wg.Add(4)
	go func() {
		defer wg.Done()
		_ = dbConn.QueryRowContext(ctx,
			`select coalesce(c.reltuples,0)::bigint, pg_total_relation_size(c.oid), c.relkind,
				exists (select 1 from pg_catalog.pg_inherits where inhparent=c.oid)
			from pg_class c join pg_namespace n on n.oid=c.relnamespace where n.nspname=$1 and c.relname=$2`,
			schema, table).Scan(&detail.Rows, &detail.SizeBytes, &detail.RelKind, &detail.HasChildren)
		if detail.RelKind == "v" || detail.RelKind == "m" {
			viewDDL = pgViewDDL(ctx, dbConn, schema, table, detail.RelKind)
		}
	}()

	go func() {
		defer wg.Done()
		rows, err := dbConn.QueryContext(ctx, `
SELECT a.attname,
       format_type(a.atttypid, a.atttypmod),
       coalesce(t.typname, ''),
       a.attnotnull,
       coalesce(pg_get_expr(d.adbin, d.adrelid), ''),
       a.attnum,
       coalesce(pg_catalog.col_description(a.attrelid, a.attnum), ''),
       exists (
         SELECT 1
         FROM pg_index ix
         WHERE ix.indrelid = a.attrelid
           AND ix.indisprimary
           AND a.attnum = ANY(ix.indkey)
       )
FROM pg_attribute a
JOIN pg_class c ON c.oid = a.attrelid
JOIN pg_namespace n ON n.oid = c.relnamespace
LEFT JOIN pg_type t ON t.oid = a.atttypid
LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
WHERE n.nspname = $1 AND c.relname = $2 AND a.attnum > 0 AND NOT a.attisdropped
ORDER BY a.attnum`, schema, table)
		if err != nil {
			colErr = wrapPgErr(err)
			return
		}
		defer rows.Close()
		for rows.Next() {
			var col types.PostgresColumn
			var notNull bool
			if err := rows.Scan(&col.Name, &col.FullType, &col.DataType, &notNull,
				&col.Default, &col.OrdinalPos, &col.Comment, &col.IsPrimaryKey); err != nil {
				colErr = wrapPgErr(err)
				return
			}
			col.Nullable = !notNull
			columns = append(columns, col)
		}
		if err := rows.Err(); err != nil {
			colErr = wrapPgErr(err)
		}
	}()

	go func() {
		defer wg.Done()
		rows, err := dbConn.QueryContext(ctx, `
SELECT i.relname, ix.indisunique, ix.indisprimary,
       array_to_string(ARRAY(SELECT pg_get_indexdef(ix.indexrelid, k+1, true) FROM generate_subscripts(ix.indkey,1) AS k ORDER BY k), ', '),
       am.amname, pg_get_indexdef(ix.indexrelid)
FROM pg_index ix
JOIN pg_class c ON c.oid = ix.indrelid
JOIN pg_class i ON i.oid = ix.indexrelid
JOIN pg_namespace n ON n.oid = c.relnamespace
JOIN pg_am am ON am.oid = i.relam
WHERE n.nspname = $1 AND c.relname = $2
ORDER BY i.relname`, schema, table)
		if err != nil {
			idxErr = wrapPgErr(err)
			return
		}
		defer rows.Close()
		for rows.Next() {
			var idx types.PostgresIndex
			if err := rows.Scan(&idx.Name, &idx.IsUnique, &idx.IsPrimary, &idx.Columns, &idx.Type, &idx.Def); err != nil {
				idxErr = wrapPgErr(err)
				return
			}
			indexes = append(indexes, idx)
		}
		if err := rows.Err(); err != nil {
			idxErr = wrapPgErr(err)
		}
	}()

	go func() {
		defer wg.Done()
		rows, err := dbConn.QueryContext(ctx, `
SELECT con.conname,
       pg_get_constraintdef(con.oid)
FROM pg_constraint con
JOIN pg_class c ON c.oid = con.conrelid
JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = $1 AND c.relname = $2 AND con.contype = 'f'`, schema, table)
		if err != nil {
			fkErr = wrapPgErr(err)
			return
		}
		defer rows.Close()
		for rows.Next() {
			var fk types.PostgresForeignKey
			var conDef string
			if err := rows.Scan(&fk.Name, &conDef); err != nil {
				fkErr = wrapPgErr(err)
				return
			}
			fk.Columns = parseFkColumns(conDef)
			fk.RefSchema, fk.RefTable, fk.RefColumns, fk.OnUpdate, fk.OnDelete = parseFkReference(conDef)
			foreignKeys = append(foreignKeys, fk)
		}
		if err := rows.Err(); err != nil {
			fkErr = wrapPgErr(err)
		}
	}()

	wg.Wait()
	if colErr != nil {
		return nil, colErr
	}
	if idxErr != nil {
		return nil, idxErr
	}
	if fkErr != nil {
		return nil, fkErr
	}
	detail.Columns = columns
	detail.Indexes = indexes
	detail.ForeignKeys = foreignKeys

	if detail.RelKind == "v" || detail.RelKind == "m" {
		detail.DDL = viewDDL
	} else {
		detail.DDL = buildPgTableDDL(schema, table, detail.Columns)
	}
	return detail, nil
}

// parseFkColumns 从 pg_get_constraintdef 结果中提取本表列名
// 例：FOREIGN KEY (col1, col2) REFERENCES ... => "col1, col2"
func parseFkColumns(conDef string) string {
	// FOREIGN KEY (col1, col2) REFERENCES ...
	start := strings.Index(conDef, "(")
	end := strings.Index(conDef, ")")
	if start < 0 || end < 0 || end <= start {
		return ""
	}
	return conDef[start+1 : end]
}

// parseFkReference 从 pg_get_constraintdef 结果中解析引用信息
// 例：FOREIGN KEY (col1) REFERENCES mydb.public.users(id) ON UPDATE CASCADE ON DELETE SET NULL
func parseFkReference(conDef string) (refSchema, refTable, refColumns, onUpdate, onDelete string) {
	// 找 REFERENCES 关键字
	refIdx := strings.Index(strings.ToUpper(conDef), "REFERENCES")
	if refIdx < 0 {
		return
	}
	rest := conDef[refIdx+len("REFERENCES"):]
	rest = strings.TrimSpace(rest)

	// 解析 schema.table(columns)
	// 格式可能是: schema.table(col) 或 table(col)
	parenStart := strings.Index(rest, "(")
	if parenStart < 0 {
		return
	}
	parenEnd := strings.Index(rest[parenStart:], ")")
	if parenEnd < 0 {
		return
	}
	parenEnd += parenStart

	refColumns = rest[parenStart+1 : parenEnd]
	refPart := strings.TrimSpace(rest[:parenStart])

	// 解析 schema.table 或 table
	parts := strings.SplitN(refPart, ".", 2)
	if len(parts) == 2 {
		refSchema = strings.Trim(parts[0], "\"")
		refTable = strings.Trim(parts[1], "\"")
	} else {
		refTable = strings.Trim(parts[0], "\"")
	}

	// 解析 ON UPDATE / ON DELETE
	upperRest := strings.ToUpper(rest[parenEnd+1:])
	if idx := strings.Index(upperRest, "ON UPDATE"); idx >= 0 {
		after := rest[parenEnd+1+idx+len("ON UPDATE"):]
		after = strings.TrimSpace(after)
		// 取到下一个 ON 或结尾
		nextOn := strings.Index(strings.ToUpper(after), "ON DELETE")
		if nextOn >= 0 {
			onUpdate = strings.TrimSpace(after[:nextOn])
			onDelete = strings.TrimSpace(after[nextOn+len("ON DELETE"):])
		} else {
			onUpdate = strings.TrimSpace(after)
		}
	}
	if idx := strings.Index(upperRest, "ON DELETE"); idx >= 0 {
		after := rest[parenEnd+1+idx+len("ON DELETE"):]
		onDelete = strings.TrimSpace(after)
	}

	return
}

func buildPgFullType(dataType, udtName string, charLen, numPrec int) string {
	// PG 的 information_schema 对 serial 类型显示为 integer/bigint，通过 udt_name 区分
	switch udtName {
	case "int4":
		return "integer"
	case "int8":
		return "bigint"
	case "int2":
		return "smallint"
	case "float4":
		return "real"
	case "float8":
		return "double precision"
	case "bool":
		return "boolean"
	case "varchar":
		if charLen > 0 {
			return fmt.Sprintf("character varying(%d)", charLen)
		}
		return "character varying"
	case "bpchar":
		if charLen > 0 {
			return fmt.Sprintf("character(%d)", charLen)
		}
		return "character"
	case "numeric":
		if numPrec > 0 {
			return fmt.Sprintf("numeric(%d)", numPrec)
		}
		return "numeric"
	}
	if charLen > 0 && (dataType == "character varying" || dataType == "character") {
		return fmt.Sprintf("%s(%d)", dataType, charLen)
	}
	if numPrec > 0 && dataType == "numeric" {
		return fmt.Sprintf("numeric(%d)", numPrec)
	}
	return dataType
}

// pgViewDDL 用 pg_get_viewdef 还原视图/物化视图定义，避免把视图错显示成 CREATE TABLE
func pgViewDDL(ctx context.Context, dbConn *sql.DB, schema, table, relKind string) string {
	var definition string
	if err := dbConn.QueryRowContext(ctx,
		`select pg_catalog.pg_get_viewdef(c.oid, true) from pg_catalog.pg_class c
		join pg_catalog.pg_namespace n on n.oid = c.relnamespace
		where n.nspname = $1 and c.relname = $2`, schema, table).Scan(&definition); err != nil {
		return ""
	}
	definition = strings.TrimSpace(definition)
	if definition == "" {
		return ""
	}
	kind := "VIEW"
	if relKind == "m" {
		kind = "MATERIALIZED VIEW"
	}
	return fmt.Sprintf("CREATE %s %s.%s AS\n%s", kind, pgQuoteIdent(schema), pgQuoteIdent(table), definition)
}

// buildPgTableDDL 基于已查询的列信息重建 CREATE TABLE 语句，避免重复查询目录表
func buildPgTableDDL(schema, table string, cols []types.PostgresColumn) string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("CREATE TABLE %s.%s (\n", pgQuoteIdent(schema), pgQuoteIdent(table)))

	var colDefs, pkCols []string
	for _, col := range cols {
		def := fmt.Sprintf("    %s %s", pgQuoteIdent(col.Name), col.FullType)
		if !col.Nullable {
			def += " NOT NULL"
		}
		if col.Default != "" {
			def += " DEFAULT " + col.Default
		}
		colDefs = append(colDefs, def)
		if col.IsPrimaryKey {
			pkCols = append(pkCols, pgQuoteIdent(col.Name))
		}
	}
	if len(pkCols) > 0 {
		colDefs = append(colDefs, "    PRIMARY KEY ("+strings.Join(pkCols, ", ")+")")
	}

	sb.WriteString(strings.Join(colDefs, ",\n"))
	sb.WriteString("\n)")
	return sb.String()
}

// execDDL 在受控超时内执行写语句并统一包装错误；权限与语句校验由调用方负责
func (c *controller) execDDL(ctx context.Context, id int64, database, sqlText string) error {
	dbConn, _, err := c.connTo(ctx, id, database)
	if err != nil {
		return err
	}

	ctx, cancel := pgOpContext(ctx)
	defer cancel()

	if _, err := dbConn.ExecContext(ctx, sqlText); err != nil {
		return wrapPgErr(err)
	}
	return nil
}

func (c *controller) CreateTable(ctx context.Context, id int64, req *types.PostgresCreateTableRequest) error {
	if err := requireAdmin(ctx); err != nil {
		return err
	}
	if req == nil || strings.TrimSpace(req.SQL) == "" {
		return apierrors.NewError(fmt.Errorf("sql is required"), http.StatusBadRequest)
	}
	if !strings.HasPrefix(strings.ToUpper(strings.TrimSpace(req.SQL)), "CREATE") {
		return apierrors.NewError(fmt.Errorf("only CREATE TABLE statements are allowed"), http.StatusBadRequest)
	}
	httputils.ApplySQLAudit(ctx, false, req.Database, req.SQL)
	return c.execDDL(ctx, id, req.Database, req.SQL)
}

func (c *controller) AlterTable(ctx context.Context, id int64, req *types.PostgresAlterTableRequest) error {
	if err := requireAdmin(ctx); err != nil {
		return err
	}
	if req == nil || strings.TrimSpace(req.SQL) == "" {
		return apierrors.NewError(fmt.Errorf("sql is required"), http.StatusBadRequest)
	}
	upper := strings.ToUpper(strings.TrimSpace(req.SQL))
	if !strings.HasPrefix(upper, "ALTER") && !strings.HasPrefix(upper, "CREATE INDEX") && !strings.HasPrefix(upper, "DROP INDEX") {
		return apierrors.NewError(fmt.Errorf("only ALTER TABLE / CREATE INDEX / DROP INDEX statements are allowed"), http.StatusBadRequest)
	}
	httputils.ApplySQLAudit(ctx, false, req.Database, req.SQL)
	return c.execDDL(ctx, id, req.Database, req.SQL)
}

func (c *controller) ListUsers(ctx context.Context, id int64) ([]types.PostgresUser, error) {
	dbConn, _, err := c.conn(ctx, id)
	if err != nil {
		return nil, err
	}

	ctx, cancel := pgOpContext(ctx)
	defer cancel()

	users, err := pgQuerySlice(ctx, dbConn, `
SELECT rolname, rolsuper, rolcreatedb, rolcreaterole, rolcanlogin, rolreplication,
       rolconnlimit, coalesce(rolvaliduntil::text, '')
FROM pg_roles
WHERE rolname NOT LIKE 'pg_%'
ORDER BY rolname`, func(r *sql.Rows) (types.PostgresUser, error) {
		var u types.PostgresUser
		err := r.Scan(&u.Name, &u.SuperUser, &u.CreateDB, &u.CreateRole, &u.CanLogin, &u.Replication, &u.ConnLimit, &u.ValidUntil)
		return u, err
	})
	if err != nil {
		return nil, wrapPgErr(err)
	}
	return users, nil
}

func (c *controller) CreateUser(ctx context.Context, id int64, req *types.PostgresCreateUserRequest) error {
	if err := requireAdmin(ctx); err != nil {
		return err
	}
	if req == nil {
		return apierrors.NewError(fmt.Errorf("request is required"), http.StatusBadRequest)
	}
	if err := pgCheckIdent("role", req.Name); err != nil {
		return err
	}
	if len(req.Password) > 128 {
		return apierrors.NewError(fmt.Errorf("password length exceeds limit 128"), http.StatusBadRequest)
	}

	var opts []string
	if req.SuperUser {
		opts = append(opts, "SUPERUSER")
	} else {
		opts = append(opts, "NOSUPERUSER")
	}
	if req.CreateDB {
		opts = append(opts, "CREATEDB")
	} else {
		opts = append(opts, "NOCREATEDB")
	}
	if req.CreateRole {
		opts = append(opts, "CREATEROLE")
	} else {
		opts = append(opts, "NOCREATEROLE")
	}
	if req.CanLogin {
		opts = append(opts, "LOGIN")
	} else {
		opts = append(opts, "NOLOGIN")
	}
	if req.ConnLimit > 0 {
		opts = append(opts, fmt.Sprintf("CONNECTION LIMIT %d", req.ConnLimit))
	}
	if req.ValidUntil != "" {
		opts = append(opts, fmt.Sprintf("VALID UNTIL '%s'", strings.ReplaceAll(req.ValidUntil, "'", "''")))
	}

	stmt := fmt.Sprintf("CREATE ROLE %s WITH PASSWORD '%s' %s",
		pgQuoteIdent(req.Name),
		strings.ReplaceAll(req.Password, "'", "''"),
		strings.Join(opts, " "))

	return c.execDDL(ctx, id, "", stmt)
}

func (c *controller) DeleteUser(ctx context.Context, id int64, name string) error {
	if err := requireAdmin(ctx); err != nil {
		return err
	}
	if err := pgCheckIdent("role", name); err != nil {
		return err
	}

	stmt := fmt.Sprintf("DROP ROLE %s", pgQuoteIdent(name))
	return c.execDDL(ctx, id, "", stmt)
}

func (c *controller) GrantRole(ctx context.Context, id int64, req *types.PostgresGrantRequest) error {
	if err := requireAdmin(ctx); err != nil {
		return err
	}
	if req == nil {
		return apierrors.NewError(fmt.Errorf("request is required"), http.StatusBadRequest)
	}
	if err := pgCheckIdent("role", req.User); err != nil {
		return err
	}

	// 校验权限白名单
	privParts := strings.Split(req.Privileges, ",")
	normalized := make([]string, 0, len(privParts))
	for _, p := range privParts {
		key := strings.ToUpper(strings.TrimSpace(p))
		if _, ok := allowedPrivileges[key]; !ok {
			return apierrors.NewError(fmt.Errorf("privilege not allowed: %s", p), http.StatusBadRequest)
		}
		normalized = append(normalized, key)
	}
	privStr := strings.Join(normalized, ", ")

	objType := strings.ToUpper(strings.TrimSpace(req.ObjectType))
	if objType == "" {
		objType = "TABLE"
	}

	var stmt string
	switch objType {
	case "DATABASE":
		stmt = fmt.Sprintf("GRANT %s ON DATABASE %s TO %s",
			privStr, pgQuoteIdent(req.Object), pgQuoteIdent(req.User))
	case "SCHEMA":
		stmt = fmt.Sprintf("GRANT %s ON SCHEMA %s TO %s",
			privStr, pgQuoteIdent(req.Object), pgQuoteIdent(req.User))
	default: // TABLE
		stmt = fmt.Sprintf("GRANT %s ON %s TO %s",
			privStr, req.Object, pgQuoteIdent(req.User))
	}

	return c.execDDL(ctx, id, "", stmt)
}

func (c *controller) ListSlowQueries(ctx context.Context, id int64, opts types.PostgresSlowQueryOptions) (*types.PostgresSlowQueryList, error) {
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

	dbConn, _, err := c.conn(ctx, id)
	if err != nil {
		return nil, err
	}

	ctx, cancel := pgOpContext(ctx)
	defer cancel()

	result := &types.PostgresSlowQueryList{Items: make([]types.PostgresSlowQuery, 0)}

	// PG13+ 用 *_exec_time 列，PG12 及以下用 *_time。
	var hasExt bool
	var serverVersion string
	_ = dbConn.QueryRowContext(ctx,
		"select exists(select 1 from pg_extension where extname='pg_stat_statements'), current_setting('server_version_num')").
		Scan(&hasExt, &serverVersion)
	result.PgStatStatements = hasExt
	if !hasExt {
		return result, nil
	}
	usePG13Cols := parsePgVersionNum(serverVersion) >= 130000

	colSuffix := "_time"
	if usePG13Cols {
		colSuffix = "_exec_time"
	}
	sortExpr := slowQuerySortExpr(opts.OrderBy, colSuffix)
	dir := "DESC"
	if strings.EqualFold(opts.OrderDir, "asc") {
		dir = "ASC"
	}

	offset := (page - 1) * pageSize
	minCol := "min" + colSuffix
	maxCol := "max" + colSuffix
	meanCol := "mean" + colSuffix
	totalCol := "total" + colSuffix
	where, args := pgSlowQueryCriteria(opts, meanCol)
	from := ` FROM pg_stat_statements s
LEFT JOIN pg_database d ON s.dbid = d.oid
LEFT JOIN pg_user u ON s.userid = u.usesysid` + where
	query := fmt.Sprintf(`
SELECT s.query, s.calls, s.%s, s.%s, s.%s, s.%s, s.rows,
       s.shared_blks_hit, s.shared_blks_read,
       d.datname as db_name,
       u.usename as user_name,
       COALESCE(100.0 * s.%s / NULLIF(SUM(s.%s) OVER (), 0), 0)%s
ORDER BY %s %s, s.dbid, s.userid, s.queryid LIMIT $%d OFFSET $%d`,
		totalCol, meanCol, minCol, maxCol, totalCol, totalCol, from, sortExpr, dir, len(args)+1, len(args)+2)

	// 总数统计与当前页数据互不依赖，并行执行以缩短慢查询页加载耗时
	var (
		wg       sync.WaitGroup
		countErr error
		itemsErr error
		items    []types.PostgresSlowQuery
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		countErr = dbConn.QueryRowContext(ctx, "SELECT count(*)"+from, args...).Scan(&result.Total)
	}()
	go func() {
		defer wg.Done()
		pageArgs := append(append([]any{}, args...), pageSize, offset)
		rows, err := dbConn.QueryContext(ctx, query, pageArgs...)
		if err != nil {
			itemsErr = wrapPgErr(err)
			return
		}
		defer rows.Close()
		list := make([]types.PostgresSlowQuery, 0)
		for rows.Next() {
			var item types.PostgresSlowQuery
			var dbName, userName sql.NullString
			if err := rows.Scan(&item.Query, &item.Calls, &item.TotalTimeMs, &item.MeanTimeMs,
				&item.MinTimeMs, &item.MaxTimeMs, &item.Rows,
				&item.SharedBlksHit, &item.SharedBlksRead, &dbName, &userName, &item.SharePercent); err != nil {
				itemsErr = wrapPgErr(err)
				return
			}
			if dbName.Valid {
				item.DBName = dbName.String
			}
			if userName.Valid {
				item.UserName = userName.String
			}
			list = append(list, item)
		}
		if err := rows.Err(); err != nil {
			itemsErr = wrapPgErr(err)
			return
		}
		items = list
	}()
	wg.Wait()
	if countErr != nil {
		return nil, wrapPgErr(countErr)
	}
	if itemsErr != nil {
		return nil, itemsErr
	}
	if result.Total == 0 {
		return result, nil
	}
	result.Items = items
	return result, nil
}

const pgSlowQueryHitRatio = "100.0 * s.shared_blks_hit / NULLIF(s.shared_blks_hit + s.shared_blks_read, 0)"

func slowQuerySortExpr(orderBy, timeSuffix string) string {
	switch strings.ToLower(orderBy) {
	case "calls":
		return "s.calls"
	case "rows":
		return "s.rows"
	case "mean_time", "meantimems":
		return "s.mean" + timeSuffix
	case "max_time", "maxtimems":
		return "s.max" + timeSuffix
	case "min_time", "mintimems":
		return "s.min" + timeSuffix
	case "hit_ratio":
		return "COALESCE(" + pgSlowQueryHitRatio + ", -1)"
	default:
		return "s.total" + timeSuffix
	}
}

func pgSlowQueryCriteria(opts types.PostgresSlowQueryOptions, meanCol string) (string, []any) {
	var conditions []string
	var args []any
	if opts.Database != "" {
		args = append(args, opts.Database)
		conditions = append(conditions, fmt.Sprintf("d.datname = $%d", len(args)))
	}
	if keyword := strings.TrimSpace(opts.Keyword); keyword != "" {
		args = append(args, keyword)
		conditions = append(conditions, fmt.Sprintf("strpos(lower(concat_ws(' ', d.datname, u.usename, s.query)), lower($%d)) > 0", len(args)))
	}
	if opts.MinTimeMs > 0 {
		args = append(args, opts.MinTimeMs)
		conditions = append(conditions, fmt.Sprintf("s.%s >= $%d", meanCol, len(args)))
	}
	if opts.LowCacheHit {
		conditions = append(conditions, "("+pgSlowQueryHitRatio+") < 90")
	}
	if len(conditions) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(conditions, " AND "), args
}

// WriteBackup 生成指定表的 SQL 文本备份（DDL + INSERT），写入 dst。
func (c *controller) WriteBackup(ctx context.Context, id int64, req *types.PostgresBackupRequest, dst io.Writer) (*types.SQLBackupSummary, error) {
	if err := requireAdmin(ctx); err != nil {
		return nil, err
	}
	if req == nil || len(req.Tables) == 0 || len(req.Tables) > sqlbackup.MaxTables {
		return nil, apierrors.NewError(fmt.Errorf("select between 1 and %d tables", sqlbackup.MaxTables), http.StatusBadRequest)
	}
	if err := pgCheckIdent("database", req.Database); err != nil {
		return nil, err
	}
	for _, table := range req.Tables {
		if err := pgCheckIdent("schema", table.Schema); err != nil {
			return nil, err
		}
		if err := pgCheckIdent("table", table.Name); err != nil {
			return nil, err
		}
	}
	limit := req.MaxRows
	if limit <= 0 || limit > maxBackupRows {
		limit = maxBackupRows
	}
	db, _, err := c.connTo(ctx, id, req.Database)
	if err != nil {
		return nil, err
	}
	result := &types.SQLBackupSummary{GeneratedAt: time.Now().UTC().Format(time.RFC3339)}
	out := sqlbackup.NewWriter(dst)
	if _, err := out.Statement(fmt.Sprintf("-- PostgreSQL dump\n-- Database: %s\n-- Generated at: %s\n\n"+
		"SET standard_conforming_strings = on;\n\n", req.Database, result.GeneratedAt)); err != nil {
		return nil, err
	}

	var ddlDuration, rowDuration time.Duration
	sizeLimited := false
	defer func() {
		klog.V(3).InfoS("PostgreSQL SQL backup stages", "ddl", ddlDuration, "dataAndWrite", rowDuration,
			"tables", result.TableNum, "withData", req.WithData)
	}()
	for _, table := range req.Tables {
		started := time.Now()
		detail, err := getPgTableDetail(ctx, db, table.Schema, table.Name)
		ddlDuration += time.Since(started)
		if err != nil {
			return nil, err
		}
		if detail.RelKind == "" {
			return nil, apierrors.NewError(fmt.Errorf("table %s.%s not found", table.Schema, table.Name), http.StatusNotFound)
		}
		ident := pgQuoteIdent(table.Schema) + "." + pgQuoteIdent(table.Name)
		ok, err := out.Statement("-- Table " + ident + "\n" + strings.TrimSuffix(detail.DDL, ";") + ";\n")
		if err != nil {
			return nil, err
		}
		if !ok {
			sizeLimited = true
			break
		}
		result.TableNum++
		if req.WithData {
			started = time.Now()
			rowLimited, full, err := writePgBackupRows(ctx, db, ident, detail.Columns, limit, out)
			rowDuration += time.Since(started)
			if err != nil {
				return nil, err
			}
			result.Truncated = result.Truncated || rowLimited
			if full {
				sizeLimited = true
				break
			}
			if rowLimited {
				ok, err := out.Statement("-- Table data truncated: row limit reached.\n")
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
	if err := out.Finish(result, "\n", sizeLimited); err != nil {
		return nil, err
	}
	return result, nil
}

func writePgBackupRows(ctx context.Context, db *sql.DB, table string, columns []types.PostgresColumn, maxRows int64, out *sqlbackup.Writer) (rowLimited, sizeLimited bool, err error) {
	names, projection := make([]string, len(columns)), make([]string, len(columns))
	for i, col := range columns {
		names[i] = pgQuoteIdent(col.Name)
		projection[i] = "pg_catalog.quote_nullable(" + names[i] + "::pg_catalog.text)"
	}
	if len(projection) == 0 {
		projection = []string{"1"}
	}
	query := "SELECT " + strings.Join(projection, ", ") + " FROM " + table
	args := make([]any, 0, 1)
	if maxRows > 0 {
		query += " LIMIT $1"
		args = append(args, maxRows+1)
	}
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return false, false, wrapPgErr(err)
	}
	defer rows.Close()

	batch := sqlbackup.NewInserts(out, "INSERT INTO "+table+" ("+strings.Join(names, ", ")+") VALUES\n")
	literals, dest := make([]string, len(names)), make([]any, len(names))
	for i := range dest {
		dest[i] = &literals[i]
	}
	tuple := make([]byte, 0, 256)
	for n := int64(0); rows.Next(); n++ {
		if maxRows > 0 && n >= maxRows {
			rowLimited = true
			break
		}
		if len(names) == 0 {
			ok, err := out.Statement("INSERT INTO " + table + " DEFAULT VALUES;\n")
			if err != nil || !ok {
				return false, !ok, err
			}
			continue
		}
		if err := rows.Scan(dest...); err != nil {
			return false, false, wrapPgErr(err)
		}
		tuple = tuple[:0]
		tuple = append(tuple, '(')
		for i, lit := range literals {
			if i > 0 {
				tuple = append(tuple, ',', ' ')
			}
			tuple = append(tuple, lit...)
		}
		tuple = append(tuple, ')')
		if ok, err := batch.RowBytes(tuple); !ok || err != nil {
			return false, !ok, err
		}
	}
	if err := rows.Err(); err != nil {
		return false, false, wrapPgErr(err)
	}
	ok, err := batch.Flush()
	if err != nil {
		return false, false, err
	}
	return rowLimited, !ok, nil
}
