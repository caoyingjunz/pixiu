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

package sqlimport

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/caoyingjunz/pixiu/pkg/types"
)

const ResultLimit = 500

type Script struct {
	Total             int
	Dialect           Dialect
	MaxStatementBytes int64
	Open              func() (io.ReadCloser, error)
}

func (s *Script) Walk(ctx context.Context, visit func(Statement) error) error {
	reader, err := s.Open()
	if err != nil {
		return err
	}
	defer reader.Close()
	scanner := NewScanner(reader, s.Dialect, s.MaxStatementBytes)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		st, err := scanner.Next(ctx)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := visit(st); err != nil {
			return err
		}
	}
}

type ProgressFunc func(types.SQLImportProgress)

const (
	commitEveryStatements = 400
	commitEveryBytes      = 16 << 20
	insertBatchBytes      = 4 << 20
	insertBatchMax        = 256
)

func Execute(ctx context.Context, conn *sql.Conn, script *Script, statementTimeout time.Duration,
	wrapError func(error) error, progress ProgressFunc) (*types.SQLImportResult, error) {
	defer func() {
		// Never return imported settings, temporary tables or open transactions to the pool.
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		_ = conn.Close()
	}()
	prepareImportSession(ctx, conn, script.Dialect)
	batch := &types.SQLImportResult{
		Items: make([]types.SQLImportResultItem, 0, min(script.Total, 2*ResultLimit)),
		Total: script.Total,
	}
	inTxn := false
	pending, pendingBytes := 0, int64(0)
	limit := int64(insertBatchBytes)
	if script.MaxStatementBytes > 0 && script.MaxStatementBytes < limit {
		limit = script.MaxStatementBytes
	}
	group := insertGroup{stmts: make([]Statement, 0, 32), values: make([]string, 0, 32)}

	begin := func() error {
		if inTxn {
			return nil
		}
		if _, err := conn.ExecContext(ctx, "BEGIN"); err != nil {
			return err
		}
		inTxn = true
		return nil
	}
	commit := func() error {
		if !inTxn {
			return nil
		}
		if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
			return err
		}
		inTxn, pending, pendingBytes = false, 0, 0
		return nil
	}
	rollback := func() {
		if !inTxn {
			return
		}
		_, _ = conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
		inTxn, pending, pendingBytes = false, 0, 0
	}
	execSQL := func(sqlText string) error {
		execCtx := ctx
		var cancel context.CancelFunc
		if statementTimeout > 0 {
			execCtx, cancel = context.WithTimeout(ctx, statementTimeout)
			defer cancel()
		}
		_, err := conn.ExecContext(execCtx, sqlText)
		return err
	}
	record := func(st Statement, kind string, duration time.Duration, execErr error) {
		item := types.SQLImportResultItem{Index: batch.Executed + 1, StartLine: st.StartLine}
		if execErr != nil {
			item.Error = truncate(wrapError(execErr).Error())
			batch.StoppedAt = item.Index
		} else {
			item.Ok = true
			item.Result = &types.SQLImportStatementResult{
				DurationMs: duration.Milliseconds(),
				Statement:  strings.ToLower(kind),
			}
			if inTxn {
				pending++
				pendingBytes += int64(len(st.Text))
			}
		}
		batch.Executed = item.Index
		batch.Items = append(batch.Items, item)
		if len(batch.Items) == 2*ResultLimit {
			copy(batch.Items, batch.Items[ResultLimit:])
			batch.Items = batch.Items[:ResultLimit]
		}
		if progress != nil {
			progress(types.SQLImportProgress{Executed: batch.Executed, ExecutedBytes: st.EndOffset})
		}
	}
	finishOK := func(st Statement, kind string, duration time.Duration) error {
		record(st, kind, duration, nil)
		if inTxn && (pending >= commitEveryStatements || pendingBytes >= commitEveryBytes) {
			return commit()
		}
		return nil
	}
	runOne := func(st Statement, kind string) error {
		started := time.Now()
		execErr := execSQL(st.Text)
		if execErr != nil {
			rollback()
			record(st, kind, time.Since(started), execErr)
			return io.EOF
		}
		return finishOK(st, kind, time.Since(started))
	}
	flushGroup := func() error {
		if len(group.stmts) == 0 {
			return nil
		}
		sqlText := group.sql()
		stmts := append([]Statement(nil), group.stmts...)
		kind := group.kind
		group.reset()
		if len(stmts) == 1 {
			return runOne(stmts[0], kind)
		}
		if inTxn {
			if _, err := conn.ExecContext(ctx, "SAVEPOINT pixiu_sqlimport_batch"); err == nil {
				started := time.Now()
				execErr := execSQL(sqlText)
				if execErr == nil {
					_, _ = conn.ExecContext(ctx, "RELEASE SAVEPOINT pixiu_sqlimport_batch")
					duration := time.Since(started)
					for _, st := range stmts {
						if err := finishOK(st, kind, duration); err != nil {
							return err
						}
					}
					return nil
				}
				_, _ = conn.ExecContext(ctx, "ROLLBACK TO SAVEPOINT pixiu_sqlimport_batch")
				_, _ = conn.ExecContext(ctx, "RELEASE SAVEPOINT pixiu_sqlimport_batch")
			}
		}
		for _, st := range stmts {
			if err := runOne(st, kind); err != nil {
				return err
			}
		}
		return nil
	}

	err := script.Walk(ctx, func(st Statement) error {
		kind := firstToken(st.Text)
		if txnControl(kind) || (script.Dialect == MySQL && mysqlImplicitCommit(kind)) {
			if err := flushGroup(); err != nil {
				return err
			}
			if err := commit(); err != nil {
				return err
			}
			return runOne(st, kind)
		}
		prefix, values, insertOK := splitInsertValues(st.Text, script.Dialect)
		if !insertOK || !group.canAdd(prefix, values, limit) {
			if err := flushGroup(); err != nil {
				return err
			}
		}
		if err := begin(); err != nil {
			return err
		}
		if insertOK {
			group.add(prefix, values, kind, st)
			if group.full(limit) {
				return flushGroup()
			}
			return nil
		}
		return runOne(st, kind)
	})
	if err == nil {
		if err = flushGroup(); err == nil {
			err = commit()
		}
	} else {
		rollback()
	}
	if len(batch.Items) > ResultLimit {
		batch.Items = batch.Items[len(batch.Items)-ResultLimit:]
	}
	batch.ItemsOmitted = batch.Executed - len(batch.Items)
	if errors.Is(err, io.EOF) {
		err = nil
	}
	return batch, err
}

