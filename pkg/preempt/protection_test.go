package preempt

import (
	"errors"
	"reflect"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestProtectionNeverNeverChosen(t *testing.T) {
	plan := Plan(Request{
		Pod:  model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 4096},
		Card: testCard(0, 4, 0),
		Victims: []Victim{
			{LeaseID: "lease-never", CardID: "card-0", Priority: 0, RestartCost: 0, MemoryMiB: 4096, Slices: 1, Protection: Never},
			{LeaseID: "lease-normal", CardID: "card-0", Priority: 5, RestartCost: 100, MemoryMiB: 4096, Slices: 1},
		},
	})
	if !plan.Feasible || !reflect.DeepEqual(plan.Order, []string{"lease-normal"}) {
		t.Fatalf("never victim plan = %+v, want [lease-normal]", plan)
	}

	onlyNever := Plan(Request{
		Pod:     model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 4096},
		Card:    testCard(0, 4, 0),
		Victims: []Victim{{LeaseID: "lease-never", CardID: "card-0", Priority: 0, MemoryMiB: 4096, Slices: 1, Protection: ProtectionNever}},
	})
	if onlyNever.Feasible || onlyNever.Reason != ReasonInsufficientAfterPreemption || len(onlyNever.Order) != 0 {
		t.Fatalf("only-never plan = %+v, want infeasible", onlyNever)
	}

	noop := Plan(Request{
		Pod:     model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024},
		Card:    testCard(4096, 4, 0),
		Victims: []Victim{{LeaseID: "lease-never", CardID: "card-0", MemoryMiB: 4096, Slices: 1, Protection: ProtectionNever}},
	})
	if !noop.Feasible || len(noop.Order) != 0 {
		t.Fatalf("no-op with never victim = %+v, want feasible empty", noop)
	}
}

func TestBestEffortFallback(t *testing.T) {
	normalFirst := Plan(Request{
		Pod:  model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 4096, Priority: 10},
		Card: testCard(0, 4, 0),
		Victims: []Victim{
			{LeaseID: "lease-best", CardID: "card-0", Priority: 0, RestartCost: 0, MemoryMiB: 4096, Slices: 1, Protection: BestEffort},
			{LeaseID: "lease-normal", CardID: "card-0", Priority: 5, RestartCost: 100, MemoryMiB: 4096, Slices: 1},
		},
	})
	if !normalFirst.Feasible || !reflect.DeepEqual(normalFirst.Order, []string{"lease-normal"}) {
		t.Fatalf("best-effort ordering = %+v, want [lease-normal] only", normalFirst)
	}

	fallback := Plan(Request{
		Pod:  model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 4096, Priority: 10},
		Card: testCard(0, 4, 0),
		Victims: []Victim{
			{LeaseID: "lease-best", CardID: "card-0", Priority: 0, RestartCost: 0, MemoryMiB: 2048, Slices: 1, Protection: BestEffort},
			{LeaseID: "lease-normal", CardID: "card-0", Priority: 5, RestartCost: 100, MemoryMiB: 2048, Slices: 1},
		},
	})
	if !fallback.Feasible || !reflect.DeepEqual(fallback.Order, []string{"lease-normal", "lease-best"}) {
		t.Fatalf("fallback plan = %+v, want [lease-normal lease-best]", fallback)
	}

	bestOnly := Plan(Request{
		Pod:  model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 4096, Priority: 5},
		Card: testCard(0, 4, 0),
		Victims: []Victim{
			{LeaseID: "lease-ineligible-normal", CardID: "card-0", Priority: 5, MemoryMiB: 4096, Slices: 1},
			{LeaseID: "lease-best", CardID: "card-0", Priority: 1, MemoryMiB: 4096, Slices: 1, Protection: BestEffort},
		},
	})
	if !bestOnly.Feasible || !reflect.DeepEqual(bestOnly.Order, []string{"lease-best"}) {
		t.Fatalf("best-only fallback = %+v, want [lease-best]", bestOnly)
	}

	// Within the best-effort class the legacy ordering still applies.
	tie := Plan(Request{
		Pod:  model.Pod{ID: "pod-0", Slices: 4, MemoryMiB: 4096, Priority: 10},
		Card: testCard(0, 4, 0),
		Victims: []Victim{
			{LeaseID: "lease-b", CardID: "card-0", Priority: 1, RestartCost: 1, MemoryMiB: 2048, Slices: 1, Protection: BestEffort},
			{LeaseID: "lease-a", CardID: "card-0", Priority: 1, RestartCost: 1, MemoryMiB: 2048, Slices: 1, Protection: BestEffort},
		},
	})
	if !tie.Feasible || !reflect.DeepEqual(tie.Order, []string{"lease-a", "lease-b"}) {
		t.Fatalf("best-effort tie order = %+v, want [lease-a lease-b]", tie)
	}
}

