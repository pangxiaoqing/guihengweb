// Package notify 实现询盘通知邮件发送（TASK-07）。
//
// 设计约束：
//   - SMTP 密码只从环境变量读取，绝不写入配置结构或数据库（沿用 TASK-05 约定）；
//   - 未配置 SMTP 时返回 Noop，调用方无需判空；
//   - 发送失败只返回 error，由调用方记日志，不影响询盘落库。
package notify

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"net"
	"net/smtp"
	"strings"
	"time"

	"dulizhan/internal/config"
	"dulizhan/internal/store"
)

// Mailer 是 SMTP 邮件发送器。
type Mailer struct {
	cfg      config.SMTPConfig
	password string
	to       string
	timeout  time.Duration
}

// NewMailer 构造发送器。to 为接收询盘通知的邮箱。
// 若 host/port/from/to 任一为空，返回 nil 表示不发送。
func NewMailer(cfg config.SMTPConfig, password, to string) *Mailer {
	if cfg.Host == "" || cfg.Port == "" || cfg.FromEmail == "" || to == "" {
		return nil
	}
	d := 15 * time.Second
	if cfg.Timeout != "" {
		if v, err := time.ParseDuration(cfg.Timeout); err == nil {
			d = v
		}
	}
	return &Mailer{cfg: cfg, password: password, to: to, timeout: d}
}

// Notify 把一条询盘格式化为通知邮件并发送。
func (m *Mailer) Notify(ctx context.Context, in store.Inquiry) error {
	if m == nil {
		return nil
	}
	subject := fmt.Sprintf("[GUIHENG Inquiry #%d] %s - %s", in.ID, in.Company, orDash(in.ProductType))
	body := formatBody(in)
	return m.send(ctx, subject, body)
}

func (m *Mailer) send(ctx context.Context, subject, body string) error {
	addr := net.JoinHostPort(m.cfg.Host, m.cfg.Port)
	from := m.cfg.FromEmail
	fromName := m.cfg.FromName
	if fromName == "" {
		fromName = "GUIHENG Website"
	}

	msg := buildMessage(fromName, from, m.to, subject, body)

	// 隐式 TLS（465）与 STARTTLS（587）两种模式。
	implicit := strings.EqualFold(m.cfg.Security, "implicit_tls")

	dialer := &net.Dialer{Timeout: m.timeout}
	var conn net.Conn
	var err error
	if implicit {
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, &tls.Config{ServerName: m.cfg.Host, MinVersion: tls.VersionTLS12})
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("smtp dial: %w", err)
	}
	defer conn.Close()

	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(m.timeout))
	}

	c, err := smtp.NewClient(conn, m.cfg.Host)
	if err != nil {
		return fmt.Errorf("smtp client: %w", err)
	}
	defer c.Close()

	if !implicit {
		if ok, _ := c.Extension("STARTTLS"); ok {
			if err := c.StartTLS(&tls.Config{ServerName: m.cfg.Host, MinVersion: tls.VersionTLS12}); err != nil {
				return fmt.Errorf("smtp starttls: %w", err)
			}
		}
	}

	if m.cfg.Username != "" {
		auth := smtp.PlainAuth("", m.cfg.Username, m.password, m.cfg.Host)
		if err := c.Auth(auth); err != nil {
			return fmt.Errorf("smtp auth: %w", err)
		}
	}

	if err := c.Mail(from); err != nil {
		return fmt.Errorf("smtp mail from: %w", err)
	}
	if err := c.Rcpt(m.to); err != nil {
		return fmt.Errorf("smtp rcpt: %w", err)
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("smtp data: %w", err)
	}
	if _, err := w.Write([]byte(msg)); err != nil {
		return fmt.Errorf("smtp write: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("smtp close data: %w", err)
	}
	return c.Quit()
}

// buildMessage 组装 MIME 邮件。主题与发件人名使用 RFC 2047 编码以支持中文。
func buildMessage(fromName, from, to, subject, body string) string {
	var b strings.Builder
	b.WriteString("From: " + encodeHeader(fromName) + " <" + from + ">\r\n")
	b.WriteString("To: " + to + "\r\n")
	b.WriteString("Subject: " + encodeHeader(subject) + "\r\n")
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
	b.WriteString("Content-Transfer-Encoding: 8bit\r\n")
	b.WriteString("Date: " + time.Now().Format(time.RFC1123Z) + "\r\n")
	b.WriteString("\r\n")
	// 正文换行统一为 CRLF，符合 SMTP 要求。
	b.WriteString(strings.ReplaceAll(body, "\n", "\r\n"))
	return b.String()
}

// encodeHeader 对非 ASCII 头部做 RFC 2047 Base64 编码。
func encodeHeader(s string) string {
	ascii := true
	for _, r := range s {
		if r > 127 {
			ascii = false
			break
		}
	}
	if ascii {
		return s
	}
	return "=?UTF-8?B?" + base64Encode(s) + "?="
}

// base64Encode 返回 s 的标准 Base64 编码（RFC 2047 要求带 padding）。
func base64Encode(s string) string {
	return base64.StdEncoding.EncodeToString([]byte(s))
}

func formatBody(in store.Inquiry) string {
	var b strings.Builder
	line := func(k, v string) {
		if v != "" {
			b.WriteString(fmt.Sprintf("%-16s %s\n", k+":", v))
		}
	}
	b.WriteString("New inquiry received from the website.\n\n")
	line("ID", fmt.Sprint(in.ID))
	line("Received", in.CreatedAt.Format("2006-01-02 15:04:05 MST"))
	line("Name", in.Name)
	line("Company", in.Company)
	line("Email", in.Email)
	line("Country", in.Country)
	line("Industry", in.Industry)
	line("Product Type", in.ProductType)
	line("Capacity", in.Capacity)
	line("Pressure", in.Pressure)
	line("Fuel", in.Fuel)
	line("Application", in.Application)
	line("Timeline", in.Timeline)
	line("Message", in.Message)
	line("Source Page", in.SourcePage)
	line("Source URL", in.SourceURL)
	line("Language", in.Lang)
	b.WriteString("\n-- \nGUIHENG Website\n")
	return b.String()
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
