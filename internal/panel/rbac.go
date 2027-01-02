package panel

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"strings"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/internal/operations"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/strictjson"
)

const (
	rbacDefaultPasswordIterations = 100000
	rbacMinPasswordIterations     = 10000
	rbacMaxPasswordIterations     = 1000000
	rbacPasswordSaltBytes         = 16
)

// Role is a local panel read-only visibility role.
type Role string

const (
	RoleViewer   Role = "viewer"
	RoleOperator Role = "operator"
	RoleAdmin    Role = "admin"
)

// Identity is the authenticated local panel caller.
type Identity struct {
	Name   string
	Role   Role
	Legacy bool
}

type identityContextKey struct{}

type rbacFile struct {
	Users []rbacUser `json:"users"`
}

type rbacUser struct {
	Name               string `json:"name"`
	Role               string `json:"role"`
	PasswordSalt       string `json:"password_salt"`
	PasswordHash       string `json:"password_hash"`
	PasswordIterations int    `json:"password_iterations,omitempty"`
}

// RBAC verifies local panel users against per-user salted PBKDF2-HMAC-SHA256
// password verifiers.
type RBAC struct {
	users map[string]rbacUser
}

func derivePasswordHash(password string, salt []byte, iterations int) []byte {
	mac := hmac.New(sha256.New, []byte(password))
	block := make([]byte, len(salt)+4)
	copy(block, salt)
	binary.BigEndian.PutUint32(block[len(salt):], 1)
	mac.Write(block)
	previous := mac.Sum(nil)
	result := append([]byte(nil), previous...)
	for index := 1; index < iterations; index++ {
		mac.Reset()
		mac.Write(previous)
		previous = mac.Sum(nil)
		for offset := range result {
			result[offset] ^= previous[offset]
		}
	}
	return result
}

// LoadRBACFile reads and validates the optional local RBAC configuration.
func LoadRBACFile(path string) (*RBAC, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("rbac file: %w", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("rbac file permissions must not grant group or other access")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("rbac file: %w", err)
	}
	var file rbacFile
	if err := strictjson.Decode(data, &file); err != nil {
		return nil, fmt.Errorf("rbac file: %w", err)
	}
	if len(file.Users) == 0 {
		return nil, fmt.Errorf("rbac file: at least one user is required")
	}
	policy := &RBAC{users: make(map[string]rbacUser, len(file.Users))}
	for _, user := range file.Users {
		user.Name = strings.TrimSpace(user.Name)
		if user.Name == "" || len(user.Name) > 128 || strings.ContainsAny(user.Name, "\x00\r\n:") {
			return nil, fmt.Errorf("rbac file: invalid user name")
		}
		if _, duplicate := policy.users[user.Name]; duplicate {
			return nil, fmt.Errorf("rbac file: duplicate user %q", user.Name)
		}
		role := Role(strings.TrimSpace(user.Role))
		if role != RoleViewer && role != RoleOperator && role != RoleAdmin {
			return nil, fmt.Errorf("rbac file: user %q has invalid role", user.Name)
		}
		user.Role = string(role)
		user.PasswordSalt = strings.ToLower(strings.TrimSpace(user.PasswordSalt))
		user.PasswordHash = strings.ToLower(strings.TrimSpace(user.PasswordHash))
		salt, err := hex.DecodeString(user.PasswordSalt)
		if err != nil || len(salt) != rbacPasswordSaltBytes {
			return nil, fmt.Errorf("rbac file: user %q has invalid password salt", user.Name)
		}
		passwordHash, err := hex.DecodeString(user.PasswordHash)
		if err != nil || len(passwordHash) != sha256.Size {
			return nil, fmt.Errorf("rbac file: user %q has invalid password hash", user.Name)
		}
		if user.PasswordIterations == 0 {
			user.PasswordIterations = rbacDefaultPasswordIterations
		}
		if user.PasswordIterations < rbacMinPasswordIterations || user.PasswordIterations > rbacMaxPasswordIterations {
			return nil, fmt.Errorf("rbac file: user %q has invalid password iterations", user.Name)
		}
		policy.users[user.Name] = user
	}
	return policy, nil
}

