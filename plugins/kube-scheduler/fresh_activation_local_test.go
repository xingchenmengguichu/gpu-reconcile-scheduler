//go:build k8s

package kubescheduler

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

type activationCardSource struct {
	mu    sync.Mutex
	cards map[string][]model.Card
	err   error
	calls int
}

func (s *activationCardSource) NodeCards(nodeName string) ([]model.Card, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	cards, ok := s.cards[nodeName]
	if !ok {
		return nil, errors.New("no cards")
	}
	return append([]model.Card(nil), cards...), nil
}

func (s *activationCardSource) set(nodeName string, cards ...model.Card) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cards = map[string][]model.Card{nodeName: append([]model.Card(nil), cards...)}
}

func (s *activationCardSource) setError(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.err = err
}

func activationBaseCard() model.Card {
	card := freshCard()
	card.MeasuredAtMillis = 1400
	card.DeclaredSampledAtMillis = 1400
	return card
}

func TestAdapterFreshActivationConfigRequiresCardSource(t *testing.T) {
	p := NewWithConfig(Config{
		MarginMiB: 0, MaxAgeMillis: 1000, RequireFreshActivation: true, Now: fixedNow(1500),
	})
	if p.initErr == nil || !strings.Contains(p.initErr.Error(), "RequireFreshActivation") {
		t.Fatalf("RequireFreshActivation without Cards initErr = %v", p.initErr)
	}
}

func TestDirectFreshActivationRevalidatesAtPreBind(t *testing.T) {
	now := int64(1500)
	source := &activationCardSource{cards: map[string][]model.Card{"node-a": {activationBaseCard()}}}
	backend := newFakeDirectBackend()
	p, err := NewWithDirectConfig(Config{
		MarginMiB: 0, MaxAgeMillis: 1000, DeclaredMaxAgeMillis: 1000,
		Cards: source, Now: func() time.Time { return time.UnixMilli(now) },
		RequireFreshActivation: true, RequireSliceAccounting: true,
		Direct: &DirectConfig{Backend: backend, Caller: "adapter-a"},
	})
	if err != nil {
		t.Fatalf("NewWithDirectConfig: %v", err)
	}
	card := activationBaseCard()
	card.MeasuredSliceKnown = true
	card.MeasuredUsedSlices = 1
	source.set("node-a", card)
	ctx := context.Background()
	state := newFakeState()
	pod := gpuPod("activation-strict", 1, 1024)
	if status := p.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("reserve = %v: %s", status.Code(), status.Message())
	}
	data := readCycleData(state)
	if data == nil || data.LeaseID == "" {
		t.Fatalf("cycle data after reserve = %+v", data)
	}

	mutations := []struct {
		name string
		card model.Card
		want string
	}{
		{
			name: "stale flag",
			card: func() model.Card { c := activationBaseCard(); c.Stale = true; return c }(),
			want: "stale_telemetry",
		},
		{
			name: "future measured timestamp",
			card: func() model.Card { c := activationBaseCard(); c.MeasuredAtMillis = 3000; return c }(),
			want: "stale_telemetry",
		},
		{
			name: "measured shortfall",
			card: func() model.Card {
				c := activationBaseCard()
				c.MeasuredFreeMiB = 256
				c.MeasuredSliceKnown = true
				c.MeasuredUsedSlices = 1
				return c
			}(),
			want: "measured_shortfall",
		},
		{
			name: "declared stale",
			card: func() model.Card {
				c := activationBaseCard()
				c.DeclaredSampledAtMillis = 400
				return c
			}(),
			want: "declared_stale",
		},
		{
			name: "feasibility declared memory",
			card: func() model.Card {
				c := activationBaseCard()
				c.DeclaredFreeMiB = 256
				c.MeasuredSliceKnown = true
				c.MeasuredUsedSlices = 1
				return c
			}(),
			want: "declared_memory",
		},
		{
			name: "measured slice unknown",
			card: activationBaseCard(),
			want: "measured_slice_unknown",
		},
	}
	for _, tc := range mutations {
		t.Run(tc.name, func(t *testing.T) {
			source.set("node-a", tc.card)
			status := p.PreBind(ctx, state, pod, "node-a")
			if status.IsSuccess() || !strings.Contains(status.Message(), tc.want) {
				t.Fatalf("strict PreBind = %v: %s, want rejection containing %q", status.Code(), status.Message(), tc.want)
			}
			leases := directSnapshot(t, p)
			if len(leases) != 1 || leases[0].ID != data.LeaseID || leases[0].State != model.LeasePending {
				t.Fatalf("rejected activation changed lease: %+v", leases)
			}
		})
	}

	// A fresh, owned, measured-slice-accounted card activates.
	okCard := activationBaseCard()
	okCard.MeasuredSliceKnown = true
	okCard.MeasuredUsedSlices = 1
	source.set("node-a", okCard)
	if status := p.PreBind(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("fresh PreBind = %v: %s", status.Code(), status.Message())
	}
	if leases := directSnapshot(t, p); len(leases) != 1 || leases[0].State != model.LeaseActive {
		t.Fatalf("leases after activation = %+v, want active", leases)
	}
	// A replay after a successful activation is not rejected by a later stale
	// snapshot; request_key replay semantics are retained.
	stale := activationBaseCard()
	stale.Stale = true
	source.set("node-a", stale)
	if status := p.PreBind(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("activation replay = %v: %s", status.Code(), status.Message())
	}
}

