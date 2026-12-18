package admission

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/cardownership"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

const admissionOwnershipManifest = `{
  "cards": [
    {"node":"node-a","card_id":"node-a/card-lease","uuid":"GPU-LEASE","pci_address":"0000:01:00.0","owner":"lease"},
    {"node":"node-a","card_id":"node-a/card-dra","uuid":"GPU-DRA","pci_address":"0000:02:00.0","owner":"dra"},
    {"node":"node-a","card_id":"node-a/card-conflict","uuid":"GPU-EXPECTED","pci_address":"0000:03:00.0","owner":"lease"}
  ]
}`

func ownershipSnapshotCard(id, node, uuid, pci string) map[string]any {
	card := snapshotCard(id, node)
	if uuid != "" {
		card["uuid"] = uuid
	}
	if pci != "" {
		card["pci_address"] = pci
	}
	return card
}

func admissionOwnershipPolicy(t *testing.T, document string) *cardownership.Policy {
	t.Helper()
	policy, err := cardownership.ParsePolicy([]byte(document))
	if err != nil {
		t.Fatal(err)
	}
	return policy
}

func TestNewHandlerRejectsOwnershipWithRequestCards(t *testing.T) {
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	policy := admissionOwnershipPolicy(t, admissionOwnershipManifest)
	if _, err := NewHandler(Config{
		Store:             store,
		AllowRequestCards: true,
		Ownership:         policy,
	}); err == nil || !strings.Contains(err.Error(), "ownership") || !strings.Contains(err.Error(), "request-supplied") {
		t.Fatalf("NewHandler error = %v, want ownership/request-supplied rejection", err)
	}
	opts := ServerOptions{
		Store:             store,
		AllowRequestCards: true,
		Ownership:         policy,
		Interval:          time.Second,
	}
	if err := opts.validate(); err == nil || !strings.Contains(err.Error(), "ownership") {
		t.Fatalf("ServerOptions.validate error = %v, want ownership rejection", err)
	}
}

func TestAdmissionOwnershipRejectsNewCreatesWithoutMutation(t *testing.T) {
	dir := t.TempDir()
	snapshot := filepath.Join(dir, "snapshot.json")
	writeSnapshot(t, snapshot, 1000,
		ownershipSnapshotCard("node-a/card-lease", "node-a", "GPU-LEASE", "0000:01:00.0"),
		ownershipSnapshotCard("node-a/card-dra", "node-a", "GPU-DRA", "0000:02:00.0"),
		ownershipSnapshotCard("node-a/card-unlisted", "node-a", "GPU-UNLISTED", "0000:04:00.0"),
		ownershipSnapshotCard("node-a/card-conflict", "node-a", "GPU-WRONG", "0000:03:00.0"),
	)
	journal := filepath.Join(dir, "leases.json")
	store, err := lease.OpenStore(journal)
	if err != nil {
		t.Fatal(err)
	}
	auditPath := filepath.Join(dir, "events.jsonl")
	audit, err := OpenAuditLog(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = audit.Close() })
	handler, err := NewHandler(Config{
		Store:     store,
		Gate:      reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		Cards:     SnapshotCardSource{Path: snapshot},
		Ownership: admissionOwnershipPolicy(t, admissionOwnershipManifest),
		Audit:     audit,
		Now:       func() int64 { return 1500 },
	})
	if err != nil {
		t.Fatal(err)
	}
	mux := handler.Mux()
	readJournal := func() string {
		t.Helper()
		data, err := os.ReadFile(journal)
		if os.IsNotExist(err) {
			return ""
		}
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	before := readJournal()
	beforeSnap, err := store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}

	for _, endpoint := range []string{"/admit", "/reserve"} {
		for _, cardID := range []string{"node-a/card-dra", "node-a/card-unlisted", "node-a/card-conflict"} {
			t.Run(endpoint+"/"+cardID, func(t *testing.T) {
				req := AdmitRequest{
					Pod:       protocol.Pod{ID: "pod-rejected", Slices: 1, MemoryMiB: 1024},
					CardID:    cardID,
					Node:      "node-a",
					RequestID: "reject-" + cardID,
				}
				rec := doJSON(t, mux, http.MethodPost, endpoint, req, "")
				if rec.Code != http.StatusConflict {
					t.Fatalf("status = %d, want 409, body = %s", rec.Code, rec.Body.String())
				}
				var body ErrorResponse
				if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
					t.Fatal(err)
				}
				if body.Code != ErrorCodeCardOwnership {
					t.Fatalf("error code = %q, want %q; body = %+v", body.Code, ErrorCodeCardOwnership, body)
				}
				if !strings.Contains(body.Error, ErrorCodeCardOwnership) {
					t.Fatalf("error message = %q, want %s prefix/detail", body.Error, ErrorCodeCardOwnership)
				}
			})
		}
	}
	after := readJournal()
	if after != before {
		t.Fatalf("journal mutated by rejected ownership creates:\nbefore=%s\nafter=%s", before, after)
	}
	afterSnap, err := store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if afterSnap.Revision != beforeSnap.Revision || len(afterSnap.Leases) != 0 {
		t.Fatalf("store snapshot changed by rejected creates: before=%+v after=%+v", beforeSnap, afterSnap)
	}

	allowed := doJSON(t, mux, http.MethodPost, "/admit", AdmitRequest{
		Pod:       protocol.Pod{ID: "pod-allowed", Slices: 1, MemoryMiB: 1024},
		CardID:    "node-a/card-lease",
		Node:      "node-a",
		RequestID: "allowed-admit",
	}, "")
	if allowed.Code != http.StatusOK {
		t.Fatalf("allowed admit = %d, body = %s", allowed.Code, allowed.Body.String())
	}
	var admitted LeaseResponse
	if err := json.Unmarshal(allowed.Body.Bytes(), &admitted); err != nil {
		t.Fatal(err)
	}
	if admitted.Lease.CardID != "node-a/card-lease" || admitted.Lease.Node != "node-a" {
		t.Fatalf("admitted lease = %+v", admitted.Lease)
	}
	if err := audit.Close(); err != nil {
		t.Fatal(err)
	}
	events, err := ReadAuditLog(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	rejects := 0
	for _, event := range events {
		if event.Kind == "reject" && event.Reason == ErrorCodeCardOwnership {
			rejects++
		}
	}
	if rejects != 6 {
		t.Fatalf("audit card_ownership rejections = %d, want 6; events=%+v", rejects, events)
	}
}

