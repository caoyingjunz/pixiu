/*
Copyright 2021 The Pixiu Authors.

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

package proxy

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/caoyingjunz/pixiu/pkg/controller/datasource"
	datasourceauth "github.com/caoyingjunz/pixiu/pkg/datasource/auth"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/types"
)

const upstreamDatasourceIDHeader = "X-Pixiu-Datasource-Id"

// datasourceTLSSkipVerify 读取已保存数据源是否跳过上游证书校验（日志/中间件共用 log，告警用 alert）。
func datasourceTLSSkipVerify(datasource *types.Datasource) bool {
	if datasource == nil {
		return false
	}
	switch datasource.Type {
	case model.DatasourceTypeLog, model.DatasourceTypeMiddleware:
		return datasource.Config.Log != nil && datasource.Config.Log.TLSSkipVerify
	case model.DatasourceTypeAlert:
		return datasource.Config.Alert != nil && datasource.Config.Alert.TLSSkipVerify
	default:
		return false
	}
}

// resolveProxyDatasource consumes the datasource ID before forwarding upstream.
// proxyCluster 为集群代理路径的被代理集群名（如 /pixiu/proxy/{cluster}/...）：
// 该路径已由 AuthorizeClusterAccessByName 完成集群级鉴权，数据源仅用于注入上游凭证，
// 按集群归属校验（WithProxyCluster）而非数据源级 owner 校验；
// 外部代理路径传空串，维持原有的数据源级资源校验。
func (p *proxyRouter) resolveProxyDatasource(c *gin.Context, proxyCluster string) (*types.Datasource, error) {
	dsIDStr := strings.TrimSpace(c.Request.Header.Get(upstreamDatasourceIDHeader))
	if dsIDStr == "" {
		return nil, nil
	}
	c.Request.Header.Del(upstreamDatasourceIDHeader)

	datasourceID, err := strconv.ParseInt(dsIDStr, 10, 64)
	if err != nil || datasourceID <= 0 {
		return nil, fmt.Errorf("invalid datasource id")
	}
	opts := []datasource.GetOption{datasource.WithCredentials()}
	if proxyCluster != "" {
		opts = append(opts, datasource.WithProxyCluster(proxyCluster))
	}
	datasource, err := p.c.Datasource().Get(c, datasourceID, opts...)
	if err != nil {
		return nil, err
	}
	if datasource == nil {
		return nil, fmt.Errorf("datasource %d not found", datasourceID)
	}
	return datasource, nil
}

// validateInternalDatasourceTarget binds datasource credentials to their Service target.
func validateInternalDatasourceTarget(datasource *types.Datasource, target *serviceProxyTarget) error {
	baseURL, err := datasourceauth.DatasourceURL(datasource)
	if err != nil {
		return err
	}
	base, err := url.Parse(baseURL)
	if err != nil {
		return fmt.Errorf("invalid datasource URL: %w", err)
	}
	parts := strings.Split(base.Hostname(), ".")
	if len(parts) < 2 || target == nil || parts[0] != target.service || parts[1] != target.namespace {
		return fmt.Errorf("proxy target does not match datasource %d", datasource.Id)
	}
	if datasourceauth.EffectivePort(base) != target.port {
		return fmt.Errorf("proxy target does not match datasource %d", datasource.Id)
	}
	return nil
}
