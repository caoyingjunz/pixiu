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

package redis

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	goredis "github.com/redis/go-redis/v9"

	apierrors "github.com/caoyingjunz/pixiu/api/server/errors"
	"github.com/caoyingjunz/pixiu/pkg/types"
)

const (
	scanCursorEnd           = "0"
	clusterScanCursorPrefix = "c1:"
	clusterScanMaxHops      = 64
)

// clusterMaster 集群中的一台主节点
type clusterMaster struct {
	addr   string
	client *goredis.Client
}

// asClusterClient 判断当前客户端是否为集群客户端（standalone/sentinel 返回 false）
func asClusterClient(client goredis.UniversalClient) (*goredis.ClusterClient, bool) {
	cc, ok := client.(*goredis.ClusterClient)
	return cc, ok
}

// collectClusterMasters 收集集群所有主节点并按地址排序，保证多节点聚合结果顺序稳定
func collectClusterMasters(ctx context.Context, cc *goredis.ClusterClient) ([]clusterMaster, error) {
	var mu sync.Mutex
	masters := make([]clusterMaster, 0, 3)
	err := cc.ForEachMaster(ctx, func(_ context.Context, node *goredis.Client) error {
		mu.Lock()
		masters = append(masters, clusterMaster{addr: node.Options().Addr, client: node})
		mu.Unlock()
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(masters, func(i, j int) bool { return masters[i].addr < masters[j].addr })
	return masters, nil
}

// ---------- 集群 SCAN 复合游标 ----------

type clusterScanNodeState struct {
	Addr   string `json:"a"`
	Cursor uint64 `json:"c"`
}

type clusterScanCursorState struct {
	Version int                    `json:"v"`
	Nodes   []clusterScanNodeState `json:"n"`
}

func encodeClusterScanCursor(nodes []clusterScanNodeState) string {
	if len(nodes) == 0 {
		return scanCursorEnd
	}
	payload, err := json.Marshal(clusterScanCursorState{Version: 1, Nodes: nodes})
	if err != nil {
		return scanCursorEnd
	}
	return clusterScanCursorPrefix + base64.RawURLEncoding.EncodeToString(payload)
}

func decodeClusterScanCursor(cursor string) ([]clusterScanNodeState, error) {
	cursor = strings.TrimSpace(cursor)
	if cursor == "" || cursor == scanCursorEnd {
		return nil, nil
	}
	if !strings.HasPrefix(cursor, clusterScanCursorPrefix) {
		return nil, fmt.Errorf("invalid redis cluster scan cursor")
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(cursor, clusterScanCursorPrefix))
	if err != nil {
		return nil, fmt.Errorf("invalid redis cluster scan cursor")
	}
	var state clusterScanCursorState
	if err = json.Unmarshal(raw, &state); err != nil || state.Version != 1 {
		return nil, fmt.Errorf("invalid redis cluster scan cursor")
	}
	return state.Nodes, nil
}

func parseSingleCursor(cursor string) (uint64, error) {
	cursor = strings.TrimSpace(cursor)
	if cursor == "" || cursor == scanCursorEnd {
		return 0, nil
	}
	value, err := strconv.ParseUint(cursor, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid redis scan cursor")
	}
	return value, nil
}

// loadKeyItems 批量读取 key 的 TYPE / TTL（pipeline 按 key slot 路由，集群下同样适用）
func loadKeyItems(ctx context.Context, client goredis.UniversalClient, batch []string) ([]types.RedisKeyItem, error) {
	items := make([]types.RedisKeyItem, 0, len(batch))
	if len(batch) == 0 {
		return items, nil
	}
	pipe := client.Pipeline()
	typeCmds := make([]*goredis.StatusCmd, len(batch))
	ttlCmds := make([]*goredis.DurationCmd, len(batch))
	for i, key := range batch {
		typeCmds[i] = pipe.Type(ctx, key)
		ttlCmds[i] = pipe.TTL(ctx, key)
	}
	if _, err := pipe.Exec(ctx); err != nil {
		return nil, err
	}
	for i, key := range batch {
		item := types.RedisKeyItem{Key: key, Type: "unknown", TTL: -1}
		if t, err := typeCmds[i].Result(); err == nil {
			item.Type = t
		}
		if ttl, err := ttlCmds[i].Result(); err == nil {
			item.TTL = int64(ttl.Seconds())
			if ttl < 0 {
				item.TTL = int64(ttl) // -1 永不过期 / -2 不存在
			}
		}
		items = append(items, item)
	}
	return items, nil
}

// scanClusterKeys 逐主节点 SCAN：复合游标记录每个节点各自的游标，
// 单节点游标归零后推进到下一个主节点，全部归零才返回结束游标。
func scanClusterKeys(ctx context.Context, cc *goredis.ClusterClient, cursor, node, match string, count int64) (*types.RedisScanResult, error) {
	cursor = strings.TrimSpace(cursor)
	node = strings.TrimSpace(node)
	initial := cursor == "" || cursor == scanCursorEnd
	pending, err := decodeClusterScanCursor(cursor)
	if err != nil {
		return nil, apierrors.NewError(err, http.StatusBadRequest)
	}

	masters, err := collectClusterMasters(ctx, cc)
	if err != nil {
		return nil, wrapRedisErr(err)
	}
	if len(masters) == 0 {
		return &types.RedisScanResult{Cursor: scanCursorEnd, Keys: []types.RedisKeyItem{}}, nil
	}
	byAddr := make(map[string]*goredis.Client, len(masters))
	for _, m := range masters {
		byAddr[m.addr] = m.client
	}
	if node != "" {
		if _, ok := byAddr[node]; !ok {
			return nil, apierrors.NewError(fmt.Errorf("redis master node(%s) not found in cluster", node), http.StatusBadRequest)
		}
	}

	if initial {
		pending = make([]clusterScanNodeState, 0, len(masters))
		if node != "" {
			pending = append(pending, clusterScanNodeState{Addr: node})
		} else {
			for _, m := range masters {
				pending = append(pending, clusterScanNodeState{Addr: m.addr})
			}
		}
	} else if len(pending) == 0 {
		return &types.RedisScanResult{Cursor: scanCursorEnd, Keys: []types.RedisKeyItem{}}, nil
	} else if node != "" {
		// 指定节点扫描：游标仅保留该节点状态；游标里没有该节点（切换节点/拓扑变化）时从该节点游标 0 开始
		active := make([]clusterScanNodeState, 0, 1)
		for _, st := range pending {
			if st.Addr == node {
				active = append(active, st)
			}
		}
		if len(active) == 0 {
			active = append(active, clusterScanNodeState{Addr: node})
		}
		pending = active
	} else {
		active := make([]clusterScanNodeState, 0, len(pending))
		for _, st := range pending {
			if _, ok := byAddr[st.Addr]; ok {
				active = append(active, st)
			}
		}
		if len(active) == 0 {
			// 游标中的主节点已不在集群（拓扑变化/主从切换），从当前主节点重新开始，避免静默漏扫
			for _, m := range masters {
				active = append(active, clusterScanNodeState{Addr: m.addr})
			}
		}
		pending = active
	}

	var collected []string
	hops := 0
	for len(pending) > 0 && hops < clusterScanMaxHops {
		hops++
		st := &pending[0]
		node := byAddr[st.Addr]
		batch, next, scanErr := node.Scan(ctx, st.Cursor, match, count).Result()
		if scanErr != nil {
			return nil, wrapRedisErr(fmt.Errorf("node %s: %w", st.Addr, scanErr))
		}
		if next == 0 {
			pending = pending[1:]
		} else {
			st.Cursor = next
		}
		if len(batch) > 0 {
			collected = batch
			break
		}
	}

	items, err := loadKeyItems(ctx, cc, collected)
	if err != nil {
		return nil, wrapRedisErr(err)
	}
	return &types.RedisScanResult{Cursor: encodeClusterScanCursor(pending), Keys: items}, nil
}

// ---------- 集群批量删除 ----------

// deleteClusterKeys 按 key 逐条管道删除：ClusterClient 会自动按各 key 的 slot 路由，
// 避免一条 DEL 带跨 slot key 触发 CROSSSLOT。
func deleteClusterKeys(ctx context.Context, client goredis.UniversalClient, keys []string) (int64, error) {
	pipe := client.Pipeline()
	cmds := make([]*goredis.IntCmd, len(keys))
	for i, key := range keys {
		cmds[i] = pipe.Del(ctx, key)
	}
	if _, err := pipe.Exec(ctx); err != nil {
		return 0, err
	}
	var total int64
	for _, cmd := range cmds {
		n, err := cmd.Result()
		if err != nil {
			return 0, err
		}
		total += n
	}
	return total, nil
}

// ---------- 集群 PING ----------

func pingClusterClient(ctx context.Context, cc *goredis.ClusterClient, cfg *types.RedisSourceConfig) *types.RedisPing {
	result := &types.RedisPing{Address: cfg.DisplayAddress(), DB: cfg.DB}
	ctx, cancel := opContext(ctx)
	defer cancel()

	var mu sync.Mutex
	nodes := make([]types.RedisPingNode, 0, 3)
	forEachErr := cc.ForEachMaster(ctx, func(nctx context.Context, node *goredis.Client) error {
		addr := node.Options().Addr
		nodeCtx, nodeCancel := context.WithTimeout(nctx, redisOpTimeout)
		defer nodeCancel()

		item := types.RedisPingNode{Address: addr}
		start := time.Now()
		if err := node.Ping(nodeCtx).Err(); err != nil {
			item.Message = err.Error()
		} else {
			item.Connected = true
			item.LatencyMs = time.Since(start).Milliseconds()
			if info, err := node.Info(nodeCtx, "server").Result(); err == nil {
				item.Version = parseRedisVersion(info)
			}
		}
		mu.Lock()
		nodes = append(nodes, item)
		mu.Unlock()
		return nil
	})
	if forEachErr != nil {
		result.Message = fmt.Sprintf("failed to load cluster masters: %v", forEachErr)
		return result
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].Address < nodes[j].Address })
	result.Nodes = nodes
	if len(nodes) == 0 {
		result.Message = "no redis master found in cluster"
		return result
	}

	okCount := 0
	var maxLatency int64
	failures := make([]string, 0)
	for _, n := range nodes {
		if n.Connected {
			okCount++
			if n.LatencyMs > maxLatency {
				maxLatency = n.LatencyMs
			}
			if result.Version == "" && n.Version != "" {
				result.Version = n.Version
			}
			continue
		}
		failures = append(failures, fmt.Sprintf("%s: %s", n.Address, n.Message))
	}
	result.LatencyMs = maxLatency
	if okCount == len(nodes) {
		result.Connected = true
		return result
	}
	result.Message = fmt.Sprintf(
		"%d/%d master nodes unreachable: %s", len(nodes)-okCount, len(nodes), strings.Join(failures, "; "),
	)
	return result
}

