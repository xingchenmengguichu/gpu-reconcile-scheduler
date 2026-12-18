package provenance

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestK3sSmokeSampleDataPinned pins the sanitized sample data and its
// artifactmeta/v1 sidecars for the local single-node k3s GPU smoke.
func TestK3sSmokeSampleDataPinned(t *testing.T) {
	root := repoRoot(t)
	dir := filepath.Join(root, "experiments", "k3s-gpu-smoke", "data")

	wantHashes := map[string]string{
		"gpu.csv":                         "0f626ecc26ae6b914d0787dbf9ef76fb2e0f18c7d4c303d3bc4d37a69495d1b3",
		"snapshot.json":                   "c0bdeb02bb99642fdac15987a33166625cf65e62ab1b4cfc34bd1ddfa574662a",
		"metrics-summary.txt":             "a06874c1a23e79496ea31be9746345be818884bf12bb62a1c54a54d2730676f6",
		"admission-admit-summary.json":    "ff0f3e3d5cbe501b6f6dcc8a2f5500c9e157ef0ada8388860cdb63930e97915c",
		"admission-complete-summary.json": "725265441c07e95b0fbfa65ac7d6f4edbd0755422cdf6adc3b9f621e66e2da77",
	}
	for name, want := range wantHashes {
		artifact := filepath.Join(dir, name)
		if got := artifactSidecarSHA256(t, artifact); got != want {
			t.Errorf("%s: sha256 = %s, want %s", name, got, want)
		}
		sidecar := artifact + ".meta.json"
		values := readArtifactSidecarStrict(t, sidecar)
		rel, err := filepath.Rel(root, artifact)
		if err != nil {
			t.Fatal(err)
		}
		if values["artifact_path"] != filepath.ToSlash(rel) {
			t.Errorf("%s: artifact_path = %q, want %q", name, values["artifact_path"], filepath.ToSlash(rel))
		}
		if values["artifact_sha256"] != want {
			t.Errorf("%s: sidecar sha256 = %s, want %s", name, values["artifact_sha256"], want)
		}
		if values["runner"] != "experiments/k3s-gpu-smoke/run.sh" {
			t.Errorf("%s: runner = %q, want experiments/k3s-gpu-smoke/run.sh", name, values["runner"])
		}
	}

	gpuCSV, err := os.ReadFile(filepath.Join(dir, "gpu.csv"))
	if err != nil {
		t.Fatal(err)
	}
	if string(gpuCSV) != "0, 8188, 2557, 5401\n" {
		t.Errorf("gpu.csv = %q, want the recorded 8188/2557/5401 row", string(gpuCSV))
	}

	var snapshot struct {
		SampledAtMillis int64 `json:"sampled_at_millis"`
		Cards           []struct {
			ID              string `json:"id"`
			Node            string `json:"node"`
			Form            string `json:"form"`
			SliceCount      int    `json:"slice_count"`
			UsedSlices      int    `json:"used_slices"`
			MemoryMiB       int64  `json:"memory_mib"`
			FreeMiB         int64  `json:"free_mib"`
			UsedMiB         int64  `json:"used_mib"`
			SampledAtMillis int64  `json:"sampled_at_millis"`
		} `json:"cards"`
	}
	data, err := os.ReadFile(filepath.Join(dir, "snapshot.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &snapshot); err != nil {
		t.Fatal(err)
	}
	if snapshot.SampledAtMillis != 1797591449135 || len(snapshot.Cards) != 1 {
		t.Fatalf("snapshot header/cards = %d/%d, want 1797591449135/1", snapshot.SampledAtMillis, len(snapshot.Cards))
	}
	card := snapshot.Cards[0]
	if card.ID != "smoke-node/card-0" || card.Node != "smoke-node" || card.Form != "timeslice" ||
		card.SliceCount != 4 || card.UsedSlices != 0 || card.MemoryMiB != 8188 || card.FreeMiB != 5401 ||
		card.UsedMiB != 2557 || card.SampledAtMillis != 1797591449135 {
		t.Errorf("snapshot card = %+v", card)
	}

	metrics, err := os.ReadFile(filepath.Join(dir, "metrics-summary.txt"))
	if err != nil {
		t.Fatal(err)
	}
	metricsText := string(metrics)
	for _, want := range []string{
		`extender_requests_total{method="standard_filter"} 8`,
		`reconcile_decisions_total{card="smoke-node/card-0",decision="admit",node="smoke-node",reason="ok"} 1`,
		`reconcile_decisions_total{card="smoke-node/card-0",decision="reject",node="smoke-node",reason="measured_shortfall"} 7`,
		`feature_enabled{feature="reconcile"} 1`,
		`telemetry_ingest_total{result="ok"} 1`,
	} {
		if !strings.Contains(metricsText, want) {
			t.Errorf("metrics-summary.txt is missing %q", want)
		}
	}

	for _, tc := range []struct {
		file  string
		state string
	}{
		{"admission-admit-summary.json", "active"},
		{"admission-complete-summary.json", "released"},
	} {
		body, err := os.ReadFile(filepath.Join(dir, tc.file))
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{`"id":"lease-1"`, `"state":"` + tc.state + `"`, `"card_id":"smoke-node/card-0"`, `"node":"smoke-node"`, `"memory_mib":1024`} {
			if !strings.Contains(string(body), want) {
				t.Errorf("%s is missing %q", tc.file, want)
			}
		}
	}

	if !strings.HasSuffix(string(mustRead(t, filepath.Join(dir, "gpu.csv"))), "\n") {
		t.Error("gpu.csv should end with a newline")
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// TestK3sSmokeEvidencePinned pins the observed values, the Aliyun mirror
// deviation, and the explicit non-claims in the k3s evidence page.
func TestK3sSmokeEvidencePinned(t *testing.T) {
	root := repoRoot(t)
	path := filepath.Join(root, "evidence", "k3s-gpu-smoke.md")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{
		"## Claim",
		"## Setup",
		"## Result",
		"## Boundary",
		"## Reproduce",
		"v1.35.0+k3s1",
		"RTX 4060 Laptop GPU",
		"8188 MiB",
		"566.24",
		"v0.17.4",
		"3c54348fe5a57e5700e7d8068e7531d2ef2d5f3ccb70c8f6bac0953432527abd",
		"nvidia.com/gpu: 4",
		"0, 8188, 2557, 5401",
		`extender_requests_total{method="standard_filter"} 8`,
		"measured_shortfall",
		"gpu-fit",
		"gpu-too-big",
		"999999",
		"lease-1",
		"active",
		"released",
		"registry.aliyuncs.com/google_containers/kube-scheduler:v1.35.8",
		"sha256:773b2b5775a7f13c6dd9b681ba798d8918e2bd6489b0d69f4c0a74f04bf451dc",
		"single-node engineering smoke",
		"not a real-cluster, MIG, real-OOM, or HA proof",
		"Time-slicing is soft time sharing with no isolation",
		"G-30",
		"G-05",
		"G-16",
		"experiments/k3s-gpu-smoke/run.sh",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("evidence/k3s-gpu-smoke.md is missing %q", want)
		}
	}
	readme, err := os.ReadFile(filepath.Join(root, "experiments", "k3s-gpu-smoke", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"REQUIRE_K3S_GPU",
		"SKIP_EXTENDER_BUILD",
		"GPU_CSV_FILE",
		"artifactmeta/v1",
		"smoke-node/card-0",
		"bash experiments/k3s-gpu-smoke/run.sh",
	} {
		if !strings.Contains(string(readme), want) {
			t.Errorf("experiments/k3s-gpu-smoke/README.md is missing %q", want)
		}
	}
}
