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

package config

import (
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/caoyingjunz/pixiu/pkg/jobmanager"
)

type Mode string

const (
	DebugMode   Mode = "debug"
	ReleaseMode Mode = "release"
)

func (m Mode) InDebug() bool {
	return m == DebugMode
}

type Config struct {
	Default     DefaultOptions          `yaml:"default"`
	Mysql       MysqlOptions            `yaml:"mysql"`
	Worker      WorkerOptions           `yaml:"worker"`
	Audit       jobmanager.AuditOptions `yaml:"audit"`
	Log         LogOptions              `yaml:"log"`
	TLS         TLSOptions              `yaml:"tls"`
	KubeGateway KubeGatewayOptions      `yaml:"kube_gateway"`
	AKSK        AKSKOptions             `yaml:"aksk"`
	Runtime     RuntimeOptions          `yaml:"runtime"`
	SQLImport   SQLImportOptions        `yaml:"sql_import"`

	AlertHistory jobmanager.AlertHistoryOptions `yaml:"alert"`
	// CronHpaHistory 定时扩缩容执行历史清理配置
	CronHpaHistory jobmanager.CronHpaHistoryOptions `yaml:"cron_hpa"`

	// Appstore 应用商店（Helm Chart 目录）配置
	Appstore AppstoreOptions `yaml:"appstore"`

	// Upgrade 自动升级配置（仅本地部署模式）；版本检测在主服务内运行，升级执行由独立 upgrade 进程完成
	Upgrade UpgradeOptions `yaml:"upgrade"`

	// CICD 流水线控制面配置
	CICD CICDOptions `yaml:"cicd"`

	// AiopsGuard 控制 AIOps 运行时对工具输出的敏感信息脱敏与不可信数据封装；未配置时默认开启。
	AiopsGuard *bool `yaml:"aiops_guard"`
}

// IsAiopsGuardEnabled 返回 AIOps 工具输出护栏是否启用；未配置时默认开启。
func (c Config) IsAiopsGuardEnabled() bool {
	return c.AiopsGuard == nil || *c.AiopsGuard
}

// CICDOptions CI/CD 控制面配置（设计第 11 节）。
type CICDOptions struct {
	Enabled               bool   `yaml:"enabled"`
	Workers               int    `yaml:"workers"`
	PollInterval          string `yaml:"poll_interval"`
	LogRetentionDays      int    `yaml:"log_retention_days"`
	MaxRunningPerPipeline int    `yaml:"max_running_per_pipeline"`
	MaxPendingRuns        int    `yaml:"max_pending_runs"`
	LogDir                string `yaml:"log_dir"`

	Build CICDBuildOptions `yaml:"build"`
}

type CICDBuildOptions struct {
	Tool             string `yaml:"tool"`
	Isolation        string `yaml:"isolation"`
	StorageDriver    string `yaml:"storage_driver"`
	InsecureRegistry bool   `yaml:"insecure_registry"`
}

func (o *CICDOptions) SetDefaults() {
	if o.PollInterval == "" {
		o.PollInterval = "3s"
	}
	if o.LogRetentionDays <= 0 {
		o.LogRetentionDays = 14
	}
	if o.MaxRunningPerPipeline <= 0 {
		o.MaxRunningPerPipeline = 1
	}
	if o.MaxPendingRuns <= 0 {
		o.MaxPendingRuns = 100
	}
	if o.LogDir == "" {
		o.LogDir = "/tmp/pixiu/cicd-logs"
	}
	if o.Build.Tool == "" {
		o.Build.Tool = "buildah"
	}
}

// UpgradeOptions 自动升级配置。
// 版本自发现（定期探测版本源并写入 server_versions）在主服务流程内执行；
// 升级执行（拉取镜像、重建服务容器）由独立的 pixiu-upgrade 进程完成。
// 「版本自发现」与「自动升级」是两个独立开关：
//   - version_discovery 控制主服务是否探测版本源，默认开启；
//   - enabled 控制自动升级（页面提示、触发接口、upgrade 进程执行），默认关闭。
type UpgradeOptions struct {
	// VersionDiscovery 是否启用版本自发现（定期探测版本源并写入 server_versions）；未配置时默认开启。
	VersionDiscovery *bool `yaml:"version_discovery"`
	// Enabled 是否启用自动升级；未配置时默认关闭，需显式 true 并在开启后部署 pixiu-upgrade。
	Enabled *bool `yaml:"enabled"`
	// VersionURL 版本号检查地址
	VersionURL string `yaml:"version_url"`
	// VersionRoute 版本号检查的具体路由，默认 /api/v2/pixiu/versions/latest
	VersionRoute string `yaml:"version_route"`
	// ImageRepository 版本源未返回镜像时的镜像仓库前缀
	ImageRepository string `yaml:"image_repository"`
	// Interval 版本检测间隔，默认 6h
	Interval string `yaml:"interval"`
	// ContainerName 待升级的服务容器名，默认 pixiu
	ContainerName string `yaml:"container_name"`
	// PollInterval upgrade 进程轮询升级请求的间隔，默认 60s
	PollInterval string `yaml:"poll_interval"`
}

