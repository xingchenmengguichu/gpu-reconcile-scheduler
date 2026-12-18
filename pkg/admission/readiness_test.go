package admission

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/cardownership"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func readinessTestStore(t *testing.T) *lease.Store {
	t.Helper()
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func TestReadinessRequiresFreshCardUnderGate(t *testing.T) {
	store := readinessTestStore(t)
	base := model.Card{
		ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096,
		DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096, MeasuredAtMillis: 1000,
	}
	opts := ServerOptions{
		Store:        store,
		Gate:         reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		ReadyTimeout: time.Second,
		Now:          func() int64 { return 2000 },
	}
	opts.Cards = readinessCards{cards: []model.Card{base}}
	if err := opts.readiness(true); err != nil {
		t.Fatalf("fresh card readiness: %v", err)
	}

	staleAge := base
	opts.Cards = readinessCards{cards: []model.Card{staleAge}}
	opts.Now = func() int64 { return 5000 }
	if err := opts.readiness(true); err == nil || !strings.Contains(err.Error(), "fresh") {
		t.Fatalf("stale-age readiness = %v, want fresh-card error", err)
	}

	staleFlag := base
	staleFlag.Stale = true
	opts.Now = func() int64 { return 1500 }
	opts.Cards = readinessCards{cards: []model.Card{staleFlag}}
	if err := opts.readiness(true); err == nil || !strings.Contains(err.Error(), "fresh") {
		t.Fatalf("stale-flag readiness = %v, want fresh-card error", err)
	}

	future := base
	future.MeasuredAtMillis = 9000
	opts.Cards = readinessCards{cards: []model.Card{future}}
	if err := opts.readiness(true); err == nil || !strings.Contains(err.Error(), "fresh") {
		t.Fatalf("future-timestamp readiness = %v, want fresh-card error", err)
	}

	// A disabled gate admits every card in decision paths, so readiness
	// follows the gate behavior and does not require freshness.
	opts.Gate.Disabled = true
	opts.Cards = readinessCards{cards: []model.Card{staleFlag}}
	if err := opts.readiness(true); err != nil {
		t.Fatalf("disabled-gate readiness = %v, want ready", err)
	}
	opts.Gate.Disabled = false

	// Zero MaxAgeMillis disables only the age check, matching reconcile.Gate.
	opts.Gate.MaxAgeMillis = 0
	opts.Now = func() int64 { return 99999 }
	opts.Cards = readinessCards{cards: []model.Card{base}}
	if err := opts.readiness(true); err != nil {
		t.Fatalf("zero-max-age readiness = %v, want ready", err)
	}
	// An age check enabled with a non-positive cycle clock rejects all cards as
	// stale in reconcile.Gate, so readiness must not report ready.
	opts.Gate.MaxAgeMillis = 1000
	opts.Now = func() int64 { return 0 }
	if err := opts.readiness(true); err == nil || !strings.Contains(err.Error(), "fresh") {
		t.Fatalf("non-positive clock readiness = %v, want fresh-card error", err)
	}
}

func TestReadinessRequiresLeaseOwnedCardUnderOwnership(t *testing.T) {
	store := readinessTestStore(t)
	manifest := `{"cards":[
		{"node":"node-a","card_id":"card-dra","uuid":"GPU-DRA","pci_address":"0000:01:00.0","owner":"dra"},
		{"node":"node-a","card_id":"card-lease","uuid":"GPU-LEASE","pci_address":"0000:02:00.0","owner":"lease"}
	]}`
	policy, err := cardownership.ParsePolicy([]byte(manifest))
	if err != nil {
		t.Fatal(err)
	}
	draCard := model.Card{
		ID: "card-dra", Node: "node-a", UUID: "GPU-DRA", PCIAddress: "0000:01:00.0",
		SliceCount: 4, MemoryMiB: 4096, DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096, MeasuredAtMillis: 1000,
	}
	leaseCard := model.Card{
		ID: "card-lease", Node: "node-a", UUID: "GPU-LEASE", PCIAddress: "0000:02:00.0",
		SliceCount: 4, MemoryMiB: 4096, DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096, MeasuredAtMillis: 1000,
	}
	opts := ServerOptions{
		Store:        store,
		Gate:         reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		Ownership:    policy,
		ReadyTimeout: time.Second,
		Now:          func() int64 { return 1500 },
	}
	opts.Cards = readinessCards{cards: []model.Card{draCard}}
	if err := opts.readiness(true); err == nil || !strings.Contains(err.Error(), "lease-owned") {
		t.Fatalf("all-DRA readiness = %v, want lease-owned error", err)
	}
	// A fresh lease-owned card suffices even when DRA cards are present.
	opts.Cards = readinessCards{cards: []model.Card{draCard, leaseCard}}
	if err := opts.readiness(true); err != nil {
		t.Fatalf("lease-owned readiness = %v", err)
	}
	// A stale lease-owned card does not make the service ready.
	opts.Now = func() int64 { return 5000 }
	if err := opts.readiness(true); err == nil || !strings.Contains(err.Error(), "fresh") {
		t.Fatalf("stale lease-owned readiness = %v, want fresh error", err)
	}
}

func TestNewHandlerValidatesGateValues(t *testing.T) {
	store := readinessTestStore(t)
	for name, gate := range map[string]reconcile.Gate{
		"negative margin":  reconcile.Gate{MarginMiB: -1, MaxAgeMillis: 1000},
		"negative max age": reconcile.Gate{MarginMiB: 0, MaxAgeMillis: -1},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := NewHandler(Config{Store: store, Gate: gate, AllowRequestCards: true}); err == nil {
				t.Fatalf("NewHandler accepted %s gate", name)
			}
		})
	}
	// Zero MaxAgeMillis remains valid and keeps the gate's documented
	// "age check disabled" semantics.
	if _, err := NewHandler(Config{
		Store: store, Gate: reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 0}, AllowRequestCards: true,
	}); err != nil {
		t.Fatalf("NewHandler rejected zero max age: %v", err)
	}
}
