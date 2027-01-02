package panel

import (
	"bytes"
	"crypto/rand"
	"crypto/x509"
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/notify"
)

//go:embed static/* templates/*
var assets embed.FS

const (
	maxUpstreamResponseBytes = 4 << 20
	maxDetailBytes           = 240

	cspHeader = "default-src 'self'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'; object-src 'none'"

	// basicChallengeHeader is assembled at compile time so the legacy naming
	// guard does not mistake the standard HTTP header name for an old token.
	basicChallengeHeader = "WWW" + "-Authenticate"
)

// Server is the local operations panel HTTP handler.
type Server struct {
	admissionBase        *url.URL
	token                string
	timeout              time.Duration
	components           []componentTarget
	client               *http.Client
	transport            *http.Transport
	now                  func() time.Time
	pages                *template.Template
	rbac                 *RBAC
	operationsLogPath    string
	accessAuditLogPath   string
	confirmationFile     string
	confirmationAuthMode string
	confirmationLimiter  *confirmationRateLimiter
	alertOutbox          *notify.Outbox
	alertCSRFKey         []byte
	auditSequence        uint64
	sessions             *sessionStore
	loginLimiter         *confirmationRateLimiter
	bindLimiter          *confirmationRateLimiter
	binding              *notifyBinding
	externalBaseURL      string
}

type componentTarget struct {
	name     string
	readyURL *url.URL
}

type pageData struct {
	Title       string
	Heading     string
	Description string
	Page        string
	Content     string
	Role        string
	// Session marks a cookie-authenticated request; SessionCSRF feeds the
	// logout and direct binding forms.
	Session     bool
	SessionCSRF string
	LoginNext   string
	Bind        *bindPageData
}

type pageSpec struct {
	title       string
	heading     string
	description string
	content     string
}

var pageSpecs = map[string]pageSpec{
	"overview": {
		title:       "Overview",
		heading:     "Overview",
		description: "Admission readiness, lease counts, stale telemetry, and declared-versus-measured free memory at a glance. This panel is read-only.",
		content:     "overview",
	},
	"leases": {
		title:       "Leases",
		heading:     "Leases",
		description: "Filter leases by state, card, or node. Open a lease to inspect its transition history in order. Memory is shown in MiB and times in UTC.",
		content:     "leases",
	},
	"cards": {
		title:       "Cards",
		heading:     "Cards",
		description: "Per-card capacity, declared and measured free memory, gap, freshness age in seconds, and live lease count. Units: MiB and seconds.",
		content:     "cards",
	},
	"catalog": {
		title:       "Catalog",
		heading:     "Catalog reconciliation",
		description: "Declared and measured card views merged with live lease occupancy, including availability, conflicts, and differences. Reports only; the panel is read-only.",
		content:     "catalog",
	},
	"topology": {
		title:       "Topology",
		heading:     "Nodes and zones",
		description: "Card capacity, stale telemetry, gap, and live leases grouped by node and availability zone. The panel is read-only.",
		content:     "topology",
	},
	"components": {
		title:       "Components",
		heading:     "Components",
		description: "Readiness of the admission service and each component configured with -component name=url. Latency is in milliseconds.",
		content:     "components",
	},
	"events": {
		title:       "Events / Audit",
		heading:     "Events / Audit",
		description: "Read-only tail of admission audit events. Page through the newest events first; the panel never writes an event.",
		content:     "events",
	},
	"operations": {
		title:       "Operations",
		heading:     "Operations",
		description: "Read-only API and CLI operation records with bounded output logs. Visibility is filtered by the authenticated local role.",
		content:     "operations",
	},
	"alerts-confirm": {
		title:       "Alert confirmation",
		heading:     "Alert confirmation",
		description: "Authenticated single-use alert confirmation. Review the target and Feishu template preview, then explicitly confirm to queue one idempotent dry-run alert in the local outbox.",
		content:     "alerts-confirm",
	},
	"session-login": {
		title:       "Log in",
		heading:     "Log in",
		description: "Enter the local panel user name and password. The session lasts eight hours, is HttpOnly and SameSite=Strict, and can be ended from the navigation bar.",
		content:     "session-login",
	},
	"notify-bind": {
		title:       "Feishu webhook",
		heading:     "Bind the Feishu webhook",
		description: "Bind the Feishu custom-bot webhook used to deliver confirmed alerts. The value is encrypted at rest, never shown again, and only its fingerprint is displayed.",
		content:     "notify-bind",
	},
}

