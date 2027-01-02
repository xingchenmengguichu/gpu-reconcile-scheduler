package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/internal/panel"
)

type panelComponentFlags []string

func (f *panelComponentFlags) String() string {
	return strings.Join(*f, ",")
}

func (f *panelComponentFlags) Set(value string) error {
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("component must be name=url")
	}
	*f = append(*f, value)
	return nil
}

func loadPanelToken(tokenFile, tokenEnv string) (string, error) {
	if strings.TrimSpace(tokenFile) != "" {
		data, err := os.ReadFile(tokenFile)
		if err != nil {
			return "", fmt.Errorf("read -token-file: %w", err)
		}
		token := strings.TrimSpace(string(data))
		if token == "" {
			return "", fmt.Errorf("-token-file is empty")
		}
		if err := validatePanelTokenValue(token); err != nil {
			return "", fmt.Errorf("-token-file: %w", err)
		}
		return token, nil
	}
	if strings.TrimSpace(tokenEnv) == "" {
		return "", nil
	}
	token := strings.TrimSpace(os.Getenv(tokenEnv))
	if token == "" {
		return "", nil
	}
	if err := validatePanelTokenValue(token); err != nil {
		return "", fmt.Errorf("environment variable %s: %w", tokenEnv, err)
	}
	return token, nil
}

func validatePanelTokenValue(token string) error {
	for _, r := range token {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("contains a control character")
		}
	}
	return nil
}

// runPanel starts the standalone read-only admission panel. It never accepts a
// token flag: the admission read_only bearer token comes from -token-file or
// -token-env and stays on the server.
func runPanel(args []string, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runPanelContext(ctx, args, stderr)
}

