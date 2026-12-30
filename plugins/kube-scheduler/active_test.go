//go:build k8s

package kubescheduler

import (
	"context"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/kube-scheduler/framework"
)

func activeGPUPod(name string, slices, memoryMiB int64) *v1.Pod {
	pod := gpuPod(name, slices, memoryMiB)
	pod.UID = types.UID("uid-" + name)
	return pod
}

func activePluginEvidence(record model.Lease, observedAtMillis int64) lease.TerminalEvidence {
	return lease.TerminalEvidence{
		PodGone: true, DeviceReleased: true,
		ObservedAtMillis: observedAtMillis, PodGoneAtMillis: observedAtMillis, DeviceReleasedAtMillis: observedAtMillis,
		LeaseID: record.ID, PodUID: record.PodUID,
		CardID: record.Placement.CardID, Node: record.Placement.Node,
	}
}

func TestActiveAdapterRejectsDisabledFreshness(t *testing.T) {
	base := Config{
		MarginMiB:    0,
		MaxAgeMillis: 1000,
		Cards:        StaticCardSource{"node-a": {freshCard()}},
		Now:          fixedNow(1500),
	}
	cases := []struct {
		name   string
		mutate func(*Config)
		want   string
	}{
		{name: "zero max age", mutate: func(c *Config) { c.MaxAgeMillis = 0 }, want: "MaxAgeMillis"},
		{name: "negative max age", mutate: func(c *Config) { c.MaxAgeMillis = -1 }, want: "MaxAgeMillis"},
		{name: "allow no max age", mutate: func(c *Config) { c.AllowNoMaxAge = true }, want: "AllowNoMaxAge"},
		{name: "disable freshness check", mutate: func(c *Config) { c.DisableFreshnessCheck = true }, want: "DisableFreshnessCheck"},
		{name: "negative margin", mutate: func(c *Config) { c.MarginMiB = -1 }, want: "MarginMiB"},
		{name: "missing card source", mutate: func(c *Config) { c.Cards = nil }, want: "card source"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base
			tc.mutate(&cfg)
			p := NewActiveWithConfig(cfg)
			if p.initErr == nil || !strings.Contains(p.initErr.Error(), tc.want) {
				t.Fatalf("NewActiveWithConfig initErr = %v, want substring %q", p.initErr, tc.want)
			}
		})
	}
}

func TestActiveLocalAdapterEnforcesFreshActivationAndEvidence(t *testing.T) {
	source := &activationCardSource{cards: map[string][]model.Card{"node-a": {activationBaseCard()}}}
	p := NewActiveWithConfig(Config{
		MarginMiB:            0,
		MaxAgeMillis:         1000,
		DeclaredMaxAgeMillis: 1000,
		Cards:                source,
		Now:                  fixedNow(1500),
	})
	if p.initErr != nil {
		t.Fatalf("NewActiveWithConfig: %v", p.initErr)
	}
	if !p.requireFreshness || !p.requireFreshActivation {
		t.Fatalf("active flags freshness=%v freshActivation=%v, want both true", p.requireFreshness, p.requireFreshActivation)
	}
	if !p.leases.RequireTerminalEvidence() {
		t.Fatal("active local adapter did not enable strict terminal evidence")
	}

	ctx := context.Background()
	state := newFakeState()
	pod := activeGPUPod("active-local", 1, 1024)
	if status := p.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("reserve = %v: %s", status.Code(), status.Message())
	}
	data := readCycleData(state)
	if data == nil || data.LeaseID == "" {
		t.Fatalf("cycle data after reserve = %+v", data)
	}

	stale := activationBaseCard()
	stale.MeasuredAtMillis = 100
	source.set("node-a", stale)
	status := p.PreBind(ctx, state, pod, "node-a")
	if status.IsSuccess() || !strings.Contains(status.Message(), "stale_telemetry") {
		t.Fatalf("stale PreBind = %v: %s, want stale_telemetry", status.Code(), status.Message())
	}
	if current, ok := p.leases.Get(data.LeaseID); !ok || current.State != model.LeasePending {
		t.Fatalf("rejected activation changed lease = %+v ok=%v", current, ok)
	}

	source.set("node-a", activationBaseCard())
	if status := p.PreBind(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("fresh PreBind = %v: %s", status.Code(), status.Message())
	}
	if current, ok := p.leases.Get(data.LeaseID); !ok || current.State != model.LeaseActive {
		t.Fatalf("active lease after PreBind = %+v ok=%v", current, ok)
	}

	if err := p.CompleteLocalLease(data.LeaseID, 1600); !errors.Is(err, lease.ErrTerminalEvidenceRequired) {
		t.Fatalf("CompleteLocalLease without evidence = %v, want ErrTerminalEvidenceRequired", err)
	}
	if reclaimed, err := p.ReclaimLocalLeases(100_000, 1); err != nil || len(reclaimed) != 0 {
		t.Fatalf("ReclaimLocalLeases reclaimed active lease: %+v err=%v", reclaimed, err)
	}
	current, ok := p.leases.Get(data.LeaseID)
	if !ok {
		t.Fatalf("active local lease %q missing", data.LeaseID)
	}
	evidence := activePluginEvidence(current, 1500)
	if err := p.CompleteLocalLeaseWithEvidence(data.LeaseID, 1600, evidence); err != nil {
		t.Fatalf("CompleteLocalLeaseWithEvidence: %v", err)
	}
}

