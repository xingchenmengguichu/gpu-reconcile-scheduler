//go:build k8s

package kubescheduler

import (
	"context"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/cardownership"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

const adapterOwnershipManifest = `{
  "cards": [
    {"node":"node-a","card_id":"card-lease","uuid":"GPU-LEASE","pci_address":"0000:01:00.0","owner":"lease"},
    {"node":"node-a","card_id":"card-dra","uuid":"GPU-DRA","pci_address":"0000:02:00.0","owner":"dra"},
    {"node":"node-b","card_id":"card-dra-only","uuid":"GPU-DRA-ONLY","pci_address":"0000:03:00.0","owner":"dra"},
    {"node":"node-c","card_id":"card-conflict","uuid":"GPU-EXPECTED","pci_address":"0000:04:00.0","owner":"lease"}
  ]
}`

func adapterOwnershipPolicy(t *testing.T) *cardownership.Policy {
	t.Helper()
	policy, err := cardownership.ParsePolicy([]byte(adapterOwnershipManifest))
	if err != nil {
		t.Fatal(err)
	}
	return policy
}

func adapterOwnershipCard(id, node, uuid, pci string) model.Card {
	return model.Card{
		ID: id, Node: node, UUID: uuid, PCIAddress: pci,
		SliceCount: 4, MemoryMiB: 4096, DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096,
		MeasuredAtMillis: 1000,
	}
}

func adapterOwnershipCards() StaticCardSource {
	return StaticCardSource{
		"node-a": {
			adapterOwnershipCard("card-lease", "node-a", "GPU-LEASE", "0000:01:00.0"),
			adapterOwnershipCard("card-dra", "node-a", "GPU-DRA", "0000:02:00.0"),
		},
		"node-b": {adapterOwnershipCard("card-dra-only", "node-b", "GPU-DRA-ONLY", "0000:03:00.0")},
		"node-c": {adapterOwnershipCard("card-conflict", "node-c", "GPU-WRONG", "0000:04:00.0")},
	}
}

func TestAdapterConfigRejectsInvalidOwnershipPolicy(t *testing.T) {
	p := NewWithConfig(Config{
		MarginMiB: 0, MaxAgeMillis: 1000,
		Cards:     adapterOwnershipCards(),
		Now:       fixedNow(1000),
		Ownership: &cardownership.Policy{},
	})
	if p.initErr == nil || !strings.Contains(p.initErr.Error(), "ownership") {
		t.Fatalf("initErr = %v, want ownership policy error", p.initErr)
	}
	if status := p.Filter(context.Background(), newFakeState(), gpuPod("pod", 1, 1024), fakeNode("node-a")); status.IsSuccess() || !strings.Contains(status.Message(), "ownership") {
		t.Fatalf("invalid ownership filter = %v: %s", status.Code(), status.Message())
	}
	backend := newFakeDirectBackend()
	if _, err := NewWithDirectConfig(Config{
		Cards:     adapterOwnershipCards(),
		Ownership: &cardownership.Policy{},
		Direct:    &DirectConfig{Backend: backend, Caller: "adapter-a"},
	}); err == nil || !strings.Contains(err.Error(), "ownership") {
		t.Fatalf("direct invalid ownership err = %v, want ownership error", err)
	}

	valid := NewWithConfig(Config{
		MarginMiB: 0, MaxAgeMillis: 1000,
		Cards:     adapterOwnershipCards(),
		Now:       fixedNow(1000),
		Ownership: adapterOwnershipPolicy(t),
	})
	if valid.initErr != nil {
		t.Fatalf("valid ownership initErr = %v", valid.initErr)
	}
}

func TestAdapterLocalOwnershipFilterScoreReserve(t *testing.T) {
	plugin := NewWithConfig(Config{
		MarginMiB: 0, MaxAgeMillis: 1000,
		Cards:     adapterOwnershipCards(),
		Now:       fixedNow(1000),
		Ownership: adapterOwnershipPolicy(t),
	})
	ctx := context.Background()
	pod := gpuPod("pod", 1, 1024)

	// node-a has both lease- and DRA-owned cards; only the lease card is used.
	if status := plugin.Filter(ctx, newFakeState(), pod, fakeNode("node-a")); !status.IsSuccess() {
		t.Fatalf("mixed node filter = %v: %s", status.Code(), status.Message())
	}
	if score, status := plugin.Score(ctx, newFakeState(), pod, fakeNode("node-a")); !status.IsSuccess() || score <= 0 {
		t.Fatalf("mixed node score = %d/%v: %s", score, status.Code(), status.Message())
	}
	state := newFakeState()
	if status := plugin.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("mixed node reserve = %v: %s", status.Code(), status.Message())
	}
	data := readCycleData(state)
	if data == nil || data.Placement.CardID != "card-lease" {
		t.Fatalf("reserved placement = %+v, want card-lease", data)
	}
	if leases := plugin.LocalLeases(); len(leases) != 1 || leases[0].Placement.CardID != "card-lease" {
		t.Fatalf("local leases = %+v, want one on card-lease", leases)
	}

	for _, node := range []string{"node-b", "node-c"} {
		if status := plugin.Filter(ctx, newFakeState(), pod, fakeNode(node)); status.IsSuccess() || !strings.Contains(status.Message(), "card_ownership") {
			t.Fatalf("filter %s = %v: %s, want card_ownership", node, status.Code(), status.Message())
		}
		if _, status := plugin.Score(ctx, newFakeState(), pod, fakeNode(node)); status.IsSuccess() || !strings.Contains(status.Message(), "card_ownership") {
			t.Fatalf("score %s = %v: %s, want card_ownership", node, status.Code(), status.Message())
		}
		before := len(plugin.LocalLeases())
		if status := plugin.Reserve(ctx, newFakeState(), pod, node); status.IsSuccess() || !strings.Contains(status.Message(), "card_ownership") {
			t.Fatalf("reserve %s = %v: %s, want card_ownership", node, status.Code(), status.Message())
		}
		if len(plugin.LocalLeases()) != before {
			t.Fatalf("rejected reserve on %s mutated local leases", node)
		}
	}
}

