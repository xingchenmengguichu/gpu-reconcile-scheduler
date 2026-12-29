package observability

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Clean(filepath.Join(wd, "..", ".."))
}

func read(t *testing.T, root, name string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(root, name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(body)
}

func TestComposeIncludesAdmissionTrafficAndSnapshot(t *testing.T) {
	root := repoRoot(t)
	compose := read(t, root, "deploy/observability/docker-compose.yaml")
	for _, want := range []string{
		"admission:",
		"admission-traffic:",
		"curlimages/curl:8.11.0",
		"admission-snapshot-init:",
		"admission-callers-init:",
		"serve",
		"-auth-config=/etc/gpu-reconcile-auth/callers.json",
		"-journal=/var/lib/gpu-reconcile/leases.json",
		"-audit-log=/var/lib/gpu-reconcile/events.jsonl",
		"-telemetry-snapshot=/etc/gpu-reconcile/snapshot.json",
		"-max-age=1h",
		"./admission/snapshot.json:/template/snapshot.json:ro",
		"admission-snapshot:/etc/gpu-reconcile:ro",
		"admission-callers:/etc/gpu-reconcile-auth:ro",
		"Authorization: Bearer $$ADMISSION_OWNER_TOKEN",
		`\"pod_uid\":\"smoke-uid-$$i\"`,
		"http://admission:8081/admit",
		"admission-data:",
		"admission-snapshot:",
		"admission-callers:",
	} {
		if !strings.Contains(compose, want) {
			t.Errorf("docker-compose.yaml is missing %q", want)
		}
	}
	if strings.Contains(compose, "-max-age=0") {
		t.Error("docker-compose.yaml still passes retired -max-age=0")
	}
	if !strings.Contains(compose, `s/("sampled_at_millis": )[0-9]+/`) {
		t.Error("docker-compose.yaml does not stamp the snapshot template timestamp at startup")
	}

	var snapshot struct {
		SampledAtMillis int64 `json:"sampled_at_millis"`
		Cards           []struct {
			ID         string `json:"id"`
			Node       string `json:"node"`
			SliceCount int    `json:"slice_count"`
			MemoryMiB  int64  `json:"memory_mib"`
			FreeMiB    int64  `json:"free_mib"`
		} `json:"cards"`
	}
	if err := json.Unmarshal([]byte(read(t, root, "deploy/observability/admission/snapshot.json")), &snapshot); err != nil {
		t.Fatalf("parse admission snapshot: %v", err)
	}
	if snapshot.SampledAtMillis <= 0 || len(snapshot.Cards) == 0 {
		t.Fatalf("admission snapshot = %+v", snapshot)
	}
	card := snapshot.Cards[0]
	if card.ID == "" || card.Node == "" || card.SliceCount < 1 || card.MemoryMiB < 1 || card.FreeMiB < 1 {
		t.Fatalf("admission snapshot card = %+v", card)
	}

	prometheus := read(t, root, "deploy/observability/prometheus/prometheus.yml")
	for _, want := range []string{
		"job_name: admission",
		`targets: ["admission:8081"]`,
		"job_name: extender",
		"job_name: exporter",
	} {
		if !strings.Contains(prometheus, want) {
			t.Errorf("prometheus.yml is missing %q", want)
		}
	}
}

func TestSmokeScriptChecksStackRoutes(t *testing.T) {
	root := repoRoot(t)
	script := read(t, root, "hack/observability-smoke.sh")
	for _, want := range []string{
		"REQUIRE_DOCKER",
		"http://127.0.0.1:8081/healthz",
		"/api/v1/targets",
		"/api/v1/rules",
		"scheduler:admission_request_rate:5m",
		"/api/datasources",
		"/api/search?query=GPU",
		"gpu-reconcile-operations",
		"/api/v2/alerts",
		"ObservabilitySmoke",
		"observability-smoke: passed",
		"--status exited --services",
		`echo "observability-smoke: $service exited before $name was ready" >&2`,
		`compose logs --no-color --tail=80 "$service" >&2`,
		`wait_for_url "admission" "http://127.0.0.1:8081/healthz" "admission"`,
		`wait_for_url "prometheus" "http://127.0.0.1:9091/-/ready" "prometheus"`,
		`wait_for_url "alertmanager" "http://127.0.0.1:9093/-/ready" "alertmanager"`,
		`wait_for_url "grafana" "http://127.0.0.1:3000/api/health" "grafana"`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("observability-smoke.sh is missing %q", want)
		}
	}
}
