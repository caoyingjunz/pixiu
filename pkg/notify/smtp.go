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

package notify

import (
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"net"
	"net/smtp"
	"strconv"
	"strings"
	"time"

	"github.com/caoyingjunz/pixiu/pkg/db/model"
)

// SendMail 使用指定 SMTP 配置发送一封纯文本邮件。
// encryption 取值：ssl/tls 隐式 TLS；starttls 先明文握手再升级；其他值走明文。
// 这是邮件发送的唯一底层实现，邮件配置管理与告警通知/智能体推送均复用它。
func SendMail(cfg *model.Email, password, to, subject, body string) error {
	if cfg == nil {
		return fmt.Errorf("email config is nil")
	}
	if strings.TrimSpace(to) == "" {
		return fmt.Errorf("email recipient is empty")
	}
	msg := buildTextMessage(cfg, to, subject, body)
	return sendMessage(cfg, password, to, msg)
}

func buildTextMessage(cfg *model.Email, to, subject, body string) []byte {
	from := cfg.FromEmail
	fromName := strings.NewReplacer("\r", "", "\n", "").Replace(cfg.FromName)
	if fromName != "" {
		from = fmt.Sprintf("%s <%s>", fromName, cfg.FromEmail)
	}
	subject = strings.NewReplacer("\r", "", "\n", "").Replace(subject)
	encodedSubject := "=?UTF-8?B?" + base64.StdEncoding.EncodeToString([]byte(subject)) + "?="
	msg := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n%s",
		from, to, encodedSubject, body)
	return []byte(msg)
}

func sendMessage(cfg *model.Email, password, to string, msg []byte) error {
	addr := net.JoinHostPort(cfg.SmtpHost, strconv.Itoa(cfg.SmtpPort))

	switch strings.ToLower(cfg.Encryption) {
	case "ssl", "tls":
		return sendImplicitTLS(cfg, password, to, addr, msg)
	case "starttls", "start_tls":
		return sendStartTLS(cfg, password, to, addr, msg)
	default:
		return sendPlain(cfg, password, to, addr, msg)
	}
}

func sendPlain(cfg *model.Email, password, to, addr string, msg []byte) error {
	conn, err := net.DialTimeout("tcp", addr, 10*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	client, err := smtp.NewClient(conn, cfg.SmtpHost)
	if err != nil {
		return err
	}
	defer client.Close()
	if cfg.Username != "" {
		if err = client.Auth(smtp.PlainAuth("", cfg.Username, password, cfg.SmtpHost)); err != nil {
			return err
		}
	}
	return deliverMail(client, cfg.FromEmail, to, msg)
}

func sendImplicitTLS(cfg *model.Email, password, to, addr string, msg []byte) error {
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	conn, err := tls.DialWithDialer(dialer, "tcp", addr, &tls.Config{ServerName: cfg.SmtpHost, MinVersion: tls.VersionTLS12})
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))

	client, err := smtp.NewClient(conn, cfg.SmtpHost)
	if err != nil {
		return err
	}
	defer client.Close()

	if cfg.Username != "" {
		if err = client.Auth(smtp.PlainAuth("", cfg.Username, password, cfg.SmtpHost)); err != nil {
			return err
		}
	}
	return deliverMail(client, cfg.FromEmail, to, msg)
}

func sendStartTLS(cfg *model.Email, password, to, addr string, msg []byte) error {
	conn, err := net.DialTimeout("tcp", addr, 10*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))

	client, err := smtp.NewClient(conn, cfg.SmtpHost)
	if err != nil {
		return err
	}
	defer client.Close()

	if err = client.StartTLS(&tls.Config{ServerName: cfg.SmtpHost, MinVersion: tls.VersionTLS12}); err != nil {
		return err
	}
	if cfg.Username != "" {
		if err = client.Auth(smtp.PlainAuth("", cfg.Username, password, cfg.SmtpHost)); err != nil {
			return err
		}
	}
	return deliverMail(client, cfg.FromEmail, to, msg)
}

func deliverMail(client *smtp.Client, from, to string, msg []byte) error {
	if err := client.Mail(from); err != nil {
		return err
	}
	if err := client.Rcpt(to); err != nil {
		return err
	}
	w, err := client.Data()
	if err != nil {
		return err
	}
	if _, err = w.Write(msg); err != nil {
		return err
	}
	if err = w.Close(); err != nil {
		return err
	}
	return client.Quit()
}
