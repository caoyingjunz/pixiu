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

package encryptutil

import (
	"strings"

	"github.com/caoyingjunz/pixiu/cmd/app/config"
)

// 敏感字段密钥派生的命名空间前缀。不同字段使用不同 salt，避免共用一个派生密钥。
// 修改这些值会导致既有密文无法解密，新增字段请追加而不要改动已有值。
const (
	SaltAccessKey    = "pixiu-access-key:"    // AK/SK 的 SecretKey
	SaltAIOpsAccount = "pixiu-aiops-account:" // AIOps AI 账号 api_key
	SaltAIOpsMCP     = "pixiu-aiops-mcp:"     // AIOps MCP Server credential
)

// Cipher 是敏感字段的加解密器，封装了密钥派生（优先 encrypt_key，回退 salt+jwt_key）
// 与 AES-GCM 加解密，供所有需要加密落库的字段复用。
// 通过 NewCipher 按字段 salt 构造，各字段密钥彼此隔离。
type Cipher struct {
	key []byte
}

// NewCipher 按字段 salt 与运行配置构造加解密器。
// 配置 EncryptKey 非空时直接以其派生密钥；否则回退 salt + JWTKey 派生，
// 保证任何部署配置下敏感字段都以密文落库。
func NewCipher(salt string, cfg config.Config) *Cipher {
	secret := cfg.Default.EncryptKey
	if len(secret) == 0 {
		secret = salt + cfg.Default.JWTKey
	}
	return &Cipher{key: DeriveKey(secret)}
}

// Encrypt 加密明文并返回 AES-GCM 密文（base64）。空字符串直接返回空，不生成密文。
func (c *Cipher) Encrypt(plaintext string) (string, error) {
	plaintext = strings.TrimSpace(plaintext)
	if plaintext == "" {
		return "", nil
	}
	return Encrypt([]byte(plaintext), c.key)
}

// Decrypt 解密密文为明文。输入不是合法密文时返回错误。
func (c *Cipher) Decrypt(encoded string) (string, error) {
	return Decrypt(encoded, c.key)
}

// DecryptOrPlain 解密密文；当输入不是合法密文（如存量明文、解密密钥已变更）
// 时原样返回输入值，保证新老数据兼容，调用方无需区分。
func (c *Cipher) DecryptOrPlain(encoded string) (string, error) {
	if encoded == "" {
		return "", nil
	}
	plaintext, err := Decrypt(encoded, c.key)
	if err != nil {
		return encoded, nil
	}
	return plaintext, nil
}
