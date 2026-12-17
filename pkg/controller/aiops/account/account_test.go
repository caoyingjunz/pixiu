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
	"testing"
)

func TestMaskAPIKey(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{name: "empty", input: "", want: "********"},
		{name: "blank", input: "   ", want: "********"},
		{name: "short key is fully hidden", input: "abcd", want: "********"},
		{name: "short key with spaces", input: "  ab  ", want: "********"},
		{name: "typical key keeps only prefix", input: "sk-1234567890abcdef", want: "sk-1********"},
		{name: "long key keeps only prefix", input: "sk-proj-AAAABBBBCCCCDDDD", want: "sk-p********"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := maskAPIKey(tt.input)
			if got != tt.want {
				t.Fatalf("maskAPIKey(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestMaskAPIKeyNeverLeaksTailOrLength(t *testing.T) {
	keys := []string{
		"sk-1234567890abcdef",
		"sk-proj-AAAABBBBCCCCDDDD",
		"abcdefghijklmnopqrstuvwxyz",
	}
	const visiblePrefix = 4

	for _, key := range keys {
		masked := maskAPIKey(key)
		trimmed := strings.TrimSpace(key)

		// 尾部字符不得出现在掩码结果中。
		tail := trimmed[len(trimmed)-4:]
		if strings.Contains(masked, tail) {
			t.Errorf("masked value %q leaks tail %q of key", masked, tail)
		}
		// 不同长度的密钥应产生相同长度的掩码，避免泄露真实长度。
		if wantLen := visiblePrefix + len("********"); len(masked) != wantLen {
			t.Errorf("masked value %q has length %d, want %d", masked, len(masked), wantLen)
		}
	}
}