func TestDirectFreshActivationDefaultOffSkipsRevalidation(t *testing.T) {
	now := int64(1500)
	source := &activationCardSource{cards: map[string][]model.Card{"node-a": {activationBaseCard()}}}
	backend := newFakeDirectBackend()
	p, err := NewWithDirectConfig(Config{
		MarginMiB: 0, MaxAgeMillis: 1000,
		Cards: source, Now: func() time.Time { return time.UnixMilli(now) },
		Direct: &DirectConfig{Backend: backend, Caller: "adapter-a"},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	state := newFakeState()
	pod := gpuPod("activation-legacy", 1, 1024)
	if status := p.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("reserve = %v: %s", status.Code(), status.Message())
	}
	stale := activationBaseCard()
	stale.Stale = true
	source.set("node-a", stale)
	if status := p.PreBind(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("legacy PreBind with stale source = %v: %s", status.Code(), status.Message())
	}
	if leases := directSnapshot(t, p); len(leases) != 1 || leases[0].State != model.LeaseActive {
		t.Fatalf("legacy leases after activation = %+v, want active", leases)
	}
}

func TestLocalFreshActivationRevalidatesAtPreBind(t *testing.T) {
	source := &activationCardSource{cards: map[string][]model.Card{"node-a": {activationBaseCard()}}}
	p := NewWithConfig(Config{
		MarginMiB: 0, MaxAgeMillis: 1000, DeclaredMaxAgeMillis: 1000,
		Cards: source, Now: fixedNow(1500), RequireFreshActivation: true,
	})
	if p.initErr != nil {
		t.Fatalf("local plugin init: %v", p.initErr)
	}
	ctx := context.Background()
	state := newFakeState()
	pod := gpuPod("activation-local", 1, 1024)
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
		t.Fatalf("local stale PreBind = %v: %s, want stale_telemetry", status.Code(), status.Message())
	}
	if current, ok := p.leases.Get(data.LeaseID); !ok || current.State != model.LeasePending {
		t.Fatalf("rejected local activation changed lease = %+v ok=%v", current, ok)
	}
	source.setError(errors.New("snapshot unavailable"))
	status = p.PreBind(ctx, state, pod, "node-a")
	if status.IsSuccess() || !strings.Contains(status.Message(), "snapshot unavailable") {
		t.Fatalf("local source-failure PreBind = %v: %s, want source error", status.Code(), status.Message())
	}
	source.setError(nil)
	source.set("node-a", activationBaseCard())
	if status := p.PreBind(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("local fresh PreBind = %v: %s", status.Code(), status.Message())
	}
	if current, ok := p.leases.Get(data.LeaseID); !ok || current.State != model.LeaseActive {
		t.Fatalf("local lease after activation = %+v ok=%v, want active", current, ok)
	}
}

