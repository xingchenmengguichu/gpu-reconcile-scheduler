// Package panel implements the local operations panel: a small HTTP server
// that serves embedded static pages and admission read-only JSON endpoints
// backed by the admission API and component readiness probes. The write
// routes are the authenticated, CSRF-protected alert confirmation endpoint
// and the session and webhook binding routes from ADR 0044.
package panel

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/notify"
)

const (
	defaultRequestTimeout = 5 * time.Second
	maxComponentNameBytes = 64
)

// Component is one configured readiness target polled at <URL>/readyz.
type Component struct {
	Name string
	URL  string
}

// Config configures a local panel server. Admission data views are read-only;
// the write-capable routes are the authenticated, CSRF-protected alert
// confirmation endpoint, enabled only when ConfirmationFile, AlertOutboxPath,
// and OperationsLogPath are all configured, and the session and webhook
// binding routes from ADR 0044. The admission bearer token is held by the
// server process and is sent only to the configured admission base URL; it is
// never returned to a browser or written to a log.
type Config struct {
	AdmissionURL       string
	Token              string
	CAFile             string
	Components         []Component
	Timeout            time.Duration
	RBACFile           string
	OperationsLogPath  string
	AccessAuditLogPath string
	ConfirmationFile   string
	AlertOutboxPath    string
	// ConfirmationAuthMode selects the confirmation authentication boundary:
	// "rbac" (default, requires RBACFile), "loopback-dev" (explicit local
	// development mode with legacy operator identity), or "proxy" (loopback
	// trusted proxy headers X-Panel-User and X-Panel-Role).
	ConfirmationAuthMode string
	// ConfirmationRateLimit and ConfirmationRateWindow bound POST
	// /alerts/confirm attempts per actor and client address. Zero values use
	// the conservative defaults of 10 requests per minute.
	ConfirmationRateLimit  int
	ConfirmationRateWindow time.Duration
	// AlertSender is an optional local outbox sender. Nil records dry-run
	// delivery without network access. CLI wiring always leaves it nil; tests
	// inject fake senders to verify idempotent delivery without external calls.
	AlertSender notify.Sender
	// SessionStorePath enables cookie sessions (ADR 0044) when set together
	// with RBACFile and OperationsLogPath. Sessions are kept in a 0600 file
	// with an eight-hour expiry.
	SessionStorePath string
	// LoginRateLimit and LoginRateWindow bound POST /session/login attempts
	// per client address. Zero values use 5 requests per minute.
	LoginRateLimit  int
	LoginRateWindow time.Duration
	// NotifySecretFile stores the Feishu webhook as AES-256-GCM ciphertext
	// once an admin binds it. It requires alert confirmation.
	NotifySecretFile string
	// NotifySecretKeyFile names the restricted 0600 file holding the 32-byte
	// AES key. Without it binding answers 503 and nothing is stored.
	NotifySecretKeyFile string
	// ExternalBaseURL is the http(s) base a phone can reach; it is used only
	// to build the QR binding URL.
	ExternalBaseURL string
	// BindRateLimit and BindRateWindow bound POST /notify/webhook attempts
	// per actor and client address. Zero values use 10 per minute.
	BindRateLimit  int
	BindRateWindow time.Duration
	// NotifySenderFactory builds the delivery sender for a bound webhook. Nil
	// uses the real Feishu sender; tests inject fakes.
	NotifySenderFactory NotifySenderFactory
	// Now overrides the panel clock in tests. Nil uses time.Now.
	Now func() time.Time
}

// NormalizeBaseURL validates an http or https base URL and removes a trailing
// slash. It rejects user info, queries, fragments, and non-http schemes.
func NormalizeBaseURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("URL is required")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid URL: %w", err)
	}
	if parsed.Opaque != "" {
		return "", fmt.Errorf("URL must be absolute")
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("URL must use http or https")
	}
	if parsed.Host == "" || parsed.Hostname() == "" {
		return "", fmt.Errorf("URL has no host")
	}
	if parsed.User != nil {
		return "", fmt.Errorf("URL must not include user info")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("URL must not include a query or a fragment")
	}
	parsed.Scheme = scheme
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	return parsed.String(), nil
}

// ValidateComponent validates one -component name=url pair.
func ValidateComponent(name, rawURL string) (Component, error) {
	if err := validateComponentName(name); err != nil {
		return Component{}, err
	}
	normalized, err := NormalizeBaseURL(rawURL)
	if err != nil {
		return Component{}, fmt.Errorf("component %q: %w", name, err)
	}
	return Component{Name: name, URL: normalized}, nil
}

func validateComponentName(name string) error {
	if name == "" {
		return fmt.Errorf("component name is required")
	}
	if len(name) > maxComponentNameBytes {
		return fmt.Errorf("component name %q is longer than %d bytes", name, maxComponentNameBytes)
	}
	for index, r := range name {
		isLetter := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		isDigit := r >= '0' && r <= '9'
		if isLetter || isDigit || r == '.' || r == '_' || r == '-' {
			if index == 0 && !isLetter && !isDigit {
				return fmt.Errorf("component name %q must start with a letter or digit", name)
			}
			continue
		}
		return fmt.Errorf("component name %q may only contain letters, digits, '.', '_', and '-'", name)
	}
	return nil
}

func validateToken(token string) error {
	for _, r := range token {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("admission token contains a control character")
		}
	}
	return nil
}

func readCAFile(path string) (*x509.CertPool, error) {
	pemData, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read CA file: %w", err)
	}
	roots, err := x509.SystemCertPool()
	if err != nil || roots == nil {
		roots = x509.NewCertPool()
	}
	if !roots.AppendCertsFromPEM(pemData) {
		return nil, fmt.Errorf("CA file contains no certificates")
	}
	return roots, nil
}

func newHTTPClient(roots *x509.CertPool, timeout time.Duration) (*http.Client, *http.Transport) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	// Send upstream requests directly so a proxy environment variable cannot
	// observe the admission bearer token.
	transport.Proxy = nil
	if roots != nil {
		transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	}
	client := &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return client, transport
}

func joinEndpoint(base *url.URL, endpoint string) *url.URL {
	target := *base
	target.Path = strings.TrimRight(base.Path, "/") + endpoint
	target.RawPath = ""
	target.RawQuery = ""
	target.Fragment = ""
	return &target
}
