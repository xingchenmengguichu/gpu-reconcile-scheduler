package extender

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

const standardStamp = int64(1_000_000)

func standardSnapshot(t *testing.T, cards []map[string]any) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "snapshot.json")
	writeStandardSnapshot(t, path, cards)
	return path
}

func writeStandardSnapshot(t *testing.T, path string, cards []map[string]any) {
	t.Helper()
	body := map[string]any{"sampled_at_millis": standardStamp, "cards": cards}
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func standardCard(id, node string, usedSlices int, memory, free, used int64) map[string]any {
	return map[string]any{
		"id": id, "node": node, "slice_count": 8, "used_slices": usedSlices,
		"memory_mib": memory, "free_mib": free, "used_mib": used,
		"declared_free_mib": free, "declared_sampled_at_millis": standardStamp,
		"sampled_at_millis": standardStamp,
	}
}

func standardHandler(t *testing.T, path string) *Handler {
	t.Helper()
	h := NewHandler(reconcile.Gate{MarginMiB: 0}, metrics.New())
	h.snapshotPath = path
	return h
}

func postPath(t *testing.T, h http.Handler, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(data))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func gpuPod(name string, slices, memoryMiB int64) map[string]any {
	return map[string]any{
		"metadata": map[string]any{"name": name, "namespace": "default"},
		"spec": map[string]any{
			"containers": []map[string]any{{
				"resources": map[string]any{"requests": map[string]any{
					"nvidia.com/gpu":    slices,
					"nvidia.com/gpumem": memoryMiB,
				}},
			}},
		},
	}
}

func TestStandardFilterByNode(t *testing.T) {
	path := standardSnapshot(t, []map[string]any{
		standardCard("card-q", "node-quiet", 2, 10240, 8192, 2048),
		standardCard("card-n", "node-noisy", 2, 10240, 3072, 7168),
	})
	handler := standardHandler(t, path)
	h := handler.Mux()
	rec := postPath(t, h, "/extender/filter", map[string]any{
		"Pod":       gpuPod("train", 2, 4096),
		"NodeNames": []string{"node-quiet", "node-noisy", "node-nocards"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var result ExtenderFilterResult
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.NodeNames == nil || len(*result.NodeNames) != 1 || (*result.NodeNames)[0] != "node-quiet" {
		t.Fatalf("node names = %v", result.NodeNames)
	}
	if result.FailedNodes["node-noisy"] != reconcile.ReasonMeasuredShortfall {
		t.Fatalf("node-noisy reason = %q", result.FailedNodes["node-noisy"])
	}
	if result.FailedNodes["node-nocards"] != "no_cards" {
		t.Fatalf("node-nocards reason = %q", result.FailedNodes["node-nocards"])
	}
	var metricsText bytes.Buffer
	if err := handler.registry.WritePrometheus(&metricsText); err != nil {
		t.Fatal(err)
	}
	want := `reconcile_decisions_total{card="card-n",decision="reject",node="node-noisy",reason="measured_shortfall"} 1`
	if !strings.Contains(metricsText.String(), want) {
		t.Fatalf("standard filter metrics missing %q:\n%s", want, metricsText.String())
	}
}

func TestStandardFilterKeepsNodeObjects(t *testing.T) {
	path := standardSnapshot(t, []map[string]any{
		standardCard("card-q", "node-quiet", 2, 10240, 8192, 2048),
	})
	h := standardHandler(t, path).Mux()
	rec := postPath(t, h, "/extender/filter", map[string]any{
		"Pod": gpuPod("train", 1, 1024),
		"Nodes": map[string]any{"items": []map[string]any{
			{"metadata": map[string]any{"name": "node-quiet"}, "spec": map[string]any{}},
			{"metadata": map[string]any{"name": "node-nocards"}, "spec": map[string]any{}},
		}},
	})
	var result ExtenderFilterResult
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Nodes == nil || len(result.Nodes.Items) != 1 {
		t.Fatalf("nodes = %+v", result.Nodes)
	}
	var node struct {
		Metadata struct {
			Name string `json:"name"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(result.Nodes.Items[0], &node); err != nil {
		t.Fatal(err)
	}
	if node.Metadata.Name != "node-quiet" {
		t.Fatalf("kept node = %q", node.Metadata.Name)
	}
}

func TestStandardFilterAdmitsNonGPUPod(t *testing.T) {
	h := NewHandler(reconcile.Gate{}, metrics.New()).Mux()
	rec := postPath(t, h, "/extender/filter", map[string]any{
		"Pod": map[string]any{
			"metadata": map[string]any{"name": "web", "namespace": "default"},
			"spec":     map[string]any{"containers": []map[string]any{{}}},
		},
		"NodeNames": []string{"node-a", "node-b"},
	})
	var result ExtenderFilterResult
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.NodeNames == nil || len(*result.NodeNames) != 2 {
		t.Fatalf("non-GPU pod should be admitted on every node: %+v", result)
	}
	if result.Error != "" {
		t.Fatalf("error = %q", result.Error)
	}
}

func TestStandardPrioritizeSensitivePrefersQuietNode(t *testing.T) {
	path := standardSnapshot(t, []map[string]any{
		standardCard("card-q", "node-quiet", 2, 10240, 8192, 2048),
		standardCard("card-n", "node-noisy", 2, 10240, 5120, 5120),
	})
	h := standardHandler(t, path).Mux()
	pod := gpuPod("infer", 2, 2048)
	pod["metadata"].(map[string]any)["annotations"] = map[string]string{AnnotationSensitive: "true"}
	rec := postPath(t, h, "/extender/prioritize", map[string]any{
		"Pod":       pod,
		"NodeNames": []string{"node-quiet", "node-noisy"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var scores HostPriorityList
	if err := json.Unmarshal(rec.Body.Bytes(), &scores); err != nil {
		t.Fatal(err)
	}
	if len(scores) != 2 {
		t.Fatalf("scores = %+v", scores)
	}
	if scores[0].Host != "node-quiet" || scores[0].Score <= scores[1].Score {
		t.Fatalf("quiet node should rank first: %+v", scores)
	}
	for _, score := range scores {
		if score.Score < 0 || score.Score > MaxExtenderPriority {
			t.Fatalf("score %d outside 0..%d", score.Score, MaxExtenderPriority)
		}
	}
}

func TestStandardPreemptFiltersOnlyKnownVictims(t *testing.T) {
	path := standardSnapshot(t, []map[string]any{
		standardCard("card-q", "node-quiet", 2, 10240, 8192, 2048),
		standardCard("card-n", "node-noisy", 6, 10240, 3072, 7168),
		standardCard("card-f", "node-full", 7, 10240, 1024, 9216),
	})
	h := standardHandler(t, path).Mux()
	victim := func(name, card string, slices, memory int64) map[string]any {
		pod := gpuPod(name, slices, memory)
		pod["metadata"].(map[string]any)["uid"] = name + "-uid"
		pod["metadata"].(map[string]any)["annotations"] = map[string]string{AnnotationCard: card}
		return pod
	}
	rec := postPath(t, h, "/extender/preempt", map[string]any{
		"Pod": gpuPod("train", 2, 4096),
		"NodeNameToVictims": map[string]any{
			"node-noisy": map[string]any{"Pods": []map[string]any{
				victim("noisy-victim", "card-n", 4, 2048),
			}},
			"node-full": map[string]any{"Pods": []map[string]any{
				victim("small-victim", "card-f", 1, 512),
			}},
			"node-quiet": map[string]any{"Pods": []map[string]any{
				victim("unplaced-victim", "unknown-card", 1, 512),
			}},
		},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var result ExtenderPreemptionResult
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if _, ok := result.NodeNameToMetaVictims["node-noisy"]; !ok {
		t.Fatalf("noisy node should stay after its victim is counted: %+v", result.NodeNameToMetaVictims)
	}
	if _, ok := result.NodeNameToMetaVictims["node-full"]; ok {
		t.Fatalf("node-full cannot fit even after preemption: %+v", result.NodeNameToMetaVictims)
	}
	if _, ok := result.NodeNameToMetaVictims["node-quiet"]; !ok {
		t.Fatalf("unknown victim placement should pass through: %+v", result.NodeNameToMetaVictims)
	}
}

func TestStandardPreemptPassesMetaVictims(t *testing.T) {
	h := standardHandler(t, standardSnapshot(t, []map[string]any{
		standardCard("card-q", "node-a", 2, 10240, 8192, 2048),
	})).Mux()
	rec := postPath(t, h, "/extender/preempt", map[string]any{
		"Pod": gpuPod("train", 1, 1024),
		"NodeNameToMetaVictims": map[string]any{
			"node-a": map[string]any{"Pods": []map[string]any{{"UID": "victim-1"}}, "NumPDBViolations": 0},
		},
	})
	var result ExtenderPreemptionResult
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if _, ok := result.NodeNameToMetaVictims["node-a"]; !ok {
		t.Fatalf("meta victims cannot be placed by card and must pass through: %+v", result)
	}
}

func TestStandardFilterRejectsMilliGPU(t *testing.T) {
	path := standardSnapshot(t, []map[string]any{
		standardCard("card-q", "node-quiet", 2, 10240, 8192, 2048),
	})
	h := standardHandler(t, path).Mux()
	pod := gpuPod("bad", 1, 1024)
	pod["spec"].(map[string]any)["containers"] = []map[string]any{{
		"resources": map[string]any{"requests": map[string]any{"nvidia.com/gpu": "500m"}},
	}}
	rec := postPath(t, h, "/extender/filter", map[string]any{
		"Pod":       pod,
		"NodeNames": []string{"node-quiet"},
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestStandardFilterWithoutSnapshotReportsError(t *testing.T) {
	handler := NewHandler(reconcile.Gate{}, metrics.New())
	h := handler.Mux()
	rec := postPath(t, h, "/extender/filter", map[string]any{
		"Pod":       gpuPod("train", 1, 1024),
		"NodeNames": []string{"node-a"},
	})
	var result ExtenderFilterResult
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Error == "" {
		t.Fatal("a GPU request without a snapshot must report an error")
	}
	var metricsText bytes.Buffer
	if err := handler.registry.WritePrometheus(&metricsText); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(metricsText.String(), `extender_errors_total{method="standard_filter"} 1`) {
		t.Fatalf("logical filter error was not counted:\n%s", metricsText.String())
	}
}

func TestExtenderPodAnnotationOverrides(t *testing.T) {
	pod := ExtenderPod{}
	pod.Metadata.Name = "p"
	pod.Metadata.Namespace = "ns"
	pod.Metadata.Annotations = map[string]string{
		AnnotationSlices:    "3",
		AnnotationMemoryMiB: "2048",
		AnnotationSensitive: "true",
		AnnotationTenant:    "team-a",
	}
	parsed, err := extenderPod(&pod)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.ID != "ns/p" || parsed.Slices != 3 || parsed.MemoryMiB != 2048 || !parsed.Sensitive || parsed.Tenant != "team-a" {
		t.Fatalf("unexpected pod: %+v", parsed)
	}
}

func TestStandardCatalogMergesDirectory(t *testing.T) {
	dir := t.TempDir()
	writeStandardSnapshot(t, filepath.Join(dir, "node-a.json"), []map[string]any{
		standardCard("card-a", "node-a", 0, 10240, 10240, 0),
	})
	writeStandardSnapshot(t, filepath.Join(dir, "node-b.json"), []map[string]any{
		standardCard("card-b", "node-b", 0, 10240, 10240, 0),
	})
	h := NewHandler(reconcile.Gate{}, metrics.New())
	h.snapshotDir = dir
	rec := postPath(t, h.Mux(), "/extender/filter", map[string]any{
		"Pod":       gpuPod("train", 1, 1024),
		"NodeNames": []string{"node-a", "node-b"},
	})
	var result ExtenderFilterResult
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.NodeNames == nil || len(*result.NodeNames) != 2 {
		t.Fatalf("both node snapshots should be merged: %+v", result)
	}
}

func TestStandardCatalogMergesNodeQualifiedDuplicateIndexes(t *testing.T) {
	dir := t.TempDir()
	writeStandardSnapshot(t, filepath.Join(dir, "node-a.json"), []map[string]any{
		standardCard("node-a/card-0", "node-a", 0, 10240, 10240, 0),
	})
	writeStandardSnapshot(t, filepath.Join(dir, "node-b.json"), []map[string]any{
		standardCard("node-b/card-0", "node-b", 0, 10240, 10240, 0),
	})
	h := NewHandler(reconcile.Gate{}, metrics.New())
	h.snapshotDir = dir
	rec := postPath(t, h.Mux(), "/extender/filter", map[string]any{
		"Pod":       gpuPod("train", 1, 1024),
		"NodeNames": []string{"node-a", "node-b"},
	})
	var result ExtenderFilterResult
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Error != "" || result.NodeNames == nil || len(*result.NodeNames) != 2 {
		t.Fatalf("node-qualified same-index cards should merge: %+v", result)
	}
}

func TestStandardCatalogRejectsDuplicateCardAcrossFiles(t *testing.T) {
	dir := t.TempDir()
	writeStandardSnapshot(t, filepath.Join(dir, "a.json"), []map[string]any{
		standardCard("card-a", "node-a", 0, 10240, 10240, 0),
	})
	writeStandardSnapshot(t, filepath.Join(dir, "b.json"), []map[string]any{
		standardCard("card-a", "node-b", 0, 10240, 10240, 0),
	})
	h := NewHandler(reconcile.Gate{}, metrics.New())
	h.snapshotDir = dir
	rec := postPath(t, h.Mux(), "/extender/filter", map[string]any{
		"Pod":       gpuPod("train", 1, 1024),
		"NodeNames": []string{"node-a", "node-b"},
	})
	var result ExtenderFilterResult
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Error == "" {
		t.Fatal("a duplicate card across snapshot files must be an error")
	}
}

func TestReadyChecksTelemetrySource(t *testing.T) {
	ready := func(h *Handler) int {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
		rec := httptest.NewRecorder()
		h.Mux().ServeHTTP(rec, req)
		return rec.Code
	}
	if code := ready(NewHandler(reconcile.Gate{}, metrics.New())); code != http.StatusOK {
		t.Fatalf("card-only handler ready status = %d", code)
	}
	missing := NewHandler(reconcile.Gate{}, metrics.New())
	missing.snapshotPath = filepath.Join(t.TempDir(), "missing.json")
	if code := ready(missing); code != http.StatusServiceUnavailable {
		t.Fatalf("missing snapshot ready status = %d, want 503", code)
	}
	good := NewHandler(reconcile.Gate{}, metrics.New())
	good.snapshotPath = standardSnapshot(t, []map[string]any{
		standardCard("card-a", "node-a", 0, 10240, 10240, 0),
	})
	if code := ready(good); code != http.StatusOK {
		t.Fatalf("valid snapshot ready status = %d", code)
	}
}

func TestReadyRequiresTelemetry(t *testing.T) {
	ready := func(h *Handler) int {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
		rec := httptest.NewRecorder()
		h.Mux().ServeHTTP(rec, req)
		return rec.Code
	}
	h := NewHandler(reconcile.Gate{}, metrics.New())
	h.requireTelemetry = true
	if code := ready(h); code != http.StatusServiceUnavailable {
		t.Fatalf("no source ready status = %d, want 503", code)
	}
	h.snapshotPath = standardSnapshot(t, []map[string]any{
		standardCard("card-a", "node-a", 0, 10240, 10240, 0),
	})
	if code := ready(h); code != http.StatusOK {
		t.Fatalf("configured source ready status = %d, want 200", code)
	}
}

func TestReadyRejectsEmptyNode(t *testing.T) {
	h := NewHandler(reconcile.Gate{}, metrics.New())
	h.snapshotPath = standardSnapshot(t, []map[string]any{
		standardCard("card-a", "", 0, 10240, 10240, 0),
	})
	req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	rec := httptest.NewRecorder()
	h.Mux().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("empty-node snapshot ready status = %d, want 503", rec.Code)
	}
}

func writeTimedSnapshot(t *testing.T, cards []map[string]any, sampledAt int64) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "snapshot.json")
	body := map[string]any{"sampled_at_millis": sampledAt, "cards": cards}
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func readyStatus(t *testing.T, h *Handler) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	rec := httptest.NewRecorder()
	h.Mux().ServeHTTP(rec, req)
	return rec
}

func TestReadyRejectsStaleSnapshotUnderMaxAge(t *testing.T) {
	path := standardSnapshot(t, []map[string]any{
		standardCard("card-a", "node-a", 0, 10240, 10240, 0),
	})
	h := NewHandler(reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000}, metrics.New())
	h.snapshotPath = path
	rec := readyStatus(t, h)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("stale snapshot ready status = %d, want 503", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "stale") {
		t.Fatalf("stale ready body = %q, want stale explanation", rec.Body.String())
	}
	// The same snapshot must reject every node as stale in the filter path.
	filterRec := postPath(t, h.Mux(), "/extender/filter", map[string]any{
		"Pod":       gpuPod("train", 1, 1024),
		"NodeNames": []string{"node-a"},
	})
	var result ExtenderFilterResult
	if err := json.Unmarshal(filterRec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.FailedNodes["node-a"] != reconcile.ReasonStale {
		t.Fatalf("filter reason = %q, want %q", result.FailedNodes["node-a"], reconcile.ReasonStale)
	}
}

func TestReadyAcceptsFreshSnapshotUnderMaxAge(t *testing.T) {
	now := time.Now().UnixMilli()
	card := standardCard("card-a", "node-a", 0, 10240, 10240, 0)
	card["sampled_at_millis"] = now
	path := writeTimedSnapshot(t, []map[string]any{card}, now)
	h := NewHandler(reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 10_000}, metrics.New())
	h.snapshotPath = path
	if rec := readyStatus(t, h); rec.Code != http.StatusOK {
		t.Fatalf("fresh snapshot ready status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

func TestCardStaleForGateDisabledBypassesStaleness(t *testing.T) {
	const now = int64(10_000)
	cases := []struct {
		name string
		card model.Card
		gate reconcile.Gate
		want bool
	}{
		{"disabled stale flag", model.Card{Stale: true}, reconcile.Gate{Disabled: true}, false},
		{"disabled old", model.Card{MeasuredAtMillis: 1}, reconcile.Gate{Disabled: true, MaxAgeMillis: 100, NowMillis: now}, false},
		{"disabled future", model.Card{MeasuredAtMillis: now + 100}, reconcile.Gate{Disabled: true, MaxAgeMillis: 100, NowMillis: now}, false},
		{"enabled stale flag", model.Card{Stale: true}, reconcile.Gate{NowMillis: now}, true},
		{"enabled old", model.Card{MeasuredAtMillis: 1}, reconcile.Gate{MaxAgeMillis: 100, NowMillis: now}, true},
		{"enabled boundary fresh", model.Card{MeasuredAtMillis: now - 100}, reconcile.Gate{MaxAgeMillis: 100, NowMillis: now}, false},
		{"enabled future", model.Card{MeasuredAtMillis: now + 1}, reconcile.Gate{MaxAgeMillis: 100, NowMillis: now}, true},
		{"enabled max age without now", model.Card{MeasuredAtMillis: now}, reconcile.Gate{MaxAgeMillis: 100}, true},
		{"enabled no max age missing timestamp", model.Card{}, reconcile.Gate{NowMillis: now}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := cardStaleForGate(tc.card, tc.gate); got != tc.want {
				t.Fatalf("cardStaleForGate = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestReadyDisabledGateBypassesAgeAndStaleGauge(t *testing.T) {
	now := time.Now().UnixMilli()
	for _, tc := range []struct {
		name  string
		stamp int64
	}{
		{"old", now - 60_000},
		{"future", now + 60_000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			card := standardCard("card-a", "node-a", 0, 10240, 10240, 0)
			card["sampled_at_millis"] = tc.stamp
			path := writeTimedSnapshot(t, []map[string]any{card}, tc.stamp)
			h := NewHandler(reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000, Disabled: true}, metrics.New())
			h.snapshotPath = path
			if rec := readyStatus(t, h); rec.Code != http.StatusOK {
				t.Fatalf("ready status = %d, want 200: %s", rec.Code, rec.Body.String())
			}
			rec := postPath(t, h.Mux(), "/extender/filter", map[string]any{
				"Pod":       gpuPod("train", 1, 1024),
				"NodeNames": []string{"node-a"},
			})
			var result ExtenderFilterResult
			if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if result.NodeNames == nil || len(*result.NodeNames) != 1 || (*result.NodeNames)[0] != "node-a" {
				t.Fatalf("disabled gate filter = %+v, want node-a admitted", result)
			}
			var metricsText bytes.Buffer
			if err := h.registry.WritePrometheus(&metricsText); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(metricsText.String(), `directory_stale_cards{card="card-a",node="node-a"} 0`) {
				t.Fatalf("disabled gate stale gauge was not aligned with decisions:\n%s", metricsText.String())
			}
		})
	}
}

func TestReadyRequiresAtLeastOneFreshEligibleCard(t *testing.T) {
	now := time.Now().UnixMilli()
	old := now - 60_000
	staleCard := func(id, node string) map[string]any {
		card := standardCard(id, node, 0, 10240, 10240, 0)
		card["sampled_at_millis"] = old
		return card
	}
	stalePath := writeTimedSnapshot(t, []map[string]any{
		staleCard("card-a", "node-a"),
		staleCard("card-b", "node-b"),
	}, old)
	h := NewHandler(reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000}, metrics.New())
	h.snapshotPath = stalePath
	rec := readyStatus(t, h)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "stale") {
		t.Fatalf("stale-only ready = %d %q, want 503 stale", rec.Code, rec.Body.String())
	}

	fresh := standardCard("card-b", "node-b", 0, 10240, 10240, 0)
	fresh["sampled_at_millis"] = now
	mixedPath := writeTimedSnapshot(t, []map[string]any{staleCard("card-a", "node-a"), fresh}, now)
	h.snapshotPath = mixedPath
	if rec := readyStatus(t, h); rec.Code != http.StatusOK {
		t.Fatalf("mixed fresh/stale ready = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

func TestReadyRejectsFutureSnapshotUnderMaxAge(t *testing.T) {
	future := time.Now().Add(time.Minute).UnixMilli()
	card := standardCard("card-a", "node-a", 0, 10240, 10240, 0)
	card["sampled_at_millis"] = future
	path := writeTimedSnapshot(t, []map[string]any{card}, future)
	h := NewHandler(reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 10_000}, metrics.New())
	h.snapshotPath = path
	if rec := readyStatus(t, h); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("future snapshot ready status = %d, want 503", rec.Code)
	}
}

func TestStandardPreemptPassesThroughPartialVictimPlacement(t *testing.T) {
	path := standardSnapshot(t, []map[string]any{
		standardCard("card-x", "node-a", 0, 10240, 1024, 9216),
	})
	h := standardHandler(t, path).Mux()
	annotated := gpuPod("annotated", 1, 1024)
	annotated["metadata"].(map[string]any)["uid"] = "annotated-uid"
	annotated["metadata"].(map[string]any)["annotations"] = map[string]string{AnnotationCard: "card-x"}
	unannotated := gpuPod("unannotated", 1, 4096)
	unannotated["metadata"].(map[string]any)["uid"] = "unannotated-uid"
	rec := postPath(t, h, "/extender/preempt", map[string]any{
		"Pod": gpuPod("train", 1, 4096),
		"NodeNameToVictims": map[string]any{
			"node-a": map[string]any{"Pods": []map[string]any{annotated, unannotated}},
		},
	})
	var result ExtenderPreemptionResult
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if _, ok := result.NodeNameToMetaVictims["node-a"]; !ok {
		t.Fatalf("partial victim placement must pass through, got %+v", result.NodeNameToMetaVictims)
	}
}

func TestStandardCatalogCacheInvalidates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "snapshot.json")
	writeStandardSnapshot(t, path, []map[string]any{
		standardCard("card-a", "node-a", 0, 10240, 10240, 0),
	})
	handler := standardHandler(t, path)
	mux := handler.Mux()
	request := func() *[]string {
		rec := postPath(t, mux, "/extender/filter", map[string]any{
			"Pod":       gpuPod("train", 1, 1024),
			"NodeNames": []string{"node-a", "node-b"},
		})
		var result ExtenderFilterResult
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result.NodeNames
	}
	if names := request(); names == nil || len(*names) != 1 {
		t.Fatalf("first filter nodes = %v", names)
	}
	writeStandardSnapshot(t, path, []map[string]any{
		standardCard("card-a", "node-a", 0, 10240, 10240, 0),
		standardCard("card-b", "node-b", 0, 10240, 10240, 0),
	})
	if names := request(); names == nil || len(*names) != 2 {
		t.Fatalf("cache did not invalidate after the snapshot changed: %v", names)
	}
}

func TestStandardCatalogCacheInvalidatesSameSizeSameMtimeRewrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "snapshot.json")
	writeStandardSnapshot(t, path, []map[string]any{
		standardCard("card-a", "node-a", 0, 10240, 10240, 0),
	})
	first, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	modTime := info.ModTime()
	handler := standardHandler(t, path)
	mux := handler.Mux()
	request := func() *[]string {
		rec := postPath(t, mux, "/extender/filter", map[string]any{
			"Pod":       gpuPod("large", 1, 12000),
			"NodeNames": []string{"node-a"},
		})
		var result ExtenderFilterResult
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result.NodeNames
	}
	if names := request(); names != nil && len(*names) != 0 {
		t.Fatalf("initial filter admitted the node: %v", names)
	}
	writeStandardSnapshot(t, path, []map[string]any{
		standardCard("card-a", "node-a", 0, 20480, 20480, 0),
	})
	second, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != len(second) {
		t.Fatalf("fixture rewrite changed file size: %d -> %d", len(first), len(second))
	}
	if err := os.Chtimes(path, modTime, modTime); err != nil {
		t.Fatal(err)
	}
	restored, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !restored.ModTime().Equal(modTime) {
		t.Fatalf("fixture did not restore mtime: %v vs %v", restored.ModTime(), modTime)
	}
	if names := request(); names == nil || len(*names) != 1 || (*names)[0] != "node-a" {
		t.Fatalf("cache did not invalidate after same-size same-mtime rewrite: %v", names)
	}
}

func TestStandardPreemptUsesInventory(t *testing.T) {
	path := standardSnapshot(t, []map[string]any{
		standardCard("card-x", "node-a", 0, 10240, 1024, 9216),
	})
	writeInventory := func(memory int64, uid string) string {
		file := filepath.Join(t.TempDir(), "inventory.json")
		data, err := json.Marshal(map[string]any{
			"sampled_at_millis": standardStamp,
			"pods": []map[string]any{
				{"uid": uid, "card": "card-x", "slices": 1, "memory_mib": memory},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return file
	}
	request := func(uid string) ExtenderPreemptionResult {
		h := standardHandler(t, path)
		h.inventoryPath = writeInventory(1024, "v1")
		if uid != "v1" {
			h.inventoryPath = writeInventory(1024, uid)
		}
		rec := postPath(t, h.Mux(), "/extender/preempt", map[string]any{
			"Pod": gpuPod("train", 1, 4096),
			"NodeNameToMetaVictims": map[string]any{
				"node-a": map[string]any{"Pods": []map[string]any{{"UID": "v1"}}},
			},
		})
		var result ExtenderPreemptionResult
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}

	if _, ok := request("v1").NodeNameToMetaVictims["node-a"]; ok {
		t.Fatal("inventory says the victim releases 1024 MiB, which cannot fit 4096 MiB")
	}
	h := standardHandler(t, path)
	h.inventoryPath = writeInventory(4096, "v1")
	rec := postPath(t, h.Mux(), "/extender/preempt", map[string]any{
		"Pod": gpuPod("train", 1, 4096),
		"NodeNameToMetaVictims": map[string]any{
			"node-a": map[string]any{"Pods": []map[string]any{{"UID": "v1"}}},
		},
	})
	var result ExtenderPreemptionResult
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if _, ok := result.NodeNameToMetaVictims["node-a"]; !ok {
		t.Fatal("inventory says the victim releases enough memory; node should stay")
	}
	if _, ok := request("unknown").NodeNameToMetaVictims["node-a"]; !ok {
		t.Fatal("a missing inventory UID must pass through")
	}
}

func TestMetaVictimsByCardDeduplicatesUIDs(t *testing.T) {
	inventory := map[string]inventoryEntry{
		"v1": {cardID: "card-x", pod: model.Pod{ID: "v1", Slices: 1, MemoryMiB: 1024}},
	}
	grouped, complete := metaVictimsByCard(&MetaVictims{
		Pods: []*MetaPod{{UID: "v1"}, {UID: "v1"}},
	}, inventory)
	if !complete {
		t.Fatal("a duplicate UID should not make the view incomplete")
	}
	if got := len(grouped["card-x"]); got != 1 {
		t.Fatalf("grouped victims = %d, want 1", got)
	}
}

func TestVictimsByCardDeduplicatesUIDs(t *testing.T) {
	victim := &ExtenderPod{}
	victim.Metadata.Name = "victim"
	victim.Metadata.UID = "v1"
	victim.Metadata.Annotations = map[string]string{AnnotationCard: "card-x"}

	grouped, complete, err := victimsByCard(&Victims{Pods: []*ExtenderPod{victim, victim}})
	if err != nil {
		t.Fatal(err)
	}
	if !complete {
		t.Fatal("a duplicate UID should not make the view incomplete")
	}
	if got := len(grouped["card-x"]); got != 1 {
		t.Fatalf("grouped victims = %d, want 1", got)
	}
}

func TestEvaluateVictimCardsRejectsOversizedVictim(t *testing.T) {
	h := NewHandler(reconcile.Gate{}, metrics.New())
	cards := map[string]model.Card{
		"card-x": {
			ID: "card-x", MemoryMiB: 8192, SliceCount: 8,
			DeclaredFreeMiB: 1024, MeasuredFreeMiB: 1024, MeasuredUsedMiB: 7168,
		},
	}
	known, feasible := h.evaluateVictimCards(
		map[string][]model.Pod{"card-x": {{ID: "v1", MemoryMiB: 1 << 40, Slices: 1}}},
		model.Pod{ID: "p", Slices: 1, MemoryMiB: 1024},
		cards,
		reconcile.Gate{},
	)
	if known || feasible {
		t.Fatalf("an oversized victim should pass through, known=%v feasible=%v", known, feasible)
	}
}

func TestEvaluateVictimCardsRejectsMalformedVictimOrCard(t *testing.T) {
	h := NewHandler(reconcile.Gate{}, metrics.New())
	goodCard := model.Card{
		ID: "card-x", MemoryMiB: 8192, SliceCount: 8,
		DeclaredFreeMiB: 1024, MeasuredFreeMiB: 1024, MeasuredUsedMiB: 7168,
	}
	pod := model.Pod{ID: "p", Slices: 1, MemoryMiB: 1024}
	cases := []struct {
		name   string
		victim model.Pod
		card   model.Card
		pod    model.Pod
	}{
		{"negative victim slices", model.Pod{ID: "v", Slices: -1, MemoryMiB: 1024}, goodCard, pod},
		{"negative victim memory", model.Pod{ID: "v", Slices: 1, MemoryMiB: -1}, goodCard, pod},
		{"negative pod", model.Pod{ID: "v", Slices: 1, MemoryMiB: 1024}, goodCard, model.Pod{ID: "p", Slices: -1}},
		{"malformed card free above total", model.Pod{ID: "v", Slices: 1, MemoryMiB: 1024}, func() model.Card {
			card := goodCard
			card.MeasuredFreeMiB = 9000
			return card
		}(), pod},
		{"inconsistent measured split", model.Pod{ID: "v", Slices: 1, MemoryMiB: 1024}, func() model.Card {
			card := goodCard
			card.MeasuredUsedMiB = 8000 // free 1024 + used 8000 > 8192
			return card
		}(), pod},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			known, feasible := h.evaluateVictimCards(
				map[string][]model.Pod{"card-x": {tc.victim}},
				tc.pod,
				map[string]model.Card{"card-x": tc.card},
				reconcile.Gate{},
			)
			if known || feasible {
				t.Fatalf("malformed preempt input accepted: known=%v feasible=%v", known, feasible)
			}
		})
	}
}

func TestStandardPreemptPassesThroughMalformedSnapshotCard(t *testing.T) {
	// A card with free > total is marked stale by telemetry.ParseSnapshot but
	// still parsed; with the snapshot catalog the preempt path must not use it
	// to drop a node.
	bad := standardCard("card-x", "node-a", 0, 10240, 20000, 0)
	path := standardSnapshot(t, []map[string]any{bad})
	h := NewHandler(reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000}, metrics.New())
	h.snapshotPath = path
	victim := gpuPod("victim", 1, 1024)
	victim["metadata"].(map[string]any)["uid"] = "v1"
	victim["metadata"].(map[string]any)["annotations"] = map[string]string{AnnotationCard: "card-x"}
	rec := postPath(t, h.Mux(), "/extender/preempt", map[string]any{
		"Pod": gpuPod("train", 1, 4096),
		"NodeNameToVictims": map[string]any{
			"node-a": map[string]any{"Pods": []map[string]any{victim}},
		},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("preempt status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var result ExtenderPreemptionResult
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if _, ok := result.NodeNameToMetaVictims["node-a"]; !ok {
		t.Fatalf("malformed card should pass through preempt: %+v", result.NodeNameToMetaVictims)
	}
}

func TestExtenderPodUsesInitContainerMaximum(t *testing.T) {
	container := func(gpu, memory string) ExtenderContainer {
		var c ExtenderContainer
		c.Resources.Requests = map[string]json.RawMessage{
			resourceGPU:          json.RawMessage(gpu),
			resourceGPUMemoryMiB: json.RawMessage(memory),
		}
		return c
	}
	pod := ExtenderPod{}
	pod.Metadata.Name = "init-heavy"
	pod.Spec.InitContainers = []ExtenderContainer{container("2", "4096")}
	pod.Spec.Containers = []ExtenderContainer{container("1", "1024")}
	parsed, err := extenderPod(&pod)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Slices != 2 || parsed.MemoryMiB != 4096 {
		t.Fatalf("init request was ignored: %+v", parsed)
	}

	pod.Spec.InitContainers = []ExtenderContainer{container("1", "1024")}
	pod.Spec.Containers = []ExtenderContainer{container("1", "1024"), container("1", "1024")}
	parsed, err = extenderPod(&pod)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Slices != 2 || parsed.MemoryMiB != 2048 {
		t.Fatalf("app sum should win when it is larger: %+v", parsed)
	}
}

func TestStandardPreemptCountsInventoryErrors(t *testing.T) {
	path := standardSnapshot(t, []map[string]any{
		standardCard("card-x", "node-a", 0, 10240, 1024, 9216),
	})
	handler := standardHandler(t, path)
	badInventory := filepath.Join(t.TempDir(), "inventory.json")
	if err := os.WriteFile(badInventory, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	handler.inventoryPath = badInventory
	rec := postPath(t, handler.Mux(), "/extender/preempt", map[string]any{
		"Pod": gpuPod("train", 1, 4096),
		"NodeNameToMetaVictims": map[string]any{
			"node-a": map[string]any{"Pods": []map[string]any{{"UID": "v1"}}},
		},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var result ExtenderPreemptionResult
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if _, ok := result.NodeNameToMetaVictims["node-a"]; !ok {
		t.Fatal("an unreadable inventory must still pass meta victims through")
	}
	var metricsText bytes.Buffer
	if err := handler.registry.WritePrometheus(&metricsText); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(metricsText.String(), "inventory_load_errors_total 1") {
		t.Fatalf("inventory error was not counted:\n%s", metricsText.String())
	}
}

func TestExtenderPodPassesThroughResourceClaims(t *testing.T) {
	var pod ExtenderPod
	if err := json.Unmarshal([]byte(`{"metadata":{"name":"dra-pod"},"spec":{"resourceClaims":[{"name":"gpu"}]}}`), &pod); err != nil {
		t.Fatal(err)
	}
	if _, err := extenderPod(&pod); !errors.Is(err, errUnmanagedPod) || !strings.Contains(err.Error(), "resourceClaims") {
		t.Fatalf("pod-level ResourceClaims error = %v, want unmanaged", err)
	}

	path := standardSnapshot(t, []map[string]any{
		standardCard("card-q", "node-quiet", 2, 10240, 8192, 2048),
	})
	h := standardHandler(t, path).Mux()
	draPod := map[string]any{
		"metadata": map[string]any{"name": "dra-pod", "namespace": "default"},
		"spec": map[string]any{
			"containers": []map[string]any{{
				"resources": map[string]any{"claims": []map[string]any{{"name": "gpu"}}},
			}},
		},
	}
	rec := postPath(t, h, "/extender/filter", map[string]any{
		"Pod": draPod, "NodeNames": []string{"node-quiet"},
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"node-quiet"`) {
		t.Fatalf("filter status = %d, body = %s; want pass-through", rec.Code, rec.Body.String())
	}
	rec = postPath(t, h, "/extender/prioritize", map[string]any{
		"Pod": draPod, "NodeNames": []string{"node-quiet"},
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"Host":"node-quiet"`) {
		t.Fatalf("prioritize status = %d, body = %s; want pass-through", rec.Code, rec.Body.String())
	}
	rec = postPath(t, h, "/extender/preempt", map[string]any{
		"Pod": draPod,
		"NodeNameToMetaVictims": map[string]any{
			"node-quiet": map[string]any{"Pods": []map[string]any{{"UID": "victim-1"}}},
		},
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"node-quiet"`) ||
		!strings.Contains(rec.Body.String(), `"victim-1"`) {
		t.Fatalf("preempt status = %d, body = %s; want pass-through", rec.Code, rec.Body.String())
	}
}

func TestStandardCatalogConcurrentReloads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "snapshot.json")
	writeStandardSnapshot(t, path, []map[string]any{
		standardCard("card-a", "node-a", 0, 10240, 10240, 0),
	})
	handler := standardHandler(t, path)
	writeAtomic := func(cards []map[string]any) {
		body := map[string]any{"sampled_at_millis": standardStamp, "cards": cards}
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, data, 0o600); err != nil {
			t.Fatal(err)
		}
		var renameErr error
		for attempt := 0; attempt < 100; attempt++ {
			renameErr = os.Rename(tmp, path)
			if renameErr == nil {
				break
			}
			time.Sleep(time.Millisecond)
		}
		if renameErr != nil {
			t.Fatal(renameErr)
		}
	}
	errCh := make(chan string, 8)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				cards, err := handler.standardCatalog()
				if err != nil {
					errCh <- err.Error()
					return
				}
				if len(cards) != 1 {
					errCh <- fmt.Sprintf("catalog has %d nodes", len(cards))
					return
				}
			}
		}()
	}
	for j := 0; j < 100; j++ {
		node := "node-a"
		card := "card-a"
		if j%2 == 1 {
			node, card = "node-b", "card-b"
		}
		writeAtomic([]map[string]any{standardCard(card, node, 0, 10240, 10240, 0)})
	}
	wg.Wait()
	close(errCh)
	for msg := range errCh {
		t.Fatal(msg)
	}
	writeAtomic([]map[string]any{standardCard("card-c", "node-c", 0, 10240, 10240, 0)})
	cards, err := handler.standardCatalog()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cards["node-c"]; !ok || len(cards) != 1 {
		t.Fatalf("cache did not converge on the last snapshot: %+v", cards)
	}
}