func TestDirectActivationWindowStrictAndLegacy(t *testing.T) {
	for _, tc := range []struct {
		name     string
		require  bool
		wantErr  bool
		wantErrT string
	}{
		{name: "legacy activates after scheduled end", require: false},
		{name: "strict rejects after scheduled end", require: true, wantErr: true, wantErrT: "activation"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := int64(1500)
			backend := newFakeDirectBackend()
			p, err := NewWithDirectConfig(Config{
				MarginMiB: 0, MaxAgeMillis: 1000,
				Cards:                   StaticCardSource{"node-a": {freshCard()}},
				Now:                     func() time.Time { return time.UnixMilli(now) },
				RequireActivationWindow: tc.require,
				Direct:                  &DirectConfig{Backend: backend, Caller: "adapter-a"},
			})
			if err != nil {
				t.Fatal(err)
			}
			card := freshCard()
			modelPod, err := fromKubePod(gpuPod("window-direct", 1, 1024))
			if err != nil {
				t.Fatal(err)
			}
			placement := model.Placement{Node: "node-a", CardID: "card-a"}
			created, _, err := p.direct.store.ReserveWithOptions(modelPod, placement, card, 1000, lease.CreateOptions{
				RequestID: "reserve-window-direct", Caller: "adapter-a",
				ScheduledStartMillis: 1000, ScheduledEndMillis: 2000,
			})
			if err != nil {
				t.Fatalf("seed pending lease: %v", err)
			}
			state := newFakeState()
			state.Write(stateKey, &cycleData{LeaseID: created.ID, Placement: placement})
			now = 3000
			status := p.PreBind(context.Background(), state, gpuPod("window-direct", 1, 1024), "node-a")
			if tc.wantErr {
				if status.IsSuccess() {
					t.Fatalf("strict activation window accepted elapsed lease: %s", status.Message())
				}
				if leases := directSnapshot(t, p); len(leases) != 1 || leases[0].State != model.LeasePending {
					t.Fatalf("strict activation window changed lease: %+v", leases)
				}
				return
			}
			if !status.IsSuccess() {
				t.Fatalf("legacy PreBind = %v: %s", status.Code(), status.Message())
			}
			if leases := directSnapshot(t, p); len(leases) != 1 || leases[0].State != model.LeaseActive {
				t.Fatalf("legacy leases after activation = %+v, want active", leases)
			}
		})
	}
}

func TestLocalActivationWindowStrictAndLegacy(t *testing.T) {
	for _, tc := range []struct {
		name    string
		require bool
		wantErr bool
	}{
		{name: "legacy activates after scheduled end", require: false},
		{name: "strict rejects after scheduled end", require: true, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require := tc.require
			p := NewWithConfig(Config{
				MarginMiB: 0, MaxAgeMillis: 1000,
				Cards: StaticCardSource{"node-a": {freshCard()}},
				Now:   fixedNow(3000), RequireActivationWindow: require,
			})
			if p.initErr != nil {
				t.Fatal(p.initErr)
			}
			pending := model.Lease{
				ID: "lease-9", PodID: "default/window-local", CreateKind: "reserve",
				Placement: model.Placement{Node: "node-a", CardID: "card-a"},
				State:     model.LeasePending, StartMillis: 1000, LastActiveMillis: 1000,
				ScheduledStartMillis: 1000, ScheduledEndMillis: 2000,
				Slices: 1, MemoryMiB: 1024,
			}
			if err := p.leases.Restore([]model.Lease{pending}); err != nil {
				t.Fatalf("restore pending lease: %v", err)
			}
			state := newFakeState()
			state.Write(stateKey, &cycleData{LeaseID: pending.ID, Placement: pending.Placement})
			status := p.PreBind(context.Background(), state, gpuPod("window-local", 1, 1024), "node-a")
			if tc.wantErr {
				if status.IsSuccess() {
					t.Fatalf("strict local activation window accepted elapsed lease: %s", status.Message())
				}
				if current, ok := p.leases.Get(pending.ID); !ok || current.State != model.LeasePending {
					t.Fatalf("strict local activation changed lease: %+v ok=%v", current, ok)
				}
				return
			}
			if !status.IsSuccess() {
				t.Fatalf("legacy local PreBind = %v: %s", status.Code(), status.Message())
			}
			if current, ok := p.leases.Get(pending.ID); !ok || current.State != model.LeaseActive {
				t.Fatalf("legacy local lease after activation = %+v ok=%v", current, ok)
			}
		})
	}
}
