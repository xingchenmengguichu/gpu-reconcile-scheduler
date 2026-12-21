package extender

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/cardownership"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

const extenderOwnershipManifest = `{
  "cards": [
    {"node":"node-lease","card_id":"card-lease","uuid":"GPU-LEASE","pci_address":"0000:01:00.0","owner":"lease"},
    {"node":"node-dra","card_id":"card-dra","uuid":"GPU-DRA","pci_address":"0000:02:00.0","owner":"dra"},
    {"node":"node-conflict","card_id":"card-conflict","uuid":"GPU-EXPECTED","pci_address":"0000:03:00.0","owner":"lease"}
  ]
}`

func extenderOwnershipPolicy(t *testing.T) *cardownership.Policy {
	t.Helper()
	policy, err := cardownership.ParsePolicy([]byte(extenderOwnershipManifest))
	if err != nil {
		t.Fatal(err)
	}
	return policy
}

func ownershipStandardSnapshotCard(id, node, uuid, pci string) map[string]any {
	card := standardCard(id, node, 2, 8192, 4096, 4096)
	card["uuid"] = uuid
	card["pci_address"] = pci
	return card
}

func ownershipProtocolCard(id, node, uuid, pci string) protocol.Card {
	return protocol.Card{
		ID: id, Node: node, UUID: uuid, PCIAddress: pci,
		SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
		MeasuredAtMillis: standardStamp,
	}
}

func TestExtenderConfigureOwnershipValidation(t *testing.T) {
	h := newTestHandler()
	if err := h.ConfigureOwnership(nil); err != nil {
		t.Fatalf("ConfigureOwnership(nil): %v", err)
	}
	if err := h.ConfigureOwnership(extenderOwnershipPolicy(t)); err != nil {
		t.Fatalf("ConfigureOwnership(valid): %v", err)
	}
	if err := h.ConfigureOwnership(&cardownership.Policy{}); err == nil {
		t.Fatal("ConfigureOwnership accepted an uncompiled policy")
	}
}

