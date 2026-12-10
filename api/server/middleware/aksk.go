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

package middleware

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"k8s.io/klog/v2"

	apierrors "github.com/caoyingjunz/pixiu/api/server/errors"
	"github.com/caoyingjunz/pixiu/api/server/httputils"
	"github.com/caoyingjunz/pixiu/cmd/app/options"
	"github.com/caoyingjunz/pixiu/pkg/util/accesssign"
	"github.com/caoyingjunz/pixiu/pkg/util/lru"
)

const (
	// akskMaxBodyBytes 需要校验请求体摘要时的 body 大小上限（1 MiB）。
	akskMaxBodyBytes = 1 << 20
	// akskLastUsedInterval 最近使用时间的更新节流间隔。
	akskLastUsedInterval = 60 * time.Second
	// akskNonceCapacity 进程内 nonce 缓存容量。
	akskNonceCapacity = 100000
)

// 说明：nonce 去重与最近使用时间节流均为进程内内存态。
// 当前部署为单副本，扩容为多副本时需改为共享存储（如 Redis）—— TODO。

var (
	// akskNonces 进程内 nonce 去重缓存，value 为过期时间。
	akskNonces = newNonceCache()
	// akskLastUsed 按 AK 记录上次写入 last_used_at 的时间戳，用于节流。
	akskLastUsed = &lastUsedThrottle{last: make(map[string]int64)}
)

// handleAccessKeyAuth 处理携带 AK 头的请求。返回 true 表示已接管（无论成功或失败），
// 调用方据此终止后续 JWT 流程；返回 false 表示请求未携带 AK 头，交由 JWT 处理。
func handleAccessKeyAuth(c *gin.Context, o *options.Options) bool {
	if c.GetHeader(accesssign.HeaderAccessKey) == "" {
		return false
	}

	if err := authenticateByAccessKey(c, o); err != nil {
		code := http.StatusUnauthorized
		if apiErr, ok := err.(apierrors.Error); ok {
			code = apiErr.Code
		}
		klog.Errorf("[AUTH-aksk] auth failed: %v", err)
		httputils.AbortFailedWithCode(c, code, err)
	}
	return true
}

// authenticateByAccessKey 完成 AK/SK 全链路校验：
// 开关 → 敏感路径 → 头格式 → 时间窗 → 请求体摘要 → 验签 → nonce 去重 → RBAC → 心跳。
func authenticateByAccessKey(c *gin.Context, o *options.Options) error {
	if !o.ComponentConfig.AKSK.IsEnabled() {
		return apierrors.NewError(fmt.Errorf("AK/SK 认证未启用"), http.StatusUnauthorized)
	}

	// 禁止凭据自增殖与会话类操作：AK/SK 不能管理凭据、不能登录/登出。
	if isAKSKForbiddenPath(c.Request.URL.Path) {
		return apierrors.NewError(fmt.Errorf("API 密钥无权访问该接口"), http.StatusForbidden)
	}

	ak := c.GetHeader(accesssign.HeaderAccessKey)
	ts := c.GetHeader(accesssign.HeaderTimestamp)
	nonce := c.GetHeader(accesssign.HeaderNonce)
	sig := c.GetHeader(accesssign.HeaderSignature)
	contentSHA := c.GetHeader(accesssign.HeaderContentSHA256)

	skew := o.ComponentConfig.AKSK.ClockSkew()

	tsUnix, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return apierrors.NewError(fmt.Errorf("时间戳格式非法"), http.StatusUnauthorized)
	}
	if !withinClockSkew(time.Unix(tsUnix, 0), time.Now(), skew) {
		return apierrors.NewError(fmt.Errorf("请求时间超出允许范围"), http.StatusUnauthorized)
	}
	if !validNonce(nonce) {
		return apierrors.NewError(fmt.Errorf("Nonce 非法"), http.StatusUnauthorized)
	}
	if !validHexSignature(sig) {
		return apierrors.NewError(fmt.Errorf("签名格式非法"), http.StatusUnauthorized)
	}
	if !validContentSHA(contentSHA) {
		return apierrors.NewError(fmt.Errorf("请求体摘要格式非法"), http.StatusUnauthorized)
	}

	// 请求体摘要校验（UNSIGNED-PAYLOAD 时跳过，但仍受时间窗与 nonce 保护）。
	if contentSHA != accesssign.UnsignedPayload {
		if c.Request.ContentLength > akskMaxBodyBytes {
			return apierrors.NewError(fmt.Errorf("请求体过大"), http.StatusUnauthorized)
		}
		body, err := io.ReadAll(io.LimitReader(c.Request.Body, akskMaxBodyBytes))
		if err != nil {
			return apierrors.NewError(fmt.Errorf("读取请求体失败"), http.StatusUnauthorized)
		}
		// 恢复 body 供后续 handler 读取。
		c.Request.Body = io.NopCloser(bytes.NewReader(body))

		sum := sha256.Sum256(body)
		if hex.EncodeToString(sum[:]) != strings.ToLower(contentSHA) {
			return apierrors.NewError(fmt.Errorf("请求体校验失败"), http.StatusUnauthorized)
		}
	}

	canonical := accesssign.CanonicalRequest(
		c.Request.Method,
		c.Request.URL.EscapedPath(),
		accesssign.CanonicalQuery(c.Request.URL.Query()),
		contentSHA,
		ts,
		nonce,
	)

	object, user, err := o.Controller.Access().VerifySignature(c, ak, canonical, sig)
	if err != nil {
		return err
	}

	// 验签成功后再登记 nonce，避免无效请求占用缓存；TTL 取 2 倍时间窗。
	if !akskNonces.register(ak+"|"+nonce, skew*2) {
		return apierrors.NewError(fmt.Errorf("请求已被重放"), http.StatusUnauthorized)
	}

	httputils.SetUserToContext(c, user)
	if err = o.Controller.User().ValidAccess(c, int64(user.Role)); err != nil {
		return apierrors.NewError(err, http.StatusForbidden)
	}

	maybeTouchLastUsed(o, object.AccessKey)
	return nil
}