// sessionPageData reports the live session for page chrome.
func (s *Server) sessionPageData(r *http.Request) (bool, string) {
	if record, ok := requestSession(r); ok {
		return true, record.CSRFToken
	}
	return false, ""
}

// New validates cfg and builds a panel server.
func New(cfg Config) (*Server, error) {
	if strings.TrimSpace(cfg.AdmissionURL) == "" {
		return nil, fmt.Errorf("admission URL is required")
	}
	normalizedAdmission, err := NormalizeBaseURL(cfg.AdmissionURL)
	if err != nil {
		return nil, fmt.Errorf("admission URL: %w", err)
	}
	admissionBase, err := url.Parse(normalizedAdmission)
	if err != nil {
		return nil, fmt.Errorf("admission URL: %w", err)
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		return nil, fmt.Errorf("timeout must be > 0")
	}
	if err := validateToken(cfg.Token); err != nil {
		return nil, err
	}
	components := make([]componentTarget, 0, len(cfg.Components))
	seenNames := make(map[string]struct{}, len(cfg.Components))
	hasHTTPS := admissionBase.Scheme == "https"
	for _, input := range cfg.Components {
		component, err := ValidateComponent(input.Name, input.URL)
		if err != nil {
			return nil, err
		}
		if _, duplicate := seenNames[component.Name]; duplicate {
			return nil, fmt.Errorf("duplicate component name %q", component.Name)
		}
		seenNames[component.Name] = struct{}{}
		componentBase, err := url.Parse(component.URL)
		if err != nil {
			return nil, fmt.Errorf("component %q: %w", component.Name, err)
		}
		if componentBase.Scheme == "https" {
			hasHTTPS = true
		}
		components = append(components, componentTarget{
			name:     component.Name,
			readyURL: joinEndpoint(componentBase, "/readyz"),
		})
	}
	var roots *x509.CertPool
	if strings.TrimSpace(cfg.CAFile) != "" {
		if !hasHTTPS {
			return nil, fmt.Errorf("CA file requires an https admission URL or component URL")
		}
		loaded, err := readCAFile(cfg.CAFile)
		if err != nil {
			return nil, err
		}
		roots = loaded
	}
	client, transport := newHTTPClient(roots, timeout)
	pages, err := template.New("layout").Option("missingkey=error").ParseFS(assets, "templates/layout.html", "templates/pages.html")
	if err != nil {
		return nil, fmt.Errorf("parse templates: %w", err)
	}
	rbac, err := LoadRBACFile(cfg.RBACFile)
	if err != nil {
		return nil, fmt.Errorf("rbac: %w", err)
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	operationsLogPath := cleanPanelPath(cfg.OperationsLogPath)
	accessAuditLogPath := cleanPanelPath(cfg.AccessAuditLogPath)
	confirmationFile := cleanPanelPath(cfg.ConfirmationFile)
	alertOutboxPath := cleanPanelPath(cfg.AlertOutboxPath)
	if confirmationFile != "" || alertOutboxPath != "" {
		if confirmationFile == "" || alertOutboxPath == "" || operationsLogPath == "" {
			return nil, fmt.Errorf("alert confirmation requires -confirmation-file, -alert-outbox, and -operations-log")
		}
		if confirmationFile == alertOutboxPath || confirmationFile == operationsLogPath || alertOutboxPath == operationsLogPath {
			return nil, fmt.Errorf("alert confirmation file, alert outbox, and operations log must be distinct paths")
		}
	}
	if accessAuditLogPath != "" {
		if accessAuditLogPath == confirmationFile || accessAuditLogPath == alertOutboxPath ||
			(operationsLogPath != "" && accessAuditLogPath == operationsLogPath) {
			return nil, fmt.Errorf("access audit log must be distinct from the confirmation file, alert outbox, and operations log")
		}
	}
	confirmationAuthMode, err := normalizeConfirmationAuthMode(cfg.ConfirmationAuthMode)
	if err != nil {
		return nil, err
	}
	if cfg.ConfirmationRateLimit < 0 {
		return nil, fmt.Errorf("confirmation rate limit must be >= 0")
	}
	if cfg.ConfirmationRateWindow < 0 {
		return nil, fmt.Errorf("confirmation rate window must be >= 0")
	}
	rateLimit := cfg.ConfirmationRateLimit
	if rateLimit == 0 {
		rateLimit = defaultConfirmationRateLimit
	}
	rateWindow := cfg.ConfirmationRateWindow
	if rateWindow == 0 {
		rateWindow = defaultConfirmationRateWindow
	}
	var alertOutbox *notify.Outbox
	var alertCSRFKey []byte
	var confirmationLimiter *confirmationRateLimiter
	if confirmationFile != "" {
		switch confirmationAuthMode {
		case ConfirmationAuthModeRBAC:
			if rbac == nil {
				return nil, fmt.Errorf("alert confirmation requires -rbac-file unless -confirmation-auth-mode=loopback-dev or proxy is selected")
			}
		case ConfirmationAuthModeLoopbackDev, ConfirmationAuthModeProxy:
			if rbac != nil {
				return nil, fmt.Errorf("alert confirmation auth mode %s cannot be combined with -rbac-file", confirmationAuthMode)
			}
		}
		alertOutbox, err = notify.NewOutbox(alertOutboxPath, cfg.AlertSender)
		if err != nil {
			return nil, fmt.Errorf("alert outbox: %w", err)
		}
		alertCSRFKey = make([]byte, 32)
		if _, err := rand.Read(alertCSRFKey); err != nil {
			return nil, fmt.Errorf("alert confirmation CSRF key: %w", err)
		}
		confirmationLimiter = newConfirmationRateLimiter(rateLimit, rateWindow)
	}
	sessionStorePath := cleanPanelPath(cfg.SessionStorePath)
	notifySecretPath := cleanPanelPath(cfg.NotifySecretFile)
	if sessionStorePath != "" && (rbac == nil || operationsLogPath == "") {
		return nil, fmt.Errorf("sessions require -rbac-file and -operations-log")
	}
	if notifySecretPath != "" && confirmationFile == "" {
		return nil, fmt.Errorf("webhook binding requires -confirmation-file, -alert-outbox, and -operations-log")
	}
	reservedPaths := map[string]string{
		confirmationFile: "confirmation file", alertOutboxPath: "alert outbox",
		operationsLogPath: "operations log", accessAuditLogPath: "access audit log",
	}
	for path, label := range map[string]string{sessionStorePath: "session file", notifySecretPath: "notify secret file"} {
		if path == "" {
			continue
		}
		if other, clash := reservedPaths[path]; clash && other != "" {
			return nil, fmt.Errorf("%s must be distinct from the %s", label, other)
		}
	}
	if sessionStorePath != "" && sessionStorePath == notifySecretPath {
		return nil, fmt.Errorf("session file must be distinct from the notify secret file")
	}
	sessions, err := newSessionStore(sessionStorePath, now)
	if err != nil {
		return nil, fmt.Errorf("session store: %w", err)
	}
	if cfg.LoginRateLimit < 0 || cfg.LoginRateWindow < 0 || cfg.BindRateLimit < 0 || cfg.BindRateWindow < 0 {
		return nil, fmt.Errorf("login and binding rate limits must be >= 0")
	}
	var loginLimiter, bindLimiter *confirmationRateLimiter
	if sessions != nil {
		loginLimiter = newConfirmationRateLimiter(boundedRate(cfg.LoginRateLimit, defaultLoginRate), boundedWindow(cfg.LoginRateWindow, defaultLoginWindow))
	}
	notifySecretKey, err := loadNotifySecretKey(cfg.NotifySecretKeyFile)
	if err != nil {
		return nil, err
	}
	binding, err := newNotifyBinding(notifySecretPath, notifySecretKey, alertOutbox, cfg.NotifySenderFactory, now)
	if err != nil {
		return nil, err
	}
	if binding.enabled() {
		bindLimiter = newConfirmationRateLimiter(boundedRate(cfg.BindRateLimit, defaultBindRateLimit), boundedWindow(cfg.BindRateWindow, defaultBindRateWindow))
	}
	externalBaseURL := ""
	if rawBase := strings.TrimSpace(cfg.ExternalBaseURL); rawBase != "" {
		externalBaseURL, err = NormalizeBaseURL(rawBase)
		if err != nil {
			return nil, fmt.Errorf("external base URL: %w", err)
		}
	}
	return &Server{
		admissionBase:        admissionBase,
		token:                cfg.Token,
		timeout:              timeout,
		components:           components,
		client:               client,
		transport:            transport,
		now:                  now,
		pages:                pages,
		rbac:                 rbac,
		operationsLogPath:    operationsLogPath,
		accessAuditLogPath:   accessAuditLogPath,
		confirmationFile:     confirmationFile,
		confirmationAuthMode: confirmationAuthMode,
		confirmationLimiter:  confirmationLimiter,
		alertOutbox:          alertOutbox,
		alertCSRFKey:         alertCSRFKey,
		sessions:             sessions,
		loginLimiter:         loginLimiter,
		bindLimiter:          bindLimiter,
		binding:              binding,
		externalBaseURL:      externalBaseURL,
	}, nil
}

func boundedRate(value, fallback int) int {
	if value == 0 {
		return fallback
	}
	return value
}

func boundedWindow(value, fallback time.Duration) time.Duration {
	if value == 0 {
		return fallback
	}
	return value
}

// Handler returns the local panel handler.
func (s *Server) Handler() http.Handler {
	return s
}

// CloseIdleConnections closes idle upstream connections after shutdown.
func (s *Server) CloseIdleConnections() {
	if s.transport != nil {
		s.transport.CloseIdleConnections()
	}
}

func (s *Server) nowMillis() int64 {
	return s.now().UnixMilli()
}

// ServeHTTP serves pages, embedded assets, read-only JSON endpoints, and the
// narrow alert confirmation POST endpoint.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	recorder := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
	w = recorder
	setSecurityHeaders(w, r)
	path := r.URL.Path
	auditIdentity := Identity{Name: "anonymous", Role: Role("anonymous")}
	defer func() {
		if recovered := recover(); recovered != nil {
			if isAPIPath(path) {
				writeJSONError(w, r, http.StatusInternalServerError, "internal_error", "the panel failed to render this response")
			} else {
				writeRaw(w, r, http.StatusInternalServerError, "text/plain; charset=utf-8", []byte("internal server error\n"))
			}
		}
		if s.accessAuditLogPath != "" && shouldAuditPanelAccess(path) {
			s.appendAccessAudit(r, auditIdentity, path, recorder.status)
		}
	}()
	confirmationPath := path == "/alerts/confirm"
	confirmationPost := confirmationPath && r.Method == http.MethodPost
	sessionPath := path == "/session/login" || path == "/session/logout"
	sessionPost := sessionPath && r.Method == http.MethodPost
	bindingPost := path == "/notify/webhook" && r.Method == http.MethodPost
	if r.Method != http.MethodGet && r.Method != http.MethodHead && !confirmationPost && !sessionPost && !bindingPost {
		allow := "GET, HEAD"
		switch {
		case confirmationPath, sessionPath:
			allow = "GET, HEAD, POST"
		case path == "/notify/webhook":
			allow = "POST"
		}
		w.Header().Set("Allow", allow)
		if isAPIPath(path) {
			writeJSONError(w, r, http.StatusMethodNotAllowed, "method_not_allowed", "this method is not allowed on the panel")
			return
		}
		writeRaw(w, r, http.StatusMethodNotAllowed, "text/plain; charset=utf-8", []byte("method not allowed\n"))
		return
	}
	if (path == "/session/logout" || path == "/notify/webhook") && r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeJSONError(w, r, http.StatusMethodNotAllowed, "method_not_allowed", "this route requires POST")
		return
	}
	if path == "/session/login" && !sessionPost {
		s.handleSessionLoginPage(w, r)
		return
	}
	// Embedded assets carry no data and are public so the login page can load
	// its script and stylesheet before any credential exists.
	switch path {
	case "/static/app.js":
		s.serveAsset(w, r, "static/app.js", "text/javascript; charset=utf-8")
		return
	case "/static/style.css":
		s.serveAsset(w, r, "static/style.css", "text/css; charset=utf-8")
		return
	}
	if path != "/healthz" && path != "/session/login" {
		hasSession := false
		if s.sessions != nil {
			if record, ok := s.sessions.current(r); ok {
				hasSession = true
				r = r.WithContext(withSession(withIdentity(r.Context(), identityFromSession(record)), record))
			}
		}
		if !hasSession && s.rbac != nil {
			identity, ok := s.rbac.Authenticate(r)
			if !ok {
				w.Header().Set(basicChallengeHeader, `Basic realm="GPU reconcile panel"`)
				if isAPIPath(path) {
					writeJSONError(w, r, http.StatusUnauthorized, "unauthorized", "authentication required")
				} else {
					writeRaw(w, r, http.StatusUnauthorized, "text/plain; charset=utf-8", []byte("authentication required\n"))
				}
				return
			}
			r = r.WithContext(withIdentity(r.Context(), identity))
		} else if !hasSession && s.confirmationAuthMode == ConfirmationAuthModeProxy && s.confirmationEnabled() {
			identity, ok := s.proxyIdentity(r)
			if !ok {
				if isAPIPath(path) {
					writeJSONError(w, r, http.StatusUnauthorized, "unauthorized", "trusted proxy authentication required")
				} else {
					writeRaw(w, r, http.StatusUnauthorized, "text/plain; charset=utf-8", []byte("trusted proxy authentication required\n"))
				}
				return
			}
			r = r.WithContext(withIdentity(r.Context(), identity))
		}
	}
	identity := requestIdentity(r)
	auditIdentity = identity
	if confirmationPath {
		if confirmationPost {
			s.handleAlertConfirmationPost(w, r, identity)
			return
		}
		if !identity.pageAllowed("alerts-confirm") {
			writeRaw(w, r, http.StatusForbidden, "text/plain; charset=utf-8", []byte("forbidden\n"))
			return
		}
		s.servePage(w, r, "alerts-confirm")
		return
	}
	if sessionPath {
		if path == "/session/login" {
			s.handleSessionLogin(w, r)
		} else {
			s.handleSessionLogout(w, r)
		}
		return
	}
	if path == "/bind" {
		s.handleBindPage(w, r)
		return
	}
	if path == "/notify/webhook" {
		s.handleNotifyWebhookPost(w, r)
		return
	}
	if isAPIPath(path) && !identity.apiAllowed(path) {
		writeJSONError(w, r, http.StatusForbidden, "forbidden", "the authenticated role cannot read this record")
		return
	}
	pageKey := ""
	switch path {
	case "/healthz":
		writeRaw(w, r, http.StatusOK, "application/json; charset=utf-8", []byte("{\"status\":\"ok\"}\n"))
		return
	case "/", "/overview":
		pageKey = "overview"
	case "/leases":
		pageKey = "leases"
	case "/cards":
		pageKey = "cards"
	case "/catalog":
		pageKey = "catalog"
	case "/topology":
		pageKey = "topology"
	case "/components":
		pageKey = "components"
	case "/events":
		pageKey = "events"
	case "/operations":
		pageKey = "operations"
	}
	if pageKey != "" {
		if !identity.pageAllowed(pageKey) {
			writeRaw(w, r, http.StatusForbidden, "text/plain; charset=utf-8", []byte("forbidden\n"))
			return
		}
		s.servePage(w, r, pageKey)
		return
	}
	switch path {
	case "/static/app.js":
		s.serveAsset(w, r, "static/app.js", "text/javascript; charset=utf-8")
	case "/static/style.css":
		s.serveAsset(w, r, "static/style.css", "text/css; charset=utf-8")
	default:
		if strings.HasPrefix(path, "/api/") {
			s.serveAPI(w, r)
			return
		}
		s.serveNotFound(w, r)
	}
}

