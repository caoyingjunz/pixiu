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

package sqlaudit

import (
	"strings"
	"testing"
)

func TestContainsWriteKeyword(t *testing.T) {
	cases := []struct {
		name    string
		sqlText string
		want    bool
	}{
		{"EXPLAIN ANALYZE DELETE", "EXPLAIN ANALYZE DELETE FROM t", true},
		{"EXPLAIN SELECT", "EXPLAIN SELECT * FROM t", false},
		{"WITH 包裹 DELETE", "WITH x AS (DELETE FROM t RETURNING id) SELECT 1", true},
		{"WITH 后接 UPDATE", "WITH x AS (SELECT 1) UPDATE t SET a=1", true},
		{"字符串字面量", "SELECT 'delete' FROM t", false},
		{"行注释", "SELECT a FROM t -- delete rows", false},
		{"双引号标识符", "SELECT \"delete\" FROM t", false},
		{"普通 UPDATE", "UPDATE t SET a=1", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ContainsWriteKeyword(tc.sqlText); got != tc.want {
				t.Fatalf("ContainsWriteKeyword(%q) = %v, want %v", tc.sqlText, got, tc.want)
			}
		})
	}
}

func TestSummary(t *testing.T) {
	cases := []struct {
		name        string
		sqlText     string
		contains    []string
		notContains []string
	}{
		{
			name:     "敏感内容隐藏",
			sqlText:  "UPDATE users SET password='x'",
			contains: []string{maskedCredential},
		},
		{
			name:        "SET 字面量折叠保留 WHERE",
			sqlText:     "UPDATE t SET a='1' WHERE id=5",
			contains:    []string{"WHERE id=5"},
			notContains: []string{"'1'"},
		},
		{
			name:     "VALUES 字面量折叠",
			sqlText:  "INSERT INTO t VALUES (1,'x')",
			contains: []string{"VALUES (?)"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Summary(tc.sqlText)
			for _, want := range tc.contains {
				if !strings.Contains(got, want) {
					t.Fatalf("Summary(%q) = %q, want contains %q", tc.sqlText, got, want)
				}
			}
			for _, banned := range tc.notContains {
				if strings.Contains(got, banned) {
					t.Fatalf("Summary(%q) = %q, must not contain %q", tc.sqlText, got, banned)
				}
			}
		})
	}
}

func TestTables(t *testing.T) {
	cases := []struct {
		name     string
		sqlText  string
		contains []string
	}{
		{"INSERT", "INSERT INTO t1 (a) VALUES (1)", []string{"db.t1"}},
		{"UPDATE JOIN", "UPDATE t1 JOIN t2 ON t1.id=t2.id SET t1.a=1", []string{"db.t1", "db.t2"}},
		{"DELETE", "DELETE FROM t1 WHERE id=1", []string{"db.t1"}},
		{"DROP IF EXISTS", "DROP TABLE IF EXISTS t1", []string{"db.t1"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Tables("db", tc.sqlText)
			for _, want := range tc.contains {
				if !strings.Contains(got, want) {
					t.Fatalf("Tables(%q) = %q, want contains %q", tc.sqlText, got, want)
				}
			}
		})
	}
}