func TestExtenderPodSidecarAndOverheadMatchKubernetes(t *testing.T) {
	var pod ExtenderPod
	if err := json.Unmarshal([]byte(`{
		"metadata":{"name":"sidecar","namespace":"default"},
		"spec":{
			"containers":[{"resources":{"requests":{"nvidia.com/gpu":"1","nvidia.com/gpumem":"1024"}}}],
			"initContainers":[
				{"restartPolicy":"Always","resources":{"requests":{"nvidia.com/gpu":"1","nvidia.com/gpumem":"1024"}}},
				{"resources":{"requests":{"nvidia.com/gpu":"3","nvidia.com/gpumem":"4096"}}}
			],
			"overhead":{"nvidia.com/gpu":"1","nvidia.com/gpumem":"512"}
		}
	}`), &pod); err != nil {
		t.Fatal(err)
	}
	got, err := extenderPod(&pod)
	if err != nil {
		t.Fatal(err)
	}
	if got.Slices != 5 || got.MemoryMiB != 5632 {
		t.Fatalf("sidecar/overhead conversion = %+v, want slices 5 and memory 5632", got)
	}

	pod.Spec.InitContainers = pod.Spec.InitContainers[:1]
	pod.Spec.Overhead = nil
	got, err = extenderPod(&pod)
	if err != nil {
		t.Fatal(err)
	}
	if got.Slices != 2 || got.MemoryMiB != 2048 {
		t.Fatalf("sidecar conversion = %+v, want slices 2 and memory 2048", got)
	}
}