// ---------- 集群 INFO 聚合 ----------

func buildRedisInfo(raw string, dbSize int64) *types.RedisInfo {
	return &types.RedisInfo{
		RedisVersion:           parseRedisVersion(raw),
		RedisMode:              parseInfoField(raw, "redis_mode"),
		OS:                     parseInfoField(raw, "os"),
		UsedMemoryHuman:        parseInfoField(raw, "used_memory_human"),
		UptimeInSeconds:        parseInfoInt(raw, "uptime_in_seconds"),
		ConnectedClients:       parseInfoInt(raw, "connected_clients"),
		KeyspaceHits:           parseInfoInt(raw, "keyspace_hits"),
		KeyspaceMisses:         parseInfoInt(raw, "keyspace_misses"),
		TotalKeys:              dbSize,
		UsedMemory:             parseInfoInt(raw, "used_memory"),
		UsedMemoryRss:          parseInfoInt(raw, "used_memory_rss"),
		UsedMemoryPeak:         parseInfoInt(raw, "used_memory_peak"),
		UsedMemoryLua:          parseInfoInt(raw, "used_memory_lua"),
		MaxMemory:              parseInfoInt(raw, "maxmemory"),
		MaxMemoryHuman:         parseInfoField(raw, "maxmemory_human"),
		MaxMemoryPolicy:        parseInfoField(raw, "maxmemory_policy"),
		TotalSystemMemory:      parseInfoInt(raw, "total_system_memory"),
		TotalSystemMemoryHuman: parseInfoField(raw, "total_system_memory_human"),
		MemFragmentation:       parseInfoFloat(raw, "mem_fragmentation_ratio"),
		TotalCommands:          parseInfoInt(raw, "total_commands_processed"),
		InstantaneousOps:       parseInfoInt(raw, "instantaneous_ops_per_sec"),
		EvictedKeys:            parseInfoInt(raw, "evicted_keys"),
		ExpiredKeys:            parseInfoInt(raw, "expired_keys"),

		// 连接
		BlockedClients: parseInfoInt(raw, "blocked_clients"),
		RejectedConns:  parseInfoInt(raw, "rejected_connections"),

		// 持久化
		RdbLastSaveStatus: parseInfoField(raw, "rdb_last_bgsave_status"),
		RdbLastSaveTime:   parseInfoInt(raw, "rdb_last_save_time"),
		AofEnabled:        parseInfoInt(raw, "aof_enabled"),

		// 复制
		Role:            parseInfoField(raw, "role"),
		ConnectedSlaves: parseInfoInt(raw, "connected_slaves"),

		// Keyspace 各 DB 分布
		KeyspaceDBs: parseKeyspaceDBs(raw),
	}
}

