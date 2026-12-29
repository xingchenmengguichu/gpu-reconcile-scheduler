package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/dra"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/placement"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/preempt"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scheduling"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

// These tests exercise existing production functions on small enumerated
// inputs. They are conformance property tests, not model checking and not a
// proof, and their results are kept separate from the abstract-model CSV.

const conformanceErrorBoundMiB int64 = 128

func TestConformanceGateAgingFreshnessDeclaredAndErrorBound(t *testing.T) {
	pod := model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1536}
	nowValues := []int64{0, 1000, 2000, 3000}
	sampleTimes := []int64{0, 1000, 2000, 3000, 4000}
	margins := []int64{0, 64, 128, 256}
	trueFreeValues := []int64{1280, 1408, 1536, 1664, 1920}
	measurementErrors := []int64{-128, 0, 128}
	checked := 0

	for _, now := range nowValues {
		for _, measuredAt := range sampleTimes {
			for _, declaredAt := range sampleTimes {
				for _, stale := range []bool{false, true} {
					for _, margin := range margins {
						for _, trueFree := range trueFreeValues {
							for _, measurementError := range measurementErrors {
								measuredFree := trueFree + measurementError
								if measuredFree < 0 || measuredFree > 2048 {
									continue
								}
								card := model.Card{
									ID: "card-0", Node: "node-a", SliceCount: 2, MemoryMiB: 2048,
									DeclaredFreeMiB: 2048, DeclaredSampledAtMillis: declaredAt,
									MeasuredFreeMiB: measuredFree, MeasuredAtMillis: measuredAt,
									Stale: stale,
								}
								gate := reconcile.Gate{
									MarginMiB: margin, MaxAgeMillis: 1000, DeclaredMaxAgeMillis: 1000,
									NowMillis: now,
								}
								decision := gate.Check(pod, card)
								wantAdmit, wantReason := expectedConformanceGateDecision(pod, card, gate)
								if decision.Admit != wantAdmit || decision.Reason != wantReason {
									t.Fatalf("Gate.Check(pod=%+v card=%+v gate=%+v) = %+v, want admit=%v reason=%q",
										pod, card, gate, decision, wantAdmit, wantReason)
								}
								if decision.Admit {
									assertConformanceGateAdmission(t, pod, card, gate)
									if gate.MarginMiB >= conformanceErrorBoundMiB &&
										absInt64(measuredFree-trueFree) <= conformanceErrorBoundMiB &&
										trueFree < pod.MemoryMiB {
										t.Fatalf("gate admitted a true shortfall under bounded error: pod=%+v card=%+v trueFree=%d gate=%+v",
											pod, card, trueFree, gate)
									}
								}
								checked++
							}
						}
					}
				}
			}
		}
	}
	if checked < 5000 {
		t.Fatalf("gate enumeration checked %d inputs, want at least 5000", checked)
	}
}

func expectedConformanceGateDecision(pod model.Pod, card model.Card, gate reconcile.Gate) (bool, string) {
	if gate.Disabled {
		return true, reconcile.ReasonOK
	}
	if pod.Slices < 0 || pod.MemoryMiB < 0 || gate.MarginMiB < 0 {
		return false, reconcile.ReasonInvalidRequest
	}
	if card.Stale {
		return false, reconcile.ReasonStale
	}
	if gate.MaxAgeMillis > 0 && gate.NowMillis <= 0 {
		return false, reconcile.ReasonStale
	}
	if gate.NowMillis > 0 && card.MeasuredAtMillis > gate.NowMillis {
		return false, reconcile.ReasonStale
	}
	if gate.MaxAgeMillis > 0 {
		if card.MeasuredAtMillis <= 0 || gate.NowMillis-card.MeasuredAtMillis > gate.MaxAgeMillis {
			return false, reconcile.ReasonStale
		}
	}
	if gate.DeclaredMaxAgeMillis > 0 {
		if gate.NowMillis <= 0 || card.DeclaredSampledAtMillis <= 0 ||
			card.DeclaredSampledAtMillis > gate.NowMillis ||
			gate.NowMillis-card.DeclaredSampledAtMillis > gate.DeclaredMaxAgeMillis {
			return false, reconcile.ReasonDeclaredStale
		}
	}
	if card.MeasuredFreeMiB-gate.MarginMiB < pod.MemoryMiB {
		return false, reconcile.ReasonMeasuredShortfall
	}
	return true, reconcile.ReasonOK
}