// IsVersionDiscoveryEnabled 返回版本自发现是否启用；未配置时默认开启。
func (o *UpgradeOptions) IsVersionDiscoveryEnabled() bool {
	return o == nil || o.VersionDiscovery == nil || *o.VersionDiscovery
}

// IsEnabled 返回自动升级是否启用；未配置时默认关闭。
func (o *UpgradeOptions) IsEnabled() bool {
	return o != nil && o.Enabled != nil && *o.Enabled
}

// AppstoreOptions 应用商店配置（Chart 包存储在本地磁盘）。
type AppstoreOptions struct {
	// DataDir 本地存储目录
	DataDir string `yaml:"data_dir"`
	// MaxUploadMB 单个 chart 包上传大小上限（MB），默认 32
	MaxUploadMB int `yaml:"max_upload_mb"`
}

func (o *AppstoreOptions) SetDefaults() {
	if o == nil {
		return
	}
	if o.DataDir == "" {
		o.DataDir = "/etc/pixiu/appstore"
	}
	if o.MaxUploadMB <= 0 {
		o.MaxUploadMB = 32
	}
}

// TLSOptions HTTPS 监听配置。kubectl 经 /k8s 网关必须走 HTTPS（client-go 不会在明文 HTTP 上发送 Bearer token）。
type TLSOptions struct {
	Enable   bool   `yaml:"enable"`
	Listen   int    `yaml:"listen"` // HTTPS 端口，默认 8443
	CertFile string `yaml:"cert_file"`
	KeyFile  string `yaml:"key_file"`
}

func (o *TLSOptions) SetDefaults() {
	if o == nil {
		return
	}
	if o.Listen <= 0 {
		o.Listen = 8443
	}
}

func (o *TLSOptions) IsEnabled() bool {
	return o != nil && o.Enable
}

type DefaultOptions struct {
	Mode   Mode   `yaml:"mode"`
	Listen int    `yaml:"listen"`
	JWTKey string `yaml:"jwt_key"`
	// EncryptKey 敏感字段（API 密钥 SecretKey 等）加密密钥。
	// 未配置时回退 sha256("pixiu-access-key:"+jwt_key) 派生，保证任何配置下都加密落库；
	// 生产环境建议显式配置强随机值。
	EncryptKey string `yaml:"encrypt_key"`
	// CloudShell/工具容器镜像
	Toolbox string `yaml:"toolbox"`

	// 自动创建指定模型的数据库表结构，不会更新已存在的数据库表
	AutoMigrate bool `yaml:"auto_migrate"`

	// 静态文件路径
	StaticFiles string `yaml:"static_files"`

	// 对外访问地址（Agent 反向隧道使用），例如 https://pixiu.example.com
	PublicURL string `yaml:"public_url"`

	// 超级管理员初始化配置，留空则使用默认值
	AdminUser     string `yaml:"admin_user"`
	AdminPassword string `yaml:"admin_password"`

	// 启用单人登录限制
	// true: 同账号仅允许单人在线；false: 允许多人同时在线
	// 默认值为 false
	SingleLogin bool `yaml:"single_login"`
}

func (o DefaultOptions) Valid() error {
	return nil
}

// AKSKOptions AK/SK 请求签名认证配置。
type AKSKOptions struct {
	// Enabled 是否启用 AK/SK 签名认证；未配置视为启用。
	Enabled *bool `yaml:"enabled"`
	// ClockSkewSeconds 签名时间窗（秒），默认 300。
	ClockSkewSeconds int `yaml:"clock_skew_seconds"`
}

// IsEnabled 返回 AK/SK 签名认证是否启用；未配置时默认开启。
func (o AKSKOptions) IsEnabled() bool {
	return o.Enabled == nil || *o.Enabled
}

// ClockSkew 返回签名时间窗；未配置或非正数时使用默认 300 秒。
func (o AKSKOptions) ClockSkew() time.Duration {
	sec := o.ClockSkewSeconds
	if sec <= 0 {
		sec = 300
	}
	return time.Duration(sec) * time.Second
}

// KubeGatewayOptions 集群代理 kubeconfig /k8s 网关配置。
type KubeGatewayOptions struct {
	Enabled               *bool `yaml:"enabled"`
	DefaultExpireHours    int   `yaml:"default_expire_hours"`
	MaxExpireHours        int   `yaml:"max_expire_hours"`
	InsecureSkipTLSVerify bool  `yaml:"insecure_skip_tls_verify"`
}

