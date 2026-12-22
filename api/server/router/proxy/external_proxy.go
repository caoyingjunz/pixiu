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
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/caoyingjunz/pixiu/api/server/httputils"
	datasourceauth "github.com/caoyingjunz/pixiu/pkg/datasource/auth"
	"github.com/caoyingjunz/pixiu/pkg/types"
)

const (
	externalProxyTargetQueryKey         = "url"
	externalProxyAuthorizationHeaderKey = "X-Pixiu-Proxy-Authorization"
	// externalProxyTLSSkipVerifyHeaderKey 供添加模式（尚无数据源 ID）透传「跳过证书校验」的表单状态
	externalProxyTLSSkipVerifyHeaderKey = "X-Pixiu-TLS-Skip-Verify"
)

const (
	externalProxyMaxBodyBytes          int64 = 10 << 20
	externalProxyDialTimeout                 = 10 * time.Second
	externalProxyTLSHandshakeTimeout         = 10 * time.Second
	externalProxyResponseHeaderTimeout       = 30 * time.Second
	externalProxyIdleConnTimeout             = 90 * time.Second
	externalProxyRequestTimeout              = 60 * time.Second
)

var errExternalProxyResponseTooLarge = errors.New("external proxy response exceeds size limit")
var errExternalProxyRequestTooLarge = errors.New("external proxy request exceeds size limit")

// newExternalProxyTransport 构建上游 HTTP transport；skipTLSVerify 用于自签/内网 CA 场景。
func newExternalProxyTransport(skipTLSVerify bool) *http.Transport {
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout: externalProxyDialTimeout,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       externalProxyIdleConnTimeout,
		TLSHandshakeTimeout:   externalProxyTLSHandshakeTimeout,
		ExpectContinueTimeout: 1 * time.Second,
		ResponseHeaderTimeout: externalProxyResponseHeaderTimeout,
	}
	if skipTLSVerify {
		// 自签证书或内网 CA 无法进系统信任库，由用户显式开启跳过校验
		transport.TLSClientConfig = &tls.Config{
			InsecureSkipVerify: true,             //nolint:gosec
			MinVersion:         tls.VersionTLS12, // 公有云托管服务的最低要求
		}
	}
	return transport
}

var (
	externalProxyTransport         = newExternalProxyTransport(false)
	externalProxyInsecureTransport = newExternalProxyTransport(true)
)

// externalProxyTransportFor 按是否跳过证书校验选择上游 transport。
func externalProxyTransportFor(skipTLSVerify bool) *http.Transport {
	if skipTLSVerify {
		return externalProxyInsecureTransport
	}
	return externalProxyTransport
}

func (p *proxyRouter) externalProxyHandler(c *gin.Context) {
	resp := httputils.NewResponse()
	// 剥离上游 401 认证挑战头，避免浏览器弹出原生 Basic Auth 登录框
	c.Writer = &challengeStrippingResponseWriter{ResponseWriter: c.Writer}
	ctx, cancel := context.WithTimeout(c.Request.Context(), externalProxyRequestTimeout)
	defer cancel()
	c.Request = c.Request.WithContext(ctx)
	if c.Request.ContentLength > externalProxyMaxBodyBytes {
		httputils.SetFailed(c, resp, errExternalProxyRequestTooLarge)
		return
	}
	if c.Request.Body != nil {
		c.Request.Body = newMaxBytesReadCloser(c.Request.Body, externalProxyMaxBodyBytes, errExternalProxyRequestTooLarge)
	}

	var req struct {
		Act string `uri:"act"`
	}
	if err := c.ShouldBindUri(&req); err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}

	// gin 路由参数会解码转义字符（如 %2F → /），导致 RabbitMQ 默认 vhost 路径失真，
	// 因此转发路径改用原始转义形式重建，解码形式仅用于校验。
	escapedAct := escapedProxyAct(c)
	target, err := resolveExternalProxyTarget(c, req.Act, escapedAct)
	if err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	datasource, err := p.resolveProxyDatasource(c, "")
	if err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	if datasource != nil {
		if err := datasourceauth.ValidateExternalTarget(datasource, target); err != nil {
			httputils.SetFailed(c, resp, err)
			return
		}
	}
	skipTLSVerify := resolveExternalProxyTLSSkipVerify(c, datasource)
	datasourceAuth, err := p.prepareExternalDatasourceRequest(c, target, datasource, skipTLSVerify)
	if err != nil {
		httputils.SetFailed(c, resp, err)
		return
	}
	p.forwardExternalRequest(c, resp, target, c.Request, datasourceAuth, skipTLSVerify)
}

// resolveExternalProxyTLSSkipVerify 决定本次转发是否跳过上游证书校验。
// 请求头优先（添加模式尚无数据源 ID，只能靠表单状态透传），否则取已保存数据源的配置。
func resolveExternalProxyTLSSkipVerify(c *gin.Context, datasource *types.Datasource) bool {
	raw := strings.TrimSpace(c.Request.Header.Get(externalProxyTLSSkipVerifyHeaderKey))
	// 该头只对后端有效，不能透传给上游
	c.Request.Header.Del(externalProxyTLSSkipVerifyHeaderKey)
	if raw != "" {
		if skip, err := strconv.ParseBool(raw); err == nil {
			return skip
		}
	}
	return datasourceTLSSkipVerify(datasource)
}

