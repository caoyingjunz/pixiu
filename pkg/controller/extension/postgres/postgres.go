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
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	apierrors "github.com/caoyingjunz/pixiu/api/server/errors"
	"github.com/caoyingjunz/pixiu/api/server/httputils"
	"github.com/caoyingjunz/pixiu/cmd/app/config"
	datasourcecontroller "github.com/caoyingjunz/pixiu/pkg/controller/datasource"
	"github.com/caoyingjunz/pixiu/pkg/controller/extension/sqlimport"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/types"
	_ "github.com/lib/pq"
)

type Interface interface {
	Ping(context.Context, int64) (*types.PostgresPing, error)
	// PingAdhoc 临时探测（不落库、不缓存连接），用于创建/编辑数据源前的连通性验证；
	// 仅管理员可调用：请求体可指定任意地址，属于认证后 SSRF 面，必须收敛权限。
	PingAdhoc(context.Context, int64, *types.PostgresSourceConfig) (*types.PostgresPing, error)
	Info(context.Context, int64) (*types.PostgresServerInfo, error)
	ListDatabases(context.Context, int64) ([]types.PostgresDatabase, error)
	ListDatabaseNames(context.Context, int64) ([]string, error)
	ListSchemas(context.Context, int64, string) ([]types.PostgresSchema, error)
	ListTables(context.Context, int64, string, string) ([]types.PostgresTable, error)
	ListTableNames(context.Context, int64, string, string) ([]types.PostgresTable, error)
	ListTableMetadata(context.Context, int64, string, string, types.TableMetadataOptions) ([]string, error)
	ListTablePage(context.Context, int64, string, string, types.PostgresTablePageOptions) (*types.PostgresTablePage, error)
	ExecuteSQL(context.Context, int64, *types.PostgresQueryRequest) (*types.PostgresQueryResult, error)
	SetParameter(context.Context, int64, *types.PostgresSetParameterRequest) (*types.PostgresSetParameterResult, error)
	ExecuteBatchSQL(context.Context, int64, *types.PostgresBatchRequest) (*types.PostgresBatchResult, error)
	CheckSQLImport(context.Context, int64, string) error
	RunSQLImport(context.Context, int64, string, *sqlimport.Script, sqlimport.ProgressFunc) (*types.SQLImportResult, error)
	WriteBackup(context.Context, int64, *types.PostgresBackupRequest, io.Writer) (*types.SQLBackupSummary, error)
	GetTableDetail(context.Context, int64, string, string, string) (*types.PostgresTableDetail, error)
	CreateTable(context.Context, int64, *types.PostgresCreateTableRequest) error
	AlterTable(context.Context, int64, *types.PostgresAlterTableRequest) error
	ListUsers(context.Context, int64) ([]types.PostgresUser, error)
	CreateUser(context.Context, int64, *types.PostgresCreateUserRequest) error
	DeleteUser(context.Context, int64, string) error
	GrantRole(context.Context, int64, *types.PostgresGrantRequest) error
	ListSlowQueries(ctx context.Context, id int64, opts types.PostgresSlowQueryOptions) (*types.PostgresSlowQueryList, error)
	ListSessions(context.Context, int64) ([]types.PostgresSession, error)
	CancelSession(context.Context, int64, int64, bool) error
}

const maxCachedConns = 64

type cached struct {
	db          *sql.DB
	version     int64
	fingerprint string
	last        time.Time
}
type controller struct {
	cc        config.Config
	factory   db.ShareDaoFactory
	mu        sync.Mutex
	conns     map[string]cached
	connLocks sync.Map
}

func New(c config.Config, f db.ShareDaoFactory) Interface {
	return &controller{cc: c, factory: f, conns: map[string]cached{}}
}
func requireAdmin(ctx context.Context) error {
	u, e := httputils.GetUserFromContext(ctx)
	if e != nil {
		return e
	}
	if u.Role != model.RoleRoot && u.Role != model.RoleAdmin {
		return apierrors.ErrForbidden
	}
	return nil
}

