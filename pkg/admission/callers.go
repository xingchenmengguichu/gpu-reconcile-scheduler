package admission

import (
	"fmt"
	"os"
	"strings"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/strictjson"
)

// Caller is one named bearer identity accepted by the admission service.
// Tenants optionally restricts the caller to a set of tenant names; an empty
// list allows every tenant.
type Caller struct {
	Name    string   `json:"name"`
	Token   string   `json:"token"`
	Tenants []string `json:"tenants,omitempty"`
	// Owner optionally selects the static card-ownership owner this caller may
	// create leases for: "lease" (default) or "dra". It lets a DRA driver or
	// placement controller use the same ownership manifest without weakening
	// the admission authority for ordinary lease callers.
	Owner string `json:"owner,omitempty"`
	// EvidenceObserver restricts this caller to POST /complete or /abort with
	// complete terminal release evidence on the active path. Ordinary owners
	// cannot self-attest that their own Pod disappeared and the device was
	// released.
	EvidenceObserver bool `json:"evidence_observer,omitempty"`
	// ReadOnly restricts this caller to GET /status, GET /live-leases,
	// GET /cards, GET /catalog, and GET /events. It cannot create, select, bind,
	// activate, heartbeat, complete, abort, or unreserve leases, and it does not
	// satisfy the active creator requirement. Name-only tenant allow-lists still
	// cannot read full-inventory views (/live-leases, /cards, /catalog, /events).
	ReadOnly bool `json:"read_only,omitempty"`
}

type callerConfig struct {
	Callers []Caller `json:"callers"`
}

// ValidateCallers checks a configured caller list for empty or duplicate
// names and tokens. It is used by NewHandler and the CLI config loader.
func ValidateCallers(callers []Caller) error {
	if len(callers) == 0 {
		return fmt.Errorf("admission: at least one caller is required")
	}
	names := make(map[string]struct{}, len(callers))
	tokens := make(map[string]struct{}, len(callers))
	for _, caller := range callers {
		name := strings.TrimSpace(caller.Name)
		if name == "" {
			return fmt.Errorf("admission: caller name is required")
		}
		if name != caller.Name {
			return fmt.Errorf("admission: caller name %q has leading or trailing whitespace", caller.Name)
		}
		if name == "default" {
			return fmt.Errorf("admission: caller name %q is reserved for the shared-token compatibility identity", name)
		}
		if caller.Token == "" {
			return fmt.Errorf("admission: caller %q has an empty token", name)
		}
		switch caller.Owner {
		case "", "lease", "dra":
		default:
			return fmt.Errorf("admission: caller %q has unknown owner %q (want lease or dra)", name, caller.Owner)
		}
		if caller.ReadOnly && caller.EvidenceObserver {
			return fmt.Errorf("admission: caller %q cannot combine read_only and evidence_observer", name)
		}
		if _, duplicate := names[name]; duplicate {
			return fmt.Errorf("admission: duplicate caller name %q", name)
		}
		if _, duplicate := tokens[caller.Token]; duplicate {
			return fmt.Errorf("admission: duplicate token for caller %q", name)
		}
		names[name] = struct{}{}
		tokens[caller.Token] = struct{}{}
		tenants := make(map[string]struct{}, len(caller.Tenants))
		for _, tenant := range caller.Tenants {
			if strings.TrimSpace(tenant) == "" {
				return fmt.Errorf("admission: caller %q has an empty tenant", name)
			}
			if _, duplicate := tenants[tenant]; duplicate {
				return fmt.Errorf("admission: caller %q lists tenant %q twice", name, tenant)
			}
			tenants[tenant] = struct{}{}
		}
	}
	return nil
}

// ValidateActiveCallers checks that an active-contract caller list contains
// named callers with at least one non-observer creator and at least one
// evidence_observer. A read_only caller cannot serve as the creator. It also
// applies the base caller validation rules.
func ValidateActiveCallers(callers []Caller) error {
	if len(callers) == 0 {
		return fmt.Errorf("admission: active contract requires named callers with at least one creator and one evidence_observer")
	}
	if err := ValidateCallers(callers); err != nil {
		return err
	}
	creators := 0
	observers := 0
	for _, caller := range callers {
		switch {
		case caller.EvidenceObserver:
			observers++
		case caller.ReadOnly:
		default:
			creators++
		}
	}
	if creators == 0 {
		return fmt.Errorf("admission: active contract requires at least one non-observer creator caller")
	}
	if observers == 0 {
		return fmt.Errorf("admission: active contract requires at least one evidence_observer caller")
	}
	return nil
}

// LoadCallersFile reads a JSON caller configuration from path. The file must
// contain one object with a callers array and no unknown fields. Treat the
// file as a secret: it contains bearer tokens and should be mode 0600.
func LoadCallersFile(path string) ([]Caller, error) {
	if path == "" {
		return nil, fmt.Errorf("admission: caller config path is empty")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("admission: read caller config %s: %w", path, err)
	}
	if len(data) > maxBodyBytes {
		return nil, fmt.Errorf("admission: caller config %s is larger than %d bytes", path, maxBodyBytes)
	}
	var cfg callerConfig
	if err := strictjson.Decode(data, &cfg); err != nil {
		return nil, fmt.Errorf("admission: decode caller config %s: %w", path, err)
	}
	if err := ValidateCallers(cfg.Callers); err != nil {
		return nil, err
	}
	return cfg.Callers, nil
}

func (c Caller) allowsTenant(tenant string) bool {
	if len(c.Tenants) == 0 {
		return true
	}
	for _, allowed := range c.Tenants {
		if allowed == tenant {
			return true
		}
	}
	return false
}
