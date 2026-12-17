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
	"encoding/base64"
	"strings"
	"testing"

	"github.com/caoyingjunz/pixiu/cmd/app/config"
)

func cipherConfig(encryptKey, jwtKey string) config.Config {
	var cfg config.Config
	cfg.Default.EncryptKey = encryptKey
	cfg.Default.JWTKey = jwtKey
	return cfg
}

func TestCipherRoundTrip(t *testing.T) {
	cfg := cipherConfig("test-encrypt-key", "test-jwt-key")
	salts := []string{SaltAccessKey, SaltAIOpsAccount, SaltAIOpsMCP}
	values := []string{
		"sk-1234567890abcdef",
		"  spaces-around-key  ",
		"credential-with-符号",
	}

	for _, salt := range salts {
		c := NewCipher(salt, cfg)
		for _, v := range values {
			encrypted, err := c.Encrypt(v)
			if err != nil {
				t.Fatalf("[%s] Encrypt(%q) error: %v", salt, v, err)
			}
			if encrypted == "" || encrypted == strings.TrimSpace(v) {
				t.Fatalf("[%s] Encrypt(%q) = %q, want ciphertext", salt, v, encrypted)
			}
			decrypted, err := c.Decrypt(encrypted)
			if err != nil {
				t.Fatalf("[%s] Decrypt error: %v", salt, err)
			}
			if want := strings.TrimSpace(v); decrypted != want {
				t.Fatalf("[%s] round trip = %q, want %q", salt, decrypted, want)
			}
		}
	}
}

func TestCipherSaltsAreIsolated(t *testing.T) {
	// 未配置 encrypt_key 时回退 salt + jwt_key，不同 salt 派生不同密钥，互相无法解密。
	// 注意：配置了 encrypt_key 时按既有设计所有字段共用该密钥，salt 不参与派生，故此处用空 encrypt_key。
	cfg := cipherConfig("", "test-jwt-key")
	plain := "sk-shared-secret"
	c1 := NewCipher(SaltAccessKey, cfg)
	c2 := NewCipher(SaltAIOpsAccount, cfg)

	encrypted, err := c1.Encrypt(plain)
	if err != nil {
		t.Fatalf("Encrypt error: %v", err)
	}
	if _, err := c2.Decrypt(encrypted); err == nil {
		t.Fatal("different salt decrypted the ciphertext; keys are not isolated")
	}
}

func TestCipherEncryptEmpty(t *testing.T) {
	c := NewCipher(SaltAIOpsAccount, cipherConfig("k", "j"))
	for _, in := range []string{"", "   "} {
		got, err := c.Encrypt(in)
		if err != nil {
			t.Fatalf("Encrypt(%q) error: %v", in, err)
		}
		if got != "" {
			t.Fatalf("Encrypt(%q) = %q, want empty", in, got)
		}
	}
}

func TestCipherDecryptOrPlainLegacyAndMalformed(t *testing.T) {
	c := NewCipher(SaltAIOpsAccount, cipherConfig("k", "j"))
	// 存量明文与畸形密文都应原样返回，保证向后兼容。
	inputs := []string{
		"sk-legacy-plaintext-key",
		base64.StdEncoding.EncodeToString([]byte("not-a-valid-gcm-payload")),
	}
	for _, in := range inputs {
		got, err := c.DecryptOrPlain(in)
		if err != nil {
			t.Fatalf("DecryptOrPlain(%q) error: %v", in, err)
		}
		if got != in {
			t.Fatalf("DecryptOrPlain(%q) = %q, want %q", in, got, in)
		}
	}
	if got, err := c.DecryptOrPlain(""); err != nil || got != "" {
		t.Fatalf("DecryptOrPlain(\"\") = %q, %v; want empty, nil", got, err)
	}
}

func TestCipherEncryptKeyPreferenceAndFallback(t *testing.T) {
	// 配置 encrypt_key 优先；未配置时回退 salt + jwt_key，两种情况下都能正常加解密。
	for _, cfg := range []config.Config{
		cipherConfig("explicit-encrypt-key", "jwt-key"),
		cipherConfig("", "jwt-only"),
	} {
		c := NewCipher(SaltAIOpsMCP, cfg)
		encrypted, err := c.Encrypt("secret")
		if err != nil {
			t.Fatalf("Encrypt error: %v", err)
		}
		decrypted, err := c.Decrypt(encrypted)
		if err != nil {
			t.Fatalf("Decrypt error: %v", err)
		}
		if decrypted != "secret" {
			t.Fatalf("round trip = %q, want %q", decrypted, "secret")
		}
	}
}
