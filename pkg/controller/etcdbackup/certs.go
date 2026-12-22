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
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"k8s.io/klog/v2"

	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/types"
	sshutil "github.com/caoyingjunz/pixiu/pkg/util/ssh"
)

const (
	// kubeadm 在 /etc/kubernetes/pki/etcd 下自带 ca.crt 与 healthcheck-client.crt/.key
	// （healthcheck-client 证书带 clientAuth EKU，专为 etcdctl 健康检查/访问签发），三个文件同目录。
	etcdPKIHostDir         = "/etc/kubernetes/pki/etcd"
	etcdCAHostFile         = etcdPKIHostDir + "/ca.crt"
	etcdClientCertHostFile = etcdPKIHostDir + "/healthcheck-client.crt"
	etcdClientKeyHostFile  = etcdPKIHostDir + "/healthcheck-client.key"

	// 单台节点读证书的超时：SSH 已建连，正常几百毫秒返回，超时即视作该节点不可用。
	nodeCertReadTimeout = 20 * time.Second
	// nodeFileMissingMarker 是远端文件不存在的哨兵输出，用来区分「文件缺失」和「读失败」。
	nodeFileMissingMarker = "pixiu-cert-file-missing"
)

// errNodeFileMissing 表示远端节点上没有该文件。
var errNodeFileMissing = errors.New("文件不存在")

// GetCerts 依次尝试集群的控制面节点，返回第一台读到的可用证书。
// 证书只从 kubeadm 标准的 /etc/kubernetes/pki/etcd 下固定路径读取（ca.crt + healthcheck-client），不接受调用方传入路径。
func (c *controller) GetCerts(ctx context.Context, clusterId int64) (*types.EtcdBackupCerts, error) {
	cluster, err := c.getAuthorizedCluster(ctx, clusterId)
	if err != nil {
		return nil, err
	}
	nodes, err := c.certEtcdNodes(ctx, cluster)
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

// certEtcdNodes 返回可用来读证书的控制面节点。
// 控制面（master）节点只来自 pixiu 部署计划（node.plan_id = cluster.PlanId）：
// 扩容只加入 worker（role=node），不产生 master 节点；导入/授权集群没有部署计划（PlanId == 0），
// 也没有纳管控制面节点，此时提示改为手动上传证书。
func (c *controller) certEtcdNodes(ctx context.Context, cluster *model.Cluster) ([]model.Node, error) {
	if cluster.ClusterType != model.ClusterTypeCustom || cluster.PlanId <= 0 {
		return nil, fmt.Errorf("仅自建集群支持自动读取 etcd 证书，请手动上传")
	}
	if cluster.PermissionId != 0 {
		return nil, fmt.Errorf("仅主集群支持自动读取 etcd 证书，请手动上传")
	}

	list, err := c.factory.Plan().Node().List(ctx, db.WithPlanIdEq(cluster.PlanId))
	if err != nil {
		return nil, err
	}
	var masters []model.Node
	for _, node := range list {
		if !strings.Contains(strings.ToLower(node.Role), model.MasterRole) {
			continue
		}
		// 没有 IP 或没存认证信息就没法 SSH，跳过避免后面报难懂的错误
		if node.Ip == "" || node.Auth == "" {
			continue
		}
		masters = append(masters, node)
	}
	if len(masters) == 0 {
		return nil, fmt.Errorf("该集群没有纳管控制面节点，无法自动读取 etcd 证书，请手动上传")
	}
	return masters, nil
}

// readEtcdCertsFromNode 通过 SSH 在节点上读 CA 与客户端证书，并校验证书、私钥、CA 是否配套。
func readEtcdCertsFromNode(ctx context.Context, node model.Node) (*types.EtcdBackupCerts, error) {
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
	certPem, err := reader.read(readCtx, etcdClientCertHostFile)
	if err != nil {
		return nil, fmt.Errorf("读取 %s 失败: %w", etcdClientCertHostFile, err)
	}
	keyPem, err := reader.read(readCtx, etcdClientKeyHostFile)
	if err != nil {
		return nil, fmt.Errorf("读取 %s 失败: %w", etcdClientKeyHostFile, err)
	}
	if err = checkClientCert(caPem, certPem, keyPem); err != nil {
		return nil, fmt.Errorf("etcd 客户端证书不可用: %w", err)
	}
	return &types.EtcdBackupCerts{
		Node:     node.Ip,
		Hostname: node.Name,
		CAPath:   etcdCAHostFile,
		CertPath: etcdClientCertHostFile,
		KeyPath:  etcdClientKeyHostFile,
		CAPem:    caPem,
		CertPem:  certPem,
		KeyPem:   keyPem,
	}, nil
}

// nodeFileReader 在已建连的 SSH 上按路径读文件；非 root 账号走 sudo，与读取 admin.conf 的做法一致。
type nodeFileReader struct {
	client   *ssh.Client
	user     string
	password string
}

func (r *nodeFileReader) read(ctx context.Context, path string) (string, error) {
	// 文件不存在时输出哨兵而不是报错，便于上游区分文件缺失与其他读取错误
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
