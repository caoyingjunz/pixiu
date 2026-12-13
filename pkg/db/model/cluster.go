/*
Copyright 2024 The Pixiu Authors.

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
	register(&Cluster{})
}

// ClusterStatus Kubernetes 集群的类型
type ClusterType uint8

const (
	ClusterTypeStandard ClusterType = iota // 标准集群
	ClusterTypeCustom                      // 自建集群
	ClusterTypeExternal                    // 受限集群（外部导入，非管理员 kubeconfig）
)

// ConnectMode 控制面访问下游集群的方式
type ConnectMode uint8

const (
	// ConnectModeDirect Pixiu 直连 kube-apiserver（默认）
	ConnectModeDirect ConnectMode = iota
	// ConnectModeTunnel 下游 Agent 出站建反向隧道，Pixiu 经隧道访问 apiserver
	ConnectModeTunnel
)

type ClusterStatus uint8

const (
	ClusterStatusRunning ClusterStatus = iota // 运行中
	ClusterStatusDeploy                       // 部署中
	ClusterStatusUnStart                      // 未部署
	ClusterStatusFailed                       // 部署失败
	ClusterStatusError                        // 集群失联，API不可用
	ClusterStatusPending                      // 等待 Agent 接入
)

// ClusterProbeStatus 集群连通性探测状态（Ready condition 语义），由 syncer 定期维护
type ClusterProbeStatus uint8

const (
	ClusterProbeUnknown   ClusterProbeStatus = iota // 未探测/不可用
	ClusterProbeHealthy                             // 健康
	ClusterProbeUnhealthy                           // 不健康
)

// Cluster kubernetes 集群信息
type Cluster struct {
	pixiu.Model

	// 集群名称，全局唯一
	Name string `gorm:"index:idx_name,unique" json:"name"`
	// 集群别名，可以重复，允许为中文
	AliasName string `json:"alias_name"`

	// 0：标准集群 1: 自建集群
	ClusterType `gorm:"type:tinyint" json:"cluster_type"`
	// 自建集群关联的 PlanId
	PlanId int64

	// 所属用户
	UserId int64 `gorm:"index:idx_user_id" json:"user_id"`
	// 关联的权限Id
	PermissionId   int64
	OwnerReference int64

	// 集群运行状态 0: 运行中 1: 部署中 2: 未部署 3: 部署失败 4: 运行中断 5: 所有的 node 不健康
	ClusterStatus `gorm:"column:status;type:tinyint" json:"status"`

	// 集群的版本
	KubernetesVersion string `gorm:"type:varchar(255)" json:"kubernetes_version,omitempty"`

	// 集群节点健康数，json 字符串
	Nodes string `gorm:"type:text" json:"nodes"`

	// 集群删除保护，开启集群删除保护时不允许删除集群
	// 0: 关闭集群删除保护 1: 开启集群删除保护
	Protected bool `json:"protected"`

	// k8s kubeConfig base64 字段（隧道模式下 server 地址需对 Agent 可达，如 kubernetes.default.svc）
	KubeConfig string `json:"kube_config"`

	// 连接模式：0 直连 1 Agent 反向隧道
	ConnectMode ConnectMode `gorm:"type:tinyint;default:0" json:"connect_mode"`

	// 集群用途描述，可以为空
	Description string `gorm:"type:text" json:"description"`

	// 集群连通性探测状态（Ready condition 语义），由 syncer 定期维护
	ProbeStatus  ClusterProbeStatus `gorm:"column:probe_status;type:tinyint;default:0" json:"probe_status"`
	ProbeReason  string             `gorm:"column:probe_reason;type:varchar(128)" json:"probe_reason"`
	ProbeMessage string             `gorm:"column:probe_message;type:varchar(512)" json:"probe_message"`
	// LastProbeTime 未探测前为 NULL，避免 MySQL 严格模式拒绝零日期
	LastProbeTime *time.Time `gorm:"column:last_probe_time;type:datetime(6);default:null" json:"last_probe_time"`
	// LastHealthyTime 最后一次探测成功的时间，用于推算失联起点与失联时长
	LastHealthyTime *time.Time `gorm:"column:last_healthy_time;type:datetime(6);default:null" json:"last_healthy_time"`

	// 当前失联周期是否已记审计，健康探测后重置，不依赖审计记录的保留时间。
	DisconnectAudited bool `gorm:"column:disconnect_audited;not null;default:false" json:"-"`

	// Agent 建连 token（仅隧道模式），全局唯一
	AgentToken string `gorm:"type:varchar(128);index:idx_agent_token" json:"agent_token,omitempty"`
}

func (*Cluster) TableName() string {
	return "clusters"
}