func assertConformanceGateAdmission(t *testing.T, pod model.Pod, card model.Card, gate reconcile.Gate) {
	t.Helper()
	if card.Stale {
		t.Fatalf("gate admitted stale card: %+v gate=%+v", card, gate)
	}
	if gate.MaxAgeMillis > 0 {
		if card.MeasuredAtMillis <= 0 || gate.NowMillis <= 0 ||
			card.MeasuredAtMillis > gate.NowMillis ||
			gate.NowMillis-card.MeasuredAtMillis > gate.MaxAgeMillis {
			t.Fatalf("gate admitted missing/stale/future measured sample: card=%+v gate=%+v", card, gate)
		}
	}
	if gate.DeclaredMaxAgeMillis > 0 {
		if card.DeclaredSampledAtMillis <= 0 || gate.NowMillis <= 0 ||
			card.DeclaredSampledAtMillis > gate.NowMillis ||
			gate.NowMillis-card.DeclaredSampledAtMillis > gate.DeclaredMaxAgeMillis {
			t.Fatalf("gate admitted missing/stale/future declared sample: card=%+v gate=%+v", card, gate)
		}
	}
	if card.MeasuredFreeMiB-gate.MarginMiB < pod.MemoryMiB {
		t.Fatalf("gate admitted measured shortfall: pod=%+v card=%+v gate=%+v", pod, card, gate)
	}
}

func TestConformanceFeasibilityHardConstraints(t *testing.T) {
	checker := feasibility.Checker{}
	pod := model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024}
	baseCard := model.Card{ID: "card-0", Node: "node-a", SliceCount: 2, MemoryMiB: 2048, DeclaredFreeMiB: 2048}
	cases := []struct {
		name   string
		pod    model.Pod
		card   model.Card
		admit  bool
		reason string
	}{
		{name: "fits", pod: pod, card: baseCard, admit: true, reason: feasibility.ReasonOK},
		{name: "stale flag", pod: pod, card: func() model.Card { c := baseCard; c.Stale = true; return c }(), reason: feasibility.ReasonStale},
		{name: "slices", pod: model.Pod{ID: "pod-0", Slices: 3, MemoryMiB: 1024}, card: baseCard, reason: feasibility.ReasonSlices},
		{name: "declared memory", pod: model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 4096}, card: baseCard, reason: feasibility.ReasonDeclaredMemory},
		{name: "invalid slices", pod: model.Pod{ID: "pod-0", Slices: -1, MemoryMiB: 1024}, card: baseCard, reason: feasibility.ReasonInvalidRequest},
	}
	for _, tc := range cases {
		decision := checker.Check(tc.pod, tc.card)
		if decision.Admit != tc.admit || decision.Reason != tc.reason {
			t.Fatalf("%s: Checker.Check = %+v, want admit=%v reason=%q", tc.name, decision, tc.admit, tc.reason)
		}
	}
	strict := feasibility.Checker{FormPolicy: feasibility.FormPolicyStrict}
	whole := model.Card{ID: "card-whole", Node: "node-a", Form: model.FormWhole, SliceCount: 2, MemoryMiB: 2048, DeclaredFreeMiB: 2048}
	if decision := strict.Check(model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024}, whole); decision.Admit || decision.Reason != feasibility.ReasonFormPolicy {
		t.Fatalf("strict whole-card partial request = %+v, want form_policy rejection", decision)
	}
	if decision := strict.Check(model.Pod{ID: "pod-0", Slices: 2, MemoryMiB: 1024}, whole); !decision.Admit {
		t.Fatalf("strict whole-card full request rejected: %+v", decision)
	}
}

