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

package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"gorm.io/gorm"
	"k8s.io/klog/v2"

	"github.com/caoyingjunz/pixiu/api/server/httputils"
	"github.com/caoyingjunz/pixiu/pkg/audit"
	controllerutil "github.com/caoyingjunz/pixiu/pkg/controller/util"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/types"
	sshutil "github.com/caoyingjunz/pixiu/pkg/util/ssh"
)

// allowedHostCommands 定义允许在主机上运行的只读诊断命令。
var allowedHostCommands = map[string]struct{}{
	"uname": {}, "hostname": {}, "uptime": {}, "date": {}, "who": {}, "w": {}, "last": {},
	"free": {}, "df": {}, "du": {}, "lsblk": {}, "mount": {}, "findmnt": {},
	"top": {}, "ps": {}, "pstree": {},
	"vmstat": {}, "iostat": {}, "mpstat": {}, "sar": {}, "pidstat": {},
	"ss": {}, "netstat": {}, "ip": {}, "ifconfig": {}, "ping": {}, "traceroute": {},
	"lsof": {}, "getent": {}, "id": {},
	"systemctl": {}, "journalctl": {}, "dmesg": {},
}

// blockedHostCommandArgs 禁止出现在诊断命令参数中的片段。
var blockedHostCommandArgs = map[string]struct{}{
	"sudo": {}, "su": {}, "sh": {}, "bash": {}, "zsh": {}, "dash": {},
	"python": {}, "python3": {}, "perl": {}, "ruby": {}, "node": {},
	"curl": {}, "wget": {}, "nc": {}, "ncat": {}, "ssh": {}, "scp": {}, "rsync": {},
	"eval": {}, "exec": {}, "-exec": {}, "--exec": {},
	"reboot": {}, "shutdown": {}, "halt": {}, "poweroff": {},
	"kill": {}, "killall": {}, "pkill": {}, "rm": {}, "mv": {}, "cp": {},
	"chmod": {}, "chown": {}, "useradd": {}, "userdel": {}, "passwd": {},
	"start": {}, "stop": {}, "restart": {}, "reload": {}, "enable": {}, "disable": {},
}