// Authenticate verifies HTTP Basic credentials for the optional RBAC mode.
func (p *RBAC) Authenticate(r *http.Request) (Identity, bool) {
	if p == nil {
		return Identity{Name: "legacy-read-only", Role: RoleOperator, Legacy: true}, true
	}
	name, password, ok := r.BasicAuth()
	if !ok {
		return Identity{}, false
	}
	return p.VerifyPassword(name, password)
}

// VerifyPassword checks a user name and password against the PBKDF2 verifiers.
// Unknown users run a bounded dummy verifier so response timing does not
// reveal user existence.
func (p *RBAC) VerifyPassword(name, password string) (Identity, bool) {
	if p == nil {
		return Identity{Name: "legacy-read-only", Role: RoleOperator, Legacy: true}, true
	}
	if name == "" || len(name) > 128 || len(password) > 512 {
		return Identity{}, false
	}
	user, found := p.users[name]
	if !found {
		dummySalt := make([]byte, rbacPasswordSaltBytes)
		_ = derivePasswordHash(password, dummySalt, rbacDefaultPasswordIterations)
		return Identity{}, false
	}
	salt, err := hex.DecodeString(user.PasswordSalt)
	if err != nil {
		return Identity{}, false
	}
	expected, err := hex.DecodeString(user.PasswordHash)
	if err != nil {
		return Identity{}, false
	}
	actual := derivePasswordHash(password, salt, user.PasswordIterations)
	if subtle.ConstantTimeCompare(actual, expected) != 1 {
		return Identity{}, false
	}
	return Identity{Name: user.Name, Role: Role(user.Role)}, true
}

func requestIdentity(r *http.Request) Identity {
	if identity, ok := r.Context().Value(identityContextKey{}).(Identity); ok {
		return identity
	}
	return Identity{Name: "legacy-read-only", Role: RoleOperator, Legacy: true}
}

func withIdentity(ctx context.Context, identity Identity) context.Context {
	return context.WithValue(ctx, identityContextKey{}, identity)
}

func (identity Identity) pageAllowed(page string) bool {
	if identity.Legacy {
		return true
	}
	if page == "notfound" {
		return true
	}
	if identity.Role == RoleViewer {
		switch page {
		case "overview", "leases", "cards", "catalog", "topology", "components", "operations", "alerts-confirm":
			return true
		default:
			return false
		}
	}
	if identity.Role == RoleOperator || identity.Role == RoleAdmin {
		return true
	}
	return false
}

func (identity Identity) apiAllowed(path string) bool {
	if identity.Legacy {
		return true
	}
	if identity.Role == RoleAdmin || identity.Role == RoleOperator {
		return true
	}
	if identity.Role != RoleViewer {
		return false
	}
	switch {
	case path == "/api/overview", path == "/api/leases", strings.HasPrefix(path, "/api/leases/"),
		path == "/api/cards", path == "/api/catalog", path == "/api/topology",
		path == "/api/components", path == "/api/operations", path == "/api/alerts/confirmation":
		return true
	default:
		return false
	}
}

func (identity Identity) recordVisible(record operations.Record) bool {
	if identity.Legacy || identity.Role == RoleAdmin {
		return true
	}
	if record.Role == string(RoleAdmin) {
		return false
	}
	return true
}

// filterOperationRecord applies server-side role visibility to one record.
// The detail flag is false for list responses and true for one-record detail.
func (identity Identity) filterOperationRecord(record operations.Record, detail bool) (operations.Record, bool) {
	if !identity.recordVisible(record) {
		return operations.Record{}, false
	}
	if identity.Legacy || identity.Role != RoleViewer {
		return record, true
	}
	if detail {
		return operations.Record{}, false
	}
	record.Output = nil
	record.Error = ""
	record.Command = ""
	record.RequestID = ""
	record.IdempotencyKey = ""
	record.AuditSequence = 0
	return record, true
}

func (identity Identity) canReadOperationDetail() bool {
	return identity.Legacy || identity.Role == RoleOperator || identity.Role == RoleAdmin
}

func (identity Identity) redactComponentError() bool {
	return !identity.Legacy && identity.Role == RoleViewer
}

func roleLabel(identity Identity) string {
	if identity.Legacy {
		return string(RoleOperator)
	}
	if identity.Role == "" {
		return string(RoleViewer)
	}
	return string(identity.Role)
}