func TestConformanceWindowHoldRetentionAndHalfOpen(t *testing.T) {
	inventory := []model.Card{conformanceCard()}

	// Existing default PlanWindows honors a live pending lease hold interval.
	// The abstract model additionally checks a new booking's own hold interval;
	// production default planning keeps the documented hold-projection limit.
	pendingOptions := conformanceWindowOptions(1000, inventory)
	pendingOptions.Leases = []model.Lease{{
		ID: "pending-hold", Placement: model.Placement{Node: "node-a", CardID: "card-0"},
		State: model.LeasePending, StartMillis: 1000, ScheduledStartMillis: 1500,
		ScheduledEndMillis: 5000, Slices: 4, MemoryMiB: 8192,
	}}
	bookings, errs := placement.PlanWindows([]placement.WindowRequest{
		conformanceWindowRequest("hold-request", 1000, 1000, 4, 8192),
	}, pendingOptions)
	if len(errs) != 0 || len(bookings) != 1 {
		t.Fatalf("pending hold planning: bookings=%+v errs=%v", bookings, errs)
	}
	if bookings[0].StartMillis < 5000 {
		t.Fatalf("pending hold interval [1000,5000) was projected free: booking=%+v", bookings[0])
	}

	plannableOptions := conformanceWindowOptions(1000, inventory)
	bookings, errs = placement.PlanWindows([]placement.WindowRequest{
		conformanceWindowRequest("first", 1000, 2000, 4, 8192),
		conformanceWindowRequest("second", 1000, 2000, 4, 8192),
	}, plannableOptions)
	if len(errs) != 0 || len(bookings) != 2 {
		t.Fatalf("two full-card bookings: bookings=%+v errs=%v", bookings, errs)
	}
	for _, booking := range bookings {
		if booking.EndMillis <= booking.StartMillis || booking.StartMillis < 1000 {
			t.Fatalf("booking has invalid window: %+v", booking)
		}
		if booking.HoldStartMillis < 1000 || booking.HoldStartMillis > booking.StartMillis {
			t.Fatalf("booking has invalid hold start: %+v", booking)
		}
	}
	if bookings[0].StartMillis < bookings[1].EndMillis && bookings[1].StartMillis < bookings[0].EndMillis {
		t.Fatalf("full-card execution windows overlap: %+v", bookings)
	}

	activeOptions := conformanceWindowOptions(3000, inventory)
	activeOptions.Leases = []model.Lease{{
		ID: "active-no-hard-end", Placement: model.Placement{Node: "node-a", CardID: "card-0"},
		State: model.LeaseActive, StartMillis: 1000, ActivationMillis: 1000,
		ScheduledStartMillis: 1000, ScheduledEndMillis: 2000,
		Slices: 4, MemoryMiB: 8192,
	}}
	bookings, errs = placement.PlanWindows([]placement.WindowRequest{
		conformanceWindowRequest("after-planned-end", 1500, 1000, 4, 8192),
	}, activeOptions)
	if len(bookings) != 0 || len(errs) != 1 || !errors.Is(errs[0], placement.ErrNoWindow) {
		t.Fatalf("active lease without hard end was freed at planned end: bookings=%+v errs=%v", bookings, errs)
	}

	// The existing default API projects an active lease with HardEndMillis from
	// its hard end without a terminal-evidence input. Strict no-free-projection
	// without evidence is covered by the abstract model; production integration
	// of that strict gate is pending.
	hardEndOptions := conformanceWindowOptions(3000, inventory)
	hardEndOptions.Leases = []model.Lease{{
		ID: "active-hard-end", Placement: model.Placement{Node: "node-a", CardID: "card-0"},
		State: model.LeaseActive, StartMillis: 1000, ActivationMillis: 1000,
		ScheduledStartMillis: 1000, ScheduledEndMillis: 2000, HardEndMillis: 5000,
		Slices: 4, MemoryMiB: 8192,
	}}
	bookings, errs = placement.PlanWindows([]placement.WindowRequest{
		conformanceWindowRequest("after-hard-end", 1500, 1000, 4, 8192),
	}, hardEndOptions)
	if len(errs) != 0 || len(bookings) != 1 || bookings[0].StartMillis < 5000 {
		t.Fatalf("legacy hard-end projection = bookings=%+v errs=%v, want start >= 5000", bookings, errs)
	}
}

func conformanceCard() model.Card {
	return model.Card{
		ID: "card-0", Node: "node-a", SliceCount: 4, MemoryMiB: 8192,
		DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192, MeasuredAtMillis: 1000,
	}
}

func conformanceWindowOptions(nowMillis int64, inventory []model.Card) placement.WindowOptions {
	return placement.WindowOptions{
		NowMillis: nowMillis, HoldBeforeMillis: 500, SearchHorizonMillis: 100_000,
		Gate:    reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 10_000},
		Checker: feasibility.Checker{},
		Policy: scheduling.Policy{
			Base: scoring.Scorer{Weights: scoring.Weights{Gap: 1, Packing: 1}},
		},
		Inventory: inventory,
	}
}

func conformanceWindowRequest(id string, earliest, duration int64, slices int, memoryMiB int64) placement.WindowRequest {
	return placement.WindowRequest{
		ID: id, EarliestStartMillis: earliest, DurationMillis: duration,
		Pod: model.Pod{ID: "ns/" + id, Slices: slices, MemoryMiB: memoryMiB, DurationMillis: duration},
	}
}