func TestExtenderReadyUsesOwnershipFilteredCatalog(t *testing.T) {
	t.Run("all DRA cards", func(t *testing.T) {
		path := standardSnapshot(t, []map[string]any{
			ownershipStandardSnapshotCard("card-dra", "node-dra", "GPU-DRA", "0000:02:00.0"),
		})
		h := standardHandler(t, path)
		if err := h.ConfigureOwnership(extenderOwnershipPolicy(t)); err != nil {
			t.Fatal(err)
		}
		rec := readyStatus(t, h)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("all-DRA ready status = %d, want 503: %s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "no eligible") {
			t.Fatalf("all-DRA ready body = %q, want clear ownership reason", rec.Body.String())
		}
		// The decision path also has no eligible cards for that node.
		filterRec := postPath(t, h.Mux(), "/extender/filter", map[string]any{
			"Pod":       gpuPod("train", 1, 1024),
			"NodeNames": []string{"node-dra"},
		})
		var result ExtenderFilterResult
		if err := json.Unmarshal(filterRec.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if result.FailedNodes["node-dra"] != "no_cards" {
			t.Fatalf("all-DRA filter failed nodes = %+v, want no_cards", result.FailedNodes)
		}
	})
	t.Run("all lease cards", func(t *testing.T) {
		path := standardSnapshot(t, []map[string]any{
			ownershipStandardSnapshotCard("card-lease", "node-lease", "GPU-LEASE", "0000:01:00.0"),
		})
		h := standardHandler(t, path)
		if err := h.ConfigureOwnership(extenderOwnershipPolicy(t)); err != nil {
			t.Fatal(err)
		}
		if rec := readyStatus(t, h); rec.Code != http.StatusOK {
			t.Fatalf("all-lease ready status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
	})
}

func TestExtenderStandardPathFiltersOwnership(t *testing.T) {
	path := standardSnapshot(t, []map[string]any{
		ownershipStandardSnapshotCard("card-lease", "node-lease", "GPU-LEASE", "0000:01:00.0"),
		ownershipStandardSnapshotCard("card-dra", "node-dra", "GPU-DRA", "0000:02:00.0"),
		ownershipStandardSnapshotCard("card-unlisted", "node-unlisted", "GPU-UNLISTED", "0000:04:00.0"),
		ownershipStandardSnapshotCard("card-conflict", "node-conflict", "GPU-WRONG", "0000:03:00.0"),
	})
	h := standardHandler(t, path)
	if err := h.ConfigureOwnership(extenderOwnershipPolicy(t)); err != nil {
		t.Fatal(err)
	}
	mux := h.Mux()
	names := []string{"node-lease", "node-dra", "node-unlisted", "node-conflict"}
	rec := postPath(t, mux, "/extender/filter", map[string]any{
		"Pod":       gpuPod("train", 1, 1024),
		"NodeNames": names,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("filter status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var filtered ExtenderFilterResult
	if err := json.Unmarshal(rec.Body.Bytes(), &filtered); err != nil {
		t.Fatal(err)
	}
	if filtered.NodeNames == nil || len(*filtered.NodeNames) != 1 || (*filtered.NodeNames)[0] != "node-lease" {
		t.Fatalf("filtered node names = %v, want only node-lease", filtered.NodeNames)
	}
	for _, node := range []string{"node-dra", "node-unlisted", "node-conflict"} {
		if filtered.FailedNodes[node] != "no_cards" {
			t.Fatalf("FailedNodes[%q] = %q, want no_cards; failed=%+v", node, filtered.FailedNodes[node], filtered.FailedNodes)
		}
	}

	rec = postPath(t, mux, "/extender/prioritize", map[string]any{
		"Pod":       gpuPod("train", 1, 1024),
		"NodeNames": names,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("prioritize status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var scores HostPriorityList
	if err := json.Unmarshal(rec.Body.Bytes(), &scores); err != nil {
		t.Fatal(err)
	}
	if len(scores) != 1 || scores[0].Host != "node-lease" {
		t.Fatalf("prioritize scores = %+v, want only node-lease", scores)
	}
}

func TestExtenderStandardPreemptUsesFilteredOwnershipCatalog(t *testing.T) {
	// node-dra has a full DRA card. If the DRA card were considered, the small
	// victim release could not make the node feasible and preempt would drop
	// it. Filtering it out leaves the node with no lease cards, so existing
	// pass-through behavior keeps the meta victims entry.
	draFull := standardCard("card-dra", "node-dra", 8, 8192, 0, 8192)
	draFull["uuid"] = "GPU-DRA"
	draFull["pci_address"] = "0000:02:00.0"
	path := standardSnapshot(t, []map[string]any{draFull})
	h := standardHandler(t, path)
	if err := h.ConfigureOwnership(extenderOwnershipPolicy(t)); err != nil {
		t.Fatal(err)
	}
	victim := gpuPod("victim", 1, 512)
	victim["metadata"].(map[string]any)["uid"] = "victim-uid"
	victim["metadata"].(map[string]any)["annotations"] = map[string]string{AnnotationCard: "card-dra"}
	rec := postPath(t, h.Mux(), "/extender/preempt", map[string]any{
		"Pod": gpuPod("train", 4, 8192),
		"NodeNameToVictims": map[string]any{
			"node-dra": map[string]any{"Pods": []map[string]any{victim}},
		},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("preempt status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var result ExtenderPreemptionResult
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if _, ok := result.NodeNameToMetaVictims["node-dra"]; !ok {
		t.Fatalf("filtered no-card node should pass through preempt: %+v", result.NodeNameToMetaVictims)
	}
}

func TestExtenderStandardCatalogCacheInvalidatesOnOwnershipChange(t *testing.T) {
	path := standardSnapshot(t, []map[string]any{
		ownershipStandardSnapshotCard("card-lease", "node-lease", "GPU-LEASE", "0000:01:00.0"),
		ownershipStandardSnapshotCard("card-dra", "node-dra", "GPU-DRA", "0000:02:00.0"),
	})
	h := standardHandler(t, path)
	if catalog, err := h.standardCatalog(); err != nil || len(catalog["node-dra"]) != 1 || len(catalog["node-lease"]) != 1 {
		t.Fatalf("legacy catalog = %+v, err=%v", catalog, err)
	}
	if err := h.ConfigureOwnership(extenderOwnershipPolicy(t)); err != nil {
		t.Fatal(err)
	}
	catalog, err := h.standardCatalog()
	if err != nil {
		t.Fatal(err)
	}
	if len(catalog["node-dra"]) != 0 || len(catalog["node-lease"]) != 1 {
		t.Fatalf("filtered catalog = %+v, want only node-lease", catalog)
	}
}

func TestExtenderCardAPIRejectsNonLeaseCardsWhenOwnershipActive(t *testing.T) {
	h := NewHandler(reconcile.Gate{Disabled: true}, metrics.New())
	if err := h.ConfigureOwnership(extenderOwnershipPolicy(t)); err != nil {
		t.Fatal(err)
	}
	leaseCard := ownershipProtocolCard("card-lease", "node-lease", "GPU-LEASE", "0000:01:00.0")
	draCard := ownershipProtocolCard("card-dra", "node-dra", "GPU-DRA", "0000:02:00.0")
	unlisted := ownershipProtocolCard("card-unlisted", "node-dra", "GPU-UNLISTED", "0000:04:00.0")
	conflict := ownershipProtocolCard("card-conflict", "node-conflict", "GPU-WRONG", "0000:03:00.0")
	pod := protocol.Pod{ID: "pod", Slices: 1, MemoryMiB: 1024}

	// Lease-owned caller card is accepted.
	rec := post(t, h.filter, protocol.FilterRequest{Pod: pod, Cards: []protocol.Card{leaseCard}})
	if rec.Code != http.StatusOK {
		t.Fatalf("lease filter status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var resp protocol.FilterResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Cards) != 1 || resp.Cards[0] != leaseCard.ID {
		t.Fatalf("lease filter cards = %+v", resp.Cards)
	}
	rec = post(t, h.prioritize, protocol.PrioritizeRequest{Pod: pod, Cards: []protocol.Card{leaseCard}})
	if rec.Code != http.StatusOK {
		t.Fatalf("lease prioritize status = %d, body = %s", rec.Code, rec.Body.String())
	}
	rec = post(t, h.preempt, protocol.PreemptRequest{
		Pod:     pod,
		Card:    leaseCard,
		Victims: []protocol.Victim{{PodID: "victim", CardID: leaseCard.ID, Priority: 1}},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("lease preempt status = %d, body = %s", rec.Code, rec.Body.String())
	}

	for _, testCase := range []struct {
		name string
		card protocol.Card
	}{
		{"dra", draCard},
		{"unlisted", unlisted},
		{"conflict", conflict},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			for _, tc := range []struct {
				name string
				call func(*testing.T) int
			}{
				{"filter", func(t *testing.T) int {
					return post(t, h.filter, protocol.FilterRequest{Pod: pod, Cards: []protocol.Card{testCase.card}}).Code
				}},
				{"prioritize", func(t *testing.T) int {
					return post(t, h.prioritize, protocol.PrioritizeRequest{Pod: pod, Cards: []protocol.Card{testCase.card}}).Code
				}},
				{"preempt", func(t *testing.T) int {
					return post(t, h.preempt, protocol.PreemptRequest{Pod: pod, Card: testCase.card}).Code
				}},
			} {
				if code := tc.call(t); code != http.StatusBadRequest {
					t.Fatalf("%s %s status = %d, want 400", tc.name, testCase.name, code)
				}
			}
		})
	}
	// The error body carries the stable ownership marker.
	rec = post(t, h.filter, protocol.FilterRequest{Pod: pod, Cards: []protocol.Card{draCard}})
	if !strings.Contains(rec.Body.String(), "card_ownership") {
		t.Fatalf("ownership rejection body = %q, want card_ownership", rec.Body.String())
	}
	// Sort-only legacy preempt has no card budget and stays unchanged.
	rec = post(t, h.preempt, protocol.PreemptRequest{Victims: []protocol.Victim{{PodID: "b", Priority: 2}, {PodID: "a", Priority: 1}}})
	if rec.Code != http.StatusOK {
		t.Fatalf("sort-only preempt = %d, body = %s", rec.Code, rec.Body.String())
	}
}

func TestExtenderCardAPINoPolicyLegacyParity(t *testing.T) {
	h := newTestHandler()
	draCard := ownershipProtocolCard("card-dra", "node-dra", "GPU-DRA", "0000:02:00.0")
	rec := post(t, h.filter, protocol.FilterRequest{
		Pod:   protocol.Pod{ID: "pod", Slices: 1, MemoryMiB: 1024},
		Cards: []protocol.Card{draCard},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("legacy no-policy filter = %d, body = %s", rec.Code, rec.Body.String())
	}
	var resp protocol.FilterResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Cards) != 1 || resp.Cards[0] != draCard.ID {
		t.Fatalf("legacy no-policy cards = %+v, want dra card unchanged", resp.Cards)
	}
}
