package admission

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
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

func TestReserveSelectionDirectoryZoneRestartReplay(t *testing.T) {
	dir := t.TempDir()
	writeSnapshot(t, filepath.Join(dir, "node-a.json"), 1900, snapshotCard("node-a/card-a", "node-a"))
	writeSnapshot(t, filepath.Join(dir, "node-b.json"), 1900, snapshotCard("node-b/card-b", "node-b"))
	devices := StaticDeviceSource{
		selectionDevice("node-a", "gpu-0", "node-a/card-a"),
		selectionDevice("node-b", "gpu-1", "node-b/card-b"),
	}
	zones := map[string]string{"node-a": "zone-a", "node-b": "zone-b"}
	callers := []Caller{
		{Name: "controller", Token: "controller-token"},
		{Name: "other", Token: "other-token"},
	}
	now := int64(2000)
	setOptions := func(cfg *Config) {
		cfg.Cards = SnapshotCardSource{Dir: dir}
		cfg.NodeZones = zones
		cfg.Callers = callers
		cfg.Now = func() int64 { return now }
	}
	handler, _, path := newSelectionHandler(t, nil, devices, setOptions)
	request := selectionRequest("ns/pod-replay-zone", "ns/claim-replay-zone", "allocation-replay-zone", "request-replay-zone")
	request.Zone = "zone-b"
	first := decodeLeaseResponse(t, doJSON(t, handler.Mux(), http.MethodPost, "/reserve-selection", request, "controller-token"))
	if first.Lease.Node != "node-b" || first.Lease.CardID != "node-b/card-b" {
		t.Fatalf("first zone-b lease = %+v, want node-b/card-b", first.Lease)
	}

	reopened, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	restarted, err := NewHandler(Config{
		Store:                reopened,
		Gate:                 reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		Cards:                SnapshotCardSource{Dir: dir},
		Devices:              devices,
		NodeZones:            zones,
		MaxLiveLeasesPerCard: 1,
		Callers:              callers,
		Now:                  func() int64 { return now },
	})
	if err != nil {
		t.Fatalf("restart handler: %v", err)
	}
	replayed := decodeLeaseResponse(t, doJSON(t, restarted.Mux(), http.MethodPost, "/reserve-selection", request, "controller-token"))
	if !replayed.Replayed || replayed.Lease.ID != first.Lease.ID {
		t.Fatalf("restarted replay = %+v, want original %q", replayed, first.Lease.ID)
	}
	fresh := selectionRequest("ns/pod-fresh-zone", "ns/claim-fresh-zone", "allocation-fresh-zone", "request-fresh-zone")
	fresh.Zone = "zone-a"
	next := decodeLeaseResponse(t, doJSON(t, restarted.Mux(), http.MethodPost, "/reserve-selection", fresh, "controller-token"))
	if next.Lease.Node != "node-a" || next.Lease.CardID != "node-a/card-a" {
		t.Fatalf("fresh zone-a lease = %+v, want node-a/card-a", next.Lease)
	}
	snapshot, err := reopened.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Leases) != 2 {
		t.Fatalf("restarted lease count = %d, want 2", len(snapshot.Leases))
	}
}
