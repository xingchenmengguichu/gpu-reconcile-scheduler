package contract

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readFixtureFile(t *testing.T, relativePath string) string {
	t.Helper()
	path := filepath.Join(repositoryRoot(t), filepath.FromSlash(relativePath))
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", relativePath, err)
	}
	return string(data)
}

// TestK3sAdmissionFixtureUsesNamedCallers pins the active admission wiring of
// the optional k3s smoke: named callers via a mounted Secret, a positive
// max-age, a fresh snapshot timestamp, non-empty Pod UID, and the owner versus
// observer terminal-evidence split.
func TestK3sAdmissionFixtureUsesNamedCallers(t *testing.T) {
	manifest := readFixtureFile(t, "experiments/k3s-gpu-smoke/manifests/admission.yaml")
	for _, want := range []string{
		"-auth-config=/etc/admission-auth/callers.json",
		"-max-age=10m",
		"mountPath: /etc/admission-auth",
		"secretName: admission-auth",
	} {
		if !strings.Contains(manifest, want) {
			t.Errorf("experiments/k3s-gpu-smoke/manifests/admission.yaml is missing %q", want)
		}
	}
	if strings.Contains(manifest, "-max-age=0") {
		t.Error("experiments/k3s-gpu-smoke/manifests/admission.yaml still passes -max-age=0")
	}

	script := readFixtureFile(t, "experiments/k3s-gpu-smoke/run.sh")
	for _, want := range []string{
		"Authorization: Bearer",
		"pod_uid",
		"terminal_evidence",
		"evidence_observer",
		"sampled_at_millis",
		"admission-auth",
		`status.allocatable.nvidia\.com/gpu`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("experiments/k3s-gpu-smoke/run.sh is missing %q", want)
		}
	}
	if strings.Contains(script, `allocatable['nvidia.com/gpu']`) {
		t.Error("experiments/k3s-gpu-smoke/run.sh uses the bracket JSONPath that returns empty on newer kubelet output")
	}
	if strings.Contains(script, "date +%s%3N") {
		t.Error("experiments/k3s-gpu-smoke/run.sh uses the portable date N format incorrectly, which can emit nanoseconds instead of milliseconds")
	}
	if !strings.Contains(script, "date +%s%N) / 1000000") {
		t.Error("experiments/k3s-gpu-smoke/run.sh should derive epoch milliseconds from nanoseconds")
	}
}

// TestCombinedDRAFixtureUsesAuthenticatedAdmission pins the active admission
// wiring of the optional combined DRA fixture: named callers via a mounted
// Secret, owner tokens injected into every admission client, authenticated
// status access, observer terminal evidence, and no raw proxy status calls.
func TestCombinedDRAFixtureUsesAuthenticatedAdmission(t *testing.T) {
	script := readFixtureFile(t, "test/e2e/dra/combined.sh")
	for _, want := range []string{
		"-auth-config=/etc/admission-auth/callers.json",
		"evidence_observer",
		"terminal_evidence",
		"Authorization: Bearer $ADMISSION_OWNER_TOKEN",
		"port-forward svc/admission",
		"ADMISSION_OBSERVER_TOKEN",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("test/e2e/dra/combined.sh is missing %q", want)
		}
	}
	if got := strings.Count(script, "name: ADMISSION_TOKEN"); got != 3 {
		t.Errorf("test/e2e/dra/combined.sh has %d ADMISSION_TOKEN env entries, want 3", got)
	}
	if got := strings.Count(script, "-admission-token-env=ADMISSION_TOKEN"); got != 3 {
		t.Errorf("test/e2e/dra/combined.sh has %d -admission-token-env flags, want 3", got)
	}
	for _, raw := range []string{
		"services/http:admission:8081/proxy/status",
		"/proxy/status",
	} {
		if strings.Contains(script, raw) {
			t.Errorf("test/e2e/dra/combined.sh still contains unauthenticated raw status proxy %q", raw)
		}
	}
}

// TestProbeDockerfileCreatesOutputDirectory guards the CUDA probe build: gcc
// cannot write /out/cuda-probe unless the build stage creates /out first.
func TestProbeDockerfileCreatesOutputDirectory(t *testing.T) {
	dockerfile := readFixtureFile(t, "experiments/single-node/Dockerfile.probe")
	if !strings.Contains(dockerfile, "mkdir -p /out") {
		t.Error("experiments/single-node/Dockerfile.probe must create /out before gcc writes the probe binary")
	}
}
