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
	"encoding/hex"
)

// AccessKeyPrefix API 密钥 AccessKey 的固定前缀。
const AccessKeyPrefix = "pixiu"

// GenerateAccessKey 生成 AccessKey：pixiu + 12 字节随机数的 24 位小写 hex。
func GenerateAccessKey() (string, error) {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return AccessKeyPrefix + hex.EncodeToString(b), nil
}

// GenerateSecretKey 生成 SecretKey：32 字节随机数的 Base64 编码。
func GenerateSecretKey() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(b), nil
}
