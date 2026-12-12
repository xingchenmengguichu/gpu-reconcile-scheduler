package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVersion(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := Run([]string{"version"}, &out, &errOut); code != 0 {
		t.Fatalf("code = %d, stderr = %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "gpu-reconcile-scheduler") {
		t.Fatalf("version output = %q", out.String())
	}
}

func TestExporterRejectsNonPositiveInterval(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := Run([]string{"exporter", "-interval=0"}, &out, &errOut); code != 2 {
		t.Fatalf("code = %d, stderr = %s", code, errOut.String())
	}
	if !strings.Contains(errOut.String(), "interval") {
		t.Fatalf("stderr = %q, want an interval error", errOut.String())
	}
}

func TestExtenderRejectsInvalidConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"config_version":"v1","unknown":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := Run([]string{"extender", "-config", path}, &out, &errOut); code != 1 {
		t.Fatalf("code = %d, stderr = %s", code, errOut.String())
	}
	if !strings.Contains(errOut.String(), "config") {
		t.Fatalf("stderr = %q, want a config error", errOut.String())
	}
}

func TestSim(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := Run([]string{"sim", "-scenario", "ledger"}, &out, &errOut); code != 0 {
		t.Fatalf("code = %d, stderr = %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "scenario=ledger") {
		t.Fatalf("sim output = %q", out.String())
	}
}

func TestUnknownCommand(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := Run([]string{"missing"}, &out, &errOut); code != 2 {
		t.Fatalf("code = %d, want 2", code)
	}
}

func TestConfigValidate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	data := []byte(`{
		"config_version": "v1",
		"cluster": {"nodes": 1, "cards_per_node": 2, "memory_mib": 8192, "slice_count": 4},
		"telemetry": {"max_age": "10s", "sample_interval": "1s"},
		"reconcile": {"enabled": true, "margin_mib": 512},
		"scoring": {"interference_weight": 1, "accounting_weight": 1, "fragmentation_weight": 0.5}
	}`)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := Run([]string{"config", "validate", "-config", path}, &out, &errOut); code != 0 {
		t.Fatalf("code = %d, stderr = %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), `"max_age": "10s"`) {
		t.Fatalf("config output = %q", out.String())
	}
}