func prepareImportSession(ctx context.Context, conn *sql.Conn, dialect Dialect) {
	switch dialect {
	case MySQL:
		_, _ = conn.ExecContext(ctx, "SET SESSION unique_checks=0, foreign_key_checks=0, autocommit=0")
		// 批量导入写入 binlog 会显著拖慢提交；有权限时临时关闭，无权限或版本不支持时忽略。
		_, _ = conn.ExecContext(ctx, "SET SESSION sql_log_bin=0")
	case Postgres:
		_, _ = conn.ExecContext(ctx, "SET synchronous_commit TO off")
	}
}

type insertGroup struct {
	prefix string
	kind   string
	stmts  []Statement
	values []string
	bytes  int
}

func (g *insertGroup) reset() {
	g.prefix = ""
	g.kind = ""
	g.stmts = g.stmts[:0]
	g.values = g.values[:0]
	g.bytes = 0
}

func (g *insertGroup) canAdd(prefix, values string, limit int64) bool {
	if len(g.stmts) == 0 {
		return true
	}
	if g.prefix != prefix {
		return false
	}
	return g.bytes+1+len(values) <= int(limit) && len(g.stmts) < insertBatchMax
}

func (g *insertGroup) full(limit int64) bool {
	return len(g.stmts) >= insertBatchMax || g.bytes >= int(limit)
}