func TestActiveDirectAdapterRequiresEvidenceAndRejectsMixedAuthority(t *testing.T) {
	backend := newFakeDirectBackend()
	source := &activationCardSource{cards: map[string][]model.Card{"node-a": {activationBaseCard()}}}
	cfg := Config{
		MarginMiB:            0,
		MaxAgeMillis:         1000,
		DeclaredMaxAgeMillis: 1000,
		Cards:                source,
		Now:                  fixedNow(1500),
		Direct:               &DirectConfig{Backend: backend, Caller: "adapter-a"},
	}
	p, err := NewActiveWithDirectConfig(cfg)
	if err != nil {
		t.Fatalf("NewActiveWithDirectConfig: %v", err)
	}
	if !p.requireFreshActivation {
		t.Fatal("active direct adapter did not enable fresh activation")
	}
	if !p.direct.store.RequireTerminalEvidence() {
		t.Fatal("active direct adapter did not enable strict terminal evidence")
	}

	ctx := context.Background()
	state := newFakeState()
	pod := activeGPUPod("active-direct", 1, 1024)
	if status := p.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("reserve = %v: %s", status.Code(), status.Message())
	}
	data := readCycleData(state)
	if data == nil || data.LeaseID == "" {
		t.Fatalf("cycle data after reserve = %+v", data)
	}
	if status := p.PreBind(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("PreBind = %v: %s", status.Code(), status.Message())
	}
	if _, err := p.CompleteDirectLease(data.LeaseID, "", 2000); !errors.Is(err, lease.ErrTerminalEvidenceRequired) {
		t.Fatalf("CompleteDirectLease without evidence = %v, want ErrTerminalEvidenceRequired", err)
	}
	if reclaimed, err := p.ReclaimDirectLeases(100_000, 1); err != nil || len(reclaimed) != 0 {
		t.Fatalf("ReclaimDirectLeases reclaimed active lease: %+v err=%v", reclaimed, err)
	}
	current, ok := p.direct.store.Manager().Get(data.LeaseID)
	if !ok {
		t.Fatalf("active direct lease %q missing", data.LeaseID)
	}
	evidence := activePluginEvidence(current, 1500)
	if _, err := p.CompleteDirectLeaseWithEvidence(data.LeaseID, "", 2000, evidence); err != nil {
		t.Fatalf("CompleteDirectLeaseWithEvidence: %v", err)
	}

	mixed := cfg
	mixed.Admission = &failingReserveClient{}
	if _, err := NewActiveWithDirectConfig(mixed); !errors.Is(err, ErrDirectConfig) {
		t.Fatalf("NewActiveWithDirectConfig with Admission = %v, want ErrDirectConfig", err)
	}
	if rejected := NewActiveWithConfig(cfg); rejected.initErr == nil || !errors.Is(rejected.initErr, ErrDirectConfig) {
		t.Fatalf("NewActiveWithConfig with Direct initErr = %v, want ErrDirectConfig", rejected.initErr)
	}

	remote := NewActiveWithConfig(Config{
		MarginMiB:    0,
		MaxAgeMillis: 1000,
		Cards:        StaticCardSource{"node-a": {freshCard()}},
		Now:          fixedNow(1500),
		Admission:    &failingReserveClient{},
	})
	if remote.initErr != nil {
		t.Fatalf("NewActiveWithConfig remote: %v", remote.initErr)
	}
	if remote.admission == nil || remote.direct != nil {
		t.Fatalf("active remote authority = admission:%v direct:%v, want admission only", remote.admission, remote.direct)
	}
	if remote.LocalLeases() != nil {
		t.Fatalf("active remote adapter exposed local leases: %+v", remote.LocalLeases())
	}
	if err := remote.CompleteLocalLease("lease-1", 1600); !errors.Is(err, ErrRemoteAdmissionLeases) {
		t.Fatalf("active remote CompleteLocalLease = %v, want ErrRemoteAdmissionLeases", err)
	}
}

