package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/telemetry"
)

func TestTelemetryCollectDeclaredStaticSourcePreservesIdentity(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "gpu.csv")
	output := filepath.Join(dir, "snapshot.json")
	declared := filepath.Join(dir, "declared.json")
	if err := os.WriteFile(input, []byte("0, 8188, 1234, 6954, GPU-abc123, 0000:01:00.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(declared, []byte(`{"cards":{"node-0/card-0":{"declared_free_mib":5000,"used_slices":2,"declared_source":"static-capacity"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := runTelemetry([]string{
		"collect", "-input", input, "-output", output, "-node", "node-0", "-declared-file", declared,
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("code = %d, stderr = %s", code, stderr.String())
	}
	raw, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"declared_source": "static-capacity"`) {
		t.Fatalf("static source missing from snapshot: %s", raw)
	}
	if strings.Contains(string(raw), "declared_sampled_at_millis") {
		t.Fatalf("collector synthesized a declared timestamp for static capacity: %s", raw)
	}
	if !strings.Contains(string(raw), `"uuid": "GPU-abc123"`) || !strings.Contains(string(raw), `"pci_address": "0000:01:00.0"`) {
		t.Fatalf("collector dropped device identity: %s", raw)
	}
	cards, _, err := telemetry.Load(output, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(cards) != 1 || cards[0].DeclaredSource != model.DeclaredSourceStaticCapacity ||
		cards[0].DeclaredSampledAtMillis != 0 || cards[0].UUID != "GPU-abc123" ||
		cards[0].PCIAddress != "0000:01:00.0" || cards[0].DeclaredFreeMiB != 5000 || cards[0].UsedSlices != 2 {
		t.Fatalf("collected card = %+v", cards)
	}
}

func TestTelemetryCollectDeclaredAllocatorMetadataRoundTrip(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "gpu.csv")
	output := filepath.Join(dir, "snapshot.json")
	declared := filepath.Join(dir, "declared.json")
	if err := os.WriteFile(input, []byte("0, 8188, 1234, 6954, GPU-abc123, 0000:01:00.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(declared, []byte(`{"cards":{"node-0/card-0":{"declared_free_mib":5000,"used_slices":2,"declared_source":"allocator","allocator_id":"alloc-a","allocator_epoch":2,"allocator_sequence":7,"declared_sampled_at_millis":900}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := runTelemetry([]string{
		"collect", "-input", input, "-output", output, "-node", "node-0",
		"-sampled-at", "1000", "-declared-file", declared,
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("code = %d, stderr = %s", code, stderr.String())
	}
	cards, _, err := telemetry.Load(output, 1000, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(cards) != 1 || cards[0].DeclaredSource != model.DeclaredSourceAllocator ||
		cards[0].AllocatorID != "alloc-a" || cards[0].AllocatorEpoch != 2 ||
		cards[0].AllocatorSequence != 7 || cards[0].DeclaredSampledAtMillis != 900 {
		t.Fatalf("collected allocator card = %+v", cards)
	}
}

func TestTelemetryCollectRejectsAllocatorDeclaredWithoutTimestamp(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "gpu.csv")
	output := filepath.Join(dir, "snapshot.json")
	declared := filepath.Join(dir, "declared.json")
	if err := os.WriteFile(input, []byte("0, 8188, 1234, 6954\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(declared, []byte(`{"cards":{"node-0/card-0":{"declared_free_mib":5000,"declared_source":"allocator","allocator_id":"alloc-a","allocator_epoch":2,"allocator_sequence":7}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := runTelemetry([]string{
		"collect", "-input", input, "-output", output, "-node", "node-0", "-declared-file", declared,
	}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("code = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "declared_sampled_at_millis") {
		t.Fatalf("stderr = %q, want allocator timestamp error", stderr.String())
	}
	if _, err := os.Stat(output); !os.IsNotExist(err) {
		t.Fatalf("invalid declared view wrote output snapshot: %v", err)
	}
}

func TestTelemetryCollectDCGMPreservesIdentityAndDeclaredSource(t *testing.T) {
	var auth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		labels := `node="node-0",gpu="0",uuid="GPU-dcgm",pci_bus_id="0000:02:00.0"`
		_, _ = w.Write([]byte(
			"DCGM_FI_DEV_FB_TOTAL{" + labels + "} 8589934592\n" +
				"DCGM_FI_DEV_FB_FREE{" + labels + "} 4294967296\n" +
				"DCGM_FI_DEV_FB_USED{" + labels + "} 4294967296\n"))
	}))
	defer server.Close()
	t.Setenv("TEST_DCGM_TOKEN", "dcgm-secret")
	dir := t.TempDir()
	output := filepath.Join(dir, "snapshot.json")
	declared := filepath.Join(dir, "declared.json")
	if err := os.WriteFile(declared, []byte(`{"cards":{"node-0/GPU-dcgm":{"declared_free_mib":3072,"used_slices":2,"declared_source":"static-capacity"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := runTelemetry([]string{
		"collect", "-dcgm-url", server.URL, "-output", output, "-node", "node-0",
		"-slice-count", "4", "-dcgm-token-env", "TEST_DCGM_TOKEN", "-declared-file", declared,
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("code = %d, stderr = %s", code, stderr.String())
	}
	if auth != "Bearer dcgm-secret" {
		t.Fatalf("authorization = %q", auth)
	}
	data, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	var snapshot telemetry.Snapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Cards) != 1 {
		t.Fatalf("snapshot = %+v", snapshot)
	}
	card := snapshot.Cards[0]
	if card.ID != "node-0/GPU-dcgm" || card.UUID != "GPU-dcgm" || card.PCIAddress != "0000:02:00.0" ||
		card.DeclaredSource != model.DeclaredSourceStaticCapacity || card.DeclaredSampledAtMillis != 0 {
		t.Fatalf("DCGM card = %+v, want identity and static declared source without timestamp", card)
	}
}