func (g *insertGroup) add(prefix, values, kind string, st Statement) {
	if len(g.stmts) == 0 {
		g.prefix, g.kind = prefix, kind
	} else {
		g.bytes++
	}
	g.stmts = append(g.stmts, st)
	g.values = append(g.values, values)
	g.bytes += len(values)
}

func (g *insertGroup) sql() string {
	if len(g.stmts) == 1 {
		return g.stmts[0].Text
	}
	var b strings.Builder
	b.Grow(len(g.prefix) + 1 + g.bytes)
	b.WriteString(g.prefix)
	b.WriteByte(' ')
	for i, values := range g.values {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(values)
	}
	return b.String()
}

func splitInsertValues(sqlText string, dialect Dialect) (prefix, values string, ok bool) {
	kind := firstToken(sqlText)
	if kind != "INSERT" && kind != "REPLACE" {
		return "", "", false
	}
	at := indexKeyword(sqlText, "VALUES", dialect)
	if at < 0 || indexKeyword(sqlText[:at], "SELECT", dialect) >= 0 {
		return "", "", false
	}
	values = strings.TrimSpace(sqlText[at+6:])
	if !strings.HasPrefix(values, "(") || !onlyValueLists(values, dialect) {
		return "", "", false
	}
	return strings.TrimSpace(sqlText[:at+6]), values, true
}

func indexKeyword(sqlText, word string, dialect Dialect) int {
	quote := byte(0)
	depth := 0
	for i := 0; i < len(sqlText); i++ {
		ch := sqlText[i]
		if quote != 0 {
			if dialect == MySQL && quote != '`' && ch == '\\' {
				i++
				continue
			}
			if ch == quote {
				if i+1 < len(sqlText) && sqlText[i+1] == quote {
					i++
				} else {
					quote = 0
				}
			}
			continue
		}
		switch ch {
		case '\'', '"':
			quote = ch
		case '`':
			if dialect == MySQL {
				quote = ch
			}
		case '#':
			if dialect == MySQL {
				if j := strings.IndexByte(sqlText[i:], '\n'); j >= 0 {
					i += j
				} else {
					return -1
				}
			}
		case '-':
			if i+1 < len(sqlText) && sqlText[i+1] == '-' {
				if j := strings.IndexByte(sqlText[i:], '\n'); j >= 0 {
					i += j
				} else {
					return -1
				}
			}
		case '/':
			if i+1 < len(sqlText) && sqlText[i+1] == '*' {
				if j := strings.Index(sqlText[i+2:], "*/"); j >= 0 {
					i += j + 3
				} else {
					return -1
				}
			}
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		default:
			if depth == 0 && keywordAt(sqlText, i, word) {
				return i
			}
		}
	}
	return -1
}

func keywordAt(sqlText string, i int, word string) bool {
	n := len(word)
	if i+n > len(sqlText) || (i > 0 && isIdentByte(sqlText[i-1])) {
		return false
	}
	for j := 0; j < n; j++ {
		ch, want := sqlText[i+j], word[j]
		if ch != want && ch != want+32 {
			return false
		}
	}
	return i+n == len(sqlText) || !isIdentByte(sqlText[i+n])
}

func isIdentByte(ch byte) bool {
	return ch == '_' || ch == '$' || ch >= '0' && ch <= '9' ||
		ch >= 'A' && ch <= 'Z' || ch >= 'a' && ch <= 'z'
}

func onlyValueLists(values string, dialect Dialect) bool {
	i := skipSpaceAndComments(values, 0, dialect)
	if i >= len(values) || values[i] != '(' {
		return false
	}
	for i < len(values) {
		end := matchParen(values, i, dialect)
		if end < 0 {
			return false
		}
		i = skipSpaceAndComments(values, end+1, dialect)
		if i >= len(values) {
			return true
		}
		if values[i] != ',' {
			return false
		}
		i = skipSpaceAndComments(values, i+1, dialect)
	}
	return false
}