func TestMinRuntimeRecentVictimSkippedUntilWindow(t *testing.T) {
	request := func(now, minRuntime, start int64) Request {
		return Request{
			Pod:              model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 4096},
			Card:             testCard(0, 4, 0),
			Victims:          []Victim{{LeaseID: "lease-1", CardID: "card-0", Priority: 1, MemoryMiB: 4096, Slices: 1, StartMillis: start}},
			NowMillis:        now,
			MinRuntimeMillis: minRuntime,
		}
	}
	for _, tc := range []struct {
		name string
		now  int64
		want bool
	}{
		{"age 50 below window", 150, false},
		{"age 99 below window", 199, false},
		{"age 100 meets window", 200, true},
		{"age 200 above window", 300, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := Plan(request(tc.now, 100, 100))
			if plan.Feasible != tc.want {
				t.Fatalf("plan = %+v, want feasible=%v", plan, tc.want)
			}
			if tc.want && !reflect.DeepEqual(plan.Order, []string{"lease-1"}) {
				t.Fatalf("order = %v, want [lease-1]", plan.Order)
			}
		})
	}

	// A protected recent victim does not block an older eligible victim.
	mixed := Request{
		Pod:  model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 4096},
		Card: testCard(0, 4, 0),
		Victims: []Victim{
			{LeaseID: "lease-recent", CardID: "card-0", Priority: 0, RestartCost: 0, MemoryMiB: 4096, Slices: 1, StartMillis: 250},
			{LeaseID: "lease-old", CardID: "card-0", Priority: 5, RestartCost: 100, MemoryMiB: 4096, Slices: 1, StartMillis: 100},
		},
		NowMillis:        300,
		MinRuntimeMillis: 100,
	}
	plan := Plan(mixed)
	if !plan.Feasible || !reflect.DeepEqual(plan.Order, []string{"lease-old"}) {
		t.Fatalf("mixed runtime plan = %+v, want [lease-old]", plan)
	}

	// Zero MinRuntimeMillis ignores StartMillis and preserves legacy behavior.
	legacyStart := request(0, 0, 999)
	if plan := Plan(legacyStart); !plan.Feasible || !reflect.DeepEqual(plan.Order, []string{"lease-1"}) {
		t.Fatalf("disabled min runtime plan = %+v, want legacy [lease-1]", plan)
	}
}

func TestProtectionInvalidClocksFailClosed(t *testing.T) {
	base := Request{
		Pod:     model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 4096},
		Card:    testCard(0, 4, 0),
		Victims: []Victim{{LeaseID: "lease-1", CardID: "card-0", Priority: 1, MemoryMiB: 4096, Slices: 1}},
	}
	cases := map[string]func(*Request){
		"unknown protection": func(r *Request) { r.Victims[0].Protection = Protection("other") },
		"negative now":       func(r *Request) { r.NowMillis = -1 },
		"negative window":    func(r *Request) { r.MinRuntimeMillis = -1 },
		"window without now": func(r *Request) { r.MinRuntimeMillis = 100 },
		"negative start":     func(r *Request) { r.Victims[0].StartMillis = -1 },
		"missing start": func(r *Request) {
			r.NowMillis = 200
			r.MinRuntimeMillis = 100
			r.Victims[0].StartMillis = 0
		},
		"future start": func(r *Request) {
			r.NowMillis = 200
			r.MinRuntimeMillis = 100
			r.Victims[0].StartMillis = 201
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			req := base
			req.Victims = append([]Victim(nil), base.Victims...)
			mutate(&req)
			plan := Plan(req)
			if plan.Feasible || plan.Reason != ReasonInvalidRequest || len(plan.Order) != 0 {
				t.Fatalf("plan = %+v, want invalid_request", plan)
			}
		})
	}

	// Invalid clocks fail closed even when the pod would already fit.
	noop := Request{
		Pod:       model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024},
		Card:      testCard(4096, 4, 0),
		NowMillis: -1,
	}
	if plan := Plan(noop); plan.Feasible || plan.Reason != ReasonInvalidRequest {
		t.Fatalf("fits with invalid clock = %+v, want invalid_request", plan)
	}
}

