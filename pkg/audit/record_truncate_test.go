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

package audit

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/caoyingjunz/pixiu/pkg/db/model"
)

func TestTruncateRunes(t *testing.T) {
	tests := []struct {
		name  string
		input string
		max   int
		want  string
	}{
		{"空字符串", "", 10, ""},
		{"未超长原样返回", "pixiu", 10, "pixiu"},
		{"恰好等于上限", "abcde", 5, "abcde"},
		{"ASCII 超长", strings.Repeat("a", 20), 8, strings.Repeat("a", 8)},
		{"中文超长", strings.Repeat("中", 20), 8, strings.Repeat("中", 8)},
		{"中英混合超长", strings.Repeat("中a", 20), 6, "中a中a中a"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := truncateRunes(tt.input, tt.max)
			if got != tt.want {
				t.Fatalf("truncateRunes(%q, %d) = %q, 期望 %q", tt.input, tt.max, got, tt.want)
			}
			if !utf8.ValidString(got) {
				t.Fatalf("截断后产生了非法 UTF-8: %q", got)
			}
			if tt.max > 0 && utf8.RuneCountInString(got) > tt.max {
				t.Fatalf("截断后 rune 数量 %d 超过上限 %d", utf8.RuneCountInString(got), tt.max)
			}
		})
	}
}

// TestTruncateRecordEachField 验证每个字段都能被单独截断到对应列宽以内。
func TestTruncateRecordEachField(t *testing.T) {
	tests := []struct {
		name string
		max  int
		set  func(r *model.Audit, v string)
		get  func(r *model.Audit) string
	}{
		{"RequestId", auditRequestIDMax,
			func(r *model.Audit, v string) { r.RequestId = v },
			func(r *model.Audit) string { return r.RequestId }},
		{"Ip", auditIPMax,
			func(r *model.Audit, v string) { r.Ip = v },
			func(r *model.Audit) string { return r.Ip }},
		{"Action", auditActionMax,
			func(r *model.Audit, v string) { r.Action = v },
			func(r *model.Audit) string { return r.Action }},
		{"Operator", auditOperatorMax,
			func(r *model.Audit, v string) { r.Operator = v },
			func(r *model.Audit) string { return r.Operator }},
		{"Path", auditPathMax,
			func(r *model.Audit, v string) { r.Path = v },
			func(r *model.Audit) string { return r.Path }},
		{"ObjectType", auditResourceTypeMax,
			func(r *model.Audit, v string) { r.ObjectType = model.ObjectType(v) },
			func(r *model.Audit) string { return string(r.ObjectType) }},
		{"Cluster", auditClusterMax,
			func(r *model.Audit, v string) { r.Cluster = v },
			func(r *model.Audit) string { return r.Cluster }},
		{"ResourceName", auditResourceNameMax,
			func(r *model.Audit, v string) { r.ResourceName = v },
			func(r *model.Audit) string { return r.ResourceName }},
		{"ResourceNamespace", auditResourceNamespaceMax,
			func(r *model.Audit, v string) { r.ResourceNamespace = v },
			func(r *model.Audit) string { return r.ResourceNamespace }},
		{"Operation", auditOperationMax,
			func(r *model.Audit, v string) { r.Operation = v },
			func(r *model.Audit) string { return r.Operation }},
		{"ResourceKind", auditResourceKindMax,
			func(r *model.Audit, v string) { r.ResourceKind = v },
			func(r *model.Audit) string { return r.ResourceKind }},
		{"Detail", auditDetailMax,
			func(r *model.Audit, v string) { r.Detail = v },
			func(r *model.Audit) string { return r.Detail }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			over := strings.Repeat("中", tt.max+5)
			record := &model.Audit{}
			tt.set(record, over)

			truncateRecord(record)

			got := tt.get(record)
			if got == over {
				t.Fatalf("%s 未被截断", tt.name)
			}
			if utf8.RuneCountInString(got) != tt.max {
				t.Fatalf("%s 截断后 rune 数量 = %d, 期望 %d", tt.name, utf8.RuneCountInString(got), tt.max)
			}
			if !utf8.ValidString(got) {
				t.Fatalf("%s 截断后产生了非法 UTF-8", tt.name)
			}
			if got != strings.Repeat("中", tt.max) {
				t.Fatalf("%s 截断内容不符合预期", tt.name)
			}
		})
	}
}

// TestTruncateRecordKeepsShortFields 验证未超长字段原样保留。
func TestTruncateRecordKeepsShortFields(t *testing.T) {
	record := &model.Audit{
		RequestId:         "req-123",
		Ip:                "10.0.0.1",
		Action:            "POST",
		Operator:          "admin",
		Path:              "/pixiu/clusters",
		ObjectType:        model.ObjectCluster,
		Cluster:           "prod",
		ResourceName:      "demo",
		ResourceNamespace: "default",
		Operation:         "create",
		ResourceKind:      "Cluster",
		Detail:            "创建集群",
	}
	want := *record

	truncateRecord(record)

	if *record != want {
		t.Fatalf("未超长字段被改动: got %+v, want %+v", *record, want)
	}
}
