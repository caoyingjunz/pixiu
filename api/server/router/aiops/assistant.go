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
	"github.com/gin-gonic/gin"

	"github.com/caoyingjunz/pixiu/api/server/router/apiregistry"
	"github.com/caoyingjunz/pixiu/cmd/app/options"
	"github.com/caoyingjunz/pixiu/pkg/controller"
)

const (
	aiopsBaseURL        = "/pixiu/aiops"
	providerBaseURL     = aiopsBaseURL + "/providers"
	accountBaseURL      = aiopsBaseURL + "/accounts"
	conversationBaseURL = aiopsBaseURL + "/conversations"
	messageBaseURL      = aiopsBaseURL + "/messages"
)

type router struct {
	c controller.PixiuInterface
}

func NewRouter(o *options.Options) {
	r := &router{
		c: o.Controller,
	}
	r.initRoutes(o.HttpEngine)
}

func (r *router) initRoutes(ginEngine *gin.Engine) {
	providerGroup := &apiregistry.Group{
		Name:    "AI运维",
		BaseURL: providerBaseURL,
		Entries: []apiregistry.RouteEntry{
			{Method: "POST", RelativePath: "", Handler: r.createProvider, Description: "Create assistant provider"},
			{Method: "PUT", RelativePath: "/:providerId", Handler: r.updateProvider, Description: "Update assistant provider"},
			{Method: "DELETE", RelativePath: "/:providerId", Handler: r.deleteProvider, Description: "Delete assistant provider"},
			{Method: "GET", RelativePath: "", Handler: r.listProviders, Description: "List assistant providers"},
			{Method: "GET", RelativePath: "/:providerId", Handler: r.getProvider, Description: "Get assistant provider"},
		},
	}
	providerGroup.Register(ginEngine.Group(providerBaseURL), r.c.APIResource())

	accountGroup := &apiregistry.Group{
		Name:    "AI运维",
		BaseURL: accountBaseURL,
		Entries: []apiregistry.RouteEntry{
			{Method: "POST", RelativePath: "", Handler: r.createAccount, Description: "Create assistant account"},
			{Method: "PUT", RelativePath: "/:accountId", Handler: r.updateAccount, Description: "Update assistant account"},
			{Method: "DELETE", RelativePath: "/:accountId", Handler: r.deleteAccount, Description: "Delete assistant account"},
			{Method: "GET", RelativePath: "", Handler: r.listAccounts, Description: "List assistant accounts"},
			{Method: "GET", RelativePath: "/:accountId", Handler: r.getAccount, Description: "Get assistant account"},
		},
	}
	accountGroup.Register(ginEngine.Group(accountBaseURL), r.c.APIResource())

	conversationGroup := &apiregistry.Group{
		Name:    "AI运维",
		BaseURL: conversationBaseURL,
		Entries: []apiregistry.RouteEntry{
			{Method: "DELETE", RelativePath: "/:conversationId", Handler: r.deleteConversation, Description: "Delete conversation"},
			{Method: "GET", RelativePath: "", Handler: r.listConversations, Description: "List conversations"},
			{Method: "GET", RelativePath: "/current", Handler: r.getCurrentConversation, Description: "Get current conversation"},
			{Method: "GET", RelativePath: "/:conversationId", Handler: r.getConversation, Description: "Get conversation"},
			{Method: "GET", RelativePath: "/:conversationId/executions", Handler: r.listConversationExecutions, Description: "List conversation executions"},
			{Method: "PUT", RelativePath: "/current", Handler: r.setCurrentConversation, Description: "Set current conversation"},
			{Method: "PUT", RelativePath: "/:conversationId", Handler: r.updateConversation, Description: "Update conversation title"},
		},
	}
	conversationGroup.Register(ginEngine.Group(conversationBaseURL), r.c.APIResource())

	messageGroup := &apiregistry.Group{
		Name:    "AI运维",
		BaseURL: messageBaseURL,
		Entries: []apiregistry.RouteEntry{
			{Method: "DELETE", RelativePath: "/:messageId", Handler: r.deleteMessage, Description: "Delete message"},
			{Method: "GET", RelativePath: "", Handler: r.listMessages, Description: "List messages"},
			{Method: "GET", RelativePath: "/:messageId", Handler: r.getMessage, Description: "Get message"},
		},
	}
	messageGroup.Register(ginEngine.Group(messageBaseURL), r.c.APIResource())

	respondGroup := &apiregistry.Group{
		Name:    "AI运维",
		BaseURL: aiopsBaseURL,
		Entries: []apiregistry.RouteEntry{
			{Method: "POST", RelativePath: "/respond/stream", Handler: r.stream, Description: "Stream assistant response"},
		},
	}
	respondGroup.Register(ginEngine.Group(aiopsBaseURL), r.c.APIResource())

	r.initMCPRoutes(ginEngine)
	r.initAgentRoutes(ginEngine)
	r.initAlertPolicyRoutes(ginEngine)
	r.initDiagnosticRoutes(ginEngine)
	r.initRcaRoutes(ginEngine)
	r.initQuotaRoutes(ginEngine)
}