// sslModes 返回 sslmode 尝试顺序。lib/pq 不支持 prefer，
// 按“优先 SSL、失败回退明文”语义模拟为“先 require 后 disable”
func sslModes(mode string) []string {
	if mode == "" || mode == "prefer" {
		return []string{"require", "disable"}
	}
	return []string{mode}
}
func dsn(c *types.PostgresSourceConfig, mode string) string {
	port := c.NormalizePort()
	dbn := c.Database
	if dbn == "" {
		dbn = "postgres"
	}
	if mode == "" {
		mode = "require"
	}
	// lib/pq 的 key/value 格式不做 URL 解码，含特殊字符的密码等参数会解析失败，
	// 统一使用 URL 形式连接串，由 lib/pq 按 URL 规则解码
	q := url.Values{}
	q.Set("sslmode", mode)
	if c.ConnectTimeout > 0 {
		q.Set("connect_timeout", strconv.Itoa(c.ConnectTimeout))
	}
	if c.ApplicationName != "" {
		q.Set("application_name", c.ApplicationName)
	}
	u := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(c.UserName, c.Password),
		Host:     net.JoinHostPort(c.Host, strconv.Itoa(port)),
		Path:     "/" + dbn,
		RawQuery: q.Encode(),
	}
	return u.String()
}
func open(ctx context.Context, c *types.PostgresSourceConfig) (*sql.DB, error) {
	if strings.TrimSpace(c.Host) == "" || strings.TrimSpace(c.UserName) == "" {
		return nil, apierrors.NewError(fmt.Errorf("postgres host and user_name are required"), http.StatusBadRequest)
	}
	var lastErr error
	for _, mode := range sslModes(c.SSLMode) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		db, e := sql.Open("postgres", dsn(c, mode))
		if e != nil {
			return nil, e
		}
		// 连接池配置：保持足够的空闲连接，避免频繁创建 TCP 连接
		db.SetMaxIdleConns(10)
		db.SetMaxOpenConns(20)
		db.SetConnMaxLifetime(30 * time.Minute)
		db.SetConnMaxIdleTime(10 * time.Minute)
		pingCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		e = db.PingContext(pingCtx)
		cancel()
		if e == nil {
			return db, nil
		}
		db.Close()
		lastErr = e
	}
	return nil, apierrors.NewError(fmt.Errorf("postgres connection failed: %v", lastErr), http.StatusBadGateway)
}

// validatePostgresDatasource 校验数据源类型与外部直连约束，Ping/PingAdhoc 共用
func validatePostgresDatasource(object *model.Datasource) error {
	if object.Type != model.DatasourceTypeMiddleware || object.SubType != model.DatasourceSubTypePostgres {
		return apierrors.NewError(fmt.Errorf("datasource(%d) is not a postgres datasource", object.Id), http.StatusBadRequest)
	}
	if !object.External {
		return apierrors.NewError(fmt.Errorf("postgres datasource only supports external direct connection"), http.StatusBadRequest)
	}
	return nil
}

func (c *controller) conn(ctx context.Context, id int64) (*sql.DB, *types.PostgresSourceConfig, error) {
	return c.connTo(ctx, id, "")
}

func pgCacheKey(id int64, database string) string {
	return strconv.FormatInt(id, 10) + "/" + database
}

func (c *controller) connectionConfig(ctx context.Context, id int64, database string) (*model.Datasource, *types.PostgresSourceConfig, error) {
	o, cfg, e := datasourcecontroller.LoadDatasourceConfig(ctx, c.factory, id, validatePostgresDatasource)
	if e != nil {
		return nil, nil, e
	}
	if cfg.Postgres == nil {
		return nil, nil, apierrors.NewError(fmt.Errorf("missing postgres config"), http.StatusBadRequest)
	}
	p := *cfg.Postgres
	dbName := strings.TrimSpace(database)
	if dbName == "" {
		dbName = p.Database
		if dbName == "" {
			dbName = "postgres"
		}
	} else if err := pgCheckIdent("database", dbName); err != nil {
		return nil, nil, err
	}
	p.Database = dbName
	return o, &p, nil
}