type clusterNodeInfoResult struct {
	addr string
	info *types.RedisInfo
	err  error
}

// infoClusterClient 在所有主节点上采集 INFO + DBSIZE 并汇总；个别节点不可达时仍返回其余节点汇总，
// 并在 Nodes 中标记失败节点。
func infoClusterClient(ctx context.Context, cc *goredis.ClusterClient) (*types.RedisInfo, error) {
	var mu sync.Mutex
	results := make([]clusterNodeInfoResult, 0, 3)
	forEachErr := cc.ForEachMaster(ctx, func(nctx context.Context, node *goredis.Client) error {
		addr := node.Options().Addr
		pipe := node.Pipeline()
		infoCmd := pipe.Info(nctx)
		dbSizeCmd := pipe.DBSize(nctx)
		_, execErr := pipe.Exec(nctx)
		res := clusterNodeInfoResult{addr: addr}
		if execErr != nil {
			res.err = execErr
		} else {
			raw, err1 := infoCmd.Result()
			dbSize, err2 := dbSizeCmd.Result()
			switch {
			case err1 != nil:
				res.err = err1
			case err2 != nil:
				res.err = err2
			default:
				res.info = buildRedisInfo(raw, dbSize)
			}
		}
		mu.Lock()
		results = append(results, res)
		mu.Unlock()
		return nil
	})
	if forEachErr != nil {
		return nil, wrapRedisErr(forEachErr)
	}
	if len(results) == 0 {
		return nil, apierrors.NewError(fmt.Errorf("no redis master found in cluster"), http.StatusBadGateway)
	}
	sort.Slice(results, func(i, j int) bool { return results[i].addr < results[j].addr })

	agg := &types.RedisInfo{RedisMode: "cluster", Role: "master"}
	nodes := make([]types.RedisNodeInfo, 0, len(results))
	dbAgg := make(map[string]*types.RedisKeyspaceDB)
	ttlWeight := make(map[string]int64)

	var (
		okCount      int
		firstErr     error
		firstInfo    *types.RedisInfo
		minUptime    int64
		hasUptime    bool
		rbdSaveMax   int64
		rdbStatus    string
		hasRdbStatus bool
		maxMemSum    int64
		anyUnlimited bool
		versionFirst string
		systemMemSum int64
	)
	for _, r := range results {
		if r.err != nil {
			if firstErr == nil {
				firstErr = r.err
			}
			nodes = append(nodes, types.RedisNodeInfo{Address: r.addr, Error: r.err.Error()})
			continue
		}
		okCount++
		ni := r.info
		if firstInfo == nil {
			firstInfo = ni
		}
		nodes = append(nodes, types.RedisNodeInfo{
			Address:             r.addr,
			Role:                ni.Role,
			Version:             ni.RedisVersion,
			RedisMode:           ni.RedisMode,
			UptimeInSeconds:     ni.UptimeInSeconds,
			TotalKeys:           ni.TotalKeys,
			UsedMemory:          ni.UsedMemory,
			UsedMemoryHuman:     ni.UsedMemoryHuman,
			MaxMemory:           ni.MaxMemory,
			MaxMemoryHuman:      ni.MaxMemoryHuman,
			MaxMemoryPolicy:     ni.MaxMemoryPolicy,
			ConnectedClients:    ni.ConnectedClients,
			ConnectedSlaves:     ni.ConnectedSlaves,
			MemFragmentation:    ni.MemFragmentation,
			AofEnabled:          ni.AofEnabled,
			RdbLastBgsaveStatus: ni.RdbLastSaveStatus,
		})

		agg.TotalKeys += ni.TotalKeys
		agg.UsedMemory += ni.UsedMemory
		agg.UsedMemoryRss += ni.UsedMemoryRss
		agg.UsedMemoryPeak += ni.UsedMemoryPeak
		agg.UsedMemoryLua += ni.UsedMemoryLua
		agg.TotalCommands += ni.TotalCommands
		agg.InstantaneousOps += ni.InstantaneousOps
		agg.EvictedKeys += ni.EvictedKeys
		agg.ExpiredKeys += ni.ExpiredKeys
		agg.ConnectedClients += ni.ConnectedClients
		agg.BlockedClients += ni.BlockedClients
		agg.RejectedConns += ni.RejectedConns
		agg.KeyspaceHits += ni.KeyspaceHits
		agg.KeyspaceMisses += ni.KeyspaceMisses
		agg.ConnectedSlaves += ni.ConnectedSlaves
		systemMemSum += ni.TotalSystemMemory

		if ni.MaxMemory <= 0 {
			anyUnlimited = true
		} else {
			maxMemSum += ni.MaxMemory
		}
		if !hasUptime || ni.UptimeInSeconds < minUptime {
			minUptime = ni.UptimeInSeconds
			hasUptime = true
		}
		if ni.RdbLastSaveTime > rbdSaveMax {
			rbdSaveMax = ni.RdbLastSaveTime
		}
		if ni.RdbLastSaveStatus != "" {
			hasRdbStatus = true
			if ni.RdbLastSaveStatus != "ok" && rdbStatus == "" {
				rdbStatus = ni.RdbLastSaveStatus
			}
		}
		if ni.AofEnabled > 0 {
			agg.AofEnabled = 1
		}
		if ni.RedisVersion != "" && versionFirst == "" {
			versionFirst = ni.RedisVersion
		}
		for _, db := range ni.KeyspaceDBs {
			cur, ok := dbAgg[db.DB]
			if !ok {
				copied := db
				dbAgg[db.DB] = &copied
			} else {
				cur.Keys += db.Keys
				cur.Expires += db.Expires
			}
			ttlWeight[db.DB] += db.AvgTTL * db.Keys
		}
	}

	if okCount == 0 {
		return nil, wrapRedisErr(fmt.Errorf("all redis master nodes unreachable: %v", firstErr))
	}

	agg.Nodes = nodes
	agg.UptimeInSeconds = minUptime
	agg.RdbLastSaveTime = rbdSaveMax
	if hasRdbStatus {
		if rdbStatus == "" {
			rdbStatus = "ok"
		}
		agg.RdbLastSaveStatus = rdbStatus
	}
	agg.RedisVersion = versionFirst
	if firstInfo != nil {
		agg.RedisMode = firstInfo.RedisMode
		if agg.RedisMode == "" {
			agg.RedisMode = "cluster"
		}
		agg.OS = firstInfo.OS
		agg.MaxMemoryPolicy = firstInfo.MaxMemoryPolicy
	}
	if anyUnlimited {
		agg.MaxMemory = 0
		agg.MaxMemoryHuman = ""
	} else {
		agg.MaxMemory = maxMemSum
		agg.MaxMemoryHuman = formatRedisHumanBytes(maxMemSum)
	}
	agg.TotalSystemMemory = systemMemSum
	agg.TotalSystemMemoryHuman = formatRedisHumanBytes(systemMemSum)
	agg.UsedMemoryHuman = formatRedisHumanBytes(agg.UsedMemory)
	if agg.UsedMemory > 0 {
		agg.MemFragmentation = float64(agg.UsedMemoryRss) / float64(agg.UsedMemory)
	}
	agg.KeyspaceDBs = make([]types.RedisKeyspaceDB, 0, len(dbAgg))
	for _, db := range dbAgg {
		if db.Keys > 0 {
			db.AvgTTL = ttlWeight[db.DB] / db.Keys
		} else {
			db.AvgTTL = 0
		}
		agg.KeyspaceDBs = append(agg.KeyspaceDBs, *db)
	}
	sort.Slice(agg.KeyspaceDBs, func(i, j int) bool { return agg.KeyspaceDBs[i].DB < agg.KeyspaceDBs[j].DB })
	return agg, nil
}