func (o *KubeGatewayOptions) IsEnabled() bool {
	if o == nil || o.Enabled == nil {
		return true
	}
	return *o.Enabled
}

// SetDefaults 补齐未配置或非法的过期时间默认值。
func (o *KubeGatewayOptions) SetDefaults() {
	if o.DefaultExpireHours <= 0 {
		o.DefaultExpireHours = 720
	}
	if o.MaxExpireHours <= 0 {
		o.MaxExpireHours = 8760
	}
	if o.DefaultExpireHours > o.MaxExpireHours {
		o.DefaultExpireHours = o.MaxExpireHours
	}
}

func (o KubeGatewayOptions) Valid() error {
	return nil
}

// MysqlOptions 数据库具体配置
type MysqlOptions struct {
	Host     string `yaml:"host"`
	User     string `yaml:"user"`
	Password string `yaml:"password"`
	Port     int    `yaml:"port"`
	Name     string `yaml:"name"`
}

func (o MysqlOptions) Valid() error {
	// TODO
	return nil
}

type WorkerOptions struct {
	WorkDir string   `yaml:"work_dir"`
	Engines []Engine `yaml:"engines"`
	// DeployTimeout 本地部署任务容器等待超时秒数，默认 1800 秒（30 分钟，等待循环每 5 秒轮询一次容器状态）
	DeployTimeout int `yaml:"deploy_timeout"`
}

type Engine struct {
	Name        string   `yaml:"name"`
	Image       string   `yaml:"image"`
	OSSupported []string `yaml:"os_supported"`
}

func (w WorkerOptions) Valid() error {
	// TODO
	return nil
}

// RuntimeOptions 宿主容器运行时配置（pixiu 调用本机运行时拉起 runner 容器）。
// 配置取值在首次实际使用运行时（runtime.New）时校验，启动链不校验。
type RuntimeOptions struct {
	CRI string `yaml:"cri"` // docker | containerd，默认 containerd
	// Socket 宿主运行时 socket 文件路径（裸路径，如 /run/containerd/containerd.sock）。
	// 留空时：containerd 使用 /run/containerd/containerd.sock；docker 沿用 DOCKER_HOST/默认 socket。
	Socket string `yaml:"socket"`
}

// defaultContainerdSocket containerd 的默认 socket 路径（runtime.socket 留空且 CRI 为 containerd 时使用）
const defaultContainerdSocket = "/run/containerd/containerd.sock"

func (o *RuntimeOptions) SetDefaults() {
	if o.CRI == "" {
		o.CRI = "containerd"
	}
	// socket 默认值仅 containerd 有固定路径；docker 留空表示沿用 DOCKER_HOST/默认 socket
	if o.Socket == "" && o.CRI == "containerd" {
		o.Socket = defaultContainerdSocket
	}
}

// Valid 校验运行时配置取值。
// 按设计，服务启动链不做任何 CRI 校验（Config.Valid 不再调用本方法）：
// 本方法只在首次实际使用运行时（pkg/util/runtime.New）时执行，
// 配置有误只在运行 CRI 时报错，不阻断 pixiu 启动。
func (o RuntimeOptions) Valid() error {
	if o.CRI != "docker" && o.CRI != "containerd" {
		return fmt.Errorf("runtime.cri 取值非法(%s)，可选值: docker, containerd", o.CRI)
	}
	if o.Socket != "" {
		if strings.Contains(o.Socket, "://") {
			return fmt.Errorf("runtime.socket 只支持裸 socket 路径(%s)，请去掉 unix:// 等协议前缀", o.Socket)
		}
		// socket 是宿主运行时的 Unix socket 路径，语义为 POSIX；
		// 不能用 filepath.IsAbs（按宿主 OS 判定，Windows 上会把 /run/... 误判为相对路径）
		if !path.IsAbs(o.Socket) {
			return fmt.Errorf("runtime.socket 必须是绝对路径(以 / 开头，如 /run/containerd/containerd.sock)，当前值(%s)", o.Socket)
		}
	}

	return nil
}

func (c *Config) Valid() (err error) {
	if err = c.Default.Valid(); err != nil {
		return
	}
	if err = c.Log.Valid(); err != nil {
		return
	}
	if err = c.Mysql.Valid(); err != nil {
		return
	}
	if err = c.Worker.Valid(); err != nil {
		return
	}
	c.KubeGateway.SetDefaults()
	if err = c.KubeGateway.Valid(); err != nil {
		return
	}
	c.TLS.SetDefaults()
	c.Runtime.SetDefaults()
	// 按设计，启动链不做任何 CRI 配置校验：坏值延迟到首次实际使用运行时（runtime.New）时报错，不阻断启动

	c.Appstore.SetDefaults()
	c.CICD.SetDefaults()

	return
}
