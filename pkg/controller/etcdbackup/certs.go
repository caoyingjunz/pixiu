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
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/klog/v2"

	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/types"
	sshutil "github.com/caoyingjunz/pixiu/pkg/util/ssh"
)

const (
	// kubeadm 默认把 etcd 相关证书放在 /etc/kubernetes/pki 下；
	// 即便 etcd 是外部部署，apiserver 连接 etcd 用的客户端证书也在这里。
	etcdPKIHostDir = "/etc/kubernetes/pki"
	etcdCAHostFile = etcdPKIHostDir + "/etcd/ca.crt"

	// 单台节点读证书的超时：SSH 已建连，正常几百毫秒返回，超时即视作该节点不可用。
	nodeCertReadTimeout = 20 * time.Second
	// nodeFileMissingMarker 是远端文件不存在的哨兵输出，用来区分「文件缺失」和「读失败」。
	nodeFileMissingMarker = "pixiu-cert-file-missing"
)

// errNodeFileMissing 表示远端节点上没有该文件，调用方按候选顺序继续回退。
var errNodeFileMissing = errors.New("文件不存在")

// etcdClientCertCandidates 是「自动生成」读取控制面节点证书时的回退顺序：
// apiserver 连 etcd 用的客户端证书优先，其次 kubeadm 自带的健康检查证书、etcd server 证书。
var etcdClientCertCandidates = []struct {
	Cert string
	Key  string
}{
	{
		Cert: etcdPKIHostDir + "/apiserver-etcd-client.crt",
		Key:  etcdPKIHostDir + "/apiserver-etcd-client.key",
	},
	{
		Cert: etcdPKIHostDir + "/etcd/healthcheck-client.crt",
		Key:  etcdPKIHostDir + "/etcd/healthcheck-client.key",
	},
	{
		Cert: etcdPKIHostDir + "/etcd/server.crt",
		Key:  etcdPKIHostDir + "/etcd/server.key",
	},
}

// GetNodeCerts 依次尝试集群的控制面节点，返回第一台读到的可用证书。
// 证书只从固定的 /etc/kubernetes/pki 路径读取，不接受调用方传入路径。
func (c *controller) GetNodeCerts(ctx context.Context, clusterId int64) (*types.EtcdBackupNodeCerts, error) {
	cluster, err := c.getAuthorizedCluster(ctx, clusterId)
	if err != nil {
		return nil, err
	}
	nodes, err := c.certSourceNodes(ctx, cluster)
	if err != nil {
		return nil, err
	}

	var failures []string
	for i := range nodes {
		bundle, readErr := readEtcdCertsFromNode(ctx, nodes[i])
		if readErr == nil {
			return bundle, nil
		}
		klog.Warningf("read etcd certs from node %s(%s) failed: %v", nodes[i].Name, nodes[i].Ip, readErr)
		failures = append(failures, fmt.Sprintf("%s(%s): %v", nodes[i].Name, nodes[i].Ip, readErr))
	}
	return nil, fmt.Errorf("读取 etcd 证书失败：%s", strings.Join(failures, "；"))
}

// certSourceNodes 返回可用来读证书的控制面节点。
// 节点凭据只对 pixiu 纳管的节点存在（部署写入的 plan 节点，或扩容写入 cluster_id 的节点），
// 导入类集群一般没有，此时提示改为手动上传证书。
func (c *controller) certSourceNodes(ctx context.Context, cluster *model.Cluster) ([]model.Node, error) {
	var (
		masters []model.Node
		seen    = make(map[int64]struct{})
	)
	collect := func(list []model.Node) {
		for _, node := range list {
			if _, ok := seen[node.Id]; ok {
				continue
			}
			seen[node.Id] = struct{}{}
			if !strings.Contains(strings.ToLower(node.Role), model.MasterRole) {
				continue
			}
			// 没有 IP 或没存认证信息就没法 SSH，跳过避免后面报难懂的错误
			if node.Ip == "" || node.Auth == "" {
				continue
			}
			masters = append(masters, node)
		}
	}
	if cluster.PlanId > 0 {
		list, err := c.factory.Plan().Node().List(ctx, db.WithPlanIdEq(cluster.PlanId))
		if err != nil {
			return nil, err
		}
		collect(list)
	}
	list, err := c.factory.Plan().Node().List(ctx, db.WithClusterIdEq(cluster.Id))
	if err != nil {
		return nil, err
	}
	collect(list)
	if len(masters) == 0 {
		return nil, fmt.Errorf("该集群没有纳管控制面节点，无法自动读取 etcd 证书，请手动上传")
	}

	// K8s 侧能读到时，把真实存在的控制面节点排在前面，少试一台已下线的主机。
	live, err := c.liveControlPlaneNodes(ctx, cluster)
	if err != nil || len(live) == 0 {
		return masters, nil
	}
	rank := make(map[string]int, len(live))
	for i, name := range live {
		rank[name] = i
	}
	sort.SliceStable(masters, func(i, j int) bool {
		return nodeRank(masters[i].Name, rank) < nodeRank(masters[j].Name, rank)
	})
	return masters, nil
}

func nodeRank(name string, rank map[string]int) int {
	if index, ok := rank[name]; ok {
		return index
	}
	return len(rank)
}