var (
	hostCommandMetaPattern   = regexp.MustCompile("[;|&$<>`\\n\\r\\\\]")
	hostCommandSecretPattern = regexp.MustCompile(`(?i)(password|passwd|token|secret|api[_-]?key|access[_-]?key|private[_-]?key)\s*[:=]\s*\S+`)
	hostCommandPEMPattern    = regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`)
)

func validateHostCommand(command string) (string, error) {
	cmd := strings.TrimSpace(command)
	if cmd == "" {
		return "", fmt.Errorf("command is required")
	}
	if len([]rune(cmd)) > 512 {
		return "", fmt.Errorf("command is too long")
	}
	if hostCommandMetaPattern.MatchString(cmd) {
		return "", fmt.Errorf("command contains unsupported shell operators")
	}

	fields := strings.Fields(cmd)
	if len(fields) == 0 {
		return "", fmt.Errorf("command is empty")
	}
	if _, ok := allowedHostCommands[fields[0]]; !ok {
		return "", fmt.Errorf("command %q is not an allowed read-only diagnostic command", fields[0])
	}
	for _, arg := range fields[1:] {
		clean := strings.ToLower(strings.Trim(arg, "-"))
		if _, ok := blockedHostCommandArgs[clean]; ok {
			return "", fmt.Errorf("command argument %q is not allowed", arg)
		}
	}

	switch fields[0] {
	case "systemctl":
		return cmd + " --no-pager", nil
	case "journalctl":
		return cmd + " --no-pager", nil
	default:
		return cmd, nil
	}
}

func redactHostOutput(output string) string {
	output = hostCommandSecretPattern.ReplaceAllString(output, "$1=***")
	output = hostCommandPEMPattern.ReplaceAllString(output, "***REDACTED PRIVATE KEY***")
	return output
}

type hostSummary struct {
	Id            int64  `json:"id"`
	Name          string `json:"name"`
	Ip            string `json:"ip"`
	Role          string `json:"role"`
	ClusterId     int64  `json:"cluster_id"`
	Status        int    `json:"status"`
	StatusMessage string `json:"status_message"`
}

func (b *builtin) handleListHosts(ctx context.Context, args map[string]interface{}) (string, error) {
	user, err := httputils.GetUserFromContext(ctx)
	if err != nil {
		return "", err
	}
	opts := make([]db.Options, 0, 2)
	if user.Role != model.RoleRoot {
		ids, err := controllerutil.AuthorizedResourceIDs(ctx, b.factory, types.ResourceTypeNode)
		if err != nil {
			return "", err
		}
		opts = append(opts, db.WithUserOrResourceIDs(user.Id, ids))
	}
	if keyword := strings.TrimSpace(stringArg(args, "name", "host", "ip")); keyword != "" {
		like := "%" + keyword + "%"
		opts = append(opts, func(tx *gorm.DB) *gorm.DB {
			return tx.Where("name like ? or ip like ?", like, like)
		})
	}

	nodes, err := b.factory.Plan().Node().List(ctx, opts...)
	if err != nil {
		return "", err
	}
	hosts := make([]hostSummary, 0, len(nodes))
	for i := range nodes {
		item := nodes[i]
		if err = controllerutil.CheckResourceAccess(ctx, b.factory, item.UserId, types.ResourceTypeNode, item.Id); err != nil {
			continue
		}
		hosts = append(hosts, hostSummary{
			Id:            item.Id,
			Name:          item.Name,
			Ip:            item.Ip,
			Role:          item.Role,
			ClusterId:     item.ClusterId,
			Status:        int(item.Status),
			StatusMessage: item.StatusMessage,
		})
	}
	return marshalToolText(hosts)
}

func (b *builtin) resolveAccessibleHost(ctx context.Context, host string) (*model.Node, error) {
	target := strings.TrimSpace(host)
	if target == "" {
		return nil, fmt.Errorf("host is required")
	}
	node, err := b.factory.Plan().Node().GetByIP(ctx, target)
	if err != nil || node == nil {
		matched, listErr := b.factory.Plan().Node().List(ctx, db.WithName(target))
		if listErr != nil {
			return nil, listErr
		}
		if len(matched) == 0 {
			return nil, fmt.Errorf("host %q is not registered in Pixiu", target)
		}
		node = &matched[0]
	}
	if err = controllerutil.CheckResourceAccess(ctx, b.factory, node.UserId, types.ResourceTypeNode, node.Id); err != nil {
		return nil, err
	}
	return node, nil
}

func (b *builtin) recordHostAudit(record *model.Audit) {
	if record == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := audit.Write(ctx, b.factory, record); err != nil {
		klog.Warningf("failed to write host diagnostic audit: %v", err)
	}
}

func (b *builtin) handleExecHostCommand(ctx context.Context, args map[string]interface{}) (string, error) {
	user, err := httputils.GetUserFromContext(ctx)
	if err != nil {
		return "", err
	}
	node, err := b.resolveAccessibleHost(ctx, stringArg(args, "host", "ip"))
	if err != nil {
		return "", err
	}
	command, err := validateHostCommand(stringArg(args, "command", "cmd"))
	if err != nil {
		return "", err
	}

	record := &model.Audit{
		Action:       model.AuditActionSystem,
		Operator:     user.Name,
		Path:         "aiops:exec_host_command",
		ObjectType:   "nodes",
		Operation:    "ssh_diagnose",
		ResourceName: node.Name,
		ResourceId:   node.Id,
		Status:       model.AuditOpFail,
		Detail:       truncateRunes(fmt.Sprintf("host=%s command=%s", node.Ip, command), 400),
	}
	defer func() {
		b.recordHostAudit(record)
	}()

	var auth types.PlanNodeAuth
	if err = auth.Unmarshal(node.Auth); err != nil {
		return "", fmt.Errorf("parse host auth: %w", err)
	}
	cfg, err := sshutil.ResolveAuth(&auth)
	if err != nil {
		return "", err
	}
	cfg.Host = node.Ip

	client, err := sshutil.NewSSHClient(cfg)
	if err != nil {
		return "", fmt.Errorf("ssh connect to %s: %w", node.Ip, err)
	}
	defer client.Close()

	session, err := client.NewSession()
	if err != nil {
		return "", fmt.Errorf("ssh session to %s: %w", node.Ip, err)
	}
	defer session.Close()

	var output bytes.Buffer
	session.Stdout = &output
	session.Stderr = &output

	done := make(chan error, 1)
	go func() {
		done <- session.Run(command)
	}()

	select {
	case err = <-done:
	case <-ctx.Done():
		_ = session.Close()
		return "", fmt.Errorf("host command on %s timed out", node.Ip)
	}
	if err != nil {
		return "", fmt.Errorf("host command failed: %v; output: %s", err, redactHostOutput(truncateRunes(output.String(), 1000)))
	}

	record.Status = model.AuditOpSuccess
	return fmt.Sprintf("host=%s (%s)\ncommand: %s\n%s", node.Name, node.Ip, command, redactHostOutput(output.String())), nil
}

func marshalToolText(value any) (string, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return string(data), nil
}