// formatRedisHumanBytes 生成与 Redis INFO 的 *_human 字段风格一致的可读字节数
func formatRedisHumanBytes(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%dB", n)
	}
	units := []string{"K", "M", "G", "T", "P"}
	value := float64(n)
	for _, unit := range units {
		value /= 1024
		if value < 1024 {
			return fmt.Sprintf("%.2f%s", value, unit)
		}
	}
	return fmt.Sprintf("%.2fE", value/1024)
}

// ---------- 集群 CONFIG ----------

func listConfigCluster(ctx context.Context, cc *goredis.ClusterClient) ([]types.RedisConfigItem, error) {
	masters, err := collectClusterMasters(ctx, cc)
	if err != nil {
		return nil, wrapRedisAdminCmdErr(err, "读取配置")
	}
	if len(masters) == 0 {
		return nil, apierrors.NewError(fmt.Errorf("no redis master found in cluster"), http.StatusBadGateway)
	}
	valuesByNode := make([]map[string]string, len(masters))
	nameSet := make(map[string]struct{})
	for i, m := range masters {
		raw, getErr := m.client.ConfigGet(ctx, "*").Result()
		if getErr != nil {
			return nil, wrapRedisAdminCmdErr(fmt.Errorf("node %s: %w", m.addr, getErr), "读取配置")
		}
		valuesByNode[i] = raw
		for name := range raw {
			nameSet[name] = struct{}{}
		}
	}
	names := make([]string, 0, len(nameSet))
	for name := range nameSet {
		names = append(names, name)
	}
	sort.Strings(names)

	items := make([]types.RedisConfigItem, 0, len(names))
	for _, name := range names {
		nodeValues := make(map[string]string, len(masters))
		distinct := make([]string, 0, len(masters))
		seen := make(map[string]struct{}, len(masters))
		for i, m := range masters {
			v := valuesByNode[i][name]
			nodeValues[m.addr] = v
			if _, ok := seen[v]; !ok {
				seen[v] = struct{}{}
				distinct = append(distinct, v)
			}
		}
		item := types.RedisConfigItem{Name: name, Value: strings.Join(distinct, " | ")}
		if len(distinct) > 1 {
			sort.Strings(distinct)
			item.Value = strings.Join(distinct, " | ")
			item.Inconsistent = true
			item.NodeValues = nodeValues
		}
		items = append(items, item)
	}
	return items, nil
}

