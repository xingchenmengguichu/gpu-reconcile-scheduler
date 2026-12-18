package gang

import (
	"errors"
	"reflect"
	"sync"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/directory"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/evaluate"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/execute"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func newExecutor(cards []model.Card) *execute.Executor {
	return &execute.Executor{
		Directory: directory.New(cards),
		Leases:    lease.New(),
		Recorder:  &evaluate.Recorder{},
	}
}

func testCards() []model.Card {
	return []model.Card{
		{ID: "card-0", Node: "node-0", SliceCount: 2, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192},
		{ID: "card-1", Node: "node-0", SliceCount: 2, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192},
	}
}

func TestPlanPlacementsAllFit(t *testing.T) {
	cards := testCards()
	original := append([]model.Card(nil), cards...)
	req := Request{
		Pods: []model.Pod{
			{ID: "pod-0", Slices: 1, MemoryMiB: 2048},
			{ID: "pod-1", Slices: 2, MemoryMiB: 4096},
			{ID: "pod-2", Slices: 1, MemoryMiB: 2048},
		},
		Cards: []model.Card{cards[1], cards[0]},
	}

	placements, err := PlanPlacements(req, reconcile.Gate{}, feasibility.Checker{})
	if err != nil {
		t.Fatal(err)
	}
	want := []model.Placement{
		{Node: "node-0", CardID: "card-0"},
		{Node: "node-0", CardID: "card-1"},
		{Node: "node-0", CardID: "card-0"},
	}
	if !reflect.DeepEqual(placements, want) {
		t.Fatalf("placements = %+v, want %+v", placements, want)
	}
	if !reflect.DeepEqual(cards, original) {
		t.Fatalf("input cards were mutated: %+v", cards)
	}
}

