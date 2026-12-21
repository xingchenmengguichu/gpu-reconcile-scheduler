package extender

import (
	"context"
	"crypto/subtle"
	"fmt"
	"io"
	"net/http"
	"os"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/strictjson"
)

const (
	maxAdminAuthConfigBytes    = 64 * 1024
	maxAdminIdentityNameBytes  = 64
	maxAdminIdentityTokenBytes = 1024
)

// AdminRole is one of the fixed admin listener roles. Roles map to routes and
// methods, not to individual resources or tenants.
type AdminRole string

const (
	// AdminRoleViewer may read config, overview, and audit.
	AdminRoleViewer AdminRole = "viewer"
	// AdminRoleOperator may read like viewer and update config.
	AdminRoleOperator AdminRole = "operator"
	// AdminRoleIngest may only post telemetry snapshots.
	AdminRoleIngest AdminRole = "ingest"
	// AdminRoleAdmin may use every admin route, including config writes and
	// telemetry ingestion.
	AdminRoleAdmin AdminRole = "admin"
)

func (r AdminRole) valid() bool {
	switch r {
	case AdminRoleViewer, AdminRoleOperator, AdminRoleIngest, AdminRoleAdmin:
		return true
	default:
		return false
	}
}

// AdminIdentity is one static bearer identity from the admin auth config.
// Tokens are compared in constant time and are never logged or echoed. An
// ingest identity may optionally declare Nodes to restrict telemetry ingestion
// to those node names; an empty list allows every node (compatibility).
type AdminIdentity struct {
	Name  string    `json:"name"`
	Role  AdminRole `json:"role"`
	Token string    `json:"token"`
	Nodes []string  `json:"nodes,omitempty"`
}

// AdminAuthConfig is the strict JSON shape accepted by -admin-auth-config:
//
//	{"identities":[{"name":"ops","role":"operator","token":"..."}]}
//
// An ingest identity may add {"nodes":["node-a","node-b"]} to scope telemetry
// ingestion to those valid node names. Only ingest identities may declare
// nodes; duplicate, empty, or invalid names are rejected.
type AdminAuthConfig struct {
	Identities []AdminIdentity `json:"identities"`
}

// reservedAdminIdentityNames are internal actors or the legacy shared admin
// token actor. A configured identity may not reuse them, so audit attribution
// stays unambiguous. The legacy admin token still authenticates as "admin"
// when additive legacy credentials are configured.
var reservedAdminIdentityNames = map[string]struct{}{
	"admin":   {},
	"ingest":  {},
	"unknown": {},
	"startup": {},
}

func printableASCII(value string) bool {
	if value == "" {
		return false
	}
	for i := 0; i < len(value); i++ {
		if value[i] < 0x21 || value[i] > 0x7e {
			return false
		}
	}
	return true
}

func validAdminIdentityName(name string) bool {
	return len(name) <= maxAdminIdentityNameBytes && printableASCII(name)
}

func validAdminIdentityToken(token string) bool {
	return len(token) <= maxAdminIdentityTokenBytes && printableASCII(token)
}

// ValidateAdminAuthConfig checks a configured identity list for empty or
// duplicate names and tokens, reserved names, unknown roles, and invalid or
// oversized values. Error messages never include token values.
func ValidateAdminAuthConfig(config AdminAuthConfig) error {
	if len(config.Identities) == 0 {
		return fmt.Errorf("extender: admin auth config requires at least one identity")
	}
	names := make(map[string]struct{}, len(config.Identities))
	tokens := make(map[string]struct{}, len(config.Identities))
	for _, identity := range config.Identities {
		if !validAdminIdentityName(identity.Name) {
			return fmt.Errorf("extender: admin identity name must be 1..%d printable ASCII bytes without whitespace", maxAdminIdentityNameBytes)
		}
		if _, reserved := reservedAdminIdentityNames[identity.Name]; reserved {
			return fmt.Errorf("extender: admin identity name %q is reserved", identity.Name)
		}
		if !identity.Role.valid() {
			return fmt.Errorf("extender: admin identity %q has an unknown role", identity.Name)
		}
		if identity.Nodes != nil {
			if identity.Role != AdminRoleIngest {
				return fmt.Errorf("extender: admin identity %q role %q must not declare nodes", identity.Name, identity.Role)
			}
			if len(identity.Nodes) == 0 {
				return fmt.Errorf("extender: admin identity %q nodes list must not be empty", identity.Name)
			}
			seenNodes := make(map[string]struct{}, len(identity.Nodes))
			for _, node := range identity.Nodes {
				if !validNodeName(node) {
					return fmt.Errorf("extender: admin identity %q has an invalid node name", identity.Name)
				}
				if _, duplicate := seenNodes[node]; duplicate {
					return fmt.Errorf("extender: admin identity %q lists node %q twice", identity.Name, node)
				}
				seenNodes[node] = struct{}{}
			}
		}
		if !validAdminIdentityToken(identity.Token) {
			return fmt.Errorf("extender: admin identity %q token must be 1..%d printable ASCII bytes without whitespace", identity.Name, maxAdminIdentityTokenBytes)
		}
		if _, duplicate := names[identity.Name]; duplicate {
			return fmt.Errorf("extender: duplicate admin identity name %q", identity.Name)
		}
		if _, duplicate := tokens[identity.Token]; duplicate {
			return fmt.Errorf("extender: duplicate admin token for identity %q; each admin identity needs a distinct token", identity.Name)
		}
		names[identity.Name] = struct{}{}
		tokens[identity.Token] = struct{}{}
	}
	return nil
}

