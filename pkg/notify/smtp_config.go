package notify

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"os"
	"strings"
	"time"
)

// SMTPOptions loads SMTP settings from non-secret flags plus environment
// variables or a secret file. An empty Addr disables external delivery and
// returns a nil sender (the outbox remains in dry-run mode). Credential values
// are never included in errors or logs.
type SMTPOptions struct {
	Addr         string
	Host         string
	From         string
	RequireTLS   bool
	CAFile       string
	UsernameEnv  string
	PasswordEnv  string
	PasswordFile string
	Timeout      time.Duration
	Getenv       func(string) string
}

// BuildSMTPSender validates SMTP options and returns nil, nil when Addr is
// empty. Callers must explicitly configure an address to enable delivery;
// credentials are read only from the named environment variables or file.
func BuildSMTPSender(opts SMTPOptions) (*SMTPSender, error) {
	if strings.TrimSpace(opts.Addr) == "" {
		return nil, nil
	}
	if strings.TrimSpace(opts.From) == "" {
		return nil, fmt.Errorf("notify: SMTP from address is required when SMTP is enabled")
	}
	getenv := opts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	var username, password string
	if opts.UsernameEnv != "" {
		username = getenv(opts.UsernameEnv)
	}
	if opts.PasswordFile != "" {
		data, err := os.ReadFile(opts.PasswordFile)
		if err != nil {
			return nil, fmt.Errorf("notify: read SMTP password file: %w", err)
		}
		password = strings.TrimRight(string(data), "\r\n")
	} else if opts.PasswordEnv != "" {
		password = getenv(opts.PasswordEnv)
	}
	if username != "" && password == "" {
		return nil, fmt.Errorf("notify: SMTP password is required when a username is configured")
	}
	if password != "" && username == "" {
		return nil, fmt.Errorf("notify: SMTP username is required when a password is configured")
	}
	cfg := SMTPConfig{
		Addr: opts.Addr, Host: opts.Host, From: opts.From,
		Username: username, Password: password,
		RequireTLS: opts.RequireTLS, Timeout: opts.Timeout,
	}
	if opts.CAFile != "" {
		pemData, err := os.ReadFile(opts.CAFile)
		if err != nil {
			return nil, fmt.Errorf("notify: read SMTP CA file: %w", err)
		}
		roots, err := x509.SystemCertPool()
		if err != nil || roots == nil {
			roots = x509.NewCertPool()
		}
		if !roots.AppendCertsFromPEM(pemData) {
			return nil, fmt.Errorf("notify: SMTP CA file contains no certificates")
		}
		cfg.TLS = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	}
	return NewSMTPSender(cfg)
}