func TestPlanPlacementsDeterministic(t *testing.T) {
	cards := testCards()
	req := Request{
		Pods:  []model.Pod{{ID: "pod-0", Slices: 1, MemoryMiB: 2048}, {ID: "pod-1", Slices: 1, MemoryMiB: 2048}},
		Cards: []model.Card{cards[1], cards[0]},
	}
	first, err := PlanPlacements(req, reconcile.Gate{}, feasibility.Checker{})
	if err != nil {
		t.Fatal(err)
	}
	req.Cards = []model.Card{cards[0], cards[1]}
	second, err := PlanPlacements(req, reconcile.Gate{}, feasibility.Checker{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("output depends on input card order: %+v versus %+v", first, second)
	}
}

func TestPlanPlacementsUnschedulable(t *testing.T) {
	req := Request{
		Pods: []model.Pod{
			{ID: "pod-0", Slices: 1, MemoryMiB: 4096},
			{ID: "pod-1", Slices: 1, MemoryMiB: 4097},
		},
		Cards: []model.Card{{
			ID: "card-0", Node: "node-0", SliceCount: 4,
			MemoryMiB: 16384, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 16384,
		}},
	}
	_, err := PlanPlacements(req, reconcile.Gate{}, feasibility.Checker{})
	if err == nil {
		t.Fatal("expected an unschedulable error")
	}
	if !errors.Is(err, ErrUnschedulable) {
		t.Fatalf("error does not wrap ErrUnschedulable: %v", err)
	}
	var unschedulable *UnschedulableError
	if !errors.As(err, &unschedulable) {
		t.Fatalf("error type = %T, want *UnschedulableError", err)
	}
	if unschedulable.PodID != "pod-1" {
		t.Fatalf("pod ID = %q, want pod-1", unschedulable.PodID)
	}
	if unschedulable.Reason != feasibility.ReasonDeclaredMemory {
		t.Fatalf("reason = %q, want %q", unschedulable.Reason, feasibility.ReasonDeclaredMemory)
	}
}

func TestPlanPlacementsCapacityExhaustion(t *testing.T) {
	req := Request{
		Pods: []model.Pod{
			{ID: "pod-0", Slices: 1, MemoryMiB: 1024},
			{ID: "pod-1", Slices: 1, MemoryMiB: 1024},
		},
		Cards: []model.Card{{
			ID: "card-0", Node: "node-0", SliceCount: 1,
			MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
		}},
	}
	_, err := PlanPlacements(req, reconcile.Gate{}, feasibility.Checker{})
	var unschedulable *UnschedulableError
	if !errors.As(err, &unschedulable) {
		t.Fatalf("error = %v, want *UnschedulableError", err)
	}
	if unschedulable.PodID != "pod-1" || unschedulable.Reason != feasibility.ReasonSlices {
		t.Fatalf("unschedulable = %+v", unschedulable)
	}
}

func TestActivateIsAtomic(t *testing.T) {
	exec := newExecutor(testCards())
	pods := []model.Pod{
		{ID: "pod-0", Slices: 1, MemoryMiB: 1024},
		{ID: "pod-1", Slices: 1, MemoryMiB: 1024},
	}
	placements := []model.Placement{
		{Node: "node-0", CardID: "card-0"},
		{Node: "node-0", CardID: "card-1"},
	}
	plan, err := Reserve(exec, placements, pods, 10)
	if err != nil {
		t.Fatal(err)
	}
	if Activate(exec, []string{plan.LeaseIDs[0], "missing"}, 20) {
		t.Fatal("activation with an unknown lease must fail")
	}
	for _, leaseID := range plan.LeaseIDs {
		lease, _ := exec.Leases.Get(leaseID)
		if lease.State != model.LeasePending {
			t.Fatalf("lease %s changed state after a rejected group activation: %+v", leaseID, lease)
		}
	}
	if !Activate(exec, plan.LeaseIDs, 20) {
		t.Fatal("all-pending activation failed")
	}
	for _, leaseID := range plan.LeaseIDs {
		lease, _ := exec.Leases.Get(leaseID)
		if lease.State != model.LeaseActive {
			t.Fatalf("lease %s is %s, want active", leaseID, lease.State)
		}
	}
}

func TestReserveWithGateRejectsStale(t *testing.T) {
	cards := testCards()
	cards[0].Stale = true
	exec := newExecutor(cards)
	_, err := ReserveWithGate(exec,
		[]model.Placement{{Node: "node-0", CardID: "card-0"}},
		[]model.Pod{{ID: "pod-0", Slices: 1, MemoryMiB: 1024}},
		reconcile.Gate{}, feasibility.Checker{}, 0,
	)
	if err == nil {
		t.Fatal("expected a gate rejection")
	}
	card, _ := exec.Directory.Card("card-0")
	if card.DeclaredFreeMiB != 8192 || card.UsedSlices != 0 {
		t.Fatalf("failed reserve mutated the card: %+v", card)
	}
	for _, lease := range exec.Leases.List() {
		if lease.State == model.LeasePending || lease.State == model.LeaseActive {
			t.Fatalf("failed reserve left a live lease: %+v", lease)
		}
	}
}

func TestReserveWithGateDisabledSkipsAgeCheck(t *testing.T) {
	cards := testCards()
	cards[0].MeasuredAtMillis = 0
	exec := newExecutor(cards)
	plan, err := ReserveWithGate(exec,
		[]model.Placement{{Node: "node-0", CardID: "card-0"}},
		[]model.Pod{{ID: "pod-0", Slices: 1, MemoryMiB: 1024}},
		reconcile.Gate{Disabled: true, MaxAgeMillis: 1000, NowMillis: 2000},
		feasibility.Checker{}, 0,
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.LeaseIDs) != 1 {
		t.Fatalf("lease IDs = %v", plan.LeaseIDs)
	}
}

func TestReserveWithGateEnforcesMarginAndAgeBoundaries(t *testing.T) {
	cases := []struct {
		name       string
		gate       reconcile.Gate
		measuredAt int64
		wantErr    bool
	}{
		{name: "margin equal", gate: reconcile.Gate{MarginMiB: 1024, NowMillis: 1500}, measuredAt: 1000},
		{name: "margin one over", gate: reconcile.Gate{MarginMiB: 1025, NowMillis: 1500}, measuredAt: 1000, wantErr: true},
		{name: "negative margin", gate: reconcile.Gate{MarginMiB: -1, NowMillis: 1500}, measuredAt: 1000, wantErr: true},
		{name: "age equal", gate: reconcile.Gate{MaxAgeMillis: 500, NowMillis: 1500}, measuredAt: 1000},
		{name: "age one over", gate: reconcile.Gate{MaxAgeMillis: 500, NowMillis: 1501}, measuredAt: 1000, wantErr: true},
		{name: "future sample", gate: reconcile.Gate{MaxAgeMillis: 500, NowMillis: 1500}, measuredAt: 2000, wantErr: true},
		{name: "missing timestamp", gate: reconcile.Gate{MaxAgeMillis: 500, NowMillis: 1500}, measuredAt: 0, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cards := testCards()
			cards[0].MeasuredFreeMiB = 2048
			cards[0].MeasuredUsedMiB = 6144
			cards[0].MeasuredAtMillis = tc.measuredAt
			exec := newExecutor(cards)
			plan, err := ReserveWithGate(exec,
				[]model.Placement{{Node: "node-0", CardID: "card-0"}},
				[]model.Pod{{ID: "pod-0", Slices: 1, MemoryMiB: 1024}},
				tc.gate,
				feasibility.Checker{},
				1500,
			)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected rejection; plan = %+v", plan)
				}
				card, _ := exec.Directory.Card("card-0")
				if card.DeclaredFreeMiB != 8192 || card.MeasuredFreeMiB != 2048 || card.UsedSlices != 0 {
					t.Fatalf("failed reserve mutated the card: %+v", card)
				}
				if len(exec.Leases.List()) != 0 {
					t.Fatalf("failed reserve left leases: %+v", exec.Leases.List())
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(plan.LeaseIDs) != 1 {
				t.Fatalf("lease IDs = %+v", plan.LeaseIDs)
			}
			card, _ := exec.Directory.Card("card-0")
			if card.DeclaredFreeMiB != 7168 || card.MeasuredFreeMiB != 1024 || card.UsedSlices != 1 {
				t.Fatalf("reserve capacity = %+v", card)
			}
		})
	}
}

