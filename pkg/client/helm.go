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
	"sync"

	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/client-go/discovery"
	memory "k8s.io/client-go/discovery/cached"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/restmapper"
	"k8s.io/client-go/tools/clientcmd"
)

type HelmRESTClientGetter struct {
	kubeConfig *rest.Config

	mu        sync.Mutex
	discovery discovery.CachedDiscoveryInterface
	mapper    meta.RESTMapper
}

var _ genericclioptions.RESTClientGetter = &HelmRESTClientGetter{}

// ToDiscoveryClient implements action.RESTClientGetter.
// 返回共享的可失效缓存：当 CRD 在本次 install 中由 templates/ 创建时，Helm 不会走
// installCRDs 的 Invalidate 分支，需由刷新型 RESTMapper 在遇到 NoMatch 时主动失效并重新发现。
func (h *HelmRESTClientGetter) ToDiscoveryClient() (discovery.CachedDiscoveryInterface, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.discoveryLocked()
}

func (h *HelmRESTClientGetter) discoveryLocked() (discovery.CachedDiscoveryInterface, error) {
	if h.discovery != nil {
		return h.discovery, nil
	}
	h.kubeConfig.Burst = 100
	discoveryClient, err := discovery.NewDiscoveryClientForConfig(h.kubeConfig)
	if err != nil {
		return nil, err
	}
	h.discovery = memory.NewMemCacheClient(discoveryClient)
	return h.discovery, nil
}

// ToRESTConfig implements action.RESTClientGetter.
func (h *HelmRESTClientGetter) ToRESTConfig() (*rest.Config, error) {
	return h.kubeConfig, nil
}

// ToRESTMapper implements action.RESTClientGetter.
func (h *HelmRESTClientGetter) ToRESTMapper() (meta.RESTMapper, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.mapper != nil {
		return h.mapper, nil
	}

	discoveryClient, err := h.discoveryLocked()
	if err != nil {
		return nil, err
	}
	mapper := restmapper.NewDeferredDiscoveryRESTMapper(discoveryClient)
	expander := restmapper.NewShortcutExpander(mapper, discoveryClient, func(string) {})
	h.mapper = &refreshingRESTMapper{RESTMapper: expander, discovery: discoveryClient}
	return h.mapper, nil
}

func (h *HelmRESTClientGetter) ToRawKubeConfigLoader() clientcmd.ClientConfig {
	loadingRules := clientcmd.NewDefaultClientConfigLoadingRules()
	loadingRules.DefaultClientConfig = &clientcmd.DefaultClientConfig
	overrides := &clientcmd.ConfigOverrides{ClusterDefaults: clientcmd.ClusterDefaults}
	return clientcmd.NewNonInteractiveDeferredLoadingClientConfig(loadingRules, overrides)
}

func NewHelmRESTClientGetter(kubeConfig *rest.Config) *HelmRESTClientGetter {
	return &HelmRESTClientGetter{
		kubeConfig: kubeConfig,
	}
}

// refreshingRESTMapper 在遇到 NoMatch 时失效 discovery 与 mapper 缓存并重试一次。
// Helm 将 CRD 放在 templates/ 时（如 tekton-operator），CRD 创建后 kubectl factory
// 仍复用安装初期缓存的 RESTMapper，导致 post-install hook 构建自定义资源对象时报
// "no matches for kind ... in version ..."。自动刷新可让 hook 看到本 release 刚建的 CRD。
type refreshingRESTMapper struct {
	meta.RESTMapper
	discovery discovery.CachedDiscoveryInterface
	mu        sync.Mutex
}

func (r *refreshingRESTMapper) refresh() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.discovery.Invalidate()
	if resettable, ok := r.RESTMapper.(meta.ResettableRESTMapper); ok {
		resettable.Reset()
	}
}

func (r *refreshingRESTMapper) RESTMapping(gk schema.GroupKind, versions ...string) (*meta.RESTMapping, error) {
	mapping, err := r.RESTMapper.RESTMapping(gk, versions...)
	if err == nil || !meta.IsNoMatchError(err) {
		return mapping, err
	}
	r.refresh()
	return r.RESTMapper.RESTMapping(gk, versions...)
}

func (r *refreshingRESTMapper) RESTMappings(gk schema.GroupKind, versions ...string) ([]*meta.RESTMapping, error) {
	mappings, err := r.RESTMapper.RESTMappings(gk, versions...)
	if err == nil || !meta.IsNoMatchError(err) {
		return mappings, err
	}
	r.refresh()
	return r.RESTMapper.RESTMappings(gk, versions...)
}