func runPanelContext(ctx context.Context, args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("panel", flag.ContinueOnError)
	fs.SetOutput(stderr)
	listen := fs.String("listen", "127.0.0.1:8090", "listen address for the local operations panel (host:port)")
	admissionURL := fs.String("admission-url", "", "admission base URL (http:// or https://); required")
	tokenEnv := fs.String("token-env", "ADMISSION_TOKEN", "environment variable holding the admission read_only bearer token")
	tokenFile := fs.String("token-file", "", "file containing the admission read_only bearer token; takes precedence over -token-env")
	caFile := fs.String("ca", "", "optional PEM CA bundle for an https admission or component URL")
	rbacFile := fs.String("rbac-file", "", "optional local RBAC JSON file with PBKDF2-HMAC-SHA256 password verifiers; enables Basic auth and role visibility")
	operationsLog := fs.String("operations-log", "", "append-only JSONL operation and audit log used by Operations and alert confirmation")
	accessAuditLog := fs.String("access-audit-log", "", "optional append-only JSONL audit log for authenticated panel access and denied authorization attempts")
	confirmationFile := fs.String("confirmation-file", "", "optional alert confirmation store; requires -alert-outbox and -operations-log")
	alertOutbox := fs.String("alert-outbox", "", "optional local alert outbox path; requires -confirmation-file and -operations-log")
	confirmationAuthMode := fs.String("confirmation-auth-mode", "rbac", "alert confirmation authentication boundary: rbac, loopback-dev, or proxy")
	confirmRateLimit := fs.Int("confirm-rate-limit", 10, "maximum POST /alerts/confirm attempts per actor and client address per window")
	confirmRateWindow := fs.Duration("confirm-rate-window", time.Minute, "confirmation rate-limit time window")
	sessionFile := fs.String("session-file", "", "optional session store file; enables cookie login and logout with -rbac-file and -operations-log")
	loginRateLimit := fs.Int("login-rate-limit", 5, "maximum POST /session/login attempts per client address per window")
	loginRateWindow := fs.Duration("login-rate-window", time.Minute, "login rate-limit time window")
	notifySecretFile := fs.String("notify-secret-file", "", "optional AES-256-GCM encrypted Feishu webhook store; requires alert confirmation and a key file named by PANEL_SECRET_KEY_FILE")
	externalBaseURL := fs.String("external-base-url", "", "optional http(s) base URL a phone can reach; used only to build the QR binding URL")
	bindRateLimit := fs.Int("bind-rate-limit", 10, "maximum POST /notify/webhook attempts per actor and client address per window")
	bindRateWindow := fs.Duration("bind-rate-window", time.Minute, "binding rate-limit time window")
	var componentArgs panelComponentFlags
	fs.Var(&componentArgs, "component", "readiness target as name=url; repeatable; polls <url>/readyz")
	timeout := fs.Duration("timeout", 5*time.Second, "upstream request timeout; must be > 0")
	if err := fs.Parse(args); err != nil {
		return flagParseExit(err)
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "panel: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	if *timeout <= 0 {
		fmt.Fprintln(stderr, "panel: -timeout must be > 0")
		return 2
	}
	listenValue := *listen
	if strings.TrimSpace(listenValue) == "" || listenValue != strings.TrimSpace(listenValue) {
		fmt.Fprintln(stderr, "panel: -listen is required and must not have surrounding whitespace")
		return 2
	}
	if _, port, err := net.SplitHostPort(listenValue); err != nil || port == "" {
		fmt.Fprintf(stderr, "panel: invalid -listen %q (want host:port)\n", listenValue)
		return 2
	}
	if strings.TrimSpace(*admissionURL) == "" {
		fmt.Fprintln(stderr, "panel: -admission-url is required")
		return 2
	}
	admissionValue, err := panel.NormalizeBaseURL(*admissionURL)
	if err != nil {
		fmt.Fprintf(stderr, "panel: invalid -admission-url: %v\n", err)
		return 2
	}
	components := make([]panel.Component, 0, len(componentArgs))
	seenComponentNames := make(map[string]struct{}, len(componentArgs))
	hasHTTPS := strings.HasPrefix(admissionValue, "https://")
	for _, raw := range componentArgs {
		name, rawURL, ok := strings.Cut(raw, "=")
		if !ok {
			fmt.Fprintln(stderr, "panel: invalid -component: want name=url")
			return 2
		}
		component, err := panel.ValidateComponent(strings.TrimSpace(name), rawURL)
		if err != nil {
			fmt.Fprintf(stderr, "panel: invalid -component: %v\n", err)
			return 2
		}
		if _, duplicate := seenComponentNames[component.Name]; duplicate {
			fmt.Fprintf(stderr, "panel: duplicate -component name %q\n", component.Name)
			return 2
		}
		seenComponentNames[component.Name] = struct{}{}
		components = append(components, component)
		if strings.HasPrefix(component.URL, "https://") {
			hasHTTPS = true
		}
	}
	*caFile = cleanCLIPath(*caFile)
	*tokenFile = cleanCLIPath(*tokenFile)
	*rbacFile = cleanCLIPath(*rbacFile)
	*operationsLog = cleanCLIPath(*operationsLog)
	*accessAuditLog = cleanCLIPath(*accessAuditLog)
	*confirmationFile = cleanCLIPath(*confirmationFile)
	*alertOutbox = cleanCLIPath(*alertOutbox)
	*sessionFile = cleanCLIPath(*sessionFile)
	*notifySecretFile = cleanCLIPath(*notifySecretFile)
	if *caFile != "" && !hasHTTPS {
		fmt.Fprintln(stderr, "panel: -ca requires an https -admission-url or https component URL")
		return 2
	}
	if *confirmRateLimit <= 0 {
		fmt.Fprintln(stderr, "panel: -confirm-rate-limit must be > 0")
		return 2
	}
	if *confirmRateWindow <= 0 {
		fmt.Fprintln(stderr, "panel: -confirm-rate-window must be > 0")
		return 2
	}
	if *loginRateLimit <= 0 || *loginRateWindow <= 0 {
		fmt.Fprintln(stderr, "panel: -login-rate-limit and -login-rate-window must be > 0")
		return 2
	}
	if *bindRateLimit <= 0 || *bindRateWindow <= 0 {
		fmt.Fprintln(stderr, "panel: -bind-rate-limit and -bind-rate-window must be > 0")
		return 2
	}
	if *externalBaseURL != "" && *notifySecretFile == "" {
		fmt.Fprintln(stderr, "panel: -external-base-url requires -notify-secret-file")
		return 2
	}
	authModeValue := strings.ToLower(strings.TrimSpace(*confirmationAuthMode))
	switch authModeValue {
	case panel.ConfirmationAuthModeRBAC, panel.ConfirmationAuthModeLoopbackDev, panel.ConfirmationAuthModeProxy:
	default:
		fmt.Fprintln(stderr, "panel: -confirmation-auth-mode must be rbac, loopback-dev, or proxy")
		return 2
	}
	if (*confirmationFile != "" || *alertOutbox != "") && (authModeValue == panel.ConfirmationAuthModeLoopbackDev || authModeValue == panel.ConfirmationAuthModeProxy) {
		listenHost, _, _ := net.SplitHostPort(listenValue)
		if !panel.IsLoopbackHost(listenHost) {
			fmt.Fprintf(stderr, "panel: -confirmation-auth-mode=%s requires a loopback -listen address\n", authModeValue)
			return 2
		}
	}
	token, err := loadPanelToken(*tokenFile, *tokenEnv)
	if err != nil {
		fmt.Fprintf(stderr, "panel: %v\n", err)
		return 1
	}
	server, err := panel.New(panel.Config{
		AdmissionURL:           admissionValue,
		Token:                  token,
		CAFile:                 *caFile,
		Components:             components,
		Timeout:                *timeout,
		RBACFile:               *rbacFile,
		OperationsLogPath:      *operationsLog,
		AccessAuditLogPath:     *accessAuditLog,
		ConfirmationFile:       *confirmationFile,
		AlertOutboxPath:        *alertOutbox,
		ConfirmationAuthMode:   authModeValue,
		ConfirmationRateLimit:  *confirmRateLimit,
		ConfirmationRateWindow: *confirmRateWindow,
		SessionStorePath:       *sessionFile,
		LoginRateLimit:         *loginRateLimit,
		LoginRateWindow:        *loginRateWindow,
		NotifySecretFile:       *notifySecretFile,
		NotifySecretKeyFile:    strings.TrimSpace(os.Getenv("PANEL_SECRET_KEY_FILE")),
		ExternalBaseURL:        *externalBaseURL,
		BindRateLimit:          *bindRateLimit,
		BindRateWindow:         *bindRateWindow,
	})
	if err != nil {
		fmt.Fprintf(stderr, "panel: %v\n", err)
		return 1
	}
	httpServer := &http.Server{
		Addr:              listenValue,
		Handler:           server.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		ErrorLog:          log.New(stderr, "panel: ", log.LstdFlags),
	}
	if *timeout > 20*time.Second {
		httpServer.WriteTimeout = *timeout + 10*time.Second
	}
	listener, err := net.Listen("tcp", listenValue)
	if err != nil {
		fmt.Fprintf(stderr, "panel: listen on %s: %v\n", listenValue, err)
		return 1
	}
	fmt.Fprintf(stderr, "panel: listening on %s (admission read-only; alert confirmation %t; sessions %t; webhook binding %t; admission %s; components %d)\n",
		listener.Addr().String(), *confirmationFile != "" && *alertOutbox != "", *sessionFile != "", *notifySecretFile != "", admissionValue, len(components))
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- httpServer.Serve(listener)
	}()
	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(shutdownCtx)
		server.CloseIdleConnections()
		return 0
	case err := <-serveErr:
		server.CloseIdleConnections()
		if errors.Is(err, http.ErrServerClosed) {
			return 0
		}
		fmt.Fprintf(stderr, "panel: server error: %v\n", err)
		return 1
	}
}
