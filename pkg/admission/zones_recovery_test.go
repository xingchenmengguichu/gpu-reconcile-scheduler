package admission

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestReserveSelectionDirectoryZoneStaleMissingAndRecovery(t *testing.T) {
	dir := t.TempDir()
	nodeAPath := filepath.Join(dir, "node-a.json")
	nodeBPath := filepath.Join(dir, "node-b.json")
	writeNodeSnapshots := func(now, nodeASample, nodeBSample int64) {
		t.Helper()
		writeSnapshot(t, nodeAPath, nodeASample,
			snapshotCard("node-a/card-a1", "node-a"),
			snapshotCard("node-a/card-a2", "node-a"),
		)
		writeSnapshot(t, nodeBPath, nodeBSample, snapshotCard("node-b/card-b1", "node-b"))
	}
	now := int64(2000)
	writeNodeSnapshots(now, 1900, 1900)
	devices := StaticDeviceSource{
		selectionDevice("node-a", "gpu-0", "node-a/card-a1"),
		selectionDevice("node-a", "gpu-1", "node-a/card-a2"),
		selectionDevice("node-b", "gpu-2", "node-b/card-b1"),
	}
	handler, store, _ := newSelectionHandler(t, nil, devices, func(cfg *Config) {
		cfg.Cards = SnapshotCardSource{Dir: dir}
		cfg.NodeZones = map[string]string{"node-a": "zone-a", "node-b": "zone-b"}
		cfg.Now = func() int64 { return now }
	})

	request := func(suffix, zone string) SelectionRequest {
		req := selectionRequest("ns/pod-"+suffix, "ns/claim-"+suffix, "allocation-"+suffix, "request-"+suffix)
		req.Zone = zone
		return req
	}

	first := decodeLeaseResponse(t, doJSON(t, handler.Mux(), http.MethodPost, "/reserve-selection",
		request("initial", "zone-a"), ""))
	if first.Lease.Node != "node-a" || first.Lease.CardID != "node-a/card-a1" {
		t.Fatalf("initial zone-a lease = %+v, want node-a/card-a1", first.Lease)
	}

	// Node A stops publishing fresh telemetry while node B stays fresh.
	now = 5000
	writeNodeSnapshots(now, 1900, 4900)
	stale := doJSON(t, handler.Mux(), http.MethodPost, "/reserve-selection",
		request("stale-a", "zone-a"), "")
	if stale.Code != http.StatusConflict {
		t.Fatalf("zone-a with stale node telemetry = %d %s, want 409", stale.Code, stale.Body.String())
	}
	if snapshot, err := store.Snapshot(); err != nil || len(snapshot.Leases) != 1 {
		t.Fatalf("stale node changed leases = %+v err=%v", snapshot.Leases, err)
	}
	freshB := decodeLeaseResponse(t, doJSON(t, handler.Mux(), http.MethodPost, "/reserve-selection",
		request("fresh-b", "zone-b"), ""))
	if freshB.Lease.Node != "node-b" || freshB.Lease.CardID != "node-b/card-b1" {
		t.Fatalf("zone-b with fresh node telemetry = %+v, want node-b/card-b1", freshB.Lease)
	}

	// A missing node snapshot file also removes only that node's cards.
	if err := os.Remove(nodeAPath); err != nil {
		t.Fatal(err)
	}
	missing := doJSON(t, handler.Mux(), http.MethodPost, "/reserve-selection",
		request("missing-a", "zone-a"), "")
	if missing.Code != http.StatusConflict {
		t.Fatalf("zone-a with missing node snapshot = %d %s, want 409", missing.Code, missing.Body.String())
	}

	// Restoring a fresh node A snapshot makes its remaining free card selectable.
	now = 5200
	writeNodeSnapshots(now, 5100, 5100)
	recovered := decodeLeaseResponse(t, doJSON(t, handler.Mux(), http.MethodPost, "/reserve-selection",
		request("recovered-a", "zone-a"), ""))
	if recovered.Lease.Node != "node-a" || recovered.Lease.CardID != "node-a/card-a2" {
		t.Fatalf("recovered zone-a lease = %+v, want node-a/card-a2", recovered.Lease)
	}
	snapshot, err := store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Leases) != 3 {
		t.Fatalf("final lease count = %d, want 3", len(snapshot.Leases))
	}
	liveOnA := 0
	for _, current := range snapshot.Leases {
		if current.Placement.Node == "node-a" && current.State == model.LeasePending {
			liveOnA++
		}
	}
	if liveOnA != 2 {
		t.Fatalf("node-a pending leases = %d, want 2", liveOnA)
	}
}