// isAKSKForbiddenPath 判定 AK/SK 禁止访问的路径：凭据管理面与登录/会话类接口。
func isAKSKForbiddenPath(path string) bool {
	return strings.HasPrefix(path, "/pixiu/api-keys") ||
		strings.HasPrefix(path, "/pixiu/auth/")
}

// withinClockSkew 判断请求时间戳是否落在 now±skew 之内。
func withinClockSkew(ts, now time.Time, skew time.Duration) bool {
	diff := now.Sub(ts)
	return diff <= skew && diff >= -skew
}

// validNonce 要求 nonce 长度 8-64 且仅含 [A-Za-z0-9_-]。
func validNonce(nonce string) bool {
	if len(nonce) < 8 || len(nonce) > 64 {
		return false
	}
	for _, r := range nonce {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
		case r == '_' || r == '-':
		default:
			return false
		}
	}
	return true
}

// validHexSignature 要求签名是 64 位 hex 字符串（大小写不敏感）。
func validHexSignature(sig string) bool {
	if len(sig) != 64 {
		return false
	}
	_, err := hex.DecodeString(sig)
	return err == nil
}

// validContentSHA 允许 64 位 hex 或 UNSIGNED-PAYLOAD。
func validContentSHA(v string) bool {
	if v == accesssign.UnsignedPayload {
		return true
	}
	return validHexSignature(v)
}

// maybeTouchLastUsed 节流写最近使用时间；距上次写入不足 60s 时跳过。异步执行不阻塞请求。
func maybeTouchLastUsed(o *options.Options, ak string) {
	now := time.Now().Unix()
	if !akskLastUsed.shouldTouch(ak, now) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		o.Controller.Access().TouchLastUsed(ctx, ak)
	}()
}

// nonceCache 基于 LRU 的进程内 nonce 去重缓存，自带互斥锁保证「检查并登记」原子。
type nonceCache struct {
	mu  sync.Mutex
	lru *lru.LRUCache
}

func newNonceCache() *nonceCache {
	return &nonceCache{lru: lru.NewLRUCache(akskNonceCapacity)}
}

// register 在 key 未存在或已过期时登记并返回 true；仍存活（重放）时返回 false。
func (n *nonceCache) register(key string, ttl time.Duration) bool {
	n.mu.Lock()
	defer n.mu.Unlock()

	now := time.Now()
	if exp, ok := n.lru.Get(key).(time.Time); ok && exp.After(now) {
		return false
	}
	n.lru.Add(key, now.Add(ttl))
	return true
}

// lastUsedThrottle 按 AK 节流最近使用时间的写入。
type lastUsedThrottle struct {
	mu   sync.Mutex
	last map[string]int64
}

// shouldTouch 距上次写入 >= interval 时返回 true 并记录当前时间。
func (t *lastUsedThrottle) shouldTouch(ak string, now int64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()

	if prev, ok := t.last[ak]; ok && now-prev < int64(akskLastUsedInterval/time.Second) {
		return false
	}
	t.last[ak] = now
	return true
}
