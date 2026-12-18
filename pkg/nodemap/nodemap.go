// Package nodemap resolves node aliases to canonical node names from a strict
// JSON configuration. It is dependency-free and deterministic: lookups are
// exact map lookups after validation, and no implicit normalization (case
// folding, trimming, or slash rewriting) is performed.
//
// The configuration format is:
//
//	{
//	  "nodes": [
//	    {"canonical": "node-a", "aliases": ["gpu-a", "gpu-a.example"]},
//	    {"canonical": "node-b"}
//	  ],
//	  "unknown_policy": "reject"
//	}
//
// Aliases map directly to a canonical node. Duplicate canonical names,
// duplicate aliases, and aliases that collide with a canonical name are
// rejected, which also rejects alias chains and cycles. Unknown node names
// fail closed by default; set unknown_policy to "passthrough" to let an
// unknown exact name pass through unchanged.
package nodemap

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
)

const (
	maxConfigBytes  = 1 << 20
	maxNodeNameSize = 253
)

// UnknownPolicy controls how Canonical handles a name that is neither a
// canonical node nor a known alias.
type UnknownPolicy string

const (
	// RejectUnknown is the default fail-closed policy.
	RejectUnknown UnknownPolicy = "reject"
	// PassthroughUnknown returns an unknown exact name unchanged.
	PassthroughUnknown UnknownPolicy = "passthrough"
)

// Config is the strict JSON configuration accepted by ParseJSON and LoadFile.
type Config struct {
	Nodes         []Node        `json:"nodes"`
	UnknownPolicy UnknownPolicy `json:"unknown_policy,omitempty"`
}

// Node declares one canonical node name and its optional aliases.
type Node struct {
	Canonical string   `json:"canonical"`
	Aliases   []string `json:"aliases,omitempty"`
}

// Map is an immutable compiled node alias map.
type Map struct {
	lookup        map[string]string
	unknownPolicy UnknownPolicy
}

// ParseJSON strictly decodes a JSON configuration. Unknown fields, trailing
// values, an empty node list, and malformed names are rejected.
func ParseJSON(data []byte) (*Map, error) {
	if len(data) > maxConfigBytes {
		return nil, fmt.Errorf("nodemap: config exceeds %d bytes", maxConfigBytes)
	}
	var cfg Config
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("nodemap: config: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("nodemap: config must contain one JSON object")
		}
		return nil, fmt.Errorf("nodemap: config: %w", err)
	}
	return New(cfg)
}

// LoadFile reads and compiles a strict JSON configuration file.
func LoadFile(path string) (*Map, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, maxConfigBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxConfigBytes {
		return nil, fmt.Errorf("nodemap: config exceeds %d bytes", maxConfigBytes)
	}
	return ParseJSON(data)
}

// New validates cfg and compiles an immutable alias map.
func New(cfg Config) (*Map, error) {
	policy := cfg.UnknownPolicy
	if policy == "" {
		policy = RejectUnknown
	}
	switch policy {
	case RejectUnknown, PassthroughUnknown:
	default:
		return nil, fmt.Errorf("nodemap: unknown policy %q", cfg.UnknownPolicy)
	}
	if len(cfg.Nodes) == 0 {
		return nil, fmt.Errorf("nodemap: config has no nodes")
	}
	canonicalSet := make(map[string]struct{}, len(cfg.Nodes))
	for _, node := range cfg.Nodes {
		if err := validateName("canonical node", node.Canonical); err != nil {
			return nil, err
		}
		if _, duplicate := canonicalSet[node.Canonical]; duplicate {
			return nil, fmt.Errorf("nodemap: duplicate canonical node %q", node.Canonical)
		}
		canonicalSet[node.Canonical] = struct{}{}
	}
	lookup := make(map[string]string, len(cfg.Nodes))
	for canonical := range canonicalSet {
		lookup[canonical] = canonical
	}
	aliasOwner := make(map[string]string)
	for _, node := range cfg.Nodes {
		for _, alias := range node.Aliases {
			if err := validateName("alias", alias); err != nil {
				return nil, err
			}
			if alias == node.Canonical {
				return nil, fmt.Errorf("nodemap: alias %q conflicts with canonical node %q", alias, node.Canonical)
			}
			if _, isCanonical := canonicalSet[alias]; isCanonical {
				return nil, fmt.Errorf("nodemap: alias %q conflicts with canonical node %q (alias chains/cycles are not allowed)", alias, alias)
			}
			if owner, duplicate := aliasOwner[alias]; duplicate {
				return nil, fmt.Errorf("nodemap: duplicate alias %q for %q and %q", alias, owner, node.Canonical)
			}
			aliasOwner[alias] = node.Canonical
			lookup[alias] = node.Canonical
		}
	}
	return &Map{lookup: lookup, unknownPolicy: policy}, nil
}

func validateName(kind, value string) error {
	if value == "" {
		return fmt.Errorf("nodemap: %s is empty", kind)
	}
	if len(value) > maxNodeNameSize {
		return fmt.Errorf("nodemap: %s %q exceeds %d bytes", kind, value, maxNodeNameSize)
	}
	if value != strings.TrimSpace(value) {
		return fmt.Errorf("nodemap: %s %q has leading or trailing whitespace", kind, value)
	}
	for i := 0; i < len(value); i++ {
		ch := value[i]
		if ch == '/' {
			return fmt.Errorf("nodemap: %s %q must not contain '/'", kind, value)
		}
		if ch <= 0x20 || ch >= 0x7f {
			return fmt.Errorf("nodemap: %s %q must contain only printable non-space ASCII characters", kind, value)
		}
	}
	return nil
}

// Canonical resolves node to its canonical name. A known canonical name
// returns itself; a known alias returns its canonical node. An unknown exact
// name returns an error unless the configured policy is PassthroughUnknown,
// in which case it is returned unchanged. Invalid names (empty, whitespace,
// control characters, or '/') always return an error.
func (m *Map) Canonical(node string) (string, error) {
	if m == nil {
		return "", fmt.Errorf("nodemap: map is nil")
	}
	if err := validateName("node", node); err != nil {
		return "", err
	}
	if canonical, ok := m.lookup[node]; ok {
		return canonical, nil
	}
	if m.unknownPolicy == PassthroughUnknown {
		return node, nil
	}
	return "", fmt.Errorf("nodemap: unknown node %q", node)
}

// Known reports whether node is a configured canonical node or alias. Invalid
// names are not known.
func (m *Map) Known(node string) bool {
	if m == nil || validateName("node", node) != nil {
		return false
	}
	_, ok := m.lookup[node]
	return ok
}
