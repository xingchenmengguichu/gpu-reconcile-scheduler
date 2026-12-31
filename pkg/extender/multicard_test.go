package extender

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func managedMultiCardDRAPod(name, uid string, slices, memoryMiB int64, extra map[string]string) map[string]any {
	annotations := map[string]string{
		AnnotationMode:      ModeMultiCardDRA,
		AnnotationSlices:    strconv.FormatInt(slices, 10),
		AnnotationMemoryMiB: strconv.FormatInt(memoryMiB, 10),
	}
	for key, value := range extra {
		annotations[key] = value
	}
	return map[string]any{
		"metadata": map[string]any{
			"name": name, "namespace": "default", "uid": uid, "annotations": annotations,
		},
		"spec": map[string]any{
			"resourceClaims": []map[string]any{{"name": "gpu"}},
			"containers": []map[string]any{{
				"resources": map[string]any{"claims": []map[string]any{{"name": "gpu"}}},
			}},
		},
	}
}

func TestStandardFilterManagedMultiCardDRAPodUsesMeasuredGate(t *testing.T) {
	path := standardSnapshot(t, []map[string]any{
		standardCard("card-a", "node-a", 0, 10240, 8192, 2048),
		standardCard("card-b", "node-b", 0, 10240, 512, 9728),
	})
	handler := standardHandler(t, path)
	pod := managedMultiCardDRAPod("dra-train", "pod-uid-dra", 1, 1024, nil)
	result := decodeFilterResult(t, postPath(t, handler.Mux(), "/extender/filter", map[string]any{
		"Pod":       pod,
		"NodeNames": []string{"node-a", "node-b"},
	}))
	if result.NodeNames == nil || len(*result.NodeNames) != 1 || (*result.NodeNames)[0] != "node-a" {
		t.Fatalf("managed DRA filter nodes = %v, want only node-a", result.NodeNames)
	}
	if result.FailedNodes["node-b"] != reconcile.ReasonMeasuredShortfall {
		t.Fatalf("node-b reason = %q, want measured shortfall", result.FailedNodes["node-b"])
	}
}

func TestStandardFilterUnmanagedDRAPodStillPassesThrough(t *testing.T) {
	path := standardSnapshot(t, []map[string]any{
		standardCard("card-a", "node-a", 0, 10240, 512, 9728),
	})
	handler := standardHandler(t, path)
	pod := map[string]any{
		"metadata": map[string]any{"name": "user-dra", "namespace": "default", "uid": "pod-uid-user-dra"},
		"spec": map[string]any{
			"resourceClaims": []map[string]any{{"name": "gpu"}},
			"containers": []map[string]any{{
				"resources": map[string]any{"claims": []map[string]any{{"name": "gpu"}}},
			}},
		},
	}
	result := decodeFilterResult(t, postPath(t, handler.Mux(), "/extender/filter", map[string]any{
		"Pod":       pod,
		"NodeNames": []string{"node-a"},
	}))
	if result.NodeNames == nil || len(*result.NodeNames) != 1 || (*result.NodeNames)[0] != "node-a" {
		t.Fatalf("unmanaged DRA filter = %+v, want node-a pass-through", result)
	}
	if len(result.FailedNodes) != 0 {
		t.Fatalf("unmanaged DRA failed nodes = %+v, want none", result.FailedNodes)
	}
}

