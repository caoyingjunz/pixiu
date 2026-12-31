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

package mcp

import (
	"strings"
	"testing"
)

func TestValidateHostCommand(t *testing.T) {
	allowed := []string{
		"uname -a",
		"free -h",
		"df -h",
		"top -bn1",
		"ps -eo pid,%cpu,cmd --sort=-%cpu",
		"systemctl --failed",
		"journalctl -n 50",
		"dmesg -T",
		"ss -tulnp",
	}
	for _, cmd := range allowed {
		if _, err := validateHostCommand(cmd); err != nil {
			t.Errorf("expected command %q to be allowed, got: %v", cmd, err)
		}
	}

	blocked := []string{
		"",
		"cat /etc/shadow",
		"rm -rf /",
		"sudo systemctl restart sshd",
		"free -h; rm -rf /",
		"df -h | grep /",
		"uname -a && id",
		"curl http://example.com",
		"top > /tmp/out",
		"systemctl stop nginx",
		"bash -c id",
		"env",
	}
	for _, cmd := range blocked {
		if _, err := validateHostCommand(cmd); err == nil {
			t.Errorf("expected command %q to be rejected", cmd)
		}
	}

	cmd, err := validateHostCommand("systemctl --failed")
	if err != nil || !strings.Contains(cmd, "--no-pager") {
		t.Errorf("expected --no-pager for systemctl, got %q, err=%v", cmd, err)
	}
}

func TestRedactHostOutput(t *testing.T) {
	input := "password=abc123 token: xyz\n-----BEGIN RSA PRIVATE KEY-----\n"
	out := redactHostOutput(input)
	if strings.Contains(out, "abc123") || strings.Contains(out, "xyz") || strings.Contains(out, "BEGIN RSA PRIVATE KEY") {
		t.Errorf("expected secrets to be redacted, got: %q", out)
	}
	if !strings.Contains(out, "password=***") || !strings.Contains(out, "token=***") {
		t.Errorf("expected redaction markers, got: %q", out)
	}
}
