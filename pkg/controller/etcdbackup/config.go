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
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/types"
	"github.com/caoyingjunz/pixiu/pkg/util/encryptutil"
)

func (c *controller) encryptionKey() []byte {
	return encryptutil.DeriveKey(firstNonEmpty(c.cc.Default.EncryptKey, "pixiu-etcd:"+c.cc.Default.JWTKey))
}

func (c *controller) privateKey(value string) (string, error) {
	// 兼容开发阶段已保存的 PEM，计划再次保存时会加密。
	if value == "" || strings.HasPrefix(strings.TrimSpace(value), "-----BEGIN ") {
		return value, nil
	}
	return encryptutil.Decrypt(value, c.encryptionKey())
}

func endpointURL(raw string) (string, error) {
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("请填写有效的 HTTPS etcd 地址")
	}
	if port, err := strconv.ParseUint(u.Port(), 10, 16); err != nil || port == 0 {
		return "", fmt.Errorf("etcd 地址端口无效")
	}
	return raw, nil
}

// configureTarget 统一处理备份计划的目标 etcd：地址显式填写并校验，证书一律由前端提交 PEM 落库，
// 不再区分集群类型（自建/标准）与拓扑（stacked/external）。
func (c *controller) configureTarget(p *model.BackupPlan, req *types.EtcdBackupPlanRequest) error {
	if req.Endpoints != nil {
		p.Endpoints = strings.Join(splitCSV(strings.Join(req.Endpoints, ",")), ",")
	}
	if p.Endpoints == "" && p.Enabled {
		return fmt.Errorf("请填写 etcd 地址")
	}
	// 统一模型：topology/cert_source 固定落库值，仅保留 DB 列兼容，不再参与任何分支判断。
	p.Topology = model.EtcdBackupTopologyExternal
	p.CertSource = model.EtcdBackupCertSourceManual
	if p.Endpoints != "" {
		items := splitCSV(p.Endpoints)
		for i := range items {
			ep, err := endpointURL(items[i])
			if err != nil {
				return err
			}
			items[i] = ep
		}
		p.Endpoints = strings.Join(items, ",")
	}
	p.CAPem, p.CertPem = firstNonEmpty(req.CAPem, p.CAPem), firstNonEmpty(req.CertPem, p.CertPem)
	key, err := c.privateKey(firstNonEmpty(req.KeyPem, p.KeyPem))
	if err != nil {
		return err
	}
	if p.Enabled {
		if strings.TrimSpace(p.CAPem) == "" || strings.TrimSpace(p.CertPem) == "" || strings.TrimSpace(key) == "" {
			return fmt.Errorf("请上传 etcd CA、客户端证书和私钥")
		}
		if err = checkClientCert(p.CAPem, p.CertPem, key); err != nil {
			return err
		}
	}
	if key != "" && (req.KeyPem != "" || p.KeyPem == key) {
		p.KeyPem, err = encryptutil.Encrypt([]byte(key), c.encryptionKey())
	}
	return err
}

// clusterKindOf 把落库的证书来源还原成表单的集群类型，供编辑态回填。
//
// Deprecated: 统一备份模型后不再区分集群类型，新计划固定为 manual（返回标准集群），
// 仅保留以兼容旧前端与历史数据，待前端移除 cluster_kind 后删除。
func clusterKindOf(source string) int {
	if source == model.EtcdBackupCertSourceManual {
		return int(model.ClusterTypeStandard)
	}
	return int(model.ClusterTypeCustom)
}

// checkClientCert 校验证书与私钥是否配对、CA 是否合法；直连 etcd 已移除，只需校验结果。
func checkClientCert(caPem, certPem, keyPem string) error {
	if _, err := tls.X509KeyPair([]byte(certPem), []byte(keyPem)); err != nil {
		return fmt.Errorf("客户端证书无效: %v", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM([]byte(caPem)) {
		return fmt.Errorf("CA 证书无效")
	}
	return nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func firstCSV(raw string) string {
	items := splitCSV(raw)
	if len(items) == 0 {
		return ""
	}
	return items[0]
}

func splitCSV(raw string) []string {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\n'
	})
	out := make([]string, 0, len(parts))
	seen := map[string]struct{}{}
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	return out
}
