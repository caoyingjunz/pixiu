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

package account

import (
	"strings"

	"github.com/caoyingjunz/pixiu/cmd/app/config"
	"github.com/caoyingjunz/pixiu/pkg/util/encryptutil"
)

// aiopsAPIKeyEncryptSalt 未配置 encrypt_key 时，AI 账号 api_key 加密密钥的回退前缀。
// 与 AK/SK（accessKeyEncryptSalt）及 MCP 凭据使用不同前缀，避免不同敏感字段共用同一派生密钥。
const aiopsAPIKeyEncryptSalt = "pixiu-aiops-account:"

// apiKeyEncryptSecret 返回 AI 账号 api_key 加密所使用的原始密钥：
// 优先使用配置 encrypt_key；未配置时回退 sha256(salt + jwt_key)，保证任何配置下 api_key 都以密文落库。
func apiKeyEncryptSecret(cfg config.Config) string {
	if len(cfg.Default.EncryptKey) != 0 {
		return cfg.Default.EncryptKey
	}
	return aiopsAPIKeyEncryptSalt + cfg.Default.JWTKey
}

func apiKeyEncryptKey(cfg config.Config) []byte {
	return encryptutil.DeriveKey(apiKeyEncryptSecret(cfg))
}

// EncryptAPIKey 对 api_key 明文加密，返回 AES-GCM 密文（base64）。
// 空字符串直接返回空，不生成密文。
func EncryptAPIKey(apiKey string, cfg config.Config) (string, error) {
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		return "", nil
	}
	return encryptutil.Encrypt([]byte(apiKey), apiKeyEncryptKey(cfg))
}

// DecryptAPIKey 解密 api_key 密文。
// 为兼容存量明文数据：当输入不是合法密文（解密失败）时，原样返回输入值，
// 避免历史明文 api_key 在改造后无法被使用；调用方无需区分新老数据。
func DecryptAPIKey(encrypted string, cfg config.Config) (string, error) {
	if encrypted == "" {
		return "", nil
	}
	plaintext, err := encryptutil.Decrypt(encrypted, apiKeyEncryptKey(cfg))
	if err != nil {
		// 存量明文数据：原样返回，保证向后兼容。
		return encrypted, nil
	}
	return plaintext, nil
}
