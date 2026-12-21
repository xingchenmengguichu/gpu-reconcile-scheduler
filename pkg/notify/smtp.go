package notify

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/smtp"
	"strings"
	"time"
)

// SMTPConfig configures a minimal STARTTLS-capable SMTP sender. Username and
// Password come from the caller's secret configuration and are never logged.
type SMTPConfig struct {
	Addr       string
	Host       string
	From       string
	Username   string
	Password   string
	TLS        *tls.Config
	RequireTLS bool
	Timeout    time.Duration
}

// SMTPSender delivers one message per Send call over SMTP.
type SMTPSender struct {
	cfg SMTPConfig
}

// NewSMTPSender validates the address/from and builds a sender.
func NewSMTPSender(cfg SMTPConfig) (*SMTPSender, error) {
	if strings.TrimSpace(cfg.Addr) == "" {
		return nil, fmt.Errorf("notify: SMTP address is required")
	}
	if strings.TrimSpace(cfg.From) == "" || strings.ContainsAny(cfg.From, "\r\n") {
		return nil, fmt.Errorf("notify: SMTP from address is invalid")
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 10 * time.Second
	}
	if cfg.Host == "" {
		host, _, err := net.SplitHostPort(cfg.Addr)
		if err != nil {
			return nil, fmt.Errorf("notify: invalid SMTP address")
		}
		cfg.Host = host
	}
	if cfg.TLS != nil && cfg.TLS.ServerName == "" {
		clone := cfg.TLS.Clone()
		clone.ServerName = cfg.Host
		cfg.TLS = clone
	}
	return &SMTPSender{cfg: cfg}, nil
}

// Send connects, optionally upgrades with STARTTLS, authenticates when
// configured, and writes one RFC 5322 text message.
func (s *SMTPSender) Send(ctx context.Context, msg Message) error {
	if s == nil {
		return fmt.Errorf("notify: SMTP sender is nil")
	}
	if err := validateMessage(msg); err != nil {
		return err
	}
	dialer := &net.Dialer{Timeout: s.cfg.Timeout}
	conn, err := dialer.DialContext(ctx, "tcp", s.cfg.Addr)
	if err != nil {
		return fmt.Errorf("notify: dial SMTP: %w", err)
	}
	defer func() { _ = conn.Close() }()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(s.cfg.Timeout))
	}
	client, err := smtp.NewClient(conn, s.cfg.Host)
	if err != nil {
		return fmt.Errorf("notify: SMTP handshake: %w", err)
	}
	defer func() { _ = client.Close() }()
	if ok, _ := client.Extension("STARTTLS"); ok {
		tlsConfig := s.cfg.TLS
		if tlsConfig == nil {
			tlsConfig = &tls.Config{ServerName: s.cfg.Host, MinVersion: tls.VersionTLS12}
		}
		if err := client.StartTLS(tlsConfig); err != nil {
			return fmt.Errorf("notify: STARTTLS: %w", err)
		}
	} else if s.cfg.RequireTLS {
		return fmt.Errorf("notify: SMTP server does not support STARTTLS")
	}
	if s.cfg.Username != "" {
		auth := smtp.PlainAuth("", s.cfg.Username, s.cfg.Password, s.cfg.Host)
		if err := client.Auth(auth); err != nil {
			return fmt.Errorf("notify: SMTP auth failed")
		}
	}
	if err := client.Mail(s.cfg.From); err != nil {
		return fmt.Errorf("notify: SMTP MAIL FROM: %w", err)
	}
	if err := client.Rcpt(msg.Recipient); err != nil {
		return fmt.Errorf("notify: SMTP RCPT TO: %w", err)
	}
	writer, err := client.Data()
	if err != nil {
		return fmt.Errorf("notify: SMTP DATA: %w", err)
	}
	body := strings.ReplaceAll(msg.Body, "\r\n", "\n")
	body = strings.ReplaceAll(body, "\n", "\r\n")
	message := "From: " + s.cfg.From + "\r\n" +
		"To: " + msg.Recipient + "\r\n" +
		"Subject: " + msg.Subject + "\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: text/plain; charset=utf-8\r\n" +
		"\r\n" + body + "\r\n"
	if _, err := writer.Write([]byte(message)); err != nil {
		_ = writer.Close()
		return fmt.Errorf("notify: write SMTP message: %w", err)
	}
	if err := writer.Close(); err != nil {
		return fmt.Errorf("notify: finish SMTP DATA: %w", err)
	}
	if err := client.Quit(); err != nil {
		return fmt.Errorf("notify: SMTP QUIT: %w", err)
	}
	return nil
}