func TestAdmissionOwnershipReplaySurvivesSnapshotOutageAndOwnershipChange(t *testing.T) {
	dir := t.TempDir()
	snapshot := filepath.Join(dir, "snapshot.json")
	writeSnapshot(t, snapshot, 1000,
		ownershipSnapshotCard("node-a/card-lease", "node-a", "GPU-LEASE", "0000:01:00.0"),
	)
	journal := filepath.Join(dir, "leases.json")
	store, err := lease.OpenStore(journal)
	if err != nil {
		t.Fatal(err)
	}
	newHandler := func(policyDoc string) *Handler {
		t.Helper()
		handler, err := NewHandler(Config{
			Store:     store,
			Gate:      reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
			Cards:     SnapshotCardSource{Path: snapshot},
			Ownership: admissionOwnershipPolicy(t, policyDoc),
			Now:       func() int64 { return 1500 },
		})
		if err != nil {
			t.Fatal(err)
		}
		return handler
	}
	handler := newHandler(admissionOwnershipManifest)
	mux := handler.Mux()
	request := AdmitRequest{
		Pod:       protocol.Pod{ID: "pod-replay", Slices: 1, MemoryMiB: 1024},
		CardID:    "node-a/card-lease",
		Node:      "node-a",
		RequestID: "ownership-replay-1",
	}
	first := doJSON(t, mux, http.MethodPost, "/admit", request, "")
	if first.Code != http.StatusOK {
		t.Fatalf("first admit = %d, body = %s", first.Code, first.Body.String())
	}
	var admitted LeaseResponse
	if err := json.Unmarshal(first.Body.Bytes(), &admitted); err != nil {
		t.Fatal(err)
	}
	// Snapshot outage must not hide the committed replay.
	if err := os.Remove(snapshot); err != nil {
		t.Fatal(err)
	}
	replay := doJSON(t, mux, http.MethodPost, "/admit", request, "")
	if replay.Code != http.StatusOK {
		t.Fatalf("replay during outage = %d, body = %s", replay.Code, replay.Body.String())
	}
	var replayed LeaseResponse
	if err := json.Unmarshal(replay.Body.Bytes(), &replayed); err != nil {
		t.Fatal(err)
	}
	if !replayed.Replayed || replayed.Lease.ID != admitted.Lease.ID {
		t.Fatalf("replay = %+v, want same lease as %+v", replayed, admitted)
	}
	// An ownership manifest change also must not hide the committed replay.
	changedOwnership := `{"cards":[{"node":"node-a","card_id":"node-a/card-lease","uuid":"GPU-LEASE","pci_address":"0000:01:00.0","owner":"dra"}]}`
	changed := newHandler(changedOwnership)
	changedReplay := doJSON(t, changed.Mux(), http.MethodPost, "/admit", request, "")
	if changedReplay.Code != http.StatusOK {
		t.Fatalf("replay after ownership change = %d, body = %s", changedReplay.Code, changedReplay.Body.String())
	}
	var replayedChanged LeaseResponse
	if err := json.Unmarshal(changedReplay.Body.Bytes(), &replayedChanged); err != nil {
		t.Fatal(err)
	}
	if !replayedChanged.Replayed || replayedChanged.Lease.ID != admitted.Lease.ID {
		t.Fatalf("changed-ownership replay = %+v, want same lease", replayedChanged)
	}

	// A new create during the snapshot outage still fails closed as unavailable.
	unknown := request
	unknown.RequestID = "ownership-new-during-outage"
	if rec := doJSON(t, mux, http.MethodPost, "/admit", unknown, ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("new create during outage = %d, want 503, body = %s", rec.Code, rec.Body.String())
	}
	// Restoring the snapshot but changing ownership rejects a new create with
	// the stable code and leaves the journal untouched.
	writeSnapshot(t, snapshot, 1000,
		ownershipSnapshotCard("node-a/card-lease", "node-a", "GPU-LEASE", "0000:01:00.0"),
	)
	before, err := os.ReadFile(journal)
	if err != nil {
		t.Fatal(err)
	}
	newPod := request
	newPod.Pod.ID = "pod-new-after-change"
	newPod.RequestID = "ownership-new-after-change"
	rec := doJSON(t, changed.Mux(), http.MethodPost, "/admit", newPod, "")
	if rec.Code != http.StatusConflict {
		t.Fatalf("new create after ownership change = %d, want 409, body = %s", rec.Code, rec.Body.String())
	}
	var body ErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Code != ErrorCodeCardOwnership {
		t.Fatalf("new create after change code = %q, want %q", body.Code, ErrorCodeCardOwnership)
	}
	after, err := os.ReadFile(journal)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatalf("journal mutated by rejected create after ownership change")
	}
	snap, err := store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Leases) != 1 || snap.Leases[0].ID != admitted.Lease.ID {
		t.Fatalf("store leases = %+v, want only original lease", snap.Leases)
	}
}