func TestConformanceEvictionTwoPhaseAndTerminalLease(t *testing.T) {
	verifyEvictionSequences(t)

	manager := lease.New()
	pod := model.Pod{ID: "pod-0", PodUID: "pod-uid-0", Slices: 1, MemoryMiB: 1536}
	place := model.Placement{Node: "node-a", CardID: "card-0"}
	pending := manager.Reserve(pod, place, 1000)
	if pending.ID == "" || pending.State != model.LeasePending {
		t.Fatalf("Reserve = %+v", pending)
	}
	active, ok := manager.Activate(pending.ID, 1500)
	if !ok || active.State != model.LeaseActive {
		t.Fatalf("Activate = %+v ok=%v", active, ok)
	}
	released, ok := manager.Release(active.ID, model.LeaseReleased, 2000)
	if !ok || released.State != model.LeaseReleased || released.EndMillis != 2000 {
		t.Fatalf("Release = %+v ok=%v", released, ok)
	}
	if _, ok := manager.Activate(active.ID, 2500); ok {
		t.Fatal("terminal lease activated")
	}
	if _, ok := manager.Release(active.ID, model.LeaseFailed, 2500); ok {
		t.Fatal("terminal lease changed terminal state")
	}
	if _, ok := manager.Claim(active.ID, []model.LeaseState{model.LeasePending, model.LeaseActive}, model.LeaseExpired, 2500); ok {
		t.Fatal("terminal lease claimed for another terminal transition")
	}
	restored := lease.New()
	if err := restored.Restore(manager.Snapshot()); err != nil {
		t.Fatalf("Restore terminal lease: %v", err)
	}
	current, ok := restored.Get(active.ID)
	if !ok || current.State != model.LeaseReleased {
		t.Fatalf("restored terminal lease = %+v ok=%v", current, ok)
	}
	if _, ok := restored.Activate(active.ID, 2600); ok {
		t.Fatal("restored terminal lease activated")
	}

	card := model.Card{
		ID: "card-0", Node: "node-a", SliceCount: 2, MemoryMiB: 2048,
		DeclaredFreeMiB: 2048, MeasuredFreeMiB: 2048, MeasuredAtMillis: 1000,
	}
	live := model.Lease{
		ID: "lease-live", PodID: "pod-live", State: model.LeaseActive,
		Placement: place, Slices: 1, MemoryMiB: 1536,
		StartMillis: 1000, ActivationMillis: 1000, LastActiveMillis: 1000,
	}
	effective := lease.EffectiveCard(card, []model.Lease{live})
	if effective.MeasuredFreeMiB > card.MemoryMiB-live.MemoryMiB ||
		effective.DeclaredFreeMiB > card.MemoryMiB-live.MemoryMiB {
		t.Fatalf("EffectiveCard freed live lease: %+v", effective)
	}
	if !lease.OverlaysCardSnapshot(live, card.MeasuredAtMillis) {
		t.Fatal("live lease did not overlay snapshot")
	}
	if lease.OverlaysCardSnapshot(model.Lease{State: model.LeaseReleased, Placement: place}, card.MeasuredAtMillis) {
		t.Fatal("terminal lease overlaid snapshot")
	}

	assertProductionBindIdentity(t)
}

func verifyEvictionSequences(t *testing.T) {
	t.Helper()
	kinds := []preempt.EvictionObservationKind{
		preempt.EvictionObservationSubmissionAccepted,
		preempt.EvictionObservationPodTerminating,
		preempt.EvictionObservationPodGone,
		preempt.EvictionObservationDeviceReleased,
	}
	var visit func(prefix []preempt.EvictionObservationKind)
	visit = func(prefix []preempt.EvictionObservationKind) {
		lifecycle := newConformanceEvictionLifecycle(t)
		submissionAccepted := false
		podGone := false
		deviceReleased := false
		for index, kind := range prefix {
			observation := preempt.EvictionObservation{
				Kind: kind, RequestID: fmt.Sprintf("request-%d", index),
				AttemptID: "attempt-0", NowMillis: 1000 + int64(index+1)*10,
			}
			next, replayed, err := lifecycle.Observe(observation)
			if replayed {
				t.Fatalf("sequence %v: unexpected replay", prefix)
			}
			if err != nil {
				if !errors.Is(err, preempt.ErrEvictionLifecycleRejected) {
					t.Fatalf("sequence %v: observe %s err=%v", prefix, kind, err)
				}
				if next.State() != lifecycle.State() || next.Evidence() != lifecycle.Evidence() {
					t.Fatalf("sequence %v: rejected observation mutated lifecycle", prefix)
				}
				continue
			}
			switch kind {
			case preempt.EvictionObservationSubmissionAccepted:
				submissionAccepted = true
			case preempt.EvictionObservationPodTerminating:
				if !submissionAccepted {
					t.Fatalf("sequence %v: pod_terminating accepted before submission", prefix)
				}
			case preempt.EvictionObservationPodGone:
				if !submissionAccepted {
					t.Fatalf("sequence %v: pod_gone accepted before submission", prefix)
				}
				podGone = true
			case preempt.EvictionObservationDeviceReleased:
				if !submissionAccepted {
					t.Fatalf("sequence %v: device_released accepted before submission", prefix)
				}
				deviceReleased = true
			}
			lifecycle = next
			evidence := lifecycle.Evidence()
			if evidence.SubmissionAccepted != submissionAccepted || evidence.PodGone != podGone ||
				evidence.DeviceReleased != deviceReleased {
				t.Fatalf("sequence %v: evidence=%+v flags=(%v,%v,%v)",
					prefix, evidence, submissionAccepted, podGone, deviceReleased)
			}
			both := podGone && deviceReleased
			if both && (lifecycle.State() != preempt.EvictionStateReleased || !lifecycle.RebindAllowed()) {
				t.Fatalf("sequence %v: both evidence did not release: state=%q", prefix, lifecycle.State())
			}
			if !both && lifecycle.RebindAllowed() {
				t.Fatalf("sequence %v: rebind allowed without both evidence: state=%q", prefix, lifecycle.State())
			}
		}
		if len(prefix) == len(kinds) {
			return
		}
		for _, kind := range kinds {
			already := false
			for _, existing := range prefix {
				if existing == kind {
					already = true
					break
				}
			}
			if already {
				continue
			}
			visit(append(append([]preempt.EvictionObservationKind(nil), prefix...), kind))
		}
	}
	visit(nil)
}

