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

package model

import (
	"time"

	"github.com/caoyingjunz/pixiu/pkg/db/model/pixiu"
)

func init() {
	register(&AiopsMcpServer{}, &AiopsMcpTool{})
}

// AiopsMcpServer stores an external MCP server registration. Only HTTP based
// transports (sse / streamable_http) are supported; stdio is intentionally
// excluded.
type AiopsMcpServer struct {
	pixiu.Model

	Name         string     `gorm:"column:name;type:varchar(128);not null;uniqueIndex:uk_aiops_mcp_servers_name" json:"name"`
	Description  string     `gorm:"column:description;type:text" json:"description"`
	Transport    string     `gorm:"column:transport;type:varchar(32);not null" json:"transport"`
	Endpoint     string     `gorm:"column:endpoint;type:varchar(512);not null" json:"endpoint"`
	AuthType     string     `gorm:"column:auth_type;type:varchar(32);not null;default:'none'" json:"auth_type"`
	Credential   string     `gorm:"column:credential;type:text" json:"-"`
	Enabled      bool       `gorm:"column:enabled;not null;default:true" json:"enabled"`
	ToolFilter   string     `gorm:"column:tool_filter;type:text" json:"tool_filter"`
	Status       string     `gorm:"column:status;type:varchar(32);not null;default:'pending'" json:"status"`
	ErrorMessage string     `gorm:"column:error_message;type:text" json:"error_message"`
	LastSyncAt   *time.Time `gorm:"column:last_sync_at;type:datetime" json:"last_sync_at"`
}

func (AiopsMcpServer) TableName() string {
	return "aiops_mcp_servers"
}

// AiopsMcpTool stores the tool catalog discovered from one external MCP server.
type AiopsMcpTool struct {
	pixiu.Model

	ServerId    int64      `gorm:"column:server_id;not null;index:idx_aiops_mcp_tools_server_id;uniqueIndex:uk_aiops_mcp_tools_server_name,priority:1" json:"server_id"`
	Name        string     `gorm:"column:name;type:varchar(128);not null;uniqueIndex:uk_aiops_mcp_tools_server_name,priority:2" json:"name"`
	Description string     `gorm:"column:description;type:text" json:"description"`
	InputSchema string     `gorm:"column:input_schema;type:longtext" json:"input_schema"`
	Risk        string     `gorm:"column:risk;type:varchar(16);not null;default:'read'" json:"risk"`
	Enabled     bool       `gorm:"column:enabled;not null;default:true" json:"enabled"`
	LastSeen    *time.Time `gorm:"column:last_seen;type:datetime" json:"last_seen"`
}

func (AiopsMcpTool) TableName() string {
	return "aiops_mcp_tools"
}