func resolveExternalProxyTarget(c *gin.Context, act, escapedAct string) (*url.URL, error) {
	raw := strings.TrimSpace(c.Query(externalProxyTargetQueryKey))
	if raw == "" {
		return nil, fmt.Errorf("missing %s query parameter", externalProxyTargetQueryKey)
	}

	baseURL, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid %s: %w", externalProxyTargetQueryKey, err)
	}
	if baseURL.Scheme != "http" && baseURL.Scheme != "https" {
		return nil, fmt.Errorf("%s must use http or https scheme", externalProxyTargetQueryKey)
	}
	if baseURL.Host == "" {
		return nil, fmt.Errorf("%s must include host", externalProxyTargetQueryKey)
	}

	targetURL := *baseURL
	targetURL.Path = joinUpstreamProxyPath(baseURL.Path, act)
	targetURL.RawPath = joinUpstreamProxyPath(baseURL.EscapedPath(), escapedAct)

	query := c.Request.URL.Query()
	query.Del(externalProxyTargetQueryKey)
	mergedQuery := baseURL.Query()
	for key, values := range query {
		mergedQuery.Del(key)
		for _, value := range values {
			mergedQuery.Add(key, value)
		}
	}
	targetURL.RawQuery = mergedQuery.Encode()
	return &targetURL, nil
}

func (p *proxyRouter) forwardExternalRequest(c *gin.Context, resp *httputils.Response, targetURL *url.URL, upstreamReq *http.Request, datasourceAuth string, skipTLSVerify bool) {
	reverseProxy := httputil.NewSingleHostReverseProxy(targetURL)
	reverseProxy.Transport = externalProxyTransportFor(skipTLSVerify)
	reverseProxy.Director = func(r *http.Request) {
		r.URL.Scheme = targetURL.Scheme
		r.URL.Host = targetURL.Host
		r.URL.Path = targetURL.Path
		r.URL.RawPath = targetURL.RawPath
		r.URL.RawQuery = targetURL.RawQuery
		r.Host = targetURL.Host
		r.Method = upstreamReq.Method

		r.Header = make(http.Header)
		for key, values := range upstreamReq.Header {
			lowerKey := strings.ToLower(strings.TrimSpace(key))
			if lowerKey == "authorization" || lowerKey == "cookie" || lowerKey == strings.ToLower(externalProxyAuthorizationHeaderKey) || lowerKey == strings.ToLower(upstreamDatasourceIDHeader) || lowerKey == strings.ToLower(externalProxyTLSSkipVerifyHeaderKey) {
				continue
			}
			for _, value := range values {
				r.Header.Add(key, value)
			}
		}

		if datasourceAuth != "" {
			r.Header.Set("Authorization", datasourceAuth)
		} else if proxyAuth := strings.TrimSpace(upstreamReq.Header.Get(externalProxyAuthorizationHeaderKey)); proxyAuth != "" {
			r.Header.Set("Authorization", proxyAuth)
		}
	}
	reverseProxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, proxyErr error) {
		httputils.SetFailed(c, resp, proxyErr)
	}
	reverseProxy.ModifyResponse = func(r *http.Response) error {
		if r != nil {
			r.Header.Del("WWW-Authenticate")
			r.Header.Del("Proxy-Authenticate")
			if r.Body != nil {
				if r.ContentLength > externalProxyMaxBodyBytes {
					r.Body.Close()
					return errExternalProxyResponseTooLarge
				}
				r.Body = newMaxBytesReadCloser(r.Body, externalProxyMaxBodyBytes, errExternalProxyResponseTooLarge)
			}
		}
		return nil
	}
	reverseProxy.ServeHTTP(c.Writer, upstreamReq)
}

type maxBytesReadCloser struct {
	rc        io.ReadCloser
	remaining int64
	limitErr  error
}

func newMaxBytesReadCloser(rc io.ReadCloser, limit int64, limitErr error) io.ReadCloser {
	return &maxBytesReadCloser{
		rc:        rc,
		remaining: limit,
		limitErr:  limitErr,
	}
}

func (m *maxBytesReadCloser) Read(p []byte) (int, error) {
	if m.remaining <= 0 {
		return 0, m.limitErr
	}

	maxRead := len(p)
	if int64(maxRead) > m.remaining {
		maxRead = int(m.remaining)
	}

	n, err := m.rc.Read(p[:maxRead])
	m.remaining -= int64(n)
	if err != nil {
		return n, err
	}

	if m.remaining == 0 {
		var probe [1]byte
		probeN, probeErr := m.rc.Read(probe[:])
		if probeN > 0 || (probeErr != nil && !errors.Is(probeErr, io.EOF)) {
			return n, m.limitErr
		}
		return n, io.EOF
	}

	return n, nil
}

func (m *maxBytesReadCloser) Close() error {
	return m.rc.Close()
}

// escapedProxyAct 返回外部代理路由的原始转义上游路径（保留 %2F 等转义字符）。
// gin 的 *act 路由参数已被解码，不能直接用于转发。
func escapedProxyAct(c *gin.Context) string {
	escaped := strings.TrimPrefix(c.Request.URL.EscapedPath(), externalProxyBaseURL)
	if escaped == "" {
		escaped = "/"
	}
	return escaped
}

func joinUpstreamProxyPath(basePath string, act string) string {
	trimmedBase := strings.TrimRight(basePath, "/")
	trimmedAct := "/" + strings.TrimLeft(act, "/")
	if trimmedBase == "" {
		return trimmedAct
	}
	if trimmedAct == "/" {
		return trimmedBase
	}
	return trimmedBase + trimmedAct
}
