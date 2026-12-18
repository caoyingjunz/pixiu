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

package config

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const DefaultSQLImportMaxFileBytes int64 = 1025 << 20

type SQLImportOptions struct {
	DataDir                 string `yaml:"data_dir"`
	MaxFileBytes            int64  `yaml:"max_file_bytes"`
	MaxStatementBytes       int64  `yaml:"max_statement_bytes"`
	MaxTempBytes            int64  `yaml:"max_temp_bytes"`
	MaxConcurrent           int    `yaml:"max_concurrent"`
	MaxConcurrentDatasource int    `yaml:"max_concurrent_datasource"`
	TotalTimeoutSeconds     int    `yaml:"total_timeout_seconds"`
	StatementTimeoutSeconds int    `yaml:"statement_timeout_seconds"`
	UploadIdleSeconds       int    `yaml:"upload_idle_seconds"`
	RetentionHours          int    `yaml:"retention_hours"`
}

func (o SQLImportOptions) WithDefaults() SQLImportOptions {
	if o.DataDir == "" {
		o.DataDir = filepath.Join(os.TempDir(), "pixiu-sql-imports")
	}
	if o.MaxFileBytes == 0 {
		o.MaxFileBytes = DefaultSQLImportMaxFileBytes
	}
	if o.MaxStatementBytes == 0 {
		o.MaxStatementBytes = 64 << 20
	}
	if o.MaxConcurrent == 0 {
		o.MaxConcurrent = 2
	}
	if o.MaxConcurrentDatasource == 0 {
		o.MaxConcurrentDatasource = 1
	}
	if o.UploadIdleSeconds == 0 {
		o.UploadIdleSeconds = 120
	}
	if o.RetentionHours == 0 {
		o.RetentionHours = 24
	}
	return o
}

func (o SQLImportOptions) Validate() error {
	if o.MaxFileBytes < 0 || o.MaxStatementBytes < 0 || o.MaxTempBytes < 0 ||
		o.MaxConcurrent < 0 || o.MaxConcurrentDatasource < 0 || o.TotalTimeoutSeconds < 0 ||
		o.StatementTimeoutSeconds < 0 || o.UploadIdleSeconds < 0 || o.RetentionHours < 0 {
		return fmt.Errorf("sql_import limits must not be negative")
	}
	if int64(o.TotalTimeoutSeconds) > int64((1<<63-1)/time.Second) ||
		int64(o.StatementTimeoutSeconds) > int64((1<<63-1)/time.Second) ||
		int64(o.UploadIdleSeconds) > int64((1<<63-1)/time.Second) ||
		int64(o.RetentionHours) > int64((1<<63-1)/time.Hour) {
		return fmt.Errorf("sql_import timeout or retention exceeds the supported duration")
	}
	return nil
}
