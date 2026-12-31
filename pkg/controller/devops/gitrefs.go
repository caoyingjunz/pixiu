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

package devops

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/transport"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"
	"github.com/go-git/go-git/v5/storage/memory"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"

	apierrors "github.com/caoyingjunz/pixiu/api/server/errors"
	"github.com/caoyingjunz/pixiu/pkg/client"
	clusterctrl "github.com/caoyingjunz/pixiu/pkg/controller/cluster"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/types"
)

// pipelineGVR 流水线（Tekton Pipeline CR）的 GVR。
var pipelineGVR = schema.GroupVersionResource{Group: "tekton.dev", Version: "v1", Resource: "pipelines"}

const (
	// cicdConfigAnnotation 流水线配置在 Pipeline CR 上的注解键（JSON）。
	cicdConfigAnnotation = "pixiu.io/cicd-config"
	// cicdCredentialLabel 凭据 Secret 的类型标签键，值为 git 表示 Git 账号密码凭据。
	cicdCredentialLabel = "pixiu.io/cicd-credential"

	branchRefPrefix = "refs/heads/"
	tagRefPrefix    = "refs/tags/"
	peeledRefSuffix = "^{}"

	// gitRefsMaxPerKind 分支 / Tag 单类返回上限，超出截断并置 truncated。
	gitRefsMaxPerKind = 2000
	// gitRefsTimeout ls-remote 调用超时时间。
	gitRefsTimeout = 15 * time.Second
)

// pipelineCICDConfig 流水线配置注解中与拉取远端引用相关的最小字段集。
type pipelineCICDConfig struct {
	Repo struct {
		URL        string `json:"url"`
		Credential string `json:"credential"`
	} `json:"repo"`
}

// ListGitRefs 从集群内 Pipeline CR 读取代码仓库地址，凭据取平台全局凭据（DB），通过 git 协议 ls-remote
// 返回远端分支与 Tag 列表。不信任前端入参。
func (c *controller) ListGitRefs(ctx context.Context, cluster, namespace, name string) (*types.DevopsGitRefsResult, error) {
	cluster = strings.TrimSpace(cluster)
	namespace = strings.TrimSpace(namespace)
	name = strings.TrimSpace(name)
	if cluster == "" || namespace == "" || name == "" {
		return nil, apierrors.NewError(fmt.Errorf("cluster, namespace and name are required"), http.StatusBadRequest)
	}

	clusterObject, err := c.factory.Cluster().GetBy(ctx, db.WithName(cluster))
	if err != nil {
		return nil, apierrors.ErrServerInternal
	}
	if clusterObject == nil {
		return nil, apierrors.NewError(fmt.Errorf("cluster %s not found", cluster), http.StatusBadRequest)
	}

	cs, err := client.NewClusterSetWithOptions(clusterObject.KubeConfig, clusterctrl.ResolveClusterSetOptions(ctx, c.factory, clusterObject))
	if err != nil {
		return nil, apierrors.NewError(fmt.Errorf("failed to build client for cluster %s: %v", cluster, err), http.StatusBadRequest)
	}
	dc, err := dynamic.NewForConfig(cs.Config)
	if err != nil {
		return nil, apierrors.NewError(fmt.Errorf("failed to create dynamic client for cluster %s: %v", cluster, err), http.StatusBadRequest)
	}

	pipeline, err := dc.Resource(pipelineGVR).Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		if k8serrors.IsNotFound(err) {
			return nil, apierrors.NewError(fmt.Errorf("获取流水线失败: 集群 %s 命名空间 %s 中流水线 %s 不存在", cluster, namespace, name), http.StatusNotFound)
		}
		return nil, apierrors.NewError(fmt.Errorf("获取流水线失败: %v", err), http.StatusBadGateway)
	}

	rawConfig := strings.TrimSpace(pipeline.GetAnnotations()[cicdConfigAnnotation])
	if rawConfig == "" {
		return nil, apierrors.NewError(fmt.Errorf("流水线未配置代码仓库地址"), http.StatusBadRequest)
	}
	var pipelineConfig pipelineCICDConfig
	if err := json.Unmarshal([]byte(rawConfig), &pipelineConfig); err != nil {
		return nil, apierrors.NewError(fmt.Errorf("流水线未配置代码仓库地址: 配置解析失败"), http.StatusBadRequest)
	}
	repoURL := strings.TrimSpace(pipelineConfig.Repo.URL)
	if repoURL == "" {
		return nil, apierrors.NewError(fmt.Errorf("流水线未配置代码仓库地址"), http.StatusBadRequest)
	}
	if err := validateGitRepoURL(repoURL); err != nil {
		return nil, apierrors.NewError(err, http.StatusBadRequest)
	}

	var username, password string
	if credential := strings.TrimSpace(pipelineConfig.Repo.Credential); credential != "" {
		// 注解中存的是 Secret 名 pixiu-devops-cred-<id>，解析出凭据 ID 后查平台全局凭据（DB，密文落库），不存在直接报错。
		id, ok := parseCredentialIDFromSecretName(credential)
		if !ok {
			return nil, apierrors.NewError(fmt.Errorf("凭据 %s 不存在", credential), http.StatusBadRequest)
		}
		cred, err := c.factory.Devops().Credential().Get(ctx, id)
		if err != nil {
			return nil, apierrors.ErrServerInternal
		}
		if cred == nil {
			return nil, apierrors.NewError(fmt.Errorf("凭据 %s 不存在", credential), http.StatusBadRequest)
		}
		if cred.Type != credentialTypeGit {
			return nil, apierrors.NewError(fmt.Errorf("凭据 %s 不是 Git 类型凭据", credential), http.StatusBadRequest)
		}
		decrypted, err := c.cipher.Decrypt(cred.Password)
		if err != nil {
			return nil, apierrors.ErrServerInternal
		}
		username = cred.Username
		password = decrypted
	}

	lsCtx, cancel := context.WithTimeout(ctx, gitRefsTimeout)
	defer cancel()

	remote := git.NewRemote(memory.NewStorage(), &config.RemoteConfig{
		Name: "origin",
		URLs: []string{repoURL},
	})
	var auth transport.AuthMethod
	if username != "" {
		auth = &githttp.BasicAuth{Username: username, Password: password}
	}
	refs, err := remote.ListContext(lsCtx, &git.ListOptions{Auth: auth})
	if err != nil {
		return nil, apierrors.NewError(fmt.Errorf("获取仓库分支/Tag 失败: %v", err), http.StatusBadGateway)
	}

	branches, tags, truncated := parseGitRefs(refs)
	return &types.DevopsGitRefsResult{
		Branches:  branches,
		Tags:      tags,
		Truncated: truncated,
	}, nil
}

