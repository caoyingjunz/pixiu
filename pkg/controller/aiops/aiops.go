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

package aiops

import (
	"context"
	"net/http"
	"time"

	"k8s.io/klog/v2"

	"github.com/caoyingjunz/pixiu/cmd/app/config"
	agentruntime "github.com/caoyingjunz/pixiu/pkg/aiops/agent"
	mcppkg "github.com/caoyingjunz/pixiu/pkg/aiops/mcp"
	"github.com/caoyingjunz/pixiu/pkg/controller/aiops/account"
	agentctrl "github.com/caoyingjunz/pixiu/pkg/controller/aiops/agent"
	"github.com/caoyingjunz/pixiu/pkg/controller/aiops/alertpolicy"
	"github.com/caoyingjunz/pixiu/pkg/controller/aiops/approval"
	"github.com/caoyingjunz/pixiu/pkg/controller/aiops/conversation"
	diagnosticctrl "github.com/caoyingjunz/pixiu/pkg/controller/aiops/diagnostic"
	kbctrl "github.com/caoyingjunz/pixiu/pkg/controller/aiops/kb"
	"github.com/caoyingjunz/pixiu/pkg/controller/aiops/mcpserver"
	"github.com/caoyingjunz/pixiu/pkg/controller/aiops/message"
	"github.com/caoyingjunz/pixiu/pkg/controller/aiops/provider"
	quotactrl "github.com/caoyingjunz/pixiu/pkg/controller/aiops/quota"
	rcactrl "github.com/caoyingjunz/pixiu/pkg/controller/aiops/rca"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/types"
)

type Getter interface {
	Aiops() Interface
}

type Interface interface {
	Stream(ctx context.Context, req *types.AiopsRespondRequest, emit func(*types.AiopsStreamEvent) error) (*types.AiopsRespondResponse, error)

	Provider() provider.Interface
	Account() account.Interface
	Conversation() conversation.Interface
	Message() message.Interface
	MCPServer() mcpserver.Interface
	MCP() *mcppkg.Server
	Agent() agentctrl.Interface
	Approval() approval.Interface
	AlertPolicy() alertpolicy.Interface
	Diagnostic() diagnosticctrl.Interface
	KB() kbctrl.Interface
	Rca() rcactrl.Interface
	Quota() quotactrl.Interface
}

type controller struct {
	cc           config.Config
	factory      db.ShareDaoFactory
	client       *http.Client
	provider     provider.Interface
	account      account.Interface
	conversation conversation.Interface
	message      message.Interface
	mcpRegistry  *mcppkg.Registry
	mcpServer    *mcppkg.Server
	mcpServers   mcpserver.Interface
	agentRuntime *agentruntime.Runtime
	agent        agentctrl.Interface
	approval     approval.Interface
	alertPolicy  alertpolicy.Interface
	diagnostic   diagnosticctrl.Interface
	kb           kbctrl.Interface
	rca          rcactrl.Interface
	quota        quotactrl.Interface
}

func New(cfg config.Config, f db.ShareDaoFactory) Interface {
	registry := mcppkg.NewRegistry()
	if err := mcppkg.RegisterBuiltin(registry, f); err != nil {
		klog.Errorf("failed to register builtin MCP tools: %v", err)
	}
	mcpSrv := mcppkg.NewServer(registry)
	mcpServers := mcpserver.New(cfg, f, registry, mcpSrv)
	if err := mcpServers.Restore(context.Background()); err != nil {
		klog.Errorf("failed to restore external MCP tools: %v", err)
	}
	mcpSrv.RefreshTools()
	rt := agentruntime.NewRuntime(f, registry)
	rt.SetGuardEnabled(cfg.IsAiopsGuardEnabled())
	agentCtrl := agentctrl.New(cfg, f, rt)
	seedCtx := db.WithDBContext(context.Background())
	if err := agentCtrl.EnsureBuiltin(seedCtx); err != nil {
		klog.Errorf("failed to seed builtin aiops agents: %v", err)
	}
	return &controller{
		cc:           cfg,
		factory:      f,
		client:       &http.Client{Timeout: 60 * time.Second},
		provider:     provider.New(cfg, f),
		account:      account.New(cfg, f),
		conversation: conversation.New(cfg, f),
		message:      message.New(cfg, f),
		mcpRegistry:  registry,
		mcpServer:    mcpSrv,
		mcpServers:   mcpServers,
		agentRuntime: rt,
		agent:        agentCtrl,
		approval:     approval.New(cfg, f),
		alertPolicy:  alertpolicy.New(cfg, f),
		diagnostic:   diagnosticctrl.New(cfg, f),
		kb:           kbctrl.New(cfg, f),
		rca:          rcactrl.New(cfg, f, agentCtrl),
		quota:        quotactrl.New(cfg, f),
	}
}

func (c *controller) MCPServer() mcpserver.Interface {
	return c.mcpServers
}

func (c *controller) MCP() *mcppkg.Server {
	return c.mcpServer
}

func (c *controller) Provider() provider.Interface {
	return c.provider
}

func (c *controller) Account() account.Interface {
	return c.account
}

func (c *controller) Conversation() conversation.Interface {
	return c.conversation
}

func (c *controller) Message() message.Interface {
	return c.message
}

func (c *controller) Agent() agentctrl.Interface {
	return c.agent
}

func (c *controller) Approval() approval.Interface {
	return c.approval
}

func (c *controller) AlertPolicy() alertpolicy.Interface {
	return c.alertPolicy
}

func (c *controller) Diagnostic() diagnosticctrl.Interface {
	return c.diagnostic
}

func (c *controller) KB() kbctrl.Interface {
	return c.kb
}

func (c *controller) Rca() rcactrl.Interface {
	return c.rca
}

func (c *controller) Quota() quotactrl.Interface {
	return c.quota
}
