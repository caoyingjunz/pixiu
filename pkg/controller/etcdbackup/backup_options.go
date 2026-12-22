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

package etcdbackup

import (
	"net"
	"net/url"
	"strings"
)

// legacyDefaultBackupImages 是按旧默认镜像保存到历史计划里的镜像串。
// 这些镜像只有 s5cmd，遇到 COS 新桶的 path-style 拒绝会失败，运行时统一换用新默认镜像。
var legacyDefaultBackupImages = map[string]struct{}{
	"crpi-0ecikjs9ylb2hqyo.cn-hangzhou.personal.cr.aliyuncs.com/pixiu-public/pixiu-cli:v2.0.2-beta.3": {},
	"crpi-0ecikjs9ylb2hqyo.cn-hangzhou.personal.cr.aliyuncs.com/pixiu-public/pixiu-cli:v2.0.2-beta.4": {},
}

// resolveBackupImage 返回本次备份实际使用的镜像：空值或旧默认镜像兜底为新默认镜像，自定义镜像原样使用。
func resolveBackupImage(image string) string {
	image = strings.TrimSpace(image)
	if image == "" {
		return defaultBackupImage
	}
	if _, legacy := legacyDefaultBackupImages[image]; legacy {
		return defaultBackupImage
	}
	return image
}

// rcloneProvider 把存储数据源的 provider 键映射为 rclone s3 provider 名。
func rcloneProvider(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "cos":
		return "TencentCOS"
	case "oss":
		return "Alibaba"
	case "obs":
		return "HuaweiOBS"
	case "aws":
		return "AWS"
	case "minio":
		return "Minio"
	default:
		return "Other"
	}
}

// isPublicCloudProvider 判断 provider 是否属于支持 virtual-hosted 寻址的公有云。
func isPublicCloudProvider(provider string) bool {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "cos", "oss", "obs", "aws":
		return true
	}
	return false
}

// endpointHost 从端点配置里取主机名；端点可能不带 scheme，补 https:// 再解析。
func endpointHost(endpoint string) string {
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" {
		return ""
	}
	if !strings.Contains(endpoint, "://") {
		endpoint = "https://" + endpoint
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// virtualHostCapable 判断端点主机能否走 virtual-host 寻址：必须是真实域名，IP 与 localhost 都不行。
func virtualHostCapable(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if host == "" {
		return false
	}
	if net.ParseIP(strings.Trim(host, "[]")) != nil {
		return false
	}
	return host != "localhost" && !strings.HasSuffix(host, ".localhost")
}

// backupForcePathStyle 推导 rclone 的 force_path_style 开关（"true"/"false"），
// 语义对齐 storage 后端的 lookupByStyle：显式 path 强制 true；显式 virtual 在域名端点上 false；
// 空/auto 时公有云域名走 virtual-hosted，其余（MinIO/自建/通用 s3）默认 path-style 最兼容。
func backupForcePathStyle(style, endpoint, provider string) string {
	host := endpointHost(endpoint)
	capable := virtualHostCapable(host)
	switch strings.ToLower(strings.TrimSpace(style)) {
	case "path", "path-style":
		return "true"
	case "virtual", "virtual-hosted", "virtual-hosted-style", "dns":
		if capable {
			return "false"
		}
		return "true"
	default:
		if isPublicCloudProvider(provider) && capable {
			return "false"
		}
		return "true"
	}
}
