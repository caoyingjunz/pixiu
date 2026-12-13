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
	"text/template"
)

// backupSecretKeys 是备份凭证 Secret 的键名清单。
// createBackupSecret 按这些键写入，备份脚本按同样的键读取，只在这里定义一份，
// 避免写入端与读取端各硬编码一套字符串、改一边漏另一边。
type backupSecretKeys struct {
	Endpoints      string
	S3Endpoint     string
	S3Region       string
	S3Bucket       string
	S3AccessKey    string
	S3SecretKey    string
	S3SessionToken string
	CA             string
	ClientCert     string
	ClientKey      string
}

var secretKeys = backupSecretKeys{
	Endpoints:      "etcd.endpoints",
	S3Endpoint:     "s3.endpoint",
	S3Region:       "s3.region",
	S3Bucket:       "s3.bucket",
	S3AccessKey:    "s3.access_key",
	S3SecretKey:    "s3.secret_key",
	S3SessionToken: "s3.session_token",
	CA:             "ca.crt",
	ClientCert:     "client.crt",
	ClientKey:      "client.key",
}

// backupScriptTemplate 是备份 Pod 里 /bin/sh -c 执行的脚本。
// 挂载目录与 Secret 键名从 Go 侧注入；证书来源用一个 if 分支表达。
// 脚本只做三件事：导出快照、上传快照、把成功/失败结果写进 termination-log。
const backupScriptTemplate = `set -eu
RESULT=/dev/termination-log

# 结果写进 termination-log，控制器从 Pod 状态读取，不依赖容器日志。
fail() {
  printf '{"error":"%s"}' "${1:-备份失败}" > "$RESULT"
}
trap 'rc=$?; if [ "$rc" -ne 0 ]; then fail "备份失败(exit $rc)"; fi' EXIT

EP="$(cat {{.SecretDir}}/{{.Keys.Endpoints}})"

# ---------- 证书 ----------
{{if .CertsFromNode}}# 自建集群：读控制面节点上的证书。私钥与证书同目录同名（.crt -> .key），
# 按 kubeadm 常见命名依次回退，不用把 crt/key 两列各写一遍。
CA="{{.PKIDir}}/etcd/ca.crt"
CRT=""
KEY=""
for candidate in \
  "{{.PKIDir}}/apiserver-etcd-client.crt" \
  "{{.PKIDir}}/etcd/healthcheck-client.crt" \
  "{{.PKIDir}}/etcd/server.crt"; do
  if [ -f "$candidate" ] && [ -f "${candidate%.crt}.key" ]; then
    CRT="$candidate"
    KEY="${candidate%.crt}.key"
    break
  fi
done
if [ -z "$CRT" ] || [ ! -f "$CA" ] || [ ! -f "$KEY" ]; then
  echo "控制面节点上没有找到可用的 etcd 证书（$CA / ${CRT:-未找到} / ${KEY:-未找到}）"
  exit 1
fi
{{else}}# 标准集群：证书由用户上传，随 Secret 挂载进来。
CA="{{.SecretDir}}/{{.Keys.CA}}"
CRT="{{.SecretDir}}/{{.Keys.ClientCert}}"
KEY="{{.SecretDir}}/{{.Keys.ClientKey}}"
{{end}}
# ---------- 导出快照 ----------
echo "[1/2] 导出快照"
etcdctl --endpoints="$EP" --dial-timeout=10s --command-timeout=25m \
  --cacert="$CA" --cert="$CRT" --key="$KEY" \
  snapshot save {{.WorkDir}}/snapshot.db
SIZE="$(wc -c < {{.WorkDir}}/snapshot.db | tr -d ' ')"

# 在线 revision 可能已前进，只从本次快照读取。
STATUS_TOOL=etcdctl
if command -v etcdutl >/dev/null 2>&1; then STATUS_TOOL=etcdutl; fi
REV="$("$STATUS_TOOL" snapshot status {{.WorkDir}}/snapshot.db -w json 2>/dev/null | sed -n 's/.*"revision":[[:space:]]*\([0-9]*\).*/\1/p' | head -n 1)"

# ---------- 上传快照 ----------
export AWS_ACCESS_KEY_ID="$(cat {{.SecretDir}}/{{.Keys.S3AccessKey}})"
export AWS_SECRET_ACCESS_KEY="$(cat {{.SecretDir}}/{{.Keys.S3SecretKey}})"
AWS_REGION_VALUE="$(cat {{.SecretDir}}/{{.Keys.S3Region}})"
export AWS_REGION="${AWS_REGION_VALUE:-us-east-1}"
S3_ENDPOINT="$(cat {{.SecretDir}}/{{.Keys.S3Endpoint}})"
case "$S3_ENDPOINT" in
  http://*|https://*) ;;
  *) S3_ENDPOINT="https://$S3_ENDPOINT" ;;
esac
TOKEN="$(cat {{.SecretDir}}/{{.Keys.S3SessionToken}})"
if [ -n "$TOKEN" ]; then
  export AWS_SESSION_TOKEN="$TOKEN"
fi
BUCKET="$(cat {{.SecretDir}}/{{.Keys.S3Bucket}})"

echo "[2/2] 上传快照"
s5cmd --endpoint-url "$S3_ENDPOINT" --retry-count 3 cp --concurrency 5 \
  {{.WorkDir}}/snapshot.db "s3://$BUCKET/$OBJECT_KEY"

# ---------- 成功回执 ----------
printf '{"size":%s,"revision":%s}' "$SIZE" "${REV:-0}" > "$RESULT"
trap - EXIT
`

var backupScriptTmpl = template.Must(template.New("etcd-backup").Parse(backupScriptTemplate))

type backupScriptData struct {
	CertsFromNode bool
	SecretDir     string
	WorkDir       string
	PKIDir        string
	Keys          backupSecretKeys
}

// etcdBackupScript 渲染备份脚本。模板与数据都是编译期固定的，Execute 出错只可能是编码错误，
// 直接 panic 好过让 Pod 跑一段半截脚本。
func etcdBackupScript(certsFromNode bool) string {
	var buf bytes.Buffer
	err := backupScriptTmpl.Execute(&buf, backupScriptData{
		CertsFromNode: certsFromNode,
		SecretDir:     backupSecretDir,
		WorkDir:       backupWorkDir,
		PKIDir:        backupPKIMountPath,
		Keys:          secretKeys,
	})
	if err != nil {
		panic(err)
	}
	return buf.String()
}
