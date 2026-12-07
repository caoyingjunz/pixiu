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

package client

import (
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/client-go/discovery"
	memory "k8s.io/client-go/discovery/cached"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/restmapper"
	"k8s.io/client-go/tools/clientcmd"
)

type HelmRESTClientGetter struct {
	kubeConfig *rest.Config
	// namespace 为本次 helm 操作的命名空间：kube client 在创建未显式声明
	// metadata.namespace 的资源时以其为准（否则回落到 kubeconfig 默认值 default，
	// 与 .Release.Namespace 不一致，导致非 default 命名空间安装时资源被劈裂到 default）。
	namespace string
}

var _ genericclioptions.RESTClientGetter = &HelmRESTClientGetter{}

// ToDiscoveryClient implements action.RESTClientGetter.
func (h *HelmRESTClientGetter) ToDiscoveryClient() (discovery.CachedDiscoveryInterface, error) {
	h.kubeConfig.Burst = 100
	discoveryClient, err := discovery.NewDiscoveryClientForConfig(h.kubeConfig)
	if err != nil {
		return nil, err
	}
	return memory.NewMemCacheClient(discoveryClient), nil
}

// ToRESTConfig implements action.RESTClientGetter.
func (h *HelmRESTClientGetter) ToRESTConfig() (*rest.Config, error) {
	return h.kubeConfig, nil
}

// ToRESTMapper implements action.RESTClientGetter.
func (h *HelmRESTClientGetter) ToRESTMapper() (meta.RESTMapper, error) {

	discoveryClient, err := h.ToDiscoveryClient()
	if err != nil {
		return nil, err
	}
	mapper := restmapper.NewDeferredDiscoveryRESTMapper(discoveryClient)
	expander := restmapper.NewShortcutExpander(mapper, discoveryClient, func(string) {})
	return expander, nil
}

func (h *HelmRESTClientGetter) ToRawKubeConfigLoader() clientcmd.ClientConfig {
	loadingRules := clientcmd.NewDefaultClientConfigLoadingRules()
	loadingRules.DefaultClientConfig = &clientcmd.DefaultClientConfig
	overrides := &clientcmd.ConfigOverrides{ClusterDefaults: clientcmd.ClusterDefaults}
	// 让 kube client 的默认命名空间与本次 helm 操作的命名空间保持一致
	if h.namespace != "" {
		overrides.Context.Namespace = h.namespace
	}
	return clientcmd.NewNonInteractiveDeferredLoadingClientConfig(loadingRules, overrides)
}

func NewHelmRESTClientGetter(kubeConfig *rest.Config, namespace string) *HelmRESTClientGetter {
	return &HelmRESTClientGetter{
		kubeConfig: kubeConfig,
		namespace:  namespace,
	}
}