func TestAdapterDirectOwnershipFilterAndReserve(t *testing.T) {
	backend := newFakeDirectBackend()
	plugin, err := NewWithDirectConfig(Config{
		MarginMiB: 0, MaxAgeMillis: 1000,
		Cards:     adapterOwnershipCards(),
		Now:       fixedNow(1500),
		Ownership: adapterOwnershipPolicy(t),
		Direct:    &DirectConfig{Backend: backend, Caller: "adapter-a"},
	})
	if err != nil {
		t.Fatalf("NewWithDirectConfig: %v", err)
	}
	ctx := context.Background()
	pod := gpuPod("pod", 1, 1024)

	for _, node := range []string{"node-b", "node-c"} {
		if status := plugin.Filter(ctx, newFakeState(), pod, fakeNode(node)); status.IsSuccess() || !strings.Contains(status.Message(), "card_ownership") {
			t.Fatalf("direct filter %s = %v: %s, want card_ownership", node, status.Code(), status.Message())
		}
		state := newFakeState()
		status := plugin.Reserve(ctx, state, pod, node)
		if status.IsSuccess() || !strings.Contains(status.Message(), "card_ownership") {
			t.Fatalf("direct reserve %s = %v: %s, want card_ownership", node, status.Code(), status.Message())
		}
		if data := readCycleData(state); data != nil && data.LeaseID != "" {
			t.Fatalf("rejected direct reserve on %s wrote lease %q", node, data.LeaseID)
		}
	}
	for _, placement := range []model.Placement{
		{Node: "node-a", CardID: "card-dra"},
		{Node: "node-b", CardID: "card-dra-only"},
		{Node: "node-c", CardID: "card-conflict"},
	} {
		if _, _, err := plugin.directReserveForPlacement(model.Pod{ID: "pod", Slices: 1, MemoryMiB: 1024}, placement, "req-"+placement.CardID); err == nil || !errors.Is(err, errCardOwnership) || !strings.Contains(err.Error(), "card_ownership") {
			t.Fatalf("directReserveForPlacement(%+v) err = %v, want card_ownership", placement, err)
		}
	}
	if backend.casCount() != 0 {
		t.Fatalf("rejected direct reserves issued %d CAS calls, want 0", backend.casCount())
	}
	if leases := directSnapshot(t, plugin); len(leases) != 0 {
		t.Fatalf("rejected direct reserves mutated store: %+v", leases)
	}

	state := newFakeState()
	if status := plugin.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("direct mixed node reserve = %v: %s", status.Code(), status.Message())
	}
	data := readCycleData(state)
	if data == nil || data.Placement.CardID != "card-lease" {
		t.Fatalf("direct reserved placement = %+v, want card-lease", data)
	}
	if leases := directSnapshot(t, plugin); len(leases) != 1 || leases[0].Placement.CardID != "card-lease" {
		t.Fatalf("direct leases = %+v, want one on card-lease", leases)
	}
}