type appliedConfigNode struct {
	master   clusterMaster
	oldValue string
}

// setConfigCluster 将 CONFIG SET 下发到每个主节点；若某节点失败，尽力回滚已成功节点并返回错误
func setConfigCluster(ctx context.Context, cc *goredis.ClusterClient, name, value string) error {
	masters, err := collectClusterMasters(ctx, cc)
	if err != nil {
		return wrapRedisAdminCmdErr(err, "修改配置")
	}
	if len(masters) == 0 {
		return apierrors.NewError(fmt.Errorf("no redis master found in cluster"), http.StatusBadGateway)
	}
	applied := make([]appliedConfigNode, 0, len(masters))
	for _, m := range masters {
		raw, getErr := m.client.ConfigGet(ctx, name).Result()
		if getErr != nil {
			rollbackConfigCluster(ctx, name, applied)
			return wrapRedisAdminCmdErr(fmt.Errorf("node %s: %w", m.addr, getErr), "修改配置")
		}
		oldValue := raw[name]
		if setErr := m.client.ConfigSet(ctx, name, value).Err(); setErr != nil {
			rollbackConfigCluster(ctx, name, applied)
			return wrapRedisAdminCmdErr(fmt.Errorf("node %s: %w", m.addr, setErr), "修改配置")
		}
		applied = append(applied, appliedConfigNode{master: m, oldValue: oldValue})
	}
	return nil
}