// validateGitRepoURL 校验代码仓库地址：仅允许 http/https，不允许内联凭据。
func validateGitRepoURL(repoURL string) error {
	u, err := url.Parse(repoURL)
	if err != nil {
		return fmt.Errorf("代码仓库地址不合法")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("代码仓库地址仅支持 http/https 协议")
	}
	if u.User != nil {
		return fmt.Errorf("代码仓库地址不允许包含内联凭据")
	}
	if u.Host == "" {
		return fmt.Errorf("代码仓库地址缺少主机名")
	}
	return nil
}

// parseGitRefs 解析 ls-remote 返回的引用列表：
// 分支取 refs/heads/ 前缀并剥离，Tag 取 refs/tags/ 前缀并剥离，跳过 Tag 的 peeled 引用（^{} 结尾）；
// 同类去重后按字典序升序，每类最多保留 gitRefsMaxPerKind 条，任一类别被截断时 truncated 为 true。
// 返回的切片恒为非 nil。
func parseGitRefs(refs []*plumbing.Reference) (branches, tags []string, truncated bool) {
	branchSet := make(map[string]struct{})
	tagSet := make(map[string]struct{})
	for _, ref := range refs {
		if ref == nil {
			continue
		}
		name := ref.Name().String()
		switch {
		case strings.HasPrefix(name, branchRefPrefix):
			if branch := strings.TrimPrefix(name, branchRefPrefix); branch != "" {
				branchSet[branch] = struct{}{}
			}
		case strings.HasPrefix(name, tagRefPrefix):
			tag := strings.TrimPrefix(name, tagRefPrefix)
			if tag == "" || strings.HasSuffix(tag, peeledRefSuffix) {
				continue
			}
			tagSet[tag] = struct{}{}
		}
	}

	var branchesTruncated, tagsTruncated bool
	branches, branchesTruncated = sortedRefNames(branchSet, gitRefsMaxPerKind)
	tags, tagsTruncated = sortedRefNames(tagSet, gitRefsMaxPerKind)
	return branches, tags, branchesTruncated || tagsTruncated
}

// sortedRefNames 将去重集合按字典序升序整理为非 nil 切片，超出 limit 时截断并返回 truncated=true。
func sortedRefNames(set map[string]struct{}, limit int) ([]string, bool) {
	names := make([]string, 0, len(set))
	for name := range set {
		names = append(names, name)
	}
	sort.Strings(names)
	if len(names) > limit {
		return names[:limit:limit], true
	}
	return names, false
}