func TestAdapterRemoteOwnershipAndAdmissionAuthority(t *testing.T) {
	dir := t.TempDir()
	store, err := lease.OpenStore(filepath.Join(dir, "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	allCards := []model.Card{
		adapterOwnershipCard("card-lease", "node-a", "GPU-LEASE", "0000:01:00.0"),
		adapterOwnershipCard("card-dra", "node-a", "GPU-DRA", "0000:02:00.0"),
		adapterOwnershipCard("card-dra-only", "node-b", "GPU-DRA-ONLY", "0000:03:00.0"),
		adapterOwnershipCard("card-conflict", "node-c", "GPU-WRONG", "0000:04:00.0"),
	}
	handler, err := admission.NewHandler(admission.Config{
		Store:     store,
		Gate:      reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		Cards:     staticAdmissionCards(allCards),
		Ownership: adapterOwnershipPolicy(t),
		Token:     "secret",
		Now:       func() int64 { return 1500 },
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler.Mux())
	t.Cleanup(server.Close)
	client, err := admissionclient.New(server.URL, "secret")
	if err != nil {
		t.Fatal(err)
	}
	plugin := NewWithConfig(Config{
		MarginMiB: 0, MaxAgeMillis: 1000,
		Cards:     adapterOwnershipCards(),
		Now:       fixedNow(1500),
		Ownership: adapterOwnershipPolicy(t),
		Admission: client,
	})
	ctx := context.Background()
	pod := gpuPod("remote-pod", 1, 1024)
	for _, node := range []string{"node-b", "node-c"} {
		if status := plugin.Filter(ctx, newFakeState(), pod, fakeNode(node)); status.IsSuccess() || !strings.Contains(status.Message(), "card_ownership") {
			t.Fatalf("remote filter %s = %v: %s, want card_ownership", node, status.Code(), status.Message())
		}
		state := newFakeState()
		if status := plugin.Reserve(ctx, state, pod, node); status.IsSuccess() || !strings.Contains(status.Message(), "card_ownership") {
			t.Fatalf("remote reserve %s = %v: %s, want card_ownership", node, status.Code(), status.Message())
		}
		if data := readCycleData(state); data != nil && data.LeaseID != "" {
			t.Fatalf("rejected remote reserve on %s wrote lease %q", node, data.LeaseID)
		}
	}
	statusResp, err := client.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if statusResp.Live != 0 || len(statusResp.Leases) != 0 {
		t.Fatalf("remote status after rejected reserves = %+v, want empty", statusResp)
	}
	// Admission remains authoritative even if an adapter is not configured with
	// the ownership policy: the direct client call is rejected with the stable
	// card_ownership error code and no lease is created.
	_, err = client.ReservePod(ctx, model.Pod{ID: "client-dra", Slices: 1, MemoryMiB: 1024}, "node-b", "card-dra-only", "client-req")
	var apiErr *admissionclient.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != admission.ErrorCodeCardOwnership {
		t.Fatalf("admission client DRA reserve err = %v, want APIError card_ownership", err)
	}

	state := newFakeState()
	if status := plugin.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("remote mixed node reserve = %v: %s", status.Code(), status.Message())
	}
	data := readCycleData(state)
	if data == nil || data.Placement.CardID != "card-lease" || data.LeaseID == "" {
		t.Fatalf("remote reserved placement = %+v, want lease on card-lease", data)
	}
	if status := plugin.PreBind(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("remote prebind = %v: %s", status.Code(), status.Message())
	}
	statusResp, err = client.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if statusResp.Live != 1 || statusResp.Leases[0].CardID != "card-lease" || statusResp.Leases[0].State != string(model.LeaseActive) {
		t.Fatalf("remote status after reserve = %+v", statusResp)
	}
}

func TestAdapterOwnershipNoPolicyLegacyParity(t *testing.T) {
	plugin := NewWithConfig(Config{
		MarginMiB: 0, MaxAgeMillis: 1000,
		Cards: StaticCardSource{
			"node-dra": {adapterOwnershipCard("card-dra", "node-dra", "GPU-DRA", "0000:02:00.0")},
		},
		Now: fixedNow(1000),
	})
	ctx := context.Background()
	pod := gpuPod("pod", 1, 1024)
	if status := plugin.Filter(ctx, newFakeState(), pod, fakeNode("node-dra")); !status.IsSuccess() {
		t.Fatalf("legacy no-policy filter = %v: %s", status.Code(), status.Message())
	}
	if score, status := plugin.Score(ctx, newFakeState(), pod, fakeNode("node-dra")); !status.IsSuccess() || score <= 0 {
		t.Fatalf("legacy no-policy score = %d/%v: %s", score, status.Code(), status.Message())
	}
	state := newFakeState()
	if status := plugin.Reserve(ctx, state, pod, "node-dra"); !status.IsSuccess() {
		t.Fatalf("legacy no-policy reserve = %v: %s", status.Code(), status.Message())
	}
	if data := readCycleData(state); data == nil || data.Placement.CardID != "card-dra" {
		t.Fatalf("legacy reserved placement = %+v, want card-dra", data)
	}
}