// connTo 按库复用连接池，database 为空时使用数据源默认库。
func (c *controller) connTo(ctx context.Context, id int64, database string) (*sql.DB, *types.PostgresSourceConfig, error) {
	o, p, e := c.connectionConfig(ctx, id, database)
	if e != nil {
		return nil, nil, e
	}
	key := pgCacheKey(id, p.Database)
	fp := dsn(p, p.SSLMode)
	c.mu.Lock()
	if x, ok := c.conns[key]; ok && x.version == o.ResourceVersion && x.fingerprint == fp {
		x.last = time.Now()
		c.conns[key] = x
		c.mu.Unlock()
		return x.db, p, nil
	}
	c.mu.Unlock()

	// 仅串行同一数据源的建连；网络探测不占用全局缓存锁。
	lock, _ := c.connLocks.LoadOrStore(id, &sync.Mutex{})
	connLock := lock.(*sync.Mutex)
	connLock.Lock()
	defer connLock.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	// 排队期间配置可能更新，冷启动时重新读取，避免旧配置覆盖新连接池。
	o, p, e = c.connectionConfig(ctx, id, database)
	if e != nil {
		return nil, nil, e
	}
	key = pgCacheKey(id, p.Database)
	fp = dsn(p, p.SSLMode)
	idPrefix := strconv.FormatInt(id, 10) + "/"
	c.mu.Lock()
	var stale []*sql.DB
	for k, x := range c.conns {
		if strings.HasPrefix(k, idPrefix) && x.version != o.ResourceVersion {
			stale = append(stale, x.db)
			delete(c.conns, k)
		}
	}
	if x, ok := c.conns[key]; ok {
		if x.version == o.ResourceVersion && x.fingerprint == fp {
			x.last = time.Now()
			c.conns[key] = x
			c.mu.Unlock()
			for _, db := range stale {
				_ = db.Close()
			}
			return x.db, p, nil
		}
		stale = append(stale, x.db)
		delete(c.conns, key)
	}
	c.mu.Unlock()
	for _, db := range stale {
		_ = db.Close()
	}
	db, e := open(ctx, p)
	if e != nil {
		return nil, nil, e
	}
	c.mu.Lock()
	c.conns[key] = cached{db: db, version: o.ResourceVersion, fingerprint: fp, last: time.Now()}
	var evicted *sql.DB
	if len(c.conns) > maxCachedConns {
		oldestKey := key
		for k, x := range c.conns {
			if x.last.Before(c.conns[oldestKey].last) {
				oldestKey = k
			}
		}
		evicted = c.conns[oldestKey].db
		delete(c.conns, oldestKey)
	}
	c.mu.Unlock()
	if evicted != nil {
		_ = evicted.Close()
	}
	return db, p, nil
}
func (c *controller) Ping(ctx context.Context, id int64) (*types.PostgresPing, error) {
	db, p, e := c.conn(ctx, id)
	if e != nil {
		return nil, e
	}
	return ping(ctx, db, p), nil
}

// PingAdhoc 使用临时连接探测指定配置，探测完成后立即关闭连接。
// 仅管理员可调用：请求体可指定任意地址，属于认证后 SSRF 面，必须收敛权限。
func (c *controller) PingAdhoc(ctx context.Context, datasourceId int64, p *types.PostgresSourceConfig) (*types.PostgresPing, error) {
	if e := requireAdmin(ctx); e != nil {
		return nil, e
	}
	if datasourceId > 0 {
		var err error
		p, err = c.resolveAdhocConfig(ctx, datasourceId, p)
		if err != nil {
			return nil, err
		}
	}
	return c.pingAdhocConfig(ctx, p)
}

// resolveAdhocConfig 基于已保存数据源补全临时探测配置：校验类型/外部直连/归属，
// 请求未携带密码时回填服务端保存的密码。管理员校验由 PingAdhoc 入口完成。
func (c *controller) resolveAdhocConfig(ctx context.Context, datasourceId int64, p *types.PostgresSourceConfig) (*types.PostgresSourceConfig, error) {
	_, saved, e := datasourcecontroller.LoadDatasourceConfigForAdhoc(ctx, c.factory, datasourceId, validatePostgresDatasource, "PostgreSQL")
	if e != nil {
		return nil, e
	}
	if saved.Postgres == nil {
		return nil, apierrors.NewError(fmt.Errorf("invalid PostgreSQL datasource config"), http.StatusBadRequest)
	}
	if p == nil {
		p = &types.PostgresSourceConfig{}
	}
	if p.Password == "" {
		p.Password = saved.Postgres.Password
	}
	return p, nil
}