func TestReserveWithGateRollsBack(t *testing.T) {
	cards := testCards()
	cards[1].Stale = true
	exec := newExecutor(cards)
	_, err := ReserveWithGate(exec,
		[]model.Placement{{Node: "node-0", CardID: "card-0"}, {Node: "node-0", CardID: "card-1"}},
		[]model.Pod{{ID: "pod-0", Slices: 1, MemoryMiB: 1024}, {ID: "pod-1", Slices: 1, MemoryMiB: 1024}},
		reconcile.Gate{}, feasibility.Checker{}, 0,
	)
	if err == nil {
		t.Fatal("expected the stale second card to fail")
	}
	card, _ := exec.Directory.Card("card-0")
	if card.DeclaredFreeMiB != 8192 || card.UsedSlices != 0 {
		t.Fatalf("rollback did not restore the first card: %+v", card)
	}
	if events := exec.Recorder.Events(); len(events) != 0 {
		t.Fatalf("failed reservation leaked recorder events: %+v", events)
	}
	for _, lease := range exec.Leases.List() {
		if lease.State == model.LeasePending || lease.State == model.LeaseActive {
			t.Fatalf("failed reservation left a live lease: %+v", lease)
		}
	}
}

func TestConcurrentReserveIsTransactional(t *testing.T) {
	placements := []model.Placement{
		{Node: "node-0", CardID: "card-0"},
		{Node: "node-0", CardID: "card-0"},
	}
	podGroups := [][]model.Pod{
		{{ID: "a-0", Slices: 1, MemoryMiB: 1024}, {ID: "a-1", Slices: 1, MemoryMiB: 1024}},
		{{ID: "b-0", Slices: 1, MemoryMiB: 1024}, {ID: "b-1", Slices: 1, MemoryMiB: 1024}},
	}
	type result struct {
		group int
		plan  Plan
		err   error
	}
	for iteration := 0; iteration < 20; iteration++ {
		exec := newExecutor([]model.Card{{
			ID: "card-0", Node: "node-0", SliceCount: 2,
			MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
		}})
		start := make(chan struct{})
		results := make(chan result, len(podGroups))
		var wg sync.WaitGroup
		for group, pods := range podGroups {
			wg.Add(1)
			go func(group int, pods []model.Pod) {
				defer wg.Done()
				<-start
				plan, err := Reserve(exec, placements, pods, 10)
				results <- result{group: group, plan: plan, err: err}
			}(group, pods)
		}
		close(start)
		wg.Wait()
		close(results)

		succeeded, failed := 0, 0
		for r := range results {
			switch {
			case r.err == nil:
				succeeded++
				if len(r.plan.LeaseIDs) != len(placements) {
					t.Fatalf("iteration %d: winning group leased %v, want %d leases", iteration, r.plan.LeaseIDs, len(placements))
				}
			case r.err != nil:
				failed++
				if len(r.plan.LeaseIDs) != 0 {
					t.Fatalf("iteration %d: failed group returned partial plan %+v: %v", iteration, r.plan, r.err)
				}
			}
		}
		if succeeded != 1 || failed != 1 {
			t.Fatalf("iteration %d: outcomes = %d succeeded, %d failed; want 1 and 1", iteration, succeeded, failed)
		}
		card, _ := exec.Directory.Card("card-0")
		if card.UsedSlices != 2 || card.DeclaredFreeMiB != 6144 || card.MeasuredFreeMiB != 6144 {
			t.Fatalf("iteration %d: card state = %+v, want two committed slices", iteration, card)
		}
		leases := exec.Leases.List()
		if len(leases) != 2 {
			t.Fatalf("iteration %d: leases = %+v, want two pending leases with no partial rollback records", iteration, leases)
		}
		for _, l := range leases {
			if l.State != model.LeasePending {
				t.Fatalf("iteration %d: lease %q is %s, want pending", iteration, l.ID, l.State)
			}
		}
	}
}

