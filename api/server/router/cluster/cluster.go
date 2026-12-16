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

package cluster

import (
	"github.com/caoyingjunz/pixiu/api/server/router/apiregistry"
	"github.com/gin-gonic/gin"

	"github.com/caoyingjunz/pixiu/cmd/app/options"
	"github.com/caoyingjunz/pixiu/pkg/controller"
)

const (
	kubeProxyBaseURL = "/pixiu/kubeproxy"
	indexerBaseURL   = "/pixiu/indexer"
)

// clusterRouter is a router to talk with the cluster controller
type clusterRouter struct {
	c controller.PixiuInterface
}

// NewRouter initializes a new cluster router
func NewRouter(o *options.Options) {
	s := &clusterRouter{
		c: o.Controller,
	}
	s.initRoutes(o.HttpEngine)
}

func (cr *clusterRouter) initRoutes(ginEngine *gin.Engine) {
	group := &apiregistry.Group{
		Name:    "集群管理",
		BaseURL: "/pixiu/clusters",
		Entries: []apiregistry.RouteEntry{
			{Method: "POST", RelativePath: "", Handler: cr.createCluster, Description: "创建集群"},
			{Method: "PUT", RelativePath: "/:clusterId", Handler: cr.updateCluster, Description: "更新集群"},
			{Method: "DELETE", RelativePath: "/:clusterId", Handler: cr.deleteCluster, Description: "删除集群"},
			{Method: "GET", RelativePath: "/:clusterId", Handler: cr.getCluster, Description: "查看详情"},
			{Method: "GET", RelativePath: "", Handler: cr.listClusters, Description: "查看列表"},

			{Method: "POST", RelativePath: "/ping", Handler: cr.pingCluster, Description: "连通测试"},
			{Method: "POST", RelativePath: "/protect/:clusterId", Handler: cr.protectCluster, Description: "删除保护"},
			{Method: "GET", RelativePath: "/:clusterId/kubeconfig", Handler: cr.getClusterKubeconfig, Description: "查看KubeConfig"},

			{Method: "POST", RelativePath: "/:clusterId/proxy-kubeconfig", Handler: cr.createProxyKubeconfig, Description: "生成代理KubeConfig"},
			{Method: "GET", RelativePath: "/:clusterId/proxy-kubeconfig", Handler: cr.getProxyKubeconfig, Description: "获取代理KubeConfig"},
			{Method: "DELETE", RelativePath: "/:clusterId/access-tokens/:jti", Handler: cr.revokeAccessToken, Description: "删除访问令牌"},
		},
	}
	group.Register(ginEngine.Group("/pixiu/clusters"), cr.c.APIResource())

	// 集群权限
	permGroup := &apiregistry.Group{
		Name:    "集群权限",
		BaseURL: "/pixiu/clusters",
		Entries: []apiregistry.RouteEntry{
			{Method: "POST", RelativePath: "/:clusterId/permissions", Handler: cr.createPermission, Description: "创建权限"},
			{Method: "GET", RelativePath: "/permissions", Handler: cr.listPermissions, Description: "权限列表"},
			{Method: "GET", RelativePath: "/permissions/:permissionId", Handler: cr.getPermission, Description: "查看权限"},
			{Method: "PUT", RelativePath: "/permissions/:permissionId", Handler: cr.updatePermission, Description: "更新权限"},
			{Method: "DELETE", RelativePath: "/permissions/:permissionId", Handler: cr.deletePermission, Description: "删除权限"},
		},
	}
	permGroup.Register(ginEngine.Group("/pixiu/clusters"), cr.c.APIResource())

	// 集群代理
	proxyGroup := &apiregistry.Group{
		Name:    "集群代理",
		BaseURL: kubeProxyBaseURL,
		Entries: []apiregistry.RouteEntry{
			{Method: "GET", RelativePath: "/clusters/:cluster/namespaces/:namespace/pods/:pod/log", Handler: cr.watchPodLog, Description: "Pod日志"},
			{Method: "GET", RelativePath: "/clusters/:cluster/namespaces/:namespace/name/:name/kind/:kind/events", Handler: cr.aggregateEvents, Description: "聚合事件"},
			//{Method: "GET", RelativePath: "/clusters/:cluster/api/v1/events", Handler: cr.getEventList, Description: "事件列表"},
			{Method: "POST", RelativePath: "/clusters/:cluster/namespaces/:namespace/jobs/:name", Handler: cr.ReRunJob, Description: "重新执行Job"},
			// ws 相关入口
			{Method: "GET", RelativePath: "/pods/ws", Handler: cr.podWebShell, Description: "Pod WebShell"},
			{Method: "GET", RelativePath: "/nodes/ws", Handler: cr.nodeWebShell, Description: "Node WebShell"},
			{Method: "GET", RelativePath: "/clusters/ws", Handler: cr.clusterWebShell, Description: "Cluster WebShell"},

			{Method: "GET", RelativePath: "/clusters/:cluster/namespaces/:namespace/pods/:pod/files", Handler: cr.listPodFiles, Description: "Pod文件列表"},
			{Method: "POST", RelativePath: PodFileDownloadRoute, Handler: cr.preparePodFileDownload, Description: "获取Pod文件下载地址"},
			{Method: "GET", RelativePath: PodFileDownloadRoute, Handler: cr.downloadPodFile, Description: "下载Pod文件"},
			{Method: "POST", RelativePath: "/clusters/:cluster/namespaces/:namespace/pods/:pod/files/upload", Handler: cr.uploadPodFile, Description: "上传Pod文件"},
		},
	}
	proxyGroup.Register(ginEngine.Group(kubeProxyBaseURL), cr.c.APIResource())

	// 集群节点扩容
	expansionGroup := &apiregistry.Group{
		Name:    "集群扩容",
		BaseURL: "/pixiu/clusters",
		Entries: []apiregistry.RouteEntry{
			// 扩容计划 API
			{Method: "POST", RelativePath: "/:clusterId/expansion-plan", Handler: cr.createOrUpdateExpansionPlan, Description: "创建扩容计划"},
			{Method: "DELETE", RelativePath: "/:clusterId/expansion-plan", Handler: cr.deleteExpansionPlan, Description: "删除扩容计划"},
			{Method: "GET", RelativePath: "/:clusterId/expansion-plan", Handler: cr.getExpansionPlan, Description: "查询扩容计划"},

			{Method: "POST", RelativePath: "/:clusterId/expansion-nodes", Handler: cr.addExpansionNodes, Description: "添加扩容节点"},
			{Method: "GET", RelativePath: "/:clusterId/expansion-nodes", Handler: cr.listExpansionNodes, Description: "扩容节点列表"},
			{Method: "DELETE", RelativePath: "/:clusterId/expansion-nodes/:nodeId", Handler: cr.removeExpansionNode, Description: "移除扩容节点"},

			// 启动扩容
			{Method: "POST", RelativePath: "/:clusterId/expansions", Handler: cr.startExpansion, Description: "开始扩容"},

			{Method: "POST", RelativePath: "/:clusterId/expansion-join-params", Handler: cr.generateExpansionJoinParams, Description: "生成扩容参数"},
			{Method: "GET", RelativePath: "/:clusterId/expansion-capabilities", Handler: cr.getExpansionCapabilities, Description: "扩容能力探测"},
		},
	}
	expansionGroup.Register(ginEngine.Group("/pixiu/clusters"), cr.c.APIResource())

	etcdBackupGroup := &apiregistry.Group{
		Name:    "ETCD备份",
		BaseURL: "/pixiu/clusters",
		Entries: []apiregistry.RouteEntry{
			{Method: "GET", RelativePath: "/:clusterId/etcd-backup/plans", Handler: cr.listEtcdBackupPlans, Description: "etcd 备份计划列表"},
			{Method: "POST", RelativePath: "/:clusterId/etcd-backup/plans", Handler: cr.createEtcdBackupPlan, Description: "创建 etcd 备份计划"},
			{Method: "GET", RelativePath: "/:clusterId/etcd-backup/plans/:planId", Handler: cr.getEtcdBackupPlan, Description: "查看 etcd 备份计划"},
			{Method: "PUT", RelativePath: "/:clusterId/etcd-backup/plans/:planId", Handler: cr.updateEtcdBackupPlan, Description: "更新 etcd 备份计划"},
			{Method: "DELETE", RelativePath: "/:clusterId/etcd-backup/plans/:planId", Handler: cr.deleteEtcdBackupPlan, Description: "删除 etcd 备份计划"},
			{Method: "GET", RelativePath: "/:clusterId/etcd-backup/backups", Handler: cr.listEtcdBackups, Description: "etcd 备份记录"},
			{Method: "POST", RelativePath: "/:clusterId/etcd-backup/backups", Handler: cr.createEtcdBackup, Description: "立即备份 etcd"},
			{Method: "DELETE", RelativePath: "/:clusterId/etcd-backup/backups/:recordId", Handler: cr.deleteEtcdBackup, Description: "删除 etcd 备份"},
			{Method: "GET", RelativePath: "/:clusterId/etcd-backup/backups/:recordId/download", Handler: cr.downloadEtcdBackup, Description: "下载 etcd 备份"},
			{Method: "GET", RelativePath: "/:clusterId/etcd-backup/certs", Handler: cr.getEtcdBackupCerts, Description: "读取控制面节点 etcd 证书"},
		},
	}
	etcdBackupGroup.Register(ginEngine.Group("/pixiu/clusters"), cr.c.APIResource())
}