func (c *controller) pingAdhocConfig(ctx context.Context, p *types.PostgresSourceConfig) (*types.PostgresPing, error) {
	if p == nil {
		return nil, apierrors.NewError(fmt.Errorf("postgres config is required"), http.StatusBadRequest)
	}
	db, e := open(ctx, p)
	if e != nil {
		return nil, e
	}
	defer db.Close()
	return ping(ctx, db, p), nil
}

func ping(ctx context.Context, db *sql.DB, p *types.PostgresSourceConfig) *types.PostgresPing {
	ctx, cancel := pgOpContext(ctx)
	defer cancel()
	r := &types.PostgresPing{Address: p.DisplayAddress()}
	st := time.Now()
	// 与 MySQL 的短版本串保持一致，取 server_version 而非完整 version() 描述；
	// 用一次查询同时完成连通性校验与版本获取，省去单独的 Ping 往返。
	var version string
	if e := db.QueryRowContext(ctx, "select current_setting('server_version')").Scan(&version); e != nil {
		r.Message = e.Error()
		return r
	}
	r.Connected = true
	r.LatencyMs = time.Since(st).Milliseconds()
	r.Version = version
	return r
}

// pgScanOne 执行单值查询并忽略错误（概览指标允许部分缺失）
func pgScanOne(ctx context.Context, db *sql.DB, query string, dest ...any) {
	_ = db.QueryRowContext(ctx, query).Scan(dest...)
}

// pgQuerySlice 执行查询并将每行扫描为 T，收敛 List* 的 rows.Next/Scan 重复模板
func pgQuerySlice[T any](ctx context.Context, db *sql.DB, query string, scan func(*sql.Rows) (T, error), args ...any) ([]T, error) {
	rows, e := db.QueryContext(ctx, query, args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		x, e := scan(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, x)
	}
	return out, rows.Err()
}
func (c *controller) Info(ctx context.Context, id int64) (*types.PostgresServerInfo, error) {
	db, _, e := c.conn(ctx, id)
	if e != nil {
		return nil, e
	}
	r := &types.PostgresServerInfo{}

	const infoSQL = `
select current_setting('server_version'),
       extract(epoch from now()-pg_postmaster_start_time())::bigint,
       a.connections,
       (select setting::bigint from pg_settings where name='max_connections'),
       a.active_sessions, a.idle_sessions, a.waiting_sessions, a.idle_in_tx_sessions,
       d.database_count, d.user_database_count, ds.data_size_bytes,
       pg_is_in_recovery(),
       s.hit, s.read, s.total_transactions, s.temp_files, s.temp_bytes, s.deadlocks,
       (select count(*) from pg_locks where not granted),
       (select count(distinct kl.pid)
          from pg_locks bl
          join pg_locks kl on kl.locktype=bl.locktype
           and kl.database is not distinct from bl.database
           and kl.relation is not distinct from bl.relation
           and kl.page is not distinct from bl.page
           and kl.tuple is not distinct from bl.tuple
           and kl.virtualxid is not distinct from bl.virtualxid
           and kl.transactionid is not distinct from bl.transactionid
           and kl.classid is not distinct from bl.classid
           and kl.objid is not distinct from bl.objid
           and kl.objsubid is not distinct from bl.objsubid
           and kl.pid<>bl.pid
         where not bl.granted and kl.granted),
       pg_size_bytes(current_setting('shared_buffers')),
       pg_size_bytes(current_setting('effective_cache_size')),
       (select exists(select 1 from pg_extension where extname='pg_stat_statements'))
from (select count(*) as connections,
             count(*) filter (where state='active') as active_sessions,
             count(*) filter (where state='idle') as idle_sessions,
             count(*) filter (where wait_event is not null) as waiting_sessions,
             count(*) filter (where state='idle in transaction') as idle_in_tx_sessions
      from pg_stat_activity) a,
     (select count(*) filter (where datallowconn) as database_count,
             count(*) filter (where not datistemplate) as user_database_count
      from pg_database) d,
     (select coalesce(sum(pg_database_size(datname)), 0) as data_size_bytes
      from pg_database
      where datallowconn and has_database_privilege(datname,'CONNECT')) ds,
     (select coalesce(sum(blks_hit),0) as hit,
             coalesce(sum(blks_read),0) as read,
             coalesce(sum(xact_commit),0)+coalesce(sum(xact_rollback),0) as total_transactions,
             coalesce(sum(temp_files),0) as temp_files,
             coalesce(sum(temp_bytes),0) as temp_bytes,
             coalesce(sum(deadlocks),0) as deadlocks
      from pg_stat_database) s`
	var hit, read int64
	if err := db.QueryRowContext(ctx, infoSQL).Scan(
		&r.Version, &r.UptimeSeconds, &r.Connections, &r.MaxConnections,
		&r.ActiveSessions, &r.IdleSessions, &r.WaitingSessions, &r.IdleInTxSessions,
		&r.DatabaseCount, &r.UserDatabaseCount, &r.DataSizeBytes,
		&r.InRecovery,
		&hit, &read, &r.TotalTransactions, &r.TempFiles, &r.TempBytes, &r.Deadlocks,
		&r.BlockedSessions, &r.BlockingSessions,
		&r.SharedBuffersBytes, &r.EffectiveCacheBytes,
		&r.PgStatStatements,
	); err != nil {
		return nil, wrapPgErr(err)
	}
	if hit+read > 0 {
		r.CacheHitRatio = float64(hit) / float64(hit+read) * 100
	}
	if r.UptimeSeconds > 0 {
		r.TPS = math.Round(float64(r.TotalTransactions)/float64(r.UptimeSeconds)*10) / 10
	}

	if r.PgStatStatements {
		if e := db.QueryRowContext(ctx, "select count(*) from pg_stat_statements where mean_exec_time>1000").Scan(&r.SlowQueries); e != nil {
			pgScanOne(ctx, db, "select count(*) from pg_stat_statements where mean_time>1000", &r.SlowQueries)
		}
	}
	if r.Version == "" {
		return nil, apierrors.NewError(fmt.Errorf("postgres instance info query failed, connection may be stale"), http.StatusBadGateway)
	}
	return r, nil
}

