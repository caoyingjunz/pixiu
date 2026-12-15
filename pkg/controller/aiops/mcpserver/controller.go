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

package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"k8s.io/klog/v2"

	apierrors "github.com/caoyingjunz/pixiu/api/server/errors"
	"github.com/caoyingjunz/pixiu/cmd/app/config"
	mcppkg "github.com/caoyingjunz/pixiu/pkg/aiops/mcp"
	controllerutil "github.com/caoyingjunz/pixiu/pkg/controller/util"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/types"
	"github.com/caoyingjunz/pixiu/pkg/util/encryptutil"
	utilerrors "github.com/caoyingjunz/pixiu/pkg/util/errors"
)

const (
	StatusPending   = "pending"
	StatusConnected = "connected"
	StatusError     = "error"

	credentialSaltPrefix = "pixiu-aiops-mcp:"
)

type Interface interface {
	Create(ctx context.Context, req *types.CreateMCPServerRequest) error
	Update(ctx context.Context, req *types.UpdateMCPServerRequest) error
	Delete(ctx context.Context, id int64) error
	Get(ctx context.Context, id int64) (*types.MCPServer, error)
	List(ctx context.Context, listOption types.ListOptions) (interface{}, error)
	Sync(ctx context.Context, id int64) (*types.MCPServer, error)
	ListTools(ctx context.Context, serverId int64) ([]types.MCPTool, error)
	Restore(ctx context.Context) error
}

type controller struct {
	cc       config.Config
	factory  db.ShareDaoFactory
	registry *mcppkg.Registry
	server   *mcppkg.Server
	mu       sync.Mutex
}

func New(cfg config.Config, f db.ShareDaoFactory, registry *mcppkg.Registry, srv *mcppkg.Server) Interface {
	return &controller{
		cc:       cfg,
		factory:  f,
		registry: registry,
		server:   srv,
	}
}

func (c *controller) encryptKey() []byte {
	secret := c.cc.Default.EncryptKey
	if secret == "" {
		secret = credentialSaltPrefix + c.cc.Default.JWTKey
	}
	return encryptutil.DeriveKey(secret)
}

func (c *controller) Create(ctx context.Context, req *types.CreateMCPServerRequest) error {
	if err := controllerutil.CheckAdmin(ctx); err != nil {
		return err
	}
	transport, err := normalizeAndValidateTransport(req.Transport)
	if err != nil {
		return err
	}
	endpoint, err := normalizeAndValidateEndpoint(req.Endpoint)
	if err != nil {
		return err
	}
	authType, err := normalizeAndValidateAuthType(req.AuthType)
	if err != nil {
		return err
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return apierrors.NewError(fmt.Errorf("name is required"), http.StatusBadRequest)
	}
	toolFilter, err := normalizeToolFilter(req.ToolFilter)
	if err != nil {
		return err
	}
	if authType == mcppkg.AuthTypeBearer && strings.TrimSpace(req.Credential) == "" {
		return apierrors.NewError(fmt.Errorf("credential is required when auth_type is bearer"), http.StatusBadRequest)
	}
	if err = c.ensureNameAvailable(ctx, name, 0); err != nil {
		return err
	}

	credential, err := c.encryptCredential(authType, strings.TrimSpace(req.Credential), "")
	if err != nil {
		klog.Errorf("failed to encrypt MCP server credential: %v", err)
		return apierrors.ErrServerInternal
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}

	_, err = c.factory.Aiops().MCPServer().Create(ctx, &model.AiopsMcpServer{
		Name:        name,
		Description: req.Description,
		Transport:   transport,
		Endpoint:    endpoint,
		AuthType:    authType,
		Credential:  credential,
		Enabled:     enabled,
		ToolFilter:  toolFilter,
		Status:      StatusPending,
	})
	if err != nil {
		klog.Errorf("failed to create MCP server: %v", err)
		if utilerrors.IsUniqueConstraintError(err) {
			return apierrors.NewError(fmt.Errorf("MCP server %q already exists", name), http.StatusConflict)
		}
		return apierrors.ErrServerInternal
	}
	return nil
}