// ParseAdminAuthConfig strictly decodes one admin auth config object. It
// rejects unknown fields, trailing data, and oversized input, then validates
// the identities. Error messages never include token values.
func ParseAdminAuthConfig(data []byte) (AdminAuthConfig, error) {
	var config AdminAuthConfig
	if len(data) > maxAdminAuthConfigBytes {
		return config, fmt.Errorf("extender: admin auth config is larger than %d bytes", maxAdminAuthConfigBytes)
	}
	if err := strictjson.Decode(data, &config); err != nil {
		return config, fmt.Errorf("extender: decode admin auth config: %w", err)
	}
	if err := ValidateAdminAuthConfig(config); err != nil {
		return config, err
	}
	return config, nil
}

// LoadAdminAuthConfig reads and validates the strict JSON admin auth config
// from path. Treat the file as a secret because it contains bearer tokens.
func LoadAdminAuthConfig(path string) (AdminAuthConfig, error) {
	var config AdminAuthConfig
	data, err := readAdminAuthConfigFile(path)
	if err != nil {
		return config, err
	}
	return ParseAdminAuthConfig(data)
}

// readAdminAuthConfigFile bounds the read before parsing so an oversized file
// cannot be loaded into memory, and wraps errors without including content.
func readAdminAuthConfigFile(path string) ([]byte, error) {
	if path == "" {
		return nil, fmt.Errorf("extender: admin auth config path is empty")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("extender: read admin auth config %s: %w", path, err)
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, maxAdminAuthConfigBytes+1))
	if err != nil {
		return nil, fmt.Errorf("extender: read admin auth config %s: %w", path, err)
	}
	if len(data) > maxAdminAuthConfigBytes {
		return nil, fmt.Errorf("extender: admin auth config %s is larger than %d bytes", path, maxAdminAuthConfigBytes)
	}
	return data, nil
}

// AdminPrincipal is the authenticated identity stored in a request context by
// AdminMuxWithAuthConfig. It deliberately contains no token. Nodes is the
// optional ingest node allow-list; empty allows every node.
type AdminPrincipal struct {
	Name  string
	Role  AdminRole
	Nodes []string
}

type adminPrincipalContextKey struct{}

// AdminPrincipalFromContext returns the authenticated admin identity stored in
// a request context.
func AdminPrincipalFromContext(ctx context.Context) (AdminPrincipal, bool) {
	if ctx == nil {
		return AdminPrincipal{}, false
	}
	principal, ok := ctx.Value(adminPrincipalContextKey{}).(AdminPrincipal)
	return principal, ok
}

type adminCredential struct {
	name  string
	role  AdminRole
	token string
	nodes []string
}

type adminPermission int

const (
	adminPermissionReadConfig adminPermission = iota
	adminPermissionWriteConfig
	adminPermissionReadAudit
	adminPermissionReadOverview
	adminPermissionIngestTelemetry
)

func adminRoleAllows(role AdminRole, permission adminPermission) bool {
	switch permission {
	case adminPermissionReadConfig, adminPermissionReadAudit, adminPermissionReadOverview:
		return role == AdminRoleViewer || role == AdminRoleOperator || role == AdminRoleAdmin
	case adminPermissionWriteConfig:
		return role == AdminRoleOperator || role == AdminRoleAdmin
	case adminPermissionIngestTelemetry:
		return role == AdminRoleIngest || role == AdminRoleAdmin
	default:
		return false
	}
}

func adminConfigPermission(method string) adminPermission {
	if method == http.MethodPut {
		return adminPermissionWriteConfig
	}
	return adminPermissionReadConfig
}

func adminAlwaysPermission(permission adminPermission) func(string) adminPermission {
	return func(string) adminPermission { return permission }
}