const pgVisibleDatabasesSQL = " from pg_database where datallowconn and has_database_privilege(datname,'CONNECT') order by datname"

func (c *controller) ListDatabaseNames(ctx context.Context, id int64) ([]string, error) {
	db, _, err := c.conn(ctx, id)
	if err != nil {
		return nil, err
	}
	names, err := pgQuerySlice(ctx, db, "select datname"+pgVisibleDatabasesSQL, func(r *sql.Rows) (string, error) {
		var name string
		err := r.Scan(&name)
		return name, err
	})
	if err != nil {
		return nil, wrapPgErr(err)
	}
	return names, nil
}

func (c *controller) ListDatabases(ctx context.Context, id int64) ([]types.PostgresDatabase, error) {
	db, _, e := c.conn(ctx, id)
	if e != nil {
		return nil, e
	}
	// pg_database_size 需要 CONNECT；无权限的库会让整条查询失败，下拉变成无数据。
	out, err := pgQuerySlice(ctx, db, "select datname,pg_get_userbyid(datdba),pg_database_size(datname),pg_encoding_to_char(encoding),datcollate"+pgVisibleDatabasesSQL, func(r *sql.Rows) (types.PostgresDatabase, error) {
		var x types.PostgresDatabase
		e := r.Scan(&x.Name, &x.Owner, &x.SizeBytes, &x.Encoding, &x.Collation)
		return x, e
	})
	if err != nil {
		return nil, wrapPgErr(err)
	}
	return out, nil
}
func (c *controller) ListSchemas(ctx context.Context, id int64, dbn string) ([]types.PostgresSchema, error) {
	db, _, e := c.connTo(ctx, id, dbn)
	if e != nil {
		return nil, e
	}
	out, err := pgQuerySlice(ctx, db, "select schema_name,coalesce(schema_owner,'') from information_schema.schemata where schema_name not like 'pg_%' and schema_name <> 'information_schema' order by schema_name", func(r *sql.Rows) (types.PostgresSchema, error) {
		var x types.PostgresSchema
		e := r.Scan(&x.Name, &x.Owner)
		return x, e
	})
	if err != nil {
		return nil, wrapPgErr(err)
	}
	return out, nil
}
func (c *controller) ListTables(ctx context.Context, id int64, dbn, schema string) ([]types.PostgresTable, error) {
	db, _, e := c.connTo(ctx, id, dbn)
	if e != nil {
		return nil, e
	}
	return listPostgresTables(ctx, db, schema)
}

