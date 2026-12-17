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
	"encoding/base64"
	"strings"
	"testing"

	"github.com/caoyingjunz/pixiu/cmd/app/config"
)

func testConfig(encryptKey, jwtKey string) config.Config {
	var cfg config.Config
	cfg.Default.EncryptKey = encryptKey
	cfg.Default.JWTKey = jwtKey
	return cfg
}

func TestEncryptDecryptAPIKeyRoundTrip(t *testing.T) {
	cfg := testConfig("test-encrypt-key", "test-jwt-key")
	keys := []string{
		"sk-1234567890abcdef",
		"sk-proj-AAAABBBBCCCCDDDD",
		"  spaces-around-key  ",
	}

	for _, key := range keys {
		encrypted, err := EncryptAPIKey(key, cfg)
		if err != nil {
			t.Fatalf("EncryptAPIKey(%q) error: %v", key, err)
		}
		if encrypted == "" {
			t.Fatalf("EncryptAPIKey(%q) returned empty", key)
		}
		if encrypted == key {
			t.Fatalf("EncryptAPIKey(%q) did not encrypt (got same value)", key)
		}

		decrypted, err := DecryptAPIKey(encrypted, cfg)
		if err != nil {
			t.Fatalf("DecryptAPIKey error: %v", err)
		}
		want := strings.TrimSpace(key)
		if decrypted != want {
			t.Fatalf("round trip = %q, want %q", decrypted, want)
		}
	}
}

func TestEncryptAPIKeyEmpty(t *testing.T) {
	cfg := testConfig("k", "j")
	for _, in := range []string{"", "   "} {
		got, err := EncryptAPIKey(in, cfg)
		if err != nil {
			t.Fatalf("EncryptAPIKey(%q) error: %v", in, err)
		}
		if got != "" {
			t.Fatalf("EncryptAPIKey(%q) = %q, want empty", in, got)
		}
	}
	got, err := DecryptAPIKey("", cfg)
	if err != nil || got != "" {
		t.Fatalf("DecryptAPIKey(\"\") = %q, %v; want empty, nil", got, err)
	}
}

func TestDecryptAPIKeyFallsBackForLegacyPlaintext(t *testing.T) {
	cfg := testConfig("k", "j")
	// 存量明文 api_key 不是合法密文，解密应原样返回，保证向后兼容。
	legacy := "sk-legacy-plaintext-key"
	got, err := DecryptAPIKey(legacy, cfg)
	if err != nil {
		t.Fatalf("DecryptAPIKey(legacy) error: %v", err)
	}
	if got != legacy {
		t.Fatalf("DecryptAPIKey(legacy) = %q, want %q", got, legacy)
	}
}

func TestDecryptAPIKeyFallsBackForMalformedCipher(t *testing.T) {
	cfg := testConfig("k", "j")
	// 合法 base64 但不是有效 GCM 密文，应 fallback 原样返回。
	malformed := base64.StdEncoding.EncodeToString([]byte("not-a-valid-gcm-payload"))
	got, err := DecryptAPIKey(malformed, cfg)
	if err != nil {
		t.Fatalf("DecryptAPIKey(malformed) error: %v", err)
	}
	if got != malformed {
		t.Fatalf("DecryptAPIKey(malformed) = %q, want %q", got, malformed)
	}
}

func TestEncryptAPIKeyUsesDistinctSaltWithoutEncryptKey(t *testing.T) {
	// 未配置 encrypt_key 时回退 salt+jwt_key，仍可正常加解密。
	cfg := testConfig("", "jwt-only")
	encrypted, err := EncryptAPIKey("sk-abcdef123456", cfg)
	if err != nil {
		t.Fatalf("EncryptAPIKey error: %v", err)
	}
	decrypted, err := DecryptAPIKey(encrypted, cfg)
	if err != nil {
		t.Fatalf("DecryptAPIKey error: %v", err)
	}
	if decrypted != "sk-abcdef123456" {
		t.Fatalf("round trip = %q, want %q", decrypted, "sk-abcdef123456")
	}
}