func TestZeroValueLegacyGoldenParity(t *testing.T) {
	req := Request{
		Pod:  model.Pod{ID: "pod-0", Slices: 4, MemoryMiB: 8192},
		Card: testCard(0, 8, 0),
		Victims: []Victim{
			{LeaseID: "lease-1", CardID: "card-0", Priority: 2, RestartCost: 1, MemoryMiB: 1024, Slices: 1},
			{LeaseID: "lease-2", CardID: "card-0", Priority: 1, RestartCost: 9, MemoryMiB: 1024, Slices: 1},
			{LeaseID: "lease-3", CardID: "card-0", Priority: 1, RestartCost: 2, MemoryMiB: 4096, Slices: 1},
			{LeaseID: "lease-4", CardID: "card-0", Priority: 1, RestartCost: 2, MemoryMiB: 2048, Slices: 1},
			{LeaseID: "lease-5", CardID: "card-0", Priority: 1, RestartCost: 2, MemoryMiB: 2048, Slices: 1},
		},
	}
	plan := Plan(req)
	want := []string{"lease-3", "lease-4", "lease-5"}
	if !plan.Feasible || !reflect.DeepEqual(plan.Order, want) {
		t.Fatalf("legacy golden plan = %+v, want order %v", plan, want)
	}
	// Zero-valued new fields exercised above; a non-zero StartMillis must not
	// change selection while MinRuntimeMillis is disabled.
	req.Victims[0].StartMillis = 999
	if got := Plan(req); !got.Feasible || !reflect.DeepEqual(got.Order, want) {
		t.Fatalf("start clock changed disabled-window plan: %+v", got)
	}
}

func TestProtectionDeterministic(t *testing.T) {
	base := []Victim{
		{LeaseID: "lease-normal", CardID: "card-0", Priority: 5, RestartCost: 100, MemoryMiB: 2048, Slices: 1, StartMillis: 40},
		{LeaseID: "lease-best", CardID: "card-0", Priority: 0, RestartCost: 0, MemoryMiB: 2048, Slices: 1, Protection: BestEffort, StartMillis: 40},
		{LeaseID: "lease-never", CardID: "card-0", Priority: 0, RestartCost: 0, MemoryMiB: 4096, Slices: 1, Protection: Never, StartMillis: 40},
		{LeaseID: "lease-recent", CardID: "card-0", Priority: 0, RestartCost: 0, MemoryMiB: 4096, Slices: 1, StartMillis: 100},
	}
	makeRequest := func(victims []Victim) Request {
		return Request{
			Pod:              model.Pod{ID: "pod-0", Slices: 2, MemoryMiB: 4096},
			Card:             testCard(0, 4, 0),
			Victims:          victims,
			NowMillis:        150,
			MinRuntimeMillis: 100,
		}
	}
	want := []string{"lease-normal", "lease-best"}
	permutations := [][]int{
		{0, 1, 2, 3}, {3, 2, 1, 0}, {1, 3, 0, 2}, {2, 0, 3, 1},
	}
	for _, order := range permutations {
		victims := make([]Victim, len(base))
		for i, index := range order {
			victims[i] = base[index]
		}
		for repeat := 0; repeat < 10; repeat++ {
			plan := Plan(makeRequest(victims))
			if !plan.Feasible || !reflect.DeepEqual(plan.Order, want) {
				t.Fatalf("order %v plan = %+v, want %v", order, plan, want)
			}
		}
	}
}

func TestExecuteRejectsProtectedVictim(t *testing.T) {
	t.Run("never", func(t *testing.T) {
		exec, victim, req, placement := newPriorityFixture(t, 1)
		req.Victims[0].Protection = Never
		forged := VictimPlan{Order: []string{victim.ID}, Feasible: true}
		if _, err := Execute(exec, req, forged, placement, 100); !errors.Is(err, ErrInvalidVictim) {
			t.Fatalf("never victim err = %v, want ErrInvalidVictim", err)
		}
		assertPriorityUnchanged(t, exec, victim)
	})

	t.Run("minimum runtime", func(t *testing.T) {
		exec, victim, req, placement := newPriorityFixture(t, 1)
		req.Victims[0].StartMillis = 10
		req.NowMillis = 50
		req.MinRuntimeMillis = 100
		forged := VictimPlan{Order: []string{victim.ID}, Feasible: true}
		if _, err := Execute(exec, req, forged, placement, 100); !errors.Is(err, ErrInvalidVictim) {
			t.Fatalf("recent victim err = %v, want ErrInvalidVictim", err)
		}
		assertPriorityUnchanged(t, exec, victim)
	})
}