func listPostgresTables(ctx context.Context, db *sql.DB, schema string) ([]types.PostgresTable, error) {
	ctx, cancel := pgQueryContext(ctx)
	defer cancel()

	out, err := pgQuerySlice(ctx, db, `
		select n.nspname, c.relname,
			case c.relkind when 'r' then 'table' when 'v' then 'view'
				when 'm' then 'materialized_view' when 'S' then 'sequence' end,
			`+pgTableSizeSQL+`,
			pg_get_userbyid(c.relowner), coalesce(obj_description(c.oid, 'pg_class'), ''),
			`+pgTableRowsSQL+`
		from pg_class c join pg_namespace n on n.oid = c.relnamespace
		where n.nspname = $1 and c.relkind in ('r', 'v', 'm', 'S')
		order by c.relname`, func(r *sql.Rows) (types.PostgresTable, error) {
		var table types.PostgresTable
		err := r.Scan(&table.Schema, &table.Name, &table.Type, &table.SizeBytes, &table.Owner, &table.Comment, &table.Rows)
		return table, err
	}, schema)
	if err != nil {
		return nil, wrapPgErr(err)
	}
	return out, nil
}

func (c *controller) ListTableNames(ctx context.Context, id int64, dbn, schema string) ([]types.PostgresTable, error) {
	db, _, err := c.connTo(ctx, id, dbn)
	if err != nil {
		return nil, err
	}
	ctx, cancel := pgOpContext(ctx)
	defer cancel()
	out, err := pgQuerySlice(ctx, db, `
		select n.nspname, c.relname,
			case c.relkind when 'r' then 'table' when 'v' then 'view'
				when 'm' then 'materialized_view' when 'S' then 'sequence' end
		from pg_catalog.pg_class c
		join pg_catalog.pg_namespace n on n.oid = c.relnamespace
		where c.relkind in ('r', 'v', 'm', 'S')
			and n.nspname not like 'pg_%'
			and n.nspname <> 'information_schema'
			and ($1 = '' or n.nspname = $1)
		order by n.nspname, c.relname`, func(r *sql.Rows) (types.PostgresTable, error) {
		var table types.PostgresTable
		err := r.Scan(&table.Schema, &table.Name, &table.Type)
		return table, err
	}, schema)
	if err != nil {
		return nil, wrapPgErr(err)
	}
	return out, nil
}

func (c *controller) ListSessions(ctx context.Context, id int64) ([]types.PostgresSession, error) {
	db, _, e := c.conn(ctx, id)
	if e != nil {
		return nil, e
	}
	return pgQuerySlice(ctx, db, "select pid,coalesce(usename,''),coalesce(client_addr::text,''),coalesce(datname,''),coalesce(application_name,''),coalesce(state,''),coalesce(wait_event,''),coalesce(query_start::text,''),coalesce(extract(epoch from now()-query_start),0),coalesce(query,'') from pg_stat_activity where pid<>pg_backend_pid() order by query_start desc nulls last", func(r *sql.Rows) (types.PostgresSession, error) {
		var x types.PostgresSession
		e := r.Scan(&x.PID, &x.User, &x.ClientAddr, &x.Database, &x.Application, &x.State, &x.WaitEvent, &x.QueryStart, &x.DurationSeconds, &x.Query)
		return x, e
	})
}
func (c *controller) CancelSession(ctx context.Context, id, pid int64, terminate bool) error {
	if e := requireAdmin(ctx); e != nil {
		return e
	}
	db, _, e := c.conn(ctx, id)
	if e != nil {
		return e
	}
	fn := "pg_cancel_backend"
	if terminate {
		fn = "pg_terminate_backend"
	}
	var ok bool
	e = db.QueryRowContext(ctx, "select "+fn+"($1)", pid).Scan(&ok)
	return e
}
