package nodemap

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const validConfig = `{
  "nodes": [
    {"canonical": "node-a", "aliases": ["gpu-a", "gpu-a.example"]},
    {"canonical": "node-b"}
  ]
}`

func TestCanonicalResolutionAndDeterminism(t *testing.T) {
	m, err := ParseJSON([]byte(validConfig))
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		"node-a":        "node-a",
		"gpu-a":         "node-a",
		"gpu-a.example": "node-a",
		"node-b":        "node-b",
	}
	for i := 0; i < 3; i++ {
		for input, want := range cases {
			got, err := m.Canonical(input)
			if err != nil {
				t.Fatalf("Canonical(%q): %v", input, err)
			}
			if got != want {
				t.Fatalf("Canonical(%q) = %q, want %q", input, got, want)
			}
		}
	}
	if !m.Known("gpu-a") || m.Known("unknown") || m.Known("") || m.Known("node/a") {
		t.Fatalf("Known returned unexpected values")
	}
}

func TestUnknownPolicy(t *testing.T) {
	m, err := ParseJSON([]byte(validConfig))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Canonical("node-c"); err == nil || !strings.Contains(err.Error(), "unknown node") {
		t.Fatalf("default unknown error = %v", err)
	}

	passthrough, err := ParseJSON([]byte(`{"nodes":[{"canonical":"node-a"}],"unknown_policy":"passthrough"}`))
	if err != nil {
		t.Fatal(err)
	}
	got, err := passthrough.Canonical("node-c")
	if err != nil || got != "node-c" {
		t.Fatalf("passthrough = %q, %v; want node-c, nil", got, err)
	}
	if _, err := passthrough.Canonical("node/c"); err == nil {
		t.Fatal("passthrough accepted a name with a slash")
	}
	if _, err := passthrough.Canonical(" node-c"); err == nil {
		t.Fatal("passthrough accepted an untrimmed name")
	}
}

func TestRejectsInvalidConfigs(t *testing.T) {
	cases := []struct {
		name string
		data string
		want string
	}{
		{name: "empty nodes", data: `{"nodes":[]}`, want: "no nodes"},
		{name: "unknown field", data: `{"nodes":[{"canonical":"node-a"}],"typo":true}`, want: "unknown field"},
		{name: "trailing object", data: `{"nodes":[{"canonical":"node-a"}]}{"nodes":[]}`, want: "one JSON object"},
		{name: "duplicate nodes", data: `{"nodes":[{"canonical":"node-a"}],"nodes":[{"canonical":"node-b"}]}`, want: "duplicate JSON key"},
		{name: "duplicate unknown policy", data: `{"nodes":[{"canonical":"node-a"}],"unknown_policy":"reject","unknown_policy":"passthrough"}`, want: "duplicate JSON key"},
		{name: "duplicate node field", data: `{"nodes":[{"canonical":"node-a","canonical":"node-b"}]}`, want: "duplicate JSON key"},
		{name: "case duplicate nodes", data: `{"nodes":[{"canonical":"node-a"}],"Nodes":[{"canonical":"node-b"}]}`, want: "duplicate JSON key"},
		{name: "bad policy", data: `{"nodes":[{"canonical":"node-a"}],"unknown_policy":"ignore"}`, want: "unknown policy"},
		{name: "empty canonical", data: `{"nodes":[{"canonical":""}]}`, want: "empty"},
		{name: "whitespace canonical", data: `{"nodes":[{"canonical":"node a"}]}`, want: "printable"},
		{name: "control canonical", data: `{"nodes":[{"canonical":"node\u0001"}]}`, want: "printable"},
		{name: "slash canonical", data: `{"nodes":[{"canonical":"node/a"}]}`, want: "'/'"},
		{name: "untrimmed canonical", data: `{"nodes":[{"canonical":" node-a"}]}`, want: "whitespace"},
		{name: "long canonical", data: `{"nodes":[{"canonical":"` + strings.Repeat("a", maxNodeNameSize+1) + `"}]}`, want: "exceeds"},
		{name: "duplicate canonical", data: `{"nodes":[{"canonical":"node-a"},{"canonical":"node-a"}]}`, want: "duplicate canonical"},
		{name: "empty alias", data: `{"nodes":[{"canonical":"node-a","aliases":[""]}]}`, want: "empty"},
		{name: "slash alias", data: `{"nodes":[{"canonical":"node-a","aliases":["gpu/a"]}]}`, want: "'/'"},
		{name: "control alias", data: `{"nodes":[{"canonical":"node-a","aliases":["gpu\u0000"]}]}`, want: "printable"},
		{name: "duplicate alias same node", data: `{"nodes":[{"canonical":"node-a","aliases":["gpu-a","gpu-a"]}]}`, want: "duplicate alias"},
		{name: "duplicate alias across nodes", data: `{"nodes":[{"canonical":"node-a","aliases":["shared"]},{"canonical":"node-b","aliases":["shared"]}]}`, want: "duplicate alias"},
		{name: "self alias", data: `{"nodes":[{"canonical":"node-a","aliases":["node-a"]}]}`, want: "conflicts"},
		{name: "alias chain", data: `{"nodes":[{"canonical":"node-a","aliases":["gpu-a"]},{"canonical":"gpu-a"}]}`, want: "conflicts"},
		{name: "alias cycle", data: `{"nodes":[{"canonical":"node-a","aliases":["node-b"]},{"canonical":"node-b","aliases":["node-a"]}]}`, want: "conflicts"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseJSON([]byte(tc.data)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("ParseJSON error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestLoadFileAndNilMap(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nodes.json")
	if err := os.WriteFile(path, []byte(validConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := m.Canonical("gpu-a.example"); err != nil || got != "node-a" {
		t.Fatalf("loaded alias = %q, %v", got, err)
	}
	var nilMap *Map
	if _, err := nilMap.Canonical("node-a"); err == nil {
		t.Fatal("nil map accepted a lookup")
	}
}