func TestStandardFilterManagedMultiCardDRAStrictLeaseIdentity(t *testing.T) {
	path := standardSnapshot(t, []map[string]any{
		standardCard("card-a", "node-a", 0, 10240, 8192, 2048),
		standardCard("card-b", "node-b", 0, 10240, 8192, 2048),
	})
	handler := standardHandler(t, path)
	reader := &staticLiveLeases{leases: []model.Lease{
		liveLease("lease-dra", "pod-uid-dra", "node-a", "card-a", model.LeasePending, 1, 1024),
	}}
	if err := handler.ConfigureLease(reader, true); err != nil {
		t.Fatalf("ConfigureLease: %v", err)
	}
	mux := handler.Mux()

	pod := managedMultiCardDRAPod("dra-train", "pod-uid-dra", 1, 1024, map[string]string{
		AnnotationLeaseCardID: "card-a",
		AnnotationLeaseNode:   "node-a",
	})
	result := decodeFilterResult(t, postPath(t, mux, "/extender/filter", map[string]any{
		"Pod":       pod,
		"NodeNames": []string{"node-a", "node-b"},
	}))
	if result.NodeNames == nil || len(*result.NodeNames) != 1 || (*result.NodeNames)[0] != "node-a" {
		t.Fatalf("managed DRA strict filter nodes = %v, want with-lease node-a", result.NodeNames)
	}
	if result.FailedNodes["node-b"] != ReasonLeaseMissing {
		t.Fatalf("node-b reason = %q, want %q", result.FailedNodes["node-b"], ReasonLeaseMissing)
	}

	wrongCard := managedMultiCardDRAPod("dra-train", "pod-uid-dra", 1, 1024, map[string]string{
		AnnotationLeaseCardID: "card-b",
	})
	wrong := decodeFilterResult(t, postPath(t, mux, "/extender/filter", map[string]any{
		"Pod":       wrongCard,
		"NodeNames": []string{"node-a", "node-b"},
	}))
	if wrong.NodeNames == nil || len(*wrong.NodeNames) != 0 {
		t.Fatalf("wrong card annotation nodes = %v, want none", wrong.NodeNames)
	}
	if wrong.FailedNodes["node-a"] != ReasonLeaseIdentityMismatch {
		t.Fatalf("node-a reason = %q, want %q", wrong.FailedNodes["node-a"], ReasonLeaseIdentityMismatch)
	}
	if wrong.FailedNodes["node-b"] != ReasonLeaseMissing {
		t.Fatalf("node-b reason = %q, want %q", wrong.FailedNodes["node-b"], ReasonLeaseMissing)
	}

	for name, extra := range map[string]map[string]string{
		"empty card annotation": {AnnotationLeaseCardID: "  "},
		"wrong node annotation": {AnnotationLeaseCardID: "card-a", AnnotationLeaseNode: "node-b"},
		"empty node annotation": {AnnotationLeaseCardID: "card-a", AnnotationLeaseNode: ""},
	} {
		invalid := managedMultiCardDRAPod("dra-train", "pod-uid-dra", 1, 1024, extra)
		result := decodeFilterResult(t, postPath(t, mux, "/extender/filter", map[string]any{
			"Pod":       invalid,
			"NodeNames": []string{"node-a", "node-b"},
		}))
		if result.NodeNames == nil || len(*result.NodeNames) != 0 {
			t.Fatalf("%s nodes = %v, want none", name, result.NodeNames)
		}
		if result.FailedNodes["node-a"] != ReasonLeaseIdentityMismatch {
			t.Fatalf("%s node-a reason = %q, want %q", name, result.FailedNodes["node-a"], ReasonLeaseIdentityMismatch)
		}
	}

	// Without the optional hint the Pod UID match remains sufficient.
	noHint := managedMultiCardDRAPod("dra-train", "pod-uid-dra", 1, 1024, nil)
	noHintResult := decodeFilterResult(t, postPath(t, mux, "/extender/filter", map[string]any{
		"Pod":       noHint,
		"NodeNames": []string{"node-a", "node-b"},
	}))
	if noHintResult.NodeNames == nil || len(*noHintResult.NodeNames) != 1 || (*noHintResult.NodeNames)[0] != "node-a" {
		t.Fatalf("hint-less managed DRA filter nodes = %v, want node-a", noHintResult.NodeNames)
	}

	prioritize := postPath(t, mux, "/extender/prioritize", map[string]any{
		"Pod":       pod,
		"NodeNames": []string{"node-a", "node-b"},
	})
	if prioritize.Code != http.StatusOK {
		t.Fatalf("prioritize status = %d body = %s", prioritize.Code, prioritize.Body.String())
	}
	var scores HostPriorityList
	if err := json.Unmarshal(prioritize.Body.Bytes(), &scores); err != nil {
		t.Fatal(err)
	}
	if len(scores) != 1 || scores[0].Host != "node-a" {
		t.Fatalf("strict prioritize = %+v, want only node-a", scores)
	}
}

func TestStandardFilterManagedMultiCardDRARejectsMissingDemand(t *testing.T) {
	path := standardSnapshot(t, []map[string]any{
		standardCard("card-a", "node-a", 0, 10240, 8192, 2048),
	})
	handler := standardHandler(t, path)
	pod := managedMultiCardDRAPod("dra-missing-demand", "pod-uid-missing", 0, 0, nil)
	rec := postPath(t, handler.Mux(), "/extender/filter", map[string]any{
		"Pod":       pod,
		"NodeNames": []string{"node-a"},
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing demand filter = %d %s, want 400", rec.Code, rec.Body.String())
	}
}

func TestSingleCardLeaseHintIsIgnored(t *testing.T) {
	path := standardSnapshot(t, []map[string]any{
		standardCard("card-a", "node-a", 0, 10240, 8192, 2048),
		standardCard("card-b", "node-b", 0, 10240, 8192, 2048),
	})
	handler := standardHandler(t, path)
	reader := &staticLiveLeases{leases: []model.Lease{
		liveLease("lease-single", "pod-uid-single", "node-a", "card-a", model.LeasePending, 1, 1024),
	}}
	if err := handler.ConfigureLease(reader, true); err != nil {
		t.Fatalf("ConfigureLease: %v", err)
	}
	pod := gpuPodWithUID("single", "pod-uid-single", 1, 1024)
	pod["metadata"].(map[string]any)["annotations"] = map[string]string{
		AnnotationLeaseCardID: "card-b",
	}
	result := decodeFilterResult(t, postPath(t, handler.Mux(), "/extender/filter", map[string]any{
		"Pod":       pod,
		"NodeNames": []string{"node-a", "node-b"},
	}))
	if result.NodeNames == nil || len(*result.NodeNames) != 1 || (*result.NodeNames)[0] != "node-a" {
		t.Fatalf("non-DRA lease hint filter nodes = %v, want node-a by Pod UID", result.NodeNames)
	}
}

func TestExtenderPodManagedMultiCardDRAErrorIsNotUnmanaged(t *testing.T) {
	pod := &ExtenderPod{}
	pod.Metadata.Name = "dra"
	pod.Metadata.Namespace = "default"
	pod.Metadata.Annotations = map[string]string{AnnotationMode: ModeMultiCardDRA}
	pod.Spec.ResourceClaims = []json.RawMessage{json.RawMessage(`{"name":"gpu"}`)}
	if _, err := extenderPod(pod); err == nil || errors.Is(err, errUnmanagedPod) {
		t.Fatalf("managed DRA pod without demand error = %v, want a validation error", err)
	}
}