func TestExtenderPodRejectsAnnotationsBelowRequested(t *testing.T) {
	for _, tc := range []struct {
		name       string
		annotation map[string]string
		wantErr    bool
	}{
		{"zero slices", map[string]string{AnnotationSlices: "0"}, true},
		{"lower slices", map[string]string{AnnotationSlices: "1"}, true},
		{"zero memory", map[string]string{AnnotationMemoryMiB: "0"}, true},
		{"lower memory", map[string]string{AnnotationMemoryMiB: "1024"}, true},
		{"raising", map[string]string{AnnotationSlices: "3", AnnotationMemoryMiB: "4096"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pod := ExtenderPod{}
			pod.Metadata.Name = "annotations"
			pod.Metadata.Namespace = "default"
			pod.Metadata.Annotations = tc.annotation
			pod.Spec.Containers = []ExtenderContainer{{
				Resources: struct {
					Requests map[string]json.RawMessage `json:"requests"`
					Claims   []json.RawMessage          `json:"claims"`
				}{Requests: map[string]json.RawMessage{
					resourceGPU:          json.RawMessage(`"2"`),
					resourceGPUMemoryMiB: json.RawMessage(`"2048"`),
				}},
			}}
			_, err := extenderPod(&pod)
			if (err != nil) != tc.wantErr {
				t.Fatalf("extenderPod error = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

func TestExtenderPodQuantityFormsMatchKubernetes(t *testing.T) {
	for _, tc := range []struct {
		gpu, memory string
		wantSlices  int64
		wantMemory  int64
	}{
		{"1", "1", 1, 1},
		{"1000m", "1.0", 1, 1},
		{"1k", "2k", 1000, 2000},
		{"1Ki", "1Mi", 1024, 1048576},
	} {
		value, err := parseIntegerQuantity(tc.gpu)
		if err != nil || value != tc.wantSlices {
			t.Fatalf("parse %q = %d, %v; want %d", tc.gpu, value, err, tc.wantSlices)
		}
		value, err = parseIntegerQuantity(tc.memory)
		if err != nil || value != tc.wantMemory {
			t.Fatalf("parse %q = %d, %v; want %d", tc.memory, value, err, tc.wantMemory)
		}
	}
	for _, bad := range []string{"1.5", "1001m", "-1", "1.2.3", "bogus"} {
		if _, err := parseIntegerQuantity(bad); err == nil {
			t.Fatalf("parseIntegerQuantity(%q) succeeded, want error", bad)
		}
	}
}