func TestReserveRollsBackUnknownCard(t *testing.T) {
	exec := newExecutor(testCards())
	pods := []model.Pod{
		{ID: "pod-0", Slices: 1, MemoryMiB: 1024},
		{ID: "pod-1", Slices: 1, MemoryMiB: 1024},
	}
	placements := []model.Placement{
		{Node: "node-0", CardID: "card-0"},
		{Node: "node-0", CardID: "missing"},
	}
	if _, err := Reserve(exec, placements, pods, 10); err == nil {
		t.Fatal("expected a reserve error")
	}
	for _, lease := range exec.Leases.List() {
		if lease.State == model.LeasePending || lease.State == model.LeaseActive {
			t.Fatalf("rollback left a live lease behind: %+v", lease)
		}
	}
	card, ok := exec.Directory.Card("card-0")
	if !ok {
		t.Fatal("card-0 disappeared")
	}
	if card.FreeSlices() != 2 || card.DeclaredFreeMiB != 8192 || card.MeasuredFreeMiB != 8192 {
		t.Fatalf("rollback did not return capacity: %+v", card)
	}
}

func TestReserveRollsBackCapacityExhaustion(t *testing.T) {
	exec := newExecutor([]model.Card{{
		ID: "card-0", Node: "node-0", SliceCount: 1,
		MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
	}})
	pods := []model.Pod{
		{ID: "pod-0", Slices: 1, MemoryMiB: 1024},
		{ID: "pod-1", Slices: 1, MemoryMiB: 1024},
	}
	placements := []model.Placement{
		{Node: "node-0", CardID: "card-0"},
		{Node: "node-0", CardID: "card-0"},
	}
	if _, err := Reserve(exec, placements, pods, 10); err == nil {
		t.Fatal("expected a reserve error")
	}
	card, _ := exec.Directory.Card("card-0")
	if card.FreeSlices() != 1 || card.DeclaredFreeMiB != 8192 {
		t.Fatalf("rollback did not return capacity: %+v", card)
	}
	for _, lease := range exec.Leases.List() {
		if lease.State == model.LeasePending || lease.State == model.LeaseActive {
			t.Fatalf("rollback left a live lease behind: %+v", lease)
		}
	}
}