func newConformanceEvictionLifecycle(t *testing.T) preempt.EvictionLifecycle {
	t.Helper()
	lifecycle, err := preempt.NewEvictionLifecycle(preempt.EvictionLifecycleConfig{
		LeaseID: "lease-0", PodID: "pod-0", RequestID: "request-init",
		AttemptID: "attempt-0", NowMillis: 1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	return lifecycle
}

func assertProductionBindIdentity(t *testing.T) {
	t.Helper()
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	card := model.Card{ID: "card-0", Node: "node-a", SliceCount: 2, MemoryMiB: 2048}
	place := model.Placement{Node: "node-a", CardID: "card-0"}
	pod := model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024}
	created, err := store.Reserve(pod, place, card, 1000)
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	options := lease.BindOptions{
		ClaimID: "claim-a", ClaimUID: "claim-uid-a", PodUID: "pod-uid-a", RequestID: "bind-1",
	}
	bound, replayed, err := store.BindWithOptions(created.ID, 1100, options)
	if err != nil || replayed || bound.ClaimID != "claim-a" || bound.ClaimUID != "claim-uid-a" || bound.PodUID != "pod-uid-a" {
		t.Fatalf("BindWithOptions = %+v replayed=%v err=%v", bound, replayed, err)
	}
	replay, replayed, err := store.BindWithOptions(created.ID, 1200, options)
	if err != nil || !replayed || replay.ClaimUID != "claim-uid-a" {
		t.Fatalf("BindWithOptions replay = %+v replayed=%v err=%v", replay, replayed, err)
	}
	changedClaim := options
	changedClaim.ClaimUID = "claim-uid-b"
	if _, _, err := store.BindWithOptions(created.ID, 1300, changedClaim); !errors.Is(err, lease.ErrConflict) {
		t.Fatalf("changed claim UID bind err = %v, want ErrConflict", err)
	}
	changedPod := options
	changedPod.PodUID = "pod-uid-b"
	if _, _, err := store.BindWithOptions(created.ID, 1400, changedPod); !errors.Is(err, lease.ErrConflict) {
		t.Fatalf("changed pod UID bind err = %v, want ErrConflict", err)
	}
}

func TestConformanceExactDeviceGenerationAndOwnership(t *testing.T) {
	devices := []dra.Device{
		{
			ID: "dev0", PartitionID: "part0",
			Card:    model.Card{ID: "card-0", Node: "node-a", SliceCount: 2, MemoryMiB: 2048},
			Healthy: true,
		},
		{
			ID: "dev1", PartitionID: "part1",
			Card:    model.Card{ID: "card-0", Node: "node-a", SliceCount: 2, MemoryMiB: 2048},
			Healthy: true,
		},
	}
	allocator, err := dra.New([]dra.Pool{{
		ID: "pool-a", Node: "node-a", Generation: 1, Devices: devices,
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	first := dra.Claim{
		UID: "claim-1", PodUID: "pod-1", Node: "node-a", Slices: 1, MemoryMiB: 1024,
		DeviceID: "dev0", PoolID: "pool-a", Generation: 1,
	}
	allocated, err := allocator.Allocate(first, 1000)
	if err != nil || allocated.DeviceID != "dev0" ||
		allocated.Generation != 1 || allocated.State != dra.ClaimAllocated {
		t.Fatalf("first exact allocation = %+v err=%v", allocated, err)
	}
	if violations := allocator.Validate(); len(violations) != 0 {
		t.Fatalf("allocator violations after first allocation: %v", violations)
	}
	second := first
	second.UID = "claim-2"
	second.PodUID = "pod-2"
	if _, err := allocator.Allocate(second, 1100); err == nil {
		t.Fatal("duplicate exact device allocation succeeded")
	}
	changedPod := first
	changedPod.PodUID = "pod-other"
	if _, err := allocator.Allocate(changedPod, 1200); err == nil {
		t.Fatal("changed pod replay was accepted")
	}
	replay, err := allocator.Allocate(first, 1300)
	if err != nil || replay.DeviceID != allocated.DeviceID || replay.Generation != allocated.Generation {
		t.Fatalf("identical allocation replay = %+v err=%v", replay, err)
	}

	stale, err := allocator.ReplacePool("pool-a", dra.Pool{
		ID: "pool-a", Node: "node-a", Generation: 2, Devices: devices,
	})
	if err != nil || len(stale) != 1 || stale[0].UID != first.UID || stale[0].State != dra.ClaimStale {
		t.Fatalf("ReplacePool stale claims = %+v err=%v", stale, err)
	}
	if _, err := allocator.Allocate(dra.Claim{
		UID: "claim-old-pin", PodUID: "pod-3", Node: "node-a", Slices: 1, MemoryMiB: 1024,
		DeviceID: "dev0", PoolID: "pool-a", Generation: 1,
	}, 1400); err == nil {
		t.Fatal("stale generation pin allocation succeeded")
	}
	if _, err := allocator.Allocate(first, 1500); err == nil {
		t.Fatal("stale claim replay succeeded")
	}
	if _, ok := allocator.Release(first.UID); !ok {
		t.Fatal("Release stale claim failed")
	}
	reprepared, err := allocator.Allocate(dra.Claim{
		UID: first.UID, PodUID: "pod-1", Node: "node-a", Slices: 1, MemoryMiB: 1024,
		DeviceID: "dev0", PoolID: "pool-a", Generation: 2,
	}, 1600)
	if err != nil || reprepared.Generation != 2 || reprepared.State != dra.ClaimAllocated {
		t.Fatalf("generation-2 reprepare = %+v err=%v", reprepared, err)
	}
	if violations := allocator.Validate(); len(violations) != 0 {
		t.Fatalf("allocator violations after generation update: %v", violations)
	}

	protector := dra.LeaseProtector{
		DeviceCards:      map[string]string{"dev0": "card-0", "dev1": "card-0"},
		DevicePartitions: map[string]string{"dev0": "part0", "dev1": "part1"},
		QualifiedIDs:     map[string]string{"dev0": "card-0/dev0", "dev1": "card-0/dev1"},
		Leases: []model.Lease{{
			State: model.LeaseActive, Placement: model.Placement{Node: "node-a", CardID: "card-0"},
			DeviceID: "card-0/dev0", PartitionID: "part0",
		}},
	}
	if !protector.InUse("dev0") || protector.InUse("dev1") {
		t.Fatalf("exact device/partition protection = dev0:%v dev1:%v", protector.InUse("dev0"), protector.InUse("dev1"))
	}
	protector.Leases = append(protector.Leases, model.Lease{
		State: model.LeasePending, Placement: model.Placement{Node: "node-a", CardID: "card-0"},
	})
	if !protector.InUse("dev1") {
		t.Fatal("legacy card-level lease did not block exact device")
	}

	manifest := &dra.OwnershipManifest{Cards: []dra.CardOwnership{
		{Node: "node-a", CardID: "node-a/card-0", Owner: dra.CardOwnerLease},
		{Node: "node-a", CardID: "node-a/card-1", Owner: dra.CardOwnerDRA},
	}}
	if err := dra.ValidateOwnershipManifest(manifest); err != nil {
		t.Fatalf("disjoint ownership manifest rejected: %v", err)
	}
	card0 := model.Card{ID: "node-a/card-0", Node: "node-a"}
	card1 := model.Card{ID: "node-a/card-1", Node: "node-a"}
	if err := dra.CheckCardOwnership(manifest, []model.Card{card0}, dra.CardOwnerLease); err != nil {
		t.Fatalf("lease-owned card check: %v", err)
	}
	if err := dra.CheckCardOwnership(manifest, []model.Card{card1}, dra.CardOwnerDRA); err != nil {
		t.Fatalf("DRA-owned card check: %v", err)
	}
	if err := dra.CheckCardOwnership(manifest, []model.Card{card0}, dra.CardOwnerDRA); err == nil {
		t.Fatal("wrong-owner card check succeeded")
	}
	overlapping := &dra.OwnershipManifest{Cards: []dra.CardOwnership{
		{Node: "node-a", CardID: "node-a/card-0", Owner: dra.CardOwnerLease},
		{Node: "node-a", CardID: "node-a/card-0", Owner: dra.CardOwnerDRA},
	}}
	if err := dra.ValidateOwnershipManifest(overlapping); err == nil {
		t.Fatal("overlapping ownership manifest accepted")
	}
}

func TestConformanceStrictOptInAPIs(t *testing.T) {
	// C1 measured slice accounting channel.
	card := conformanceCard()
	pod := model.Pod{ID: "pod-slice", Slices: 2, MemoryMiB: 1536}
	gate := reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 10000, NowMillis: 2000, RequireSliceAccounting: true}
	if decision := gate.Check(pod, card); decision.Admit || decision.Reason != reconcile.ReasonMeasuredSliceUnknown {
		t.Fatalf("strict slice accounting unknown card = %+v, want unknown rejection", decision)
	}
	card.MeasuredSliceKnown = true
	card.MeasuredUsedSlices = 3
	if decision := gate.Check(pod, card); decision.Admit || decision.Reason != reconcile.ReasonMeasuredSliceShortfall {
		t.Fatalf("strict slice accounting hidden occupancy = %+v, want shortfall", decision)
	}
	card.MeasuredUsedSlices = 2
	if decision := gate.Check(pod, card); !decision.Admit {
		t.Fatalf("strict slice accounting within capacity rejected: %+v", decision)
	}
	legacyGate := gate
	legacyGate.RequireSliceAccounting = false
	legacyCard := conformanceCard()
	if decision := legacyGate.Check(pod, legacyCard); !decision.Admit {
		t.Fatalf("legacy gate rejected card without measured slice channel: %+v", decision)
	}

	// C5 RespectHoldIntervals makes the new booking's own hold interval fit.
	inventory := []model.Card{conformanceCard()}
	pendingLease := model.Lease{
		ID: "pending-hold-optin", Placement: model.Placement{Node: "node-a", CardID: "card-0"},
		State: model.LeasePending, StartMillis: 1000, ScheduledStartMillis: 1500,
		ScheduledEndMillis: 5000, Slices: 4, MemoryMiB: 8192,
	}
	holdLegacy := conformanceWindowOptions(1000, inventory)
	holdLegacy.HoldBeforeMillis = 500
	holdLegacy.Leases = []model.Lease{pendingLease}
	legacyBookings, legacyErrs := placement.PlanWindows([]placement.WindowRequest{
		conformanceWindowRequest("hold-optin", 1000, 1000, 4, 8192),
	}, holdLegacy)
	if len(legacyErrs) != 0 || len(legacyBookings) != 1 || legacyBookings[0].StartMillis != 5000 {
		t.Fatalf("legacy hold projection = bookings=%+v errs=%v, want start 5000", legacyBookings, legacyErrs)
	}
	holdStrict := holdLegacy
	holdStrict.RespectHoldIntervals = true
	strictBookings, strictErrs := placement.PlanWindows([]placement.WindowRequest{
		conformanceWindowRequest("hold-optin", 1000, 1000, 4, 8192),
	}, holdStrict)
	if len(strictErrs) != 0 || len(strictBookings) != 1 || strictBookings[0].StartMillis < 5500 ||
		strictBookings[0].HoldStartMillis < 5000 {
		t.Fatalf("hold-safe planning = bookings=%+v errs=%v, want hold start >= 5000 and start >= 5500", strictBookings, strictErrs)
	}

	// C5 StrictHardEnd keeps an active lease blocking past HardEndMillis.
	activeHardEnd := model.Lease{
		ID: "active-hard-end-optin", Placement: model.Placement{Node: "node-a", CardID: "card-0"},
		State: model.LeaseActive, StartMillis: 1000, ActivationMillis: 1000,
		ScheduledStartMillis: 1000, ScheduledEndMillis: 2000, HardEndMillis: 5000,
		Slices: 4, MemoryMiB: 8192,
	}
	hardLegacy := conformanceWindowOptions(3000, inventory)
	hardLegacy.Leases = []model.Lease{activeHardEnd}
	legacyHardBookings, legacyHardErrs := placement.PlanWindows([]placement.WindowRequest{
		conformanceWindowRequest("strict-hard-end", 3000, 1000, 4, 8192),
	}, hardLegacy)
	if len(legacyHardErrs) != 0 || len(legacyHardBookings) != 1 || legacyHardBookings[0].StartMillis < 5000 {
		t.Fatalf("legacy hard-end projection = bookings=%+v errs=%v, want start >= 5000", legacyHardBookings, legacyHardErrs)
	}
	hardStrict := hardLegacy
	hardStrict.StrictHardEnd = true
	strictHardBookings, strictHardErrs := placement.PlanWindows([]placement.WindowRequest{
		conformanceWindowRequest("strict-hard-end", 3000, 1000, 4, 8192),
	}, hardStrict)
	if len(strictHardBookings) != 0 || len(strictHardErrs) != 1 || !errors.Is(strictHardErrs[0], placement.ErrNoWindow) {
		t.Fatalf("strict hard end = bookings=%+v errs=%v, want ErrNoWindow", strictHardBookings, strictHardErrs)
	}

	// C2/C3 durable strict evidence and opt-in activation window.
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetRequireTerminalEvidence(true); err != nil {
		t.Fatal(err)
	}
	place := model.Placement{Node: "node-a", CardID: "card-0"}
	active, err := store.Admit(model.Pod{ID: "pod-evidence", Slices: 1, MemoryMiB: 1024}, place, conformanceCard(), 1000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Complete(active.ID, 2000); !errors.Is(err, lease.ErrTerminalEvidenceRequired) {
		t.Fatalf("strict complete without evidence err = %v, want ErrTerminalEvidenceRequired", err)
	}
	if _, err := store.CompleteWithEvidence(active.ID, 2000, lease.TerminalEvidence{}); !errors.Is(err, lease.ErrTerminalEvidenceRequired) {
		t.Fatalf("strict complete with empty evidence err = %v, want ErrTerminalEvidenceRequired", err)
	}
	if _, err := store.CompleteWithEvidence(active.ID, 2000, lease.TerminalEvidence{
		PodGone: true, DeviceReleased: true,
		ObservedAtMillis: 999, PodGoneAtMillis: 999, DeviceReleasedAtMillis: 999,
	}); !errors.Is(err, lease.ErrInvalidTerminalEvidence) {
		t.Fatalf("strict complete with pre-start evidence err = %v, want ErrInvalidTerminalEvidence", err)
	}
	if _, err := store.CompleteWithEvidence(active.ID, 2000, lease.TerminalEvidence{
		PodGone: true, DeviceReleased: true,
		ObservedAtMillis: 1500, PodGoneAtMillis: 1400, DeviceReleasedAtMillis: 1500,
	}); err != nil {
		t.Fatalf("strict complete with valid evidence: %v", err)
	}
	reopened, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	_ = reopened
	// Reopen the same journal path to verify sticky strict evidence policy.
	path := filepath.Join(t.TempDir(), "sticky.json")
	sticky, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := sticky.SetRequireTerminalEvidence(true); err != nil {
		t.Fatal(err)
	}
	stickyActive, err := sticky.Admit(model.Pod{ID: "pod-sticky", Slices: 1, MemoryMiB: 1024}, place, conformanceCard(), 1000)
	if err != nil {
		t.Fatal(err)
	}
	reopenedSticky, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reopenedSticky.RequireTerminalEvidence() {
		t.Fatal("reopened store lost sticky strict evidence policy")
	}
	if _, err := reopenedSticky.Complete(stickyActive.ID, 2000); !errors.Is(err, lease.ErrTerminalEvidenceRequired) {
		t.Fatalf("reopened strict complete err = %v, want ErrTerminalEvidenceRequired", err)
	}

	pending, _, err := sticky.ReserveWithOptions(
		model.Pod{ID: "pod-window", Slices: 1, MemoryMiB: 1024}, place, conformanceCard(), 1000,
		lease.CreateOptions{RequestID: "conformance-window", ScheduledStartMillis: 1000, ScheduledEndMillis: 2000},
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := sticky.ActivateWithOptions(pending.ID, 3000, lease.TransitionOptions{
		RequestID: "conformance-activate-window", EnforceActivationWindow: true,
	}); !errors.Is(err, lease.ErrAfterWindow) {
		t.Fatalf("strict activation window err = %v, want ErrAfterWindow", err)
	}
}

func absInt64(value int64) int64 {
	if value < 0 {
		return -value
	}
	return value
}
