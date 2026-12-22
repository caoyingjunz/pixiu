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

// Package accesssign 实现 AK/SK 请求签名（HMAC-SHA256）的规范化与校验。
//
// 签名串（canonical request）由以下 6 行以 "\n" 连接构成：
//
//	METHOD
//	escapedPath
//	canonicalQuery
//	contentSHA256
//	timestamp
//	nonce
//
// 客户端以 SecretKey 对 canonical 做 HMAC-SHA256，输出小写 hex 作为签名。
package accesssign

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"sort"
	"strings"
)

const (
	// UnsignedPayload 表示客户端不对请求体做摘要校验（仍受时间窗与 nonce 保护）。
	UnsignedPayload = "UNSIGNED-PAYLOAD"

	// HeaderAccessKey 请求头：AccessKey。
	HeaderAccessKey = "X-Pixiu-Access-Key"
	// HeaderTimestamp 请求头：Unix 秒时间戳。
	HeaderTimestamp = "X-Pixiu-Timestamp"
	// HeaderNonce 请求头：一次性随机串，用于防重放。
	HeaderNonce = "X-Pixiu-Nonce"
	// HeaderContentSHA256 请求头：请求体 sha256（hex）或 UNSIGNED-PAYLOAD。
	HeaderContentSHA256 = "X-Pixiu-Content-SHA256"
	// HeaderSignature 请求头：HMAC-SHA256 签名（小写 hex）。
	HeaderSignature = "X-Pixiu-Signature"
)

// CanonicalRequest 拼接标准签名串。method 统一转大写。
func CanonicalRequest(method, escapedPath, canonicalQuery, contentSHA256, timestamp, nonce string) string {
	return strings.Join([]string{
		strings.ToUpper(method),
		escapedPath,
		canonicalQuery,
		contentSHA256,
		timestamp,
		nonce,
	}, "\n")
}

// CanonicalQuery 将 query 规范化为签名串：
// key 升序；同 key 的 value 升序；每项 url.QueryEscape(k)=url.QueryEscape(v)，
// 并将空格编码的 "+" 统一替换为 "%20"；以 "&" 连接。空值保留 "k="。
func CanonicalQuery(values url.Values) string {
	if len(values) == 0 {
		return ""
	}

	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var b strings.Builder
	first := true
	for _, k := range keys {
		vs := append([]string(nil), values[k]...)
		sort.Strings(vs)
		for _, v := range vs {
			if !first {
				b.WriteByte('&')
			}
			first = false
			b.WriteString(escapeQuery(k))
			b.WriteByte('=')
			b.WriteString(escapeQuery(v))
		}
	}
	return b.String()
}

// escapeQuery 使用 url.QueryEscape 并将 "+" 统一为 "%20"。
func escapeQuery(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}

// Sign 以 secretKey 对 canonical 计算 HMAC-SHA256，返回小写 hex。
func Sign(secretKey, canonical string) string {
	mac := hmac.New(sha256.New, []byte(secretKey))
	mac.Write([]byte(canonical))
	return hex.EncodeToString(mac.Sum(nil))
}

// Verify 校验 signature 是否为 secretKey 对 canonical 的正确签名。
// 签名必须是 64 位 hex；使用常量时间比较避免时序侧信道。
func Verify(secretKey, canonical, signature string) bool {
	expected, err := hex.DecodeString(signature)
	if err != nil || len(expected) != sha256.Size {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secretKey))
	mac.Write([]byte(canonical))
	return hmac.Equal(mac.Sum(nil), expected)
}
