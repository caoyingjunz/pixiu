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

package util

import (
	"crypto/rand"
	"encoding/base64"
	"math/big"
)

// AccessKeyPrefix API 密钥 AccessKey 的固定前缀。
const AccessKeyPrefix = "AKID"

// accessKeyAlphabet base62 字符集（数字 + 大写 + 小写），AccessKey 主体从中取字符。
const accessKeyAlphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// randomAlphanumeric 从 base62 字符集生成 n 位随机串（crypto/rand，逐位拒绝采样避免模偏）。
func randomAlphanumeric(n int) (string, error) {
	out := make([]byte, 0, n)
	max := big.NewInt(int64(len(accessKeyAlphabet)))
	for len(out) < n {
		idx, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		out = append(out, accessKeyAlphabet[idx.Int64()])
	}
	return string(out), nil
}

// GenerateAccessKey 生成 AccessKey：AKID + 24 位 base62 随机串（含大小写字母与数字）。
func GenerateAccessKey() (string, error) {
	body, err := randomAlphanumeric(24)
	if err != nil {
		return "", err
	}
	return AccessKeyPrefix + body, nil
}

// GenerateSecretKey 生成 SecretKey：32 字节随机数的 Base64 编码。
func GenerateSecretKey() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(b), nil
}