func TestAdmissionOwnershipAllowsReserveAndTransitions(t *testing.T) {
	dir := t.TempDir()
	snapshot := filepath.Join(dir, "snapshot.json")
	writeSnapshot(t, snapshot, 1000,
		ownershipSnapshotCard("node-a/card-lease", "node-a", "GPU-LEASE", "0000:01:00.0"),
	)
	journal := filepath.Join(dir, "leases.json")
	store, err := lease.OpenStore(journal)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(Config{
		Store:     store,
		Gate:      reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		Cards:     SnapshotCardSource{Path: snapshot},
		Ownership: admissionOwnershipPolicy(t, admissionOwnershipManifest),
		Now:       func() int64 { return 1500 },
	})
	if err != nil {
		t.Fatal(err)
	}
	mux := handler.Mux()
	rec := doJSON(t, mux, http.MethodPost, "/reserve", AdmitRequest{
		Pod:       protocol.Pod{ID: "pod-reserve", Slices: 1, MemoryMiB: 1024},
		CardID:    "node-a/card-lease",
		Node:      "node-a",
		RequestID: "lease-reserve-1",
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("allowed reserve = %d, body = %s", rec.Code, rec.Body.String())
	}
	var reserved LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &reserved); err != nil {
		t.Fatal(err)
	}
	if reserved.Lease.State != string(model.LeasePending) {
		t.Fatalf("reserve state = %q, want pending", reserved.Lease.State)
	}
	// Transitions must remain unaffected by ownership policy even when the
	// snapshot is removed after the reservation.
	if err := os.Remove(snapshot); err != nil {
		t.Fatal(err)
	}
	if rec := doJSON(t, mux, http.MethodPost, "/activate", LeaseIDRequest{LeaseID: reserved.Lease.ID}, ""); rec.Code != http.StatusOK {
		t.Fatalf("activate = %d, body = %s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(t, mux, http.MethodPost, "/complete", LeaseIDRequest{LeaseID: reserved.Lease.ID}, ""); rec.Code != http.StatusOK {
		t.Fatalf("complete = %d, body = %s", rec.Code, rec.Body.String())
	}
}