func rollbackConfigCluster(ctx context.Context, name string, applied []appliedConfigNode) {
	for i := len(applied) - 1; i >= 0; i-- {
		if applied[i].oldValue == "" {
			continue
		}
		_ = applied[i].master.client.ConfigSet(ctx, name, applied[i].oldValue).Err()
	}
}

// ---------- 集群 ACL ----------

func aclListOnClient(ctx context.Context, client goredis.UniversalClient) ([]types.RedisACLUser, error) {
	raw, err := client.Do(ctx, "ACL", "LIST").StringSlice()
	if err != nil {
		return nil, err
	}
	users := make([]types.RedisACLUser, 0, len(raw))
	for _, line := range raw {
		if user, ok := parseACLUser(line); ok {
			users = append(users, user)
		}
	}
	return users, nil
}

func aclUserSignature(user types.RedisACLUser) string {
	return fmt.Sprintf("%t|%t|%s|%s|%s|%s",
		user.Enabled, user.NoPass, user.Commands,
		strings.Join(user.Keys, " "), strings.Join(user.Channels, " "), strings.Join(user.Flags, " "))
}

func listACLUsersCluster(ctx context.Context, cc *goredis.ClusterClient) (*types.RedisACLListResult, error) {
	masters, err := collectClusterMasters(ctx, cc)
	if err != nil {
		return nil, wrapRedisAdminCmdErr(err, "读取 ACL 用户")
	}
	if len(masters) == 0 {
		return &types.RedisACLListResult{Supported: false, Message: "未发现可用的 Redis 主节点", Users: []types.RedisACLUser{}}, nil
	}
	merged := make(map[string]*types.RedisACLUser)
	signatures := make(map[string]string)
	var unsupportedErr error
	for _, m := range masters {
		users, listErr := aclListOnClient(ctx, m.client)
		if listErr != nil {
			if isRedisACLUnsupported(listErr) {
				if unsupportedErr == nil {
					unsupportedErr = listErr
				}
				continue
			}
			return nil, wrapRedisAdminCmdErr(fmt.Errorf("node %s: %w", m.addr, listErr), "读取 ACL 用户")
		}
		for _, user := range users {
			if existing, ok := merged[user.Name]; ok {
				if signatures[user.Name] != aclUserSignature(user) {
					existing.Inconsistent = true
				}
				existing.Nodes = append(existing.Nodes, m.addr)
				continue
			}
			copied := user
			copied.Nodes = []string{m.addr}
			merged[user.Name] = &copied
			signatures[user.Name] = aclUserSignature(user)
		}
	}
	if unsupportedErr != nil {
		return &types.RedisACLListResult{
			Supported: false,
			Message:   aclUnsupportedMessage(unsupportedErr),
			Users:     []types.RedisACLUser{},
		}, nil
	}
	users := make([]types.RedisACLUser, 0, len(merged))
	for _, user := range merged {
		sort.Strings(user.Nodes)
		users = append(users, *user)
	}
	sort.Slice(users, func(i, j int) bool { return users[i].Name < users[j].Name })
	return &types.RedisACLListResult{Supported: true, Users: users}, nil
}

