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
	"context"
	"time"

	"github.com/caoyingjunz/pixiu/pkg/controller/extension/sqlimport"
	"github.com/caoyingjunz/pixiu/pkg/types"
)

func (c *controller) CheckSQLImport(ctx context.Context, id int64, database string) error {
	if err := requireMySQLAdmin(ctx); err != nil {
		return err
	}
	if database != "" {
		if err := checkIdentifier("database", database); err != nil {
			return err
		}
	}
	_, _, err := c.connFor(ctx, id)
	return err
}

func (c *controller) RunSQLImport(ctx context.Context, id int64, database string, script *sqlimport.Script, progress sqlimport.ProgressFunc) (*types.SQLImportResult, error) {
	db, _, err := c.connFor(ctx, id)
	if err != nil {
		return nil, err
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, wrapMySQLErr(err)
	}
	if database != "" {
		if _, err := conn.ExecContext(ctx, "USE "+quoteIdent(database)); err != nil {
			_ = conn.Close()
			return nil, wrapMySQLErr(err)
		}
	}
	return sqlimport.Execute(ctx, conn, script,
		time.Duration(c.cc.SQLImport.StatementTimeoutSeconds)*time.Second, wrapMySQLErr, progress)
}