func TestReserveAndActivate(t *testing.T) {
	exec := newExecutor(testCards())
	pods := []model.Pod{
		{ID: "pod-0", Slices: 1, MemoryMiB: 2048},
		{ID: "pod-1", Slices: 1, MemoryMiB: 2048},
	}
	placements := []model.Placement{
		{Node: "node-0", CardID: "card-0"},
		{Node: "node-0", CardID: "card-1"},
	}
	plan, err := Reserve(exec, placements, pods, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.LeaseIDs) != 2 {
		t.Fatalf("lease IDs = %+v", plan.LeaseIDs)
	}
	for _, leaseID := range plan.LeaseIDs {
		lease, ok := exec.Leases.Get(leaseID)
		if !ok || lease.State != model.LeasePending {
			t.Fatalf("lease %s is not pending: %+v", leaseID, lease)
		}
	}
	if Activate(exec, append(plan.LeaseIDs, "missing"), 20) {
		t.Fatal("activation with an unknown lease should fail")
	}
	for _, leaseID := range plan.LeaseIDs {
		lease, _ := exec.Leases.Get(leaseID)
		if lease.State != model.LeasePending {
			t.Fatalf("failed activation changed lease %s: %+v", leaseID, lease)
		}
	}
	if !Activate(exec, plan.LeaseIDs, 20) {
		t.Fatal("activation should succeed")
	}
	for _, leaseID := range plan.LeaseIDs {
		lease, _ := exec.Leases.Get(leaseID)
		if lease.State != model.LeaseActive {
			t.Fatalf("lease %s is not active: %+v", leaseID, lease)
		}
	}
}

func TestUnreserveReturnsCapacity(t *testing.T) {
	exec := newExecutor(testCards())
	pods := []model.Pod{
		{ID: "pod-0", Slices: 1, MemoryMiB: 1024},
		{ID: "pod-1", Slices: 1, MemoryMiB: 1024},
	}
	placements := []model.Placement{
		{Node: "node-0", CardID: "card-0"},
		{Node: "node-0", CardID: "card-0"},
	}
	plan, err := Reserve(exec, placements, pods, 10)
	if err != nil {
		t.Fatal(err)
	}
	Unreserve(exec, plan.LeaseIDs, 20)
	card, _ := exec.Directory.Card("card-0")
	if card.FreeSlices() != 2 || card.DeclaredFreeMiB != 8192 {
		t.Fatalf("unreserve did not return capacity: %+v", card)
	}
	for _, leaseID := range plan.LeaseIDs {
		lease, _ := exec.Leases.Get(leaseID)
		if lease.State != model.LeaseFailed {
			t.Fatalf("lease %s state = %s, want failed", leaseID, lease.State)
		}
	}
}

func TestReserveLengthMismatch(t *testing.T) {
	exec := newExecutor(testCards())
	if _, err := Reserve(exec, []model.Placement{{Node: "node-0", CardID: "card-0"}}, nil, 0); err == nil {
		t.Fatal("expected a length mismatch error")
	}
}

func TestPlanRejectsDuplicateIDs(t *testing.T) {
	_, err := PlanPlacements(Request{
		Pods: []model.Pod{
			{ID: "pod-0", Slices: 1, MemoryMiB: 1024},
			{ID: "pod-0", Slices: 1, MemoryMiB: 1024},
		},
		Cards: testCards(),
	}, reconcile.Gate{}, feasibility.Checker{})
	if !errors.Is(err, ErrUnschedulable) {
		t.Fatalf("duplicate pod error = %v, want ErrUnschedulable", err)
	}
	_, err = PlanPlacements(Request{
		Pods: []model.Pod{{ID: "pod-0", Slices: 1, MemoryMiB: 1024}},
		Cards: []model.Card{
			{ID: "card-0", Node: "node-0", SliceCount: 2, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192},
			{ID: "card-0", Node: "node-0", SliceCount: 2, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192},
		},
	}, reconcile.Gate{}, feasibility.Checker{})
	if !errors.Is(err, ErrInvalidInventory) {
		t.Fatalf("duplicate card error = %v, want ErrInvalidInventory", err)
	}
}

