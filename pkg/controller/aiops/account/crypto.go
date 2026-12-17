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
	"github.com/caoyingjunz/pixiu/cmd/app/config"
	"github.com/caoyingjunz/pixiu/pkg/util/encryptutil"
)

// apiKeyCipher 返回 AI 账号 api_key 的加解密器（salt 与其他敏感字段隔离）。
func apiKeyCipher(cfg config.Config) *encryptutil.Cipher {
	return encryptutil.NewCipher(encryptutil.SaltAIOpsAccount, cfg)
}

// EncryptAPIKey 对 api_key 明文加密，返回 AES-GCM 密文（base64）。
// 空字符串直接返回空，不生成密文。
func EncryptAPIKey(apiKey string, cfg config.Config) (string, error) {
	return apiKeyCipher(cfg).Encrypt(apiKey)
}

// DecryptAPIKey 解密 api_key 密文。
// 为兼容存量明文数据：当输入不是合法密文（解密失败）时原样返回输入值，
// 避免历史明文 api_key 在改造后无法被使用；调用方无需区分新老数据。
func DecryptAPIKey(encrypted string, cfg config.Config) (string, error) {
	return apiKeyCipher(cfg).DecryptOrPlain(encrypted)
}