func TestActiveLocalAdapterBindRequiresActiveLease(t *testing.T) {
	calls := 0
	source := &activationCardSource{cards: map[string][]model.Card{"node-a": {activationBaseCard()}}}
	p := NewActiveWithConfig(Config{
		MarginMiB:            0,
		MaxAgeMillis:         1000,
		DeclaredMaxAgeMillis: 1000,
		Cards:                source,
		Now:                  fixedNow(1500),
		BindFunc: func(model.Pod, model.Placement) error {
			calls++
			return nil
		},
	})
	if p.initErr != nil {
		t.Fatalf("NewActiveWithConfig: %v", p.initErr)
	}
	ctx := context.Background()
	state := newFakeState()
	pod := activeGPUPod("active-bind", 1, 1024)
	if status := p.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("reserve = %v: %s", status.Code(), status.Message())
	}
	if status := p.Bind(ctx, state, pod, "node-a"); status.IsSuccess() {
		t.Fatal("Bind accepted a pending lease before PreBind activated it")
	}
	if calls != 0 {
		t.Fatalf("bindFunc called %d times for a pending lease, want 0", calls)
	}
	if status := p.PreBind(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("PreBind = %v: %s", status.Code(), status.Message())
	}
	if status := p.Bind(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("Bind after PreBind = %v: %s", status.Code(), status.Message())
	}
	if calls != 1 {
		t.Fatalf("bindFunc called %d times, want 1", calls)
	}
}

func TestActiveRemoteAdapterRevalidatesFreshnessAtPreBind(t *testing.T) {
	source := &activationCardSource{cards: map[string][]model.Card{"node-a": {activationBaseCard()}}}
	activations := 0
	client := &stubAdmissionClient{
		reserve: func(_ context.Context, pod model.Pod, node, cardID, _ string) (model.Lease, error) {
			return model.Lease{
				ID: "lease-remote", PodID: pod.ID, State: model.LeasePending,
				Placement: model.Placement{Node: node, CardID: cardID},
				Slices:    pod.Slices, MemoryMiB: pod.MemoryMiB,
				Tenant: pod.Tenant, Sensitive: pod.Sensitive,
			}, nil
		},
		activate: func(_ context.Context, leaseID, _ string) (model.Lease, error) {
			activations++
			return model.Lease{
				ID: leaseID, State: model.LeaseActive,
				Placement: model.Placement{Node: "node-a", CardID: "card-a"},
			}, nil
		},
	}
	p := NewActiveWithConfig(Config{
		MarginMiB:            0,
		MaxAgeMillis:         1000,
		DeclaredMaxAgeMillis: 1000,
		Cards:                source,
		Now:                  fixedNow(1500),
		Admission:            client,
	})
	if p.initErr != nil {
		t.Fatalf("NewActiveWithConfig: %v", p.initErr)
	}
	ctx := context.Background()
	state := newFakeState()
	pod := activeGPUPod("active-remote", 1, 1024)
	if status := p.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("reserve = %v: %s", status.Code(), status.Message())
	}
	stale := activationBaseCard()
	stale.MeasuredAtMillis = 100
	source.set("node-a", stale)
	status := p.PreBind(ctx, state, pod, "node-a")
	if status.IsSuccess() || !strings.Contains(status.Message(), "stale_telemetry") {
		t.Fatalf("stale PreBind = %v: %s, want stale_telemetry", status.Code(), status.Message())
	}
	if activations != 0 {
		t.Fatalf("remote activate called %d times for a stale card, want 0", activations)
	}
	source.set("node-a", activationBaseCard())
	if status := p.PreBind(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("fresh PreBind = %v: %s", status.Code(), status.Message())
	}
	if activations != 1 {
		t.Fatalf("remote activate called %d times, want 1", activations)
	}
}