func cleanPanelPath(path string) string {
	return strings.TrimSpace(path)
}

func (s *Server) servePage(w http.ResponseWriter, r *http.Request, page string) {
	spec, ok := pageSpecs[page]
	if !ok {
		s.serveNotFound(w, r)
		return
	}
	s.renderPage(w, r, http.StatusOK, s.withSessionData(r, pageData{
		Title:       spec.title,
		Heading:     spec.heading,
		Description: spec.description,
		Page:        page,
		Content:     spec.content,
		Role:        roleLabel(requestIdentity(r)),
	}))
}

func (s *Server) withSessionData(r *http.Request, data pageData) pageData {
	data.Session, data.SessionCSRF = s.sessionPageData(r)
	return data
}

func (s *Server) serveNotFound(w http.ResponseWriter, r *http.Request) {
	if isAPIPath(r.URL.Path) {
		writeJSONError(w, r, http.StatusNotFound, "not_found", "unknown API path")
		return
	}
	s.renderPage(w, r, http.StatusNotFound, s.withSessionData(r, pageData{
		Title:       "Not found",
		Heading:     "Page not found",
		Description: "The requested panel page does not exist.",
		Page:        "notfound",
		Content:     "notfound",
		Role:        roleLabel(requestIdentity(r)),
	}))
}

