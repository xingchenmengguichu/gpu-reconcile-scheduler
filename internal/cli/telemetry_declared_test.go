package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/telemetry"
)

func TestTelemetryCollectAppliesDeclaredFile(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "gpu.csv")
	output := filepath.Join(dir, "snapshot.json")
	declared := filepath.Join(dir, "declared.json")
	if err := os.WriteFile(input, []byte("0, 8188, 1234, 6954\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(declared, []byte(`{"cards":{"node-0/card-0":{"declared_free_mib":5000,"used_slices":2}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := runTelemetry([]string{
		"collect", "-input", input, "-output", output, "-node", "node-0", "-declared-file", declared,
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("code = %d, stderr = %s", code, stderr.String())
	}
	cards, _, err := telemetry.Load(output, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(cards) != 1 || cards[0].DeclaredFreeMiB != 5000 || cards[0].UsedSlices != 2 {
		t.Fatalf("declared view not applied: %+v", cards)
	}
}

func TestTelemetryCollectRejectsUnknownDeclaredCard(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "gpu.csv")
	output := filepath.Join(dir, "snapshot.json")
	declared := filepath.Join(dir, "declared.json")
	if err := os.WriteFile(input, []byte("0, 8188, 1234, 6954\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(declared, []byte(`{"cards":{"node-0/card-9":{"used_slices":1}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := runTelemetry([]string{
		"collect", "-input", input, "-output", output, "-node", "node-0", "-declared-file", declared,
	}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("code = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "unknown card") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}