func createACLUserCluster(ctx context.Context, cc *goredis.ClusterClient, name string, args []interface{}) error {
	masters, err := collectClusterMasters(ctx, cc)
	if err != nil {
		return wrapRedisAdminCmdErr(err, "创建 ACL 用户")
	}
	for _, m := range masters {
		exists, existsErr := aclUserExists(ctx, m.client, name)
		if existsErr != nil {
			return wrapRedisAdminCmdErr(fmt.Errorf("node %s: %w", m.addr, existsErr), "创建 ACL 用户")
		}
		if exists {
			return apierrors.NewError(fmt.Errorf("acl user(%s) already exists on node %s", name, m.addr), http.StatusConflict)
		}
	}
	applied := make([]clusterMaster, 0, len(masters))
	for _, m := range masters {
		callArgs := append([]interface{}{}, args...)
		if setErr := m.client.Do(ctx, callArgs...).Err(); setErr != nil {
			for _, done := range applied {
				_, _ = done.client.Do(ctx, "ACL", "DELUSER", name).Int64()
			}
			return wrapRedisAdminCmdErr(fmt.Errorf("node %s: %w", m.addr, setErr), "创建 ACL 用户")
		}
		applied = append(applied, m)
	}
	return nil
}

func deleteACLUserCluster(ctx context.Context, cc *goredis.ClusterClient, name string) error {
	masters, err := collectClusterMasters(ctx, cc)
	if err != nil {
		return wrapRedisAdminCmdErr(err, "删除 ACL 用户")
	}
	var deleted int64
	for _, m := range masters {
		n, delErr := m.client.Do(ctx, "ACL", "DELUSER", name).Int64()
		if delErr != nil {
			return wrapRedisAdminCmdErr(fmt.Errorf("node %s: %w", m.addr, delErr), "删除 ACL 用户")
		}
		deleted += n
	}
	if deleted == 0 {
		return apierrors.NewError(fmt.Errorf("acl user(%s) not found", name), http.StatusNotFound)
	}
	return nil
}

func grantACLUserCluster(ctx context.Context, cc *goredis.ClusterClient, name string, args []interface{}) error {
	masters, err := collectClusterMasters(ctx, cc)
	if err != nil {
		return wrapRedisAdminCmdErr(err, "授权 ACL 用户")
	}
	for _, m := range masters {
		exists, existsErr := aclUserExists(ctx, m.client, name)
		if existsErr != nil {
			return wrapRedisAdminCmdErr(fmt.Errorf("node %s: %w", m.addr, existsErr), "授权 ACL 用户")
		}
		if !exists {
			return apierrors.NewError(fmt.Errorf("acl user(%s) not found on node %s", name, m.addr), http.StatusNotFound)
		}
	}
	for _, m := range masters {
		callArgs := append([]interface{}{}, args...)
		if setErr := m.client.Do(ctx, callArgs...).Err(); setErr != nil {
			return wrapRedisAdminCmdErr(fmt.Errorf("node %s: %w", m.addr, setErr), "授权 ACL 用户")
		}
	}
	return nil
}