// liveControlPlaneNodes 从 K8s 读控制面节点名；集群不可达时返回错误，由调用方退化到库内顺序。
func (c *controller) liveControlPlaneNodes(ctx context.Context, cluster *model.Cluster) ([]string, error) {
	cs, err := c.clusters.GetClusterSetByName(ctx, cluster.Name)
	if err != nil {
		return nil, err
	}
	nodes, err := cs.Client.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	var names []string
	for _, node := range nodes.Items {
		if isControlPlaneNode(node.Labels) {
			names = append(names, node.Name)
		}
	}
	return names, nil
}

func isControlPlaneNode(labels map[string]string) bool {
	if labels == nil {
		return false
	}
	if _, ok := labels["node-role.kubernetes.io/control-plane"]; ok {
		return true
	}
	_, ok := labels["node-role.kubernetes.io/master"]
	return ok
}

// readEtcdCertsFromNode 通过 SSH 在节点上读 CA 与客户端证书，并校验证书、私钥、CA 是否配套。
func readEtcdCertsFromNode(ctx context.Context, node model.Node) (*types.EtcdBackupNodeCerts, error) {
	var auth types.PlanNodeAuth
	if err := auth.Unmarshal(node.Auth); err != nil {
		return nil, fmt.Errorf("解析节点认证失败: %w", err)
	}
	req, err := sshutil.ResolveAuth(&auth)
	if err != nil {
		return nil, err
	}
	req.Host = node.Ip
	sshClient, err := sshutil.NewSSHClient(req)
	if err != nil {
		return nil, fmt.Errorf("SSH 连接失败: %w", err)
	}
	defer sshClient.Close()

	readCtx, cancel := context.WithTimeout(ctx, nodeCertReadTimeout)
	defer cancel()
	reader := &nodeFileReader{client: sshClient, user: req.User, password: req.Password}

	caPem, err := reader.read(readCtx, etcdCAHostFile)
	if err != nil {
		return nil, fmt.Errorf("读取 %s 失败: %w", etcdCAHostFile, err)
	}
	for _, candidate := range etcdClientCertCandidates {
		certPem, certErr := reader.read(readCtx, candidate.Cert)
		if certErr != nil {
			continue
		}
		keyPem, keyErr := reader.read(readCtx, candidate.Key)
		if keyErr != nil {
			continue
		}
		if certErr = checkClientCert(caPem, certPem, keyPem); certErr != nil {
			klog.Warningf("node %s cert %s unusable: %v", node.Ip, candidate.Cert, certErr)
			continue
		}
		return &types.EtcdBackupNodeCerts{
			Node:     node.Ip,
			Hostname: node.Name,
			CAPath:   etcdCAHostFile,
			CertPath: candidate.Cert,
			KeyPath:  candidate.Key,
			CAPem:    caPem,
			CertPem:  certPem,
			KeyPem:   keyPem,
		}, nil
	}
	return nil, fmt.Errorf("没有找到可用的 etcd 客户端证书（已依次尝试 apiserver-etcd-client、healthcheck-client、server）")
}

// nodeFileReader 在已建连的 SSH 上按路径读文件；非 root 账号走 sudo，与读取 admin.conf 的做法一致。
type nodeFileReader struct {
	client   *ssh.Client
	user     string
	password string
}

func (r *nodeFileReader) read(ctx context.Context, path string) (string, error) {
	// 文件不存在时输出哨兵而不是报错，便于按候选列表回退
	script := fmt.Sprintf(`if [ -r %s ]; then base64 < %s | tr -d '\n'; else printf '%%s' '%s'; fi`,
		path, path, nodeFileMissingMarker)
	cmd := script
	if r.user != "" && r.user != "root" {
		// -S 从 stdin 读密码，-p '' 关闭提示，避免提示串进 stdout
		cmd = `sudo -S -p '' sh -c "` + strings.ReplaceAll(script, `"`, `\"`) + `"`
	}

	type readResult struct {
		output string
		err    error
	}
	done := make(chan readResult, 1)
	go func() {
		output, err := r.run(cmd)
		done <- readResult{output: output, err: err}
	}()

	select {
	case <-ctx.Done():
		// 关闭连接即可中断阻塞中的 session，避免请求挂住
		_ = r.client.Close()
		return "", ctx.Err()
	case result := <-done:
		if result.err != nil {
			return "", result.err
		}
		output := strings.TrimSpace(result.output)
		if output == nodeFileMissingMarker {
			return "", errNodeFileMissing
		}
		data, err := base64.StdEncoding.DecodeString(output)
		if err != nil {
			return "", fmt.Errorf("证书内容解码失败: %w", err)
		}
		if len(data) == 0 {
			return "", fmt.Errorf("证书内容为空")
		}
		return string(data), nil
	}
}

func (r *nodeFileReader) run(cmd string) (string, error) {
	session, err := r.client.NewSession()
	if err != nil {
		return "", err
	}
	defer session.Close()

	// 密码只喂给 sudo -S：远端命令本身不读 stdin，读文件走重定向
	if strings.HasPrefix(cmd, "sudo") && r.password != "" {
		session.Stdin = strings.NewReader(r.password + "\n")
	}
	var stdout, stderr bytes.Buffer
	session.Stdout, session.Stderr = &stdout, &stderr
	if err = session.Run(cmd); err != nil {
		message := strings.TrimSpace(stderr.String())
		if message == "" {
			message = err.Error()
		}
		return "", fmt.Errorf("%s", message)
	}
	return stdout.String(), nil
}