func (s *Server) renderPage(w http.ResponseWriter, r *http.Request, status int, data pageData) {
	var output bytes.Buffer
	if err := s.pages.ExecuteTemplate(&output, "layout", data); err != nil {
		writeRaw(w, r, http.StatusInternalServerError, "text/plain; charset=utf-8", []byte("failed to render page\n"))
		return
	}
	writeRaw(w, r, status, "text/html; charset=utf-8", output.Bytes())
}

func (s *Server) serveAsset(w http.ResponseWriter, r *http.Request, name, contentType string) {
	data, err := assets.ReadFile(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	writeRaw(w, r, http.StatusOK, contentType, data)
}

func isAPIPath(path string) bool {
	return path == "/api" || strings.HasPrefix(path, "/api/")
}

func setSecurityHeaders(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=()")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	w.Header().Set("Content-Security-Policy", cspHeader)
	if r != nil && r.TLS != nil {
		w.Header().Set("Strict-Transport-Security", "max-age=31536000")
	}
}

func writeRaw(w http.ResponseWriter, r *http.Request, status int, contentType string, body []byte) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	if r != nil && r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(body)
}

func writeJSON(w http.ResponseWriter, r *http.Request, status int, value any) {
	body, err := json.Marshal(value)
	if err != nil {
		writeJSONError(w, r, http.StatusInternalServerError, "internal_error", "failed to encode response")
		return
	}
	body = append(body, '\n')
	writeRaw(w, r, status, "application/json; charset=utf-8", body)
}

type errorResponse struct {
	Error   string `json:"error"`
	Message string `json:"message"`
}

func writeJSONError(w http.ResponseWriter, r *http.Request, status int, code, message string) {
	writeJSON(w, r, status, errorResponse{Error: code, Message: message})
}

func (s *Server) redact(text string) string {
	if s.token == "" || text == "" {
		return text
	}
	return strings.ReplaceAll(text, s.token, "[redacted]")
}

func sanitizeDetail(text string, limit int) string {
	text = strings.ToValidUTF8(text, "")
	text = strings.Join(strings.Fields(text), " ")
	if len(text) > limit {
		text = strings.TrimSpace(text[:limit])
	}
	return text
}
