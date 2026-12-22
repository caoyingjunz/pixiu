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

package token

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v4"
)

type Claims struct {
	jwt.RegisteredClaims

	Id     int64  `json:"id"`
	Name   string `json:"name"`   // 用户名
	Tenant int64  `json:"tenant"` // 租户id，预留，后续可能会用到

	Role int64 `json:"role"` // 角色ID
}

// GenerateToken 生成 token
func GenerateToken(uid int64, name string, tenant int64, jwtKey []byte) (string, error) {
	// Generate jwt, 临时有效期 360 分钟
	nowTime := time.Now()
	expiresTime := nowTime.Add(360 * time.Minute)
	claims := &Claims{
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(expiresTime), // 过期时间
			IssuedAt:  jwt.NewNumericDate(nowTime),     // 签发时间
			NotBefore: jwt.NewNumericDate(nowTime),     // 生效时间
		},
		Id:     uid,
		Name:   name,
		Tenant: tenant,
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString(jwtKey)
}

func ParseToken(tokenStr string, jwtKey []byte) (*Claims, error) {
	token, err := jwt.ParseWithClaims(tokenStr, &Claims{}, func(t *jwt.Token) (interface{}, error) {
		return jwtKey, nil
	})
	if err != nil {
		if ve, ok := err.(*jwt.ValidationError); ok {
			if ve.Errors == jwt.ValidationErrorExpired {
				return nil, fmt.Errorf("登录已过期，请重新登录")
			}
		}
		return nil, err
	}

	if claims, ok := token.Claims.(*Claims); ok && token.Valid {
		return claims, nil
	}

	return nil, fmt.Errorf("failed to parse token")
}

// WSTokenCookie 浏览器 WebSocket 握手无法自定义 Authorization 时使用的兜底通道。
// 前端会把 access token 同步写入该 Cookie（Path=/pixiu/kubeproxy; SameSite=Strict），
// 用于部分网关剥离 Sec-WebSocket-Protocol 头的部署环境。
const WSTokenCookie = "pixiu-ws-token"

// ExtractToken 从请求头中获取 token
func ExtractToken(c *gin.Context, ws bool) (string, error) {
	emptyFunc := func(t string) bool { return len(t) == 0 }
	if ws {
		if v := c.GetHeader("Sec-WebSocket-Protocol"); len(v) > 0 {
			return v, nil
		}
		if v, err := c.Cookie(WSTokenCookie); err == nil && len(v) > 0 {
			return v, nil
		}
		return "", fmt.Errorf("websocket token is not provided (Sec-WebSocket-Protocol / cookie %s missing)", WSTokenCookie)
	}

	token := c.GetHeader("Authorization")
	if emptyFunc(token) {
		return "", fmt.Errorf("authorization header is not provided")
	}
	fields := strings.Fields(token)
	if len(fields) != 2 {
		return "", fmt.Errorf("invalid authorization header format")
	}
	if fields[0] != "Bearer" {
		return "", fmt.Errorf("unsupported authorization type")
	}

	return fields[1], nil
}

// Generate creates a random 24-byte hex-encoded token for agent / deploy-agent authentication.
func Generate() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

const AgentTokenHeader = "X-Pixiu-Deploy-Token"

// ExtractAgentToken 从请求头中提取 Agent 鉴权 token，已去除首尾空格。
func ExtractAgentToken(c *gin.Context) string {
	return strings.TrimSpace(c.GetHeader(AgentTokenHeader))
}