// buildAdminCredentials validates the configured identities and adds any
// non-empty legacy tokens as an additive union. Legacy adminToken keeps full
// admin privileges and actor "admin"; legacy ingestToken keeps ingest-only
// access. A token shared by two credentials is rejected because its role and
// actor would be ambiguous.
func buildAdminCredentials(adminToken, ingestToken string, config AdminAuthConfig) ([]adminCredential, error) {
	if len(config.Identities) > 0 {
		if err := ValidateAdminAuthConfig(config); err != nil {
			return nil, err
		}
	}
	credentials := make([]adminCredential, 0, len(config.Identities)+2)
	tokens := make(map[string]struct{}, len(config.Identities)+2)
	for _, identity := range config.Identities {
		credentials = append(credentials, adminCredential{
			name:  identity.Name,
			role:  identity.Role,
			token: identity.Token,
			nodes: append([]string(nil), identity.Nodes...),
		})
		tokens[identity.Token] = struct{}{}
	}
	addLegacy := func(name string, role AdminRole, token, label string) error {
		if token == "" {
			return nil
		}
		if _, duplicate := tokens[token]; duplicate {
			return fmt.Errorf("extender: duplicate token between %s and the configured identities; each admin credential needs a distinct token", label)
		}
		tokens[token] = struct{}{}
		credentials = append(credentials, adminCredential{name: name, role: role, token: token})
		return nil
	}
	if err := addLegacy("admin", AdminRoleAdmin, adminToken, "legacy admin token"); err != nil {
		return nil, err
	}
	if err := addLegacy("ingest", AdminRoleIngest, ingestToken, "legacy ingest token"); err != nil {
		return nil, err
	}
	if len(credentials) == 0 {
		return nil, fmt.Errorf("extender: admin auth config requires at least one identity or legacy token")
	}
	return credentials, nil
}

// AdminMuxWithAuthConfig returns the operator endpoints with static named
// identities. Non-empty legacy adminToken and ingestToken are added to the
// identity union. Missing or unknown bearer tokens receive 401; authenticated
// identities without permission for the route and method receive 403.
// Telemetry ingestion is limited to the admin and ingest roles. Security and
// no-store headers match the legacy AdminMux paths.
func (h *Handler) AdminMuxWithAuthConfig(config AdminAuthConfig, adminToken, ingestToken string) (http.Handler, error) {
	credentials, err := buildAdminCredentials(adminToken, ingestToken, config)
	if err != nil {
		return nil, err
	}
	return h.adminMux(func() []adminCredential { return credentials }), nil
}

func (h *Handler) adminMux(credentials func() []adminCredential) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/admin/config", h.adminRoleAuth(credentials, adminConfigPermission, h.adminConfig))
	mux.HandleFunc("/admin/audit", h.adminRoleAuth(credentials, adminAlwaysPermission(adminPermissionReadAudit), h.adminAudit))
	mux.HandleFunc("/admin/overview", h.adminRoleAuth(credentials, adminAlwaysPermission(adminPermissionReadOverview), h.adminOverview))
	mux.HandleFunc("/admin/telemetry", h.adminRoleAuth(credentials, adminAlwaysPermission(adminPermissionIngestTelemetry), h.adminTelemetry))
	mux.HandleFunc("/ui", h.ui)
	mux.HandleFunc("/ui/", h.ui)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	return mux
}

func (h *Handler) adminRoleAuth(credentials func() []adminCredential, permission func(method string) adminPermission, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		setAdminSecurityHeaders(w)
		current := credentials()
		got := r.Header.Get("Authorization")
		matched := 0
		matchedIndex := 0
		for i := range current {
			want := "Bearer " + current[i].token
			compare := subtle.ConstantTimeCompare([]byte(got), []byte(want))
			matched |= compare
			matchedIndex = subtle.ConstantTimeSelect(compare, i, matchedIndex)
		}
		if matched != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		credential := current[matchedIndex]
		if !adminRoleAllows(credential.role, permission(r.Method)) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		ctx := context.WithValue(r.Context(), adminPrincipalContextKey{}, AdminPrincipal{
			Name:  credential.name,
			Role:  credential.role,
			Nodes: append([]string(nil), credential.nodes...),
		})
		next(w, r.WithContext(ctx))
	}
}

// adminPrincipalAllowsNode reports whether an authenticated principal may
// ingest telemetry for node. Legacy admin/ingest tokens and named identities
// without a nodes list keep unrestricted node access; a scoped ingest
// identity is limited to its declared nodes.
func adminPrincipalAllowsNode(principal AdminPrincipal, node string) bool {
	if principal.Role != AdminRoleIngest || len(principal.Nodes) == 0 {
		return true
	}
	for _, allowed := range principal.Nodes {
		if allowed == node {
			return true
		}
	}
	return false
}
