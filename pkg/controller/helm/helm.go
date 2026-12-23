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

package helm

import (
	"context"

	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/cli"
	"helm.sh/helm/v3/pkg/kube"
	"k8s.io/klog/v2"

	"github.com/caoyingjunz/pixiu/pkg/client"
	"github.com/caoyingjunz/pixiu/pkg/controller/cluster"
	"github.com/caoyingjunz/pixiu/pkg/db"
)

// AllNamespacesToken 是「全部命名空间」的哨兵值，由前端在请求路径中传入
// (GET .../namespaces/<token>/releases)。k8s 命名空间名不允许下划线，
// 因此该值与任何真实命名空间都不会冲突。
const AllNamespacesToken = "_all"

type HelmGetter interface {
	Helm() Interface
}

type Interface interface {
	Release(cluster, namespace string) ReleaseInterface
}

type Helm struct {
	factory db.ShareDaoFactory
}

func (h *Helm) Release(cluster, namespace string) ReleaseInterface {
	cs := h.MustGetClusterSetByName(context.Background(), cluster)
	settings := cli.New()
	settings.SetNamespace(namespace)
	actionConfig := new(action.Configuration)
	resetClientGetter := client.NewHelmRESTClientGetter(cs.Config)

	// storage driver 在 Init 时按命名空间绑定：secrets driver 内部持有
	// Secrets(namespace) 客户端，List 时据此列举。要真正跨命名空间列举，
	// 必须用「空命名空间」Init（空命名空间下 Secrets("").List() 走 all-namespaces 查询），
	// 这与 helm CLI `list --all-namespaces` 重新 Init 的机制一致。
	// 详见 pkg/controller/helm/releases.go List() 中的说明。
	initNamespace := settings.Namespace()
	if initNamespace == AllNamespacesToken {
		initNamespace = ""
	}
	actionConfig.Init(
		resetClientGetter,
		initNamespace,
		"secrets",
		klog.Infof,
	)
	applyKubeClientNamespace(actionConfig, initNamespace)
	return NewReleases(actionConfig, settings)
}

// applyKubeClientNamespace 把 release 命名空间显式绑定到 Helm 的 kube.Client。
// Helm 渲染后下发资源时，模板中未显式声明 metadata.namespace 的资源会落到
// kube.Client 的默认命名空间；该默认值来自 ToRawKubeConfigLoader（pixiu 的自定义
// getter 走本机默认 kubeconfig，恒为 default），导致安装到非 default 命名空间的
// 资源实际被创建到 default。显式设置 Namespace 可绕过该回退。
func applyKubeClientNamespace(actionConfig *action.Configuration, namespace string) {
	if kc, ok := actionConfig.KubeClient.(*kube.Client); ok && namespace != "" {
		kc.Namespace = namespace
	}
}

func NewHelm(factory db.ShareDaoFactory) Interface {
	return &Helm{
		factory: factory,
	}
}

func (h *Helm) MustGetClusterSetByName(ctx context.Context, name string) client.ClusterSet {
	object, err := h.factory.Cluster().GetBy(ctx, db.WithName(name))
	if err != nil {
		return client.ClusterSet{}
	}
	if object == nil {
		return client.ClusterSet{}
	}

	// 与 cluster.GetClusterSetByName 对齐：授权子集群跳过缓存强制重建，
	// 避免命中曾以错误 ConnectMode 构建的历史缓存。
	if object.PermissionId == 0 {
		if cs, ok := cluster.ClusterIndexer.Get(name); ok {
			klog.Infof("Get %s clusterSet from indexer", name)
			return cs
		}
	}

	klog.Infof("building clusterSet for %s", name)
	// 缓存未命中（或授权子集群），按集群 connect_mode / 主集群关系构造拨号选项，
	// 隧道集群走 remotedialer 反向隧道，避免直连 apiserver 失败。
	opts := cluster.ResolveClusterSetOptions(ctx, h.factory, object)
	newClusterSet, err := client.NewClusterSetWithOptions(object.KubeConfig, opts)
	if err != nil {
		klog.Errorf("build clusterSet for %s failed: %v", name, err)
		return client.ClusterSet{}
	}

	klog.Infof("set %s clusterSet into indexer", name)
	cluster.ClusterIndexer.Set(name, *newClusterSet)
	return *newClusterSet
}