func (c *controller) Update(ctx context.Context, req *types.UpdateMCPServerRequest) error {
	if err := controllerutil.CheckAdmin(ctx); err != nil {
		return err
	}
	transport, err := normalizeAndValidateTransport(req.Transport)
	if err != nil {
		return err
	}
	endpoint, err := normalizeAndValidateEndpoint(req.Endpoint)
	if err != nil {
		return err
	}
	authType, err := normalizeAndValidateAuthType(req.AuthType)
	if err != nil {
		return err
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return apierrors.NewError(fmt.Errorf("name is required"), http.StatusBadRequest)
	}
	toolFilter, err := normalizeToolFilter(req.ToolFilter)
	if err != nil {
		return err
	}

	old, err := c.factory.Aiops().MCPServer().Get(ctx, req.Id)
	if err != nil {
		klog.Errorf("failed to get MCP server(%d): %v", req.Id, err)
		return apierrors.ErrServerInternal
	}
	if old == nil {
		return apierrors.NewError(fmt.Errorf("MCP server not found"), http.StatusNotFound)
	}
	if err = c.ensureNameAvailable(ctx, name, req.Id); err != nil {
		return err
	}

	credential, err := c.encryptCredential(authType, strings.TrimSpace(req.Credential), old.Credential)
	if err != nil {
		if err == errCredentialRequired {
			return apierrors.NewError(err, http.StatusBadRequest)
		}
		klog.Errorf("failed to encrypt MCP server credential: %v", err)
		return apierrors.ErrServerInternal
	}

	enabled := old.Enabled
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	connectionChanged := old.Transport != transport ||
		old.Endpoint != endpoint ||
		old.AuthType != authType ||
		old.Credential != credential

	updates := map[string]interface{}{
		"name":        name,
		"description": req.Description,
		"transport":   transport,
		"endpoint":    endpoint,
		"auth_type":   authType,
		"credential":  credential,
		"enabled":     enabled,
		"tool_filter": toolFilter,
	}
	if connectionChanged {
		updates["status"] = StatusPending
		updates["error_message"] = ""
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if err = c.factory.Aiops().MCPServer().Update(ctx, req.Id, req.ResourceVersion, updates); err != nil {
		if utilerrors.IsRecordNotFound(err) {
			return apierrors.NewError(fmt.Errorf("MCP server not found or resource version conflict"), http.StatusConflict)
		}
		klog.Errorf("failed to update MCP server(%d): %v", req.Id, err)
		return apierrors.ErrServerInternal
	}

	updated, err := c.factory.Aiops().MCPServer().Get(ctx, req.Id)
	if err != nil || updated == nil {
		klog.Errorf("failed to reload MCP server(%d): %v", req.Id, err)
		return apierrors.ErrServerInternal
	}

	c.registry.UnregisterByServer(updated.Id)
	if updated.Enabled && !connectionChanged {
		tools, listErr := c.factory.Aiops().MCPTool().List(ctx, db.WithMCPServerId(updated.Id))
		if listErr != nil {
			klog.Errorf("failed to list MCP tools for server(%d): %v", updated.Id, listErr)
		} else {
			c.registerTools(updated, tools)
		}
	}
	if c.server != nil {
		c.server.RefreshTools()
	}
	return nil
}

func (c *controller) Delete(ctx context.Context, id int64) error {
	if err := controllerutil.CheckAdmin(ctx); err != nil {
		return err
	}
	old, err := c.factory.Aiops().MCPServer().Get(ctx, id)
	if err != nil {
		klog.Errorf("failed to get MCP server(%d): %v", id, err)
		return apierrors.ErrServerInternal
	}
	if old == nil {
		return apierrors.NewError(fmt.Errorf("MCP server not found"), http.StatusNotFound)
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if err = c.factory.Aiops().MCPServer().Delete(ctx, id); err != nil {
		if utilerrors.IsRecordNotFound(err) {
			return apierrors.NewError(fmt.Errorf("MCP server not found"), http.StatusNotFound)
		}
		klog.Errorf("failed to delete MCP server(%d): %v", id, err)
		return apierrors.ErrServerInternal
	}
	if err = c.factory.Aiops().MCPTool().DeleteByServerId(ctx, id); err != nil {
		klog.Errorf("failed to delete MCP tools for server(%d): %v", id, err)
	}
	c.registry.UnregisterByServer(id)
	if c.server != nil {
		c.server.RefreshTools()
	}
	return nil
}

func (c *controller) Get(ctx context.Context, id int64) (*types.MCPServer, error) {
	object, err := c.factory.Aiops().MCPServer().Get(ctx, id)
	if err != nil {
		klog.Errorf("failed to get MCP server(%d): %v", id, err)
		return nil, apierrors.ErrServerInternal
	}
	if object == nil {
		return nil, apierrors.NewError(fmt.Errorf("MCP server not found"), http.StatusNotFound)
	}
	return modelToType(object), nil
}

func (c *controller) List(ctx context.Context, listOption types.ListOptions) (interface{}, error) {
	listOption.SetDefaultPageOption()

	pageResult := types.PageResult{
		PageRequest: types.PageRequest{
			Page:  listOption.Page,
			Limit: listOption.Limit,
		},
	}

	opts := []db.Options{db.WithNameLike(listOption.NameSelector)}
	if listOption.Enabled != nil {
		opts = append(opts, db.WithEnabled(*listOption.Enabled))
	}

	var err error
	pageResult.Total, err = c.factory.Aiops().MCPServer().Count(ctx, opts...)
	if err != nil {
		klog.Errorf("failed to count MCP servers: %v", err)
		return nil, apierrors.ErrServerInternal
	}

	offset := (listOption.Page - 1) * listOption.Limit
	opts = append(opts,
		db.WithModifyOrderByDesc(),
		db.WithOffset(offset),
		db.WithLimit(listOption.Limit),
	)

	objects, err := c.factory.Aiops().MCPServer().List(ctx, opts...)
	if err != nil {
		klog.Errorf("failed to list MCP servers: %v", err)
		return nil, apierrors.ErrServerInternal
	}

	items := make([]types.MCPServer, 0, len(objects))
	for i := range objects {
		items = append(items, *modelToType(&objects[i]))
	}
	pageResult.Items = items
	return pageResult, nil
}

func (c *controller) Sync(ctx context.Context, id int64) (*types.MCPServer, error) {
	if err := controllerutil.CheckAdmin(ctx); err != nil {
		return nil, err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	object, err := c.factory.Aiops().MCPServer().Get(ctx, id)
	if err != nil {
		klog.Errorf("failed to get MCP server(%d): %v", id, err)
		return nil, apierrors.ErrServerInternal
	}
	if object == nil {
		return nil, apierrors.NewError(fmt.Errorf("MCP server not found"), http.StatusNotFound)
	}

	syncCtx, cancel := context.WithTimeout(ctx, mcppkg.DefaultTimeout)
	defer cancel()

	remoteTools, syncErr := mcppkg.ListExternalTools(syncCtx, c.serverConfig(object))
	now := time.Now()
	if syncErr != nil {
		errorMessage := mcppkg.TruncateOutput(syncErr.Error())
		if updateErr := c.factory.Aiops().MCPServer().Update(ctx, id, object.ResourceVersion, map[string]interface{}{
			"status":        StatusError,
			"error_message": errorMessage,
			"last_sync_at":  now,
		}); updateErr != nil {
			klog.Errorf("failed to persist MCP server sync error(%d): %v", id, updateErr)
		}
		return nil, apierrors.NewError(fmt.Errorf("failed to sync MCP server: %v", syncErr), http.StatusBadGateway)
	}

	filter, err := parseToolFilter(object.ToolFilter)
	if err != nil {
		return nil, apierrors.NewError(err, http.StatusBadRequest)
	}
	persisted := make([]model.AiopsMcpTool, 0, len(remoteTools))
	for _, tool := range remoteTools {
		name := strings.TrimSpace(tool.Name)
		if name == "" {
			continue
		}
		if len(filter) > 0 && !filter[name] {
			continue
		}
		risk := mcppkg.NormalizeRisk(string(tool.Risk))
		persisted = append(persisted, model.AiopsMcpTool{
			ServerId:    id,
			Name:        name,
			Description: tool.Description,
			InputSchema: string(tool.InputSchema),
			Risk:        string(risk),
			Enabled:     true,
			LastSeen:    &now,
		})
	}

	if err = c.factory.Aiops().MCPTool().ReplaceForServer(ctx, id, persisted); err != nil {
		klog.Errorf("failed to replace MCP tools for server(%d): %v", id, err)
		return nil, apierrors.ErrServerInternal
	}
	if err = c.factory.Aiops().MCPServer().Update(ctx, id, object.ResourceVersion, map[string]interface{}{
		"status":        StatusConnected,
		"error_message": "",
		"last_sync_at":  now,
	}); err != nil {
		if utilerrors.IsRecordNotFound(err) {
			return nil, apierrors.NewError(fmt.Errorf("MCP server resource version conflict"), http.StatusConflict)
		}
		klog.Errorf("failed to update MCP server sync status(%d): %v", id, err)
		return nil, apierrors.ErrServerInternal
	}
	updated, err := c.factory.Aiops().MCPServer().Get(ctx, id)
	if err != nil || updated == nil {
		klog.Errorf("failed to reload MCP server(%d): %v", id, err)
		return nil, apierrors.ErrServerInternal
	}

	c.registry.UnregisterByServer(id)
	if updated.Enabled {
		c.registerTools(updated, persisted)
	}
	if c.server != nil {
		c.server.RefreshTools()
	}
	return modelToType(updated), nil
}

func (c *controller) ListTools(ctx context.Context, serverId int64) ([]types.MCPTool, error) {
	server, err := c.factory.Aiops().MCPServer().Get(ctx, serverId)
	if err != nil {
		klog.Errorf("failed to get MCP server(%d): %v", serverId, err)
		return nil, apierrors.ErrServerInternal
	}
	if server == nil {
		return nil, apierrors.NewError(fmt.Errorf("MCP server not found"), http.StatusNotFound)
	}
	tools, err := c.factory.Aiops().MCPTool().List(ctx, db.WithMCPServerId(serverId), db.WithOrderByDesc())
	if err != nil {
		klog.Errorf("failed to list MCP tools for server(%d): %v", serverId, err)
		return nil, apierrors.ErrServerInternal
	}
	items := make([]types.MCPTool, 0, len(tools))
	for i := range tools {
		items = append(items, *modelToolToType(&tools[i], server.Name))
	}
	return items, nil
}

// Restore registers persisted tools of enabled servers into the registry on
// startup. Credentials are only decrypted at tool execution time.
func (c *controller) Restore(ctx context.Context) error {
	servers, err := c.factory.Aiops().MCPServer().List(ctx, db.WithEnabled(true))
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range servers {
		server := &servers[i]
		tools, listErr := c.factory.Aiops().MCPTool().List(ctx, db.WithMCPServerId(server.Id))
		if listErr != nil {
			klog.Errorf("failed to restore MCP tools for server(%d): %v", server.Id, listErr)
			continue
		}
		c.registerTools(server, tools)
	}
	return nil
}

func (c *controller) registerTools(server *model.AiopsMcpServer, tools []model.AiopsMcpTool) {
	if server == nil || c.registry == nil {
		return
	}
	for i := range tools {
		tool := tools[i]
		if !tool.Enabled {
			continue
		}
		exposedName := mcppkg.QualifiedName(server.Name, tool.Name)
		serverId := server.Id
		remoteName := tool.Name
		entry := mcppkg.Tool{
			Name:        exposedName,
			Description: tool.Description,
			InputSchema: parseInputSchema(tool.InputSchema),
			Risk:        mcppkg.NormalizeRisk(tool.Risk),
			Source:      mcppkg.SourceExternal,
			ServerId:    server.Id,
			ServerName:  server.Name,
			Enabled:     true,
			Handler: func(ctx context.Context, raw json.RawMessage) (any, error) {
				args := map[string]interface{}{}
				if len(raw) > 0 {
					if err := json.Unmarshal(raw, &args); err != nil {
						return nil, fmt.Errorf("parse tool arguments: %v", err)
					}
				}
				return c.callExternal(ctx, serverId, remoteName, args)
			},
		}
		if err := c.registry.Register(entry); err != nil {
			klog.Errorf("failed to register MCP tool %s: %v", exposedName, err)
		}
	}
}

func (c *controller) callExternal(ctx context.Context, serverId int64, toolName string, args map[string]interface{}) (string, error) {
	object, err := c.factory.Aiops().MCPServer().Get(ctx, serverId)
	if err != nil {
		return "", err
	}
	if object == nil || !object.Enabled {
		return "", fmt.Errorf("external MCP server is unavailable")
	}
	return mcppkg.CallExternalTool(ctx, c.serverConfig(object), toolName, args)
}

func (c *controller) serverConfig(object *model.AiopsMcpServer) mcppkg.ServerConfig {
	credential := ""
	if object.AuthType == mcppkg.AuthTypeBearer && object.Credential != "" {
		plaintext, err := encryptutil.Decrypt(object.Credential, c.encryptKey())
		if err != nil {
			klog.Errorf("failed to decrypt MCP server(%d) credential: %v", object.Id, err)
		} else {
			credential = plaintext
		}
	}
	return mcppkg.ServerConfig{
		Transport:  object.Transport,
		Endpoint:   object.Endpoint,
		AuthType:   object.AuthType,
		Credential: credential,
		Timeout:    mcppkg.DefaultTimeout,
	}
}

var errCredentialRequired = fmt.Errorf("credential is required when auth_type is bearer")

func (c *controller) encryptCredential(authType, plaintext, existing string) (string, error) {
	if authType != mcppkg.AuthTypeBearer {
		return "", nil
	}
	if plaintext == "" {
		if existing == "" {
			return "", errCredentialRequired
		}
		return existing, nil
	}
	return encryptutil.Encrypt([]byte(plaintext), c.encryptKey())
}

func (c *controller) ensureNameAvailable(ctx context.Context, name string, excludeId int64) error {
	objects, err := c.factory.Aiops().MCPServer().List(ctx, db.WithName(name))
	if err != nil {
		klog.Errorf("failed to check MCP server name %q: %v", name, err)
		return apierrors.ErrServerInternal
	}
	for i := range objects {
		if objects[i].Id != excludeId {
			return apierrors.NewError(fmt.Errorf("MCP server %q already exists", name), http.StatusConflict)
		}
	}
	return nil
}

func normalizeAndValidateTransport(value string) (string, error) {
	transport := mcppkg.NormalizeTransport(value)
	if err := mcppkg.ValidateTransport(transport); err != nil {
		return "", apierrors.NewError(err, http.StatusBadRequest)
	}
	return transport, nil
}

func normalizeAndValidateEndpoint(value string) (string, error) {
	endpoint := strings.TrimSpace(value)
	if err := mcppkg.ValidateEndpoint(endpoint); err != nil {
		return "", apierrors.NewError(err, http.StatusBadRequest)
	}
	return endpoint, nil
}

func normalizeAndValidateAuthType(value string) (string, error) {
	authType := mcppkg.NormalizeAuthType(value)
	if err := mcppkg.ValidateAuthType(authType); err != nil {
		return "", apierrors.NewError(err, http.StatusBadRequest)
	}
	return authType, nil
}

func normalizeToolFilter(value string) (string, error) {
	names, err := parseToolFilter(value)
	if err != nil {
		return "", apierrors.NewError(err, http.StatusBadRequest)
	}
	if len(names) == 0 {
		return "", nil
	}
	list := make([]string, 0, len(names))
	for name := range names {
		list = append(list, name)
	}
	data, err := json.Marshal(list)
	if err != nil {
		return "", apierrors.NewError(err, http.StatusBadRequest)
	}
	return string(data), nil
}

func parseToolFilter(value string) (map[string]bool, error) {
	value = strings.TrimSpace(value)
	result := map[string]bool{}
	if value == "" {
		return result, nil
	}
	var names []string
	if strings.HasPrefix(value, "[") {
		if err := json.Unmarshal([]byte(value), &names); err != nil {
			return nil, fmt.Errorf("invalid tool_filter JSON array: %v", err)
		}
	} else {
		names = strings.Split(value, ",")
	}
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name != "" {
			result[name] = true
		}
	}
	return result, nil
}

func parseInputSchema(raw string) map[string]interface{} {
	raw = strings.TrimSpace(raw)
	if raw != "" {
		var schema map[string]interface{}
		if err := json.Unmarshal([]byte(raw), &schema); err == nil && len(schema) > 0 {
			return schema
		}
	}
	return mcppkg.ObjectSchema(nil, nil)
}

func modelToType(object *model.AiopsMcpServer) *types.MCPServer {
	return &types.MCPServer{
		PixiuMeta: types.PixiuMeta{
			Id:              object.Id,
			ResourceVersion: object.ResourceVersion,
		},
		TimeMeta: types.TimeMeta{
			GmtCreate:   object.GmtCreate,
			GmtModified: object.GmtModified,
		},
		Name:         object.Name,
		Description:  object.Description,
		Transport:    object.Transport,
		Endpoint:     object.Endpoint,
		AuthType:     object.AuthType,
		Enabled:      object.Enabled,
		ToolFilter:   object.ToolFilter,
		Status:       object.Status,
		ErrorMessage: object.ErrorMessage,
		LastSyncAt:   object.LastSyncAt,
	}
}

func modelToolToType(object *model.AiopsMcpTool, serverName string) *types.MCPTool {
	return &types.MCPTool{
		PixiuMeta: types.PixiuMeta{
			Id:              object.Id,
			ResourceVersion: object.ResourceVersion,
		},
		TimeMeta: types.TimeMeta{
			GmtCreate:   object.GmtCreate,
			GmtModified: object.GmtModified,
		},
		ServerId:    object.ServerId,
		ServerName:  serverName,
		Name:        object.Name,
		Description: object.Description,
		InputSchema: object.InputSchema,
		Risk:        object.Risk,
		Enabled:     object.Enabled,
		LastSeen:    object.LastSeen,
	}
}