func TestPlanRejectsInvalidRequest(t *testing.T) {
	_, err := PlanPlacements(Request{
		Pods:  []model.Pod{{ID: "bad", Slices: -1, MemoryMiB: 1024}},
		Cards: testCards(),
	}, reconcile.Gate{}, feasibility.Checker{})
	if !errors.Is(err, ErrUnschedulable) {
		t.Fatalf("error = %v, want ErrUnschedulable", err)
	}
	var unschedulable *UnschedulableError
	if !errors.As(err, &unschedulable) || unschedulable.Reason != ReasonInvalidRequest {
		t.Fatalf("unexpected error: %#v", err)
	}
}

func TestPlanPlacementsMostConstrainedFirst(t *testing.T) {
	// Input-order greedy places pod-0 on card-0, then pod-1 cannot fit. The
	// most-constrained-first order places pod-1 on card-0 and pod-0 on card-1.
	cards := []model.Card{
		{ID: "card-0", Node: "node-0", SliceCount: 2, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192},
		{ID: "card-1", Node: "node-0", SliceCount: 1, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192},
	}
	req := Request{
		Pods: []model.Pod{
			{ID: "pod-0", Slices: 1, MemoryMiB: 2048},
			{ID: "pod-1", Slices: 2, MemoryMiB: 4096},
		},
		Cards: cards,
	}
	placements, err := PlanPlacements(req, reconcile.Gate{}, feasibility.Checker{})
	if err != nil {
		t.Fatalf("expected a feasible group: %v", err)
	}
	want := []model.Placement{
		{Node: "node-0", CardID: "card-1"},
		{Node: "node-0", CardID: "card-0"},
	}
	if !reflect.DeepEqual(placements, want) {
		t.Fatalf("placements = %+v, want %+v", placements, want)
	}
}

func TestReserveRejectsMeasuredShortfall(t *testing.T) {
	cards := []model.Card{{
		ID: "card-0", Node: "node-0", SliceCount: 4, MemoryMiB: 8192,
		DeclaredFreeMiB: 8192, MeasuredFreeMiB: 1024,
	}}
	exec := newExecutor(cards)
	_, err := Reserve(exec,
		[]model.Placement{{Node: "node-0", CardID: "card-0"}},
		[]model.Pod{{ID: "pod-0", Slices: 1, MemoryMiB: 4096}},
		0,
	)
	if err == nil {
		t.Fatal("expected a measured-shortfall error")
	}
	card, _ := exec.Directory.Card("card-0")
	if card.UsedSlices != 0 || card.MeasuredFreeMiB != 1024 {
		t.Fatalf("failed reserve mutated the card: %+v", card)
	}
}

func TestReserveRejectsStaleWithoutGate(t *testing.T) {
	cards := []model.Card{{
		ID: "card-0", Node: "node-0", SliceCount: 4, MemoryMiB: 8192,
		DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192, Stale: true,
	}}
	exec := newExecutor(cards)
	_, err := Reserve(exec,
		[]model.Placement{{Node: "node-0", CardID: "card-0"}},
		[]model.Pod{{ID: "pod-0", Slices: 1, MemoryMiB: 1024}},
		0,
	)
	if err == nil {
		t.Fatal("expected a stale-card error")
	}
	card, _ := exec.Directory.Card("card-0")
	if card.UsedSlices != 0 || card.MeasuredFreeMiB != 8192 {
		t.Fatalf("failed reserve mutated the card: %+v", card)
	}
}