func skipSpaceAndComments(sqlText string, i int, dialect Dialect) int {
	for i < len(sqlText) {
		switch sqlText[i] {
		case ' ', '\t', '\r', '\n', '\f':
			i++
		case '#':
			if dialect != MySQL {
				return i
			}
			if j := strings.IndexByte(sqlText[i:], '\n'); j >= 0 {
				i += j + 1
			} else {
				return len(sqlText)
			}
		case '-':
			if i+1 < len(sqlText) && sqlText[i+1] == '-' {
				if j := strings.IndexByte(sqlText[i:], '\n'); j >= 0 {
					i += j + 1
					continue
				}
				return len(sqlText)
			}
			return i
		case '/':
			if i+1 < len(sqlText) && sqlText[i+1] == '*' {
				if j := strings.Index(sqlText[i+2:], "*/"); j >= 0 {
					i += j + 4
					continue
				}
				return len(sqlText)
			}
			return i
		default:
			return i
		}
	}
	return i
}

func matchParen(sqlText string, i int, dialect Dialect) int {
	if i >= len(sqlText) || sqlText[i] != '(' {
		return -1
	}
	quote := byte(0)
	depth := 0
	for i < len(sqlText) {
		ch := sqlText[i]
		if quote != 0 {
			if dialect == MySQL && quote != '`' && ch == '\\' {
				i += 2
				continue
			}
			if ch == quote {
				if i+1 < len(sqlText) && sqlText[i+1] == quote {
					i += 2
					continue
				}
				quote = 0
			}
			i++
			continue
		}
		switch ch {
		case '\'', '"':
			quote = ch
		case '`':
			if dialect == MySQL {
				quote = ch
			}
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		}
		i++
	}
	return -1
}

func firstToken(sqlText string) string {
	i, n := 0, len(sqlText)
	for i < n {
		switch sqlText[i] {
		case ' ', '\t', '\r', '\n':
			i++
		case '-':
			if i+1 < n && sqlText[i+1] == '-' {
				if j := strings.IndexByte(sqlText[i:], '\n'); j >= 0 {
					i += j + 1
					continue
				}
				return ""
			}
			return ""
		case '#':
			if j := strings.IndexByte(sqlText[i:], '\n'); j >= 0 {
				i += j + 1
				continue
			}
			return ""
		case '/':
			if i+1 < n && sqlText[i+1] == '*' {
				if j := strings.Index(sqlText[i+2:], "*/"); j >= 0 {
					i += j + 4
					continue
				}
				return ""
			}
			return ""
		default:
			start := i
			for i < n && ((sqlText[i] >= 'A' && sqlText[i] <= 'Z') || (sqlText[i] >= 'a' && sqlText[i] <= 'z') || sqlText[i] == '_') {
				i++
			}
			if start == i {
				return ""
			}
			return strings.ToUpper(sqlText[start:i])
		}
	}
	return ""
}

func txnControl(kind string) bool {
	switch kind {
	case "BEGIN", "COMMIT", "ROLLBACK", "START", "SAVEPOINT", "RELEASE", "END":
		return true
	default:
		return false
	}
}

func mysqlImplicitCommit(kind string) bool {
	switch kind {
	case "ALTER", "CREATE", "DROP", "RENAME", "TRUNCATE", "GRANT", "REVOKE",
		"LOCK", "UNLOCK", "LOAD", "PREPARE", "DEALLOCATE", "INSTALL", "UNINSTALL",
		"ANALYZE", "OPTIMIZE", "REPAIR", "FLUSH", "RESET":
		return true
	default:
		return false
	}
}

func truncate(value string) string {
	if len(value) <= 4096 {
		return value
	}
	return strings.ToValidUTF8(value[:4096], "") + "..."
}
