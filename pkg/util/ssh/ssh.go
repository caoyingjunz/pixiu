/*
Copyright 2021 The Pixiu Authors.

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

package ssh

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"k8s.io/klog/v2"

	"github.com/caoyingjunz/pixiu/pkg/types"
)

func NewSSHClient(sshConfig *types.WebSSHRequest) (*ssh.Client, error) {
	return Dial(sshConfig, 5*time.Second)
}

// Dial 建立 SSH 连接。容器访问宿主机 IP 被 NAT RST 时，改走网桥网关并核对对端地址。
func Dial(sshConfig *types.WebSSHRequest, timeout time.Duration) (*ssh.Client, error) {
	if sshConfig == nil {
		return nil, fmt.Errorf("ssh config is nil")
	}
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	port := sshConfig.Port
	if port == 0 {
		port = 22
	}

	cfg := &ssh.ClientConfig{
		Timeout:         timeout,
		User:            sshConfig.User,
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
	}
	if sshConfig.PrivateKey != "" {
		signer, err := ParsePrivateKeySigner(sshConfig.PrivateKey)
		if err != nil {
			return nil, fmt.Errorf("parse private key: %w", err)
		}
		cfg.Auth = []ssh.AuthMethod{ssh.PublicKeys(signer)}
	} else {
		cfg.Auth = []ssh.AuthMethod{ssh.Password(sshConfig.Password)}
	}

	host := strings.TrimSpace(sshConfig.Host)
	client, err := ssh.Dial("tcp", net.JoinHostPort(host, strconv.Itoa(port)), cfg)
	if err == nil {
		return client, nil
	}

	// 只处理 hairpin：容器访问宿主机局域网 IP，握手阶段 RST。
	// 认证失败、拒绝、超时原样返回，避免误连本机 sshd。
	if !isHairpinReset(err) {
		return nil, err
	}
	gw := dockerGateway()
	if gw == "" || sameIP(gw, host) {
		return nil, err
	}
	alt, altErr := ssh.Dial("tcp", net.JoinHostPort(gw, strconv.Itoa(port)), cfg)
	if altErr != nil {
		return nil, err
	}
	if isLoopback(host) || hostHasIP(alt, host) {
		klog.Infof("SSH %s rewritten to docker gateway %s", host, gw)
		return alt, nil
	}
	_ = alt.Close()
	return nil, err
}

func dockerGateway() string {
	if _, err := os.Stat("/.dockerenv"); err != nil {
		return ""
	}
	f, err := os.Open("/proc/net/route")
	if err != nil {
		return ""
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	if !sc.Scan() {
		return ""
	}
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 3 || fields[1] != "00000000" {
			continue
		}
		v, err := strconv.ParseUint(fields[2], 16, 32)
		if err != nil {
			continue
		}
		ip := net.IPv4(byte(v), byte(v>>8), byte(v>>16), byte(v>>24)).To4()
		if ip == nil || ip.IsUnspecified() {
			continue
		}
		return ip.String()
	}
	return ""
}

func isHairpinReset(err error) bool {
	if err == nil {
		return false
	}
	// x/crypto/ssh 用 %v 包装成 "ssh: handshake failed: ..."，errors.As 解不开。
	return strings.Contains(strings.ToLower(err.Error()), "connection reset")
}

func hostHasIP(client *ssh.Client, host string) bool {
	ip := net.ParseIP(strings.TrimSpace(host))
	if ip == nil || ip.IsLoopback() {
		return false
	}
	session, err := client.NewSession()
	if err != nil {
		return false
	}
	defer session.Close()
	out, err := session.CombinedOutput("hostname -I")
	if err != nil && len(out) == 0 {
		return false
	}
	for _, f := range strings.Fields(string(out)) {
		if p := net.ParseIP(f); p != nil && p.Equal(ip) {
			return true
		}
	}
	return false
}

func isLoopback(host string) bool {
	h := strings.TrimSpace(strings.ToLower(host))
	if h == "localhost" || h == "127.0.0.1" || h == "::1" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func sameIP(a, b string) bool {
	ia, ib := net.ParseIP(strings.TrimSpace(a)), net.ParseIP(strings.TrimSpace(b))
	if ia != nil && ib != nil {
		return ia.Equal(ib)
	}
	return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
}