func TestActiveRemoteAdapterConcurrentReserveSerializesCapacity(t *testing.T) {
	card := model.Card{
		ID: "card-a", Node: "node-a", Form: model.FormTimeSlice,
		SliceCount: 4, MemoryMiB: 4096,
		DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096, MeasuredUsedMiB: 0,
		MeasuredAtMillis: 1000,
	}
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	handler, err := admission.NewActiveHandler(admission.Config{
		Store: store,
		Gate:  reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		Cards: staticAdmissionCards{card},
		Callers: []admission.Caller{
			{Name: "owner", Token: "owner-token"},
			{Name: "observer", Token: "observer-token", EvidenceObserver: true},
		},
		EvidenceMaxAgeMillis: 1000,
		Now:                  func() int64 { return 1500 },
	})
	if err != nil {
		t.Fatalf("NewActiveHandler: %v", err)
	}
	server := httptest.NewServer(handler.Mux())
	t.Cleanup(server.Close)
	client, err := admissionclient.New(server.URL, "owner-token")
	if err != nil {
		t.Fatal(err)
	}
	observer, err := admissionclient.New(server.URL, "observer-token")
	if err != nil {
		t.Fatal(err)
	}
	binds := 0
	p := NewActiveWithConfig(Config{
		MarginMiB:    0,
		MaxAgeMillis: 1000,
		Cards:        StaticCardSource{"node-a": {card}},
		Now:          fixedNow(1500),
		BindFunc: func(model.Pod, model.Placement) error {
			binds++
			return nil
		},
		Admission: client,
	})
	if p.initErr != nil {
		t.Fatalf("NewActiveWithConfig: %v", p.initErr)
	}
	ctx := context.Background()
	const workers = 6
	states := make([]*fakeCycleState, workers)
	pods := make([]*v1.Pod, workers)
	for index := 0; index < workers; index++ {
		states[index] = newFakeState()
		pods[index] = activeGPUPod("active-remote-race-"+string(rune('a'+index)), 1, 3072)
		if status := p.Filter(ctx, states[index], pods[index], fakeNode("node-a")); !status.IsSuccess() {
			t.Fatalf("Filter before race = %v: %s", status.Code(), status.Message())
		}
	}
	statuses := make(chan *framework.Status, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for index := 0; index < workers; index++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			statuses <- p.Reserve(ctx, states[index], pods[index], "node-a")
		}(index)
	}
	close(start)
	wg.Wait()
	close(statuses)
	winner := -1
	succeeded := 0
	for status := range statuses {
		if status.IsSuccess() {
			succeeded++
		}
	}
	if succeeded != 1 {
		t.Fatalf("reserve succeeded %d times, want 1", succeeded)
	}
	// Identify the single winner from CycleState rather than status channel order.
	for index := 0; index < workers; index++ {
		data := readCycleData(states[index])
		if data != nil && data.LeaseID != "" {
			if winner != -1 {
				t.Fatalf("multiple concurrent reserves recorded a lease: %d and %d", winner, index)
			}
			winner = index
		}
	}
	if winner == -1 {
		t.Fatal("no concurrent reserve recorded a lease")
	}
	snap, err := store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	live := make([]model.Lease, 0, len(snap.Leases))
	for _, item := range snap.Leases {
		if item.State == model.LeasePending || item.State == model.LeaseActive {
			live = append(live, item)
		}
	}
	if len(live) != 1 || live[0].State != model.LeasePending {
		t.Fatalf("live leases after concurrent reserve = %+v, want one pending", live)
	}
	if status := p.PreBind(ctx, states[winner], pods[winner], "node-a"); !status.IsSuccess() {
		t.Fatalf("winner PreBind = %v: %s", status.Code(), status.Message())
	}
	if status := p.Bind(ctx, states[winner], pods[winner], "node-a"); !status.IsSuccess() {
		t.Fatalf("winner Bind = %v: %s", status.Code(), status.Message())
	}
	if binds != 1 {
		t.Fatalf("bindFunc called %d times, want 1", binds)
	}
	evidence := activePluginEvidence(live[0], 1500)
	if _, err := observer.CompleteWithEvidence(ctx, live[0].ID, "complete-race", evidence); err != nil {
		t.Fatalf("complete winner with evidence: %v", err)
	}
	if _, err := client.ReservePod(ctx, model.Pod{ID: "after-release", PodUID: "pod-uid-after-release", Slices: 1, MemoryMiB: 3072}, "node-a", "card-a", "after-release"); err != nil {
		t.Fatalf("reserve after release: %v", err)
	}
}
