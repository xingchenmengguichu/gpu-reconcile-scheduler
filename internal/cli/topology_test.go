package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTopologyValidate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "topology.json")
	body := `{"endpoints":[
		{"id":"card-0","node":"node-0","switch":"switch-0","rack":"rack-0","domain":"domain-0"},
		{"id":"card-1","node":"node-0","switch":"switch-0","rack":"rack-0","domain":"domain-0"}
	],"links":[{"a":"card-0","b":"card-1","class":"nvlink"}]}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := Run([]string{"topology", "validate", "-file", path}, &out, &errOut); code != 0 {
		t.Fatalf("code = %d, stderr = %s", code, errOut.String())
	}
	for _, want := range []string{`"valid": true`, `"endpoints": 2`, `"links": 1`} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output = %q, want %q", out.String(), want)
		}
	}

	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte(`{"endpoints":[{"id":"card-0"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errOut.Reset()
	if code := Run([]string{"topology", "validate", "-file", bad}, &out, &errOut); code != 1 {
		t.Fatalf("bad topology code = %d, stderr = %s", code, errOut.String())
	}
	if !strings.Contains(errOut.String(), "topology validate") {
		t.Fatalf("bad topology stderr = %q", errOut.String())
	}

	out.Reset()
	errOut.Reset()
	if code := Run([]string{"topology", "validate"}, &out, &errOut); code != 2 {
		t.Fatalf("missing file code = %d", code)
	}
	out.Reset()
	errOut.Reset()
	if code := Run([]string{"topology", "-h"}, &out, &errOut); code != 0 {
		t.Fatalf("help code = %d, stderr = %s", code, errOut.String())
	}
}

func TestExtenderRejectsInvalidPolicyWeights(t *testing.T) {
	cases := [][]string{
		{"extender", "-fragmentation-weight", "-1"},
		{"extender", "-topology-weight", "-0.5"},
		{"extender", "-fragmentation-weight", "NaN"},
	}
	for _, args := range cases {
		var out, errOut bytes.Buffer
		if code := Run(args, &out, &errOut); code != 2 {
			t.Fatalf("Run(%v) code = %d, stderr = %s", args, code, errOut.String())
		}
	}
}
