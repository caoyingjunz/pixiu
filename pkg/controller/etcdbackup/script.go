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
	S3ForcePath    string
	S3Provider     string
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
	S3ForcePath:    "s3.force_path_style",
	S3Provider:     "s3.provider",
	CA:             "ca.crt",
	ClientCert:     "client.crt",
	ClientKey:      "client.key",
}

// backupScriptSource 是备份 Pod 里 /bin/sh -c 执行的脚本。
// 挂载目录与 Secret 键名从 Go 侧注入；统一备份模型下证书一律由 Secret 挂载提供。
// 脚本只做三件事：导出快照、上传快照、把成功/失败结果写进 termination-log。
const backupScriptSource = `set -eu
RESULT=/dev/termination-log
ERRLOG={{.WorkDir}}/backup.err
: > "$ERRLOG"

# 结果写进 termination-log，控制器从 Pod 状态读取，不依赖容器日志。
# 失败时把 stderr 末尾追加进结果（纯文本），Job/Pod 被清理后仍能从 DB 排障。
fail() {
  msg="${1:-备份失败}"
  if [ -d {{.WorkDir}} ] && [ -f "$ERRLOG" ]; then
    cat "$ERRLOG" >&2 2>/dev/null || true
  fi
  printf '%s' "$msg" > "$RESULT"
  if [ -s "$ERRLOG" ]; then
    printf '\n' >> "$RESULT"
    tail -c 1700 "$ERRLOG" >> "$RESULT" 2>/dev/null || true
  fi
}
trap 'rc=$?; if [ "$rc" -ne 0 ]; then fail "备份失败(exit $rc)"; fi' EXIT

EP="$(cat {{.SecretDir}}/{{.Keys.Endpoints}})"

# ---------- 证书 ----------
# 证书由用户上传（或「自动生成」读取后提交），随 Secret 挂载进来。
CA="{{.SecretDir}}/{{.Keys.CA}}"
CRT="{{.SecretDir}}/{{.Keys.ClientCert}}"
KEY="{{.SecretDir}}/{{.Keys.ClientKey}}"

# ---------- 导出快照 ----------
echo "[1/2] 导出快照"
etcdctl --endpoints="$EP" --dial-timeout=10s --command-timeout=25m \
  --cacert="$CA" --cert="$CRT" --key="$KEY" \
  snapshot save {{.WorkDir}}/snapshot.db 2>>"$ERRLOG"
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
export S3_FORCE_PATH_STYLE="$(cat {{.SecretDir}}/{{.Keys.S3ForcePath}})"
export S3_PROVIDER="$(cat {{.SecretDir}}/{{.Keys.S3Provider}})"

echo "[2/2] 上传快照"
# 优先用 rclone（支持 virtual-hosted 寻址，兼容 COS 新桶）；旧镜像只有 s5cmd 时回退。
export RCLONE_CONFIG_PIXIU_TYPE=s3
export RCLONE_CONFIG_PIXIU_PROVIDER="${S3_PROVIDER:-Other}"
export RCLONE_CONFIG_PIXIU_ENDPOINT="$S3_ENDPOINT"
export RCLONE_CONFIG_PIXIU_REGION="$AWS_REGION"
export RCLONE_CONFIG_PIXIU_ACCESS_KEY_ID="$AWS_ACCESS_KEY_ID"
export RCLONE_CONFIG_PIXIU_SECRET_ACCESS_KEY="$AWS_SECRET_ACCESS_KEY"
if [ -n "$TOKEN" ]; then
  export RCLONE_CONFIG_PIXIU_SESSION_TOKEN="$TOKEN"
fi
export RCLONE_CONFIG_PIXIU_FORCE_PATH_STYLE="${S3_FORCE_PATH_STYLE:-true}"
if command -v rclone >/dev/null 2>&1; then
  rclone copyto {{.WorkDir}}/snapshot.db "pixiu:$BUCKET/$OBJECT_KEY" \
    --s3-no-check-bucket --retries 3 --low-level-retries 5 2>>"$ERRLOG"
else
  s5cmd --endpoint-url "$S3_ENDPOINT" --retry-count 3 cp --concurrency 5 \
    {{.WorkDir}}/snapshot.db "s3://$BUCKET/$OBJECT_KEY" 2>>"$ERRLOG"
fi

# ---------- 成功回执 ----------
printf '{"size":%s,"revision":%s}' "$SIZE" "${REV:-0}" > "$RESULT"
trap - EXIT
`

var backupScriptTemplate = template.Must(template.New("etcd-backup").Parse(backupScriptSource))

type backupScriptData struct {
	SecretDir string
	WorkDir   string
	Keys      backupSecretKeys
}

// etcdBackupScript 渲染备份脚本。模板与数据都是编译期固定的，Execute 出错只可能是编码错误，
// 直接 panic 好过让 Pod 跑一段半截脚本。
func etcdBackupScript() string {
	var buf bytes.Buffer
	err := backupScriptTemplate.Execute(&buf, backupScriptData{
		SecretDir: backupSecretDir,
		WorkDir:   backupWorkDir,
		Keys:      secretKeys,
	})
	if err != nil {
		panic(err)
	}
	return buf.String()
}