// ---------- 集群慢日志 / 会话 ----------

func slowLogsCluster(ctx context.Context, cc *goredis.ClusterClient, count int64) ([]types.RedisSlowLogItem, error) {
	masters, err := collectClusterMasters(ctx, cc)
	if err != nil {
		return nil, wrapRedisAdminCmdErr(err, "读取慢日志")
	}
	items := make([]types.RedisSlowLogItem, 0)
	for _, m := range masters {
		logs, logErr := m.client.SlowLogGet(ctx, count).Result()
		if logErr != nil {
			return nil, wrapRedisAdminCmdErr(fmt.Errorf("node %s: %w", m.addr, logErr), "读取慢日志")
		}
		for _, item := range logs {
			command := ""
			if len(item.Args) > 0 {
				command = item.Args[0]
			}
			items = append(items, types.RedisSlowLogItem{
				ID:         item.ID,
				Timestamp:  item.Time.Unix(),
				DurationUs: item.Duration.Microseconds(),
				Command:    command,
				Args:       item.Args,
				ClientAddr: item.ClientAddr,
				ClientName: item.ClientName,
				Node:       m.addr,
			})
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Timestamp != items[j].Timestamp {
			return items[i].Timestamp > items[j].Timestamp
		}
		return items[i].ID > items[j].ID
	})
	if int64(len(items)) > count {
		items = items[:count]
	}
	return items, nil
}

func parseClientsRaw(raw, node string) []types.RedisClientItem {
	lines := strings.Split(raw, "\n")
	items := make([]types.RedisClientItem, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := parseClientFields(line)
		items = append(items, types.RedisClientItem{
			ID:     fields["id"],
			Addr:   fields["addr"],
			Name:   fields["name"],
			Age:    parseClientInt(fields["age"]),
			Idle:   parseClientInt(fields["idle"]),
			Flags:  fields["flags"],
			DB:     fields["db"],
			Cmd:    fields["cmd"],
			User:   fields["user"],
			TotMem: parseClientInt(fields["tot-mem"]),
			Node:   node,
		})
	}
	return items
}

func listClientsCluster(ctx context.Context, cc *goredis.ClusterClient) ([]types.RedisClientItem, error) {
	masters, err := collectClusterMasters(ctx, cc)
	if err != nil {
		return nil, wrapRedisAdminCmdErr(err, "读取客户端")
	}
	items := make([]types.RedisClientItem, 0)
	for _, m := range masters {
		raw, listErr := m.client.ClientList(ctx).Result()
		if listErr != nil {
			return nil, wrapRedisAdminCmdErr(fmt.Errorf("node %s: %w", m.addr, listErr), "读取客户端")
		}
		items = append(items, parseClientsRaw(raw, m.addr)...)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Node != items[j].Node {
			return items[i].Node < items[j].Node
		}
		a, _ := strconv.ParseInt(items[i].ID, 10, 64)
		b, _ := strconv.ParseInt(items[j].ID, 10, 64)
		return a < b
	})
	return items, nil
}

func killClientCluster(ctx context.Context, cc *goredis.ClusterClient, id, node string) error {
	masters, err := collectClusterMasters(ctx, cc)
	if err != nil {
		return wrapRedisAdminCmdErr(err, "断开客户端")
	}
	if strings.TrimSpace(node) != "" {
		for _, m := range masters {
			if m.addr != node {
				continue
			}
			n, killErr := m.client.ClientKillByFilter(ctx, "ID", id).Result()
			if killErr != nil {
				return wrapRedisAdminCmdErr(fmt.Errorf("node %s: %w", m.addr, killErr), "断开客户端")
			}
			if n == 0 {
				return apierrors.NewError(fmt.Errorf("client(%s) not found on node %s", id, node), http.StatusNotFound)
			}
			return nil
		}
		return apierrors.NewError(fmt.Errorf("redis node(%s) not found in cluster", node), http.StatusNotFound)
	}
	var killed int64
	for _, m := range masters {
		n, killErr := m.client.ClientKillByFilter(ctx, "ID", id).Result()
		if killErr != nil {
			return wrapRedisAdminCmdErr(fmt.Errorf("node %s: %w", m.addr, killErr), "断开客户端")
		}
		killed += n
	}
	if killed == 0 {
		return apierrors.NewError(fmt.Errorf("client(%s) not found", id), http.StatusNotFound)
	}
	return nil
}
