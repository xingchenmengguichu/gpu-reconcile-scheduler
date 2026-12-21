package main

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/placement"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/preempt"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scheduling"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

// These tests exercise actual production predicates on enumerated small
// inputs. They are property tests, not model-checking and not a proof of the
// production packages.

func TestProductionGateFreshnessAndMonotonicity(t *testing.T) {
	pods := []model.Pod{
		{ID: "valid", Slices: 1, MemoryMiB: 1536},
		{ID: "small", Slices: 0, MemoryMiB: 256},
		{ID: "invalid-memory", Slices: 1, MemoryMiB: -1},
		{ID: "invalid-slices", Slices: -1, MemoryMiB: 256},
	}
	measuredFreeValues := []int64{0, 256, 512, 1024, 2048}
	margins := []int64{0, 64, 128, 256, -1}
	staleFlags := []bool{false, true}
	maxAges := []int64{0, 500, 1000}
	declaredMaxAges := []int64{0, 500, 1000}
	nowValues := []int64{0, 1000, 100_000}
	checked := 0

	for _, now := range nowValues {
		measuredTimes := uniqueInt64(0, maxInt64(0, now-1), now, now+1)
		declaredTimes := uniqueInt64(0, maxInt64(0, now-1), now, now+1)
		for _, pod := range pods {
			for _, measuredFree := range measuredFreeValues {
				for _, stale := range staleFlags {
					for _, maxAge := range maxAges {
						for _, declaredMaxAge := range declaredMaxAges {
							for _, measuredTime := range measuredTimes {
								for _, declaredTime := range declaredTimes {
									for _, margin := range margins {
										gate := reconcile.Gate{
											MarginMiB:            margin,
											MaxAgeMillis:         maxAge,
											DeclaredMaxAgeMillis: declaredMaxAge,
											NowMillis:            now,
										}
										card := model.Card{
											ID:                      "card-0",
											Node:                    "node-a",
											SliceCount:              2,
											MemoryMiB:               2048,
											DeclaredFreeMiB:         2048,
											DeclaredSampledAtMillis: declaredTime,
											MeasuredFreeMiB:         measuredFree,
											MeasuredUsedMiB:         2048 - measuredFree,
											MeasuredAtMillis:        measuredTime,
											Stale:                   stale,
										}
										decision := gate.Check(pod, card)
										wantAdmit, wantReason := expectedGateDecision(pod, card, gate)
										if decision.Admit != wantAdmit || decision.Reason != wantReason {
											t.Fatalf("Gate.Check(pod=%+v, card=%+v, gate=%+v) = %+v, want admit=%v reason=%q",
												pod, card, gate, decision, wantAdmit, wantReason)
										}
										if decision.Admit && !gate.Disabled {
											if pod.MemoryMiB > card.MeasuredFreeMiB-gate.MarginMiB {
												t.Fatalf("gate admitted shortfall: pod=%+v card=%+v gate=%+v", pod, card, gate)
											}
											if gate.DeclaredMaxAgeMillis > 0 &&
												!(gate.NowMillis > 0 && card.DeclaredSampledAtMillis > 0 &&
													card.DeclaredSampledAtMillis <= gate.NowMillis &&
													gate.NowMillis-card.DeclaredSampledAtMillis <= gate.DeclaredMaxAgeMillis) {
												t.Fatalf("gate admitted absent/stale/future declared sample: pod=%+v card=%+v gate=%+v",
													pod, card, gate)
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
		}
	}

	// Margin monotonicity: admitting at a larger non-negative margin implies
	// admitting at every smaller non-negative margin for the same snapshot.
	card := model.Card{
		ID: "card-0", Node: "node-a", SliceCount: 4, MemoryMiB: 4096,
		DeclaredFreeMiB: 4096, DeclaredSampledAtMillis: 100_000,
		MeasuredFreeMiB: 2048, MeasuredUsedMiB: 2048, MeasuredAtMillis: 99_500,
	}
	pod := model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024}
	orderedMargins := []int64{0, 16, 64, 128, 256, 512, 1024, 2048}
	for _, maxAge := range []int64{0, 1000} {
		for _, declaredMaxAge := range []int64{0, 1000} {
			for _, measuredTime := range []int64{0, 98_000, 99_500, 100_000, 100_001} {
				for _, declaredTime := range []int64{0, 98_000, 99_500, 100_000, 100_001} {
					testCard := card
					testCard.MeasuredAtMillis = measuredTime
					testCard.DeclaredSampledAtMillis = declaredTime
					admittedAt := make([]bool, len(orderedMargins))
					for index, margin := range orderedMargins {
						gate := reconcile.Gate{
							MarginMiB: margin, MaxAgeMillis: maxAge,
							DeclaredMaxAgeMillis: declaredMaxAge, NowMillis: 100_000,
						}
						admittedAt[index] = gate.Check(pod, testCard).Admit
					}
					for high := range orderedMargins {
						for low := 0; low <= high; low++ {
							if admittedAt[high] && !admittedAt[low] {
								t.Fatalf("margin monotonicity failed: high=%d low=%d card=%+v maxAge=%d declaredMaxAge=%d",
									orderedMargins[high], orderedMargins[low], testCard, maxAge, declaredMaxAge)
							}
						}
					}
				}
			}
		}
	}

	if checked < 10_000 {
		t.Fatalf("gate enumeration checked %d inputs, want at least 10,000", checked)
	}
}

func expectedGateDecision(pod model.Pod, card model.Card, gate reconcile.Gate) (bool, string) {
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

func TestProductionLeaseTransitionsAndAccounting(t *testing.T) {
	pod := model.Pod{ID: "pod-0", PodUID: "uid-0", Slices: 1, MemoryMiB: 1536}
	placementValue := model.Placement{Node: "node-a", CardID: "card-0"}

	for _, initial := range []model.LeaseState{model.LeasePending, model.LeaseActive} {
		for _, terminal := range []model.LeaseState{model.LeaseReleased, model.LeaseExpired, model.LeaseFailed} {
			manager := lease.New()
			var created model.Lease
			if initial == model.LeasePending {
				created = manager.Reserve(pod, placementValue, 1000)
			} else {
				created = manager.Acquire(pod, placementValue, 1000)
			}
			if created.ID == "" || created.State != initial {
				t.Fatalf("create state=%q lease=%+v, want %q", initial, created, initial)
			}
			if initial == model.LeasePending {
				if _, ok := manager.Activate(created.ID, 1500); !ok {
					t.Fatalf("pending lease failed to activate: %+v", created)
				}
				if _, ok := manager.Activate(created.ID, 1600); ok {
					t.Fatal("active lease activated a second time")
				}
			}
			released, ok := manager.Release(created.ID, terminal, 2000)
			if !ok || released.State != terminal || released.EndMillis != 2000 {
				t.Fatalf("release to %q = %+v ok=%v", terminal, released, ok)
			}
			assertTerminalAbsorbing(t, manager, created.ID, terminal, 3000)
			assertNoTerminalResurrectionFromRestore(t, manager, created.ID, terminal)
		}
	}

	// Idle reclaim must not return active exact-device leases or terminal
	// records. Restore constructs the exact-device shape used by DRA leases.
	manager := lease.New()
	exactLease := model.Lease{
		ID: "lease-1", PodID: "pod-0", State: model.LeaseActive,
		Placement: placementValue, DeviceID: "device-0",
		StartMillis: 1000, ActivationMillis: 1000, LastActiveMillis: 1000,
		Slices: 1, MemoryMiB: 1536,
	}
	if err := manager.Restore([]model.Lease{exactLease}); err != nil {
		t.Fatalf("restore exact-device active lease: %v", err)
	}
	if reclaimed := manager.Reclaim(1_000_000, 1); len(reclaimed) != 0 {
		t.Fatalf("reclaim returned active exact-device lease: %+v", reclaimed)
	}
	got, ok := manager.Get(exactLease.ID)
	if !ok || got.State != model.LeaseActive {
		t.Fatalf("active exact-device lease after reclaim = %+v ok=%v", got, ok)
	}
	if _, ok := manager.Release(exactLease.ID, model.LeaseReleased, 2_000_000); !ok {
		t.Fatal("active exact-device lease failed explicit release")
	}
	if reclaimed := manager.Reclaim(3_000_000, 1); len(reclaimed) != 0 {
		t.Fatalf("reclaim returned terminal lease: %+v", reclaimed)
	}

	// A newer full snapshot cannot free capacity committed to a live lease.
	card := model.Card{
		ID: "card-0", Node: "node-a", SliceCount: 2, MemoryMiB: 2048,
		UsedSlices: 0, DeclaredFreeMiB: 2048, MeasuredFreeMiB: 2048,
		MeasuredAtMillis: 1000,
	}
	for _, state := range []model.LeaseState{model.LeasePending, model.LeaseActive} {
		live := model.Lease{
			ID: "lease-live", PodID: "pod-0", State: state,
			Placement: placementValue, Slices: 1, MemoryMiB: 1536,
			StartMillis: 1000, ActivationMillis: 1000,
		}
		effective := lease.EffectiveCard(card, []model.Lease{live})
		if effective.MeasuredFreeMiB > cardMemoryMiB-1536 || effective.DeclaredFreeMiB > cardMemoryMiB-1536 {
			t.Fatalf("effective card freed live lease (%s): %+v", state, effective)
		}
		if !lease.OverlaysCardSnapshot(live, card.MeasuredAtMillis) {
			t.Fatalf("live lease (%s) did not overlay snapshot", state)
		}
	}
	if lease.OverlaysCardSnapshot(model.Lease{State: model.LeaseReleased, Placement: placementValue}, 1000) {
		t.Fatal("terminal lease overlaid snapshot")
	}
}

func assertTerminalAbsorbing(t *testing.T, manager *lease.Manager, id string, terminal model.LeaseState, now int64) {
	t.Helper()
	if _, ok := manager.Activate(id, now); ok {
		t.Fatalf("terminal lease %s activated", terminal)
	}
	if _, ok := manager.Release(id, model.LeaseReleased, now); ok {
		t.Fatalf("terminal lease %s released again", terminal)
	}
	if _, ok := manager.Release(id, model.LeaseFailed, now); ok {
		t.Fatalf("terminal lease %s changed terminal state", terminal)
	}
	if _, ok := manager.Claim(id, []model.LeaseState{model.LeasePending, model.LeaseActive}, model.LeaseExpired, now); ok {
		t.Fatalf("terminal lease %s claimed", terminal)
	}
	if manager.MarkActive(id, now) {
		t.Fatalf("terminal lease %s marked active", terminal)
	}
	current, ok := manager.Get(id)
	if !ok || current.State != terminal {
		t.Fatalf("terminal lease %s changed to %+v ok=%v", terminal, current, ok)
	}
}

func assertNoTerminalResurrectionFromRestore(t *testing.T, manager *lease.Manager, id string, terminal model.LeaseState) {
	t.Helper()
	restored := lease.New()
	if err := restored.Restore(manager.Snapshot()); err != nil {
		t.Fatalf("restore terminal lease %s: %v", terminal, err)
	}
	current, ok := restored.Get(id)
	if !ok || current.State != terminal {
		t.Fatalf("restored lease %s state=%+v ok=%v, want %s", id, current, ok, terminal)
	}
	if _, ok := restored.Activate(id, 3000); ok {
		t.Fatalf("restored terminal lease %s activated", terminal)
	}
	if _, ok := restored.Release(id, model.LeaseFailed, 3000); ok {
		t.Fatalf("restored terminal lease %s changed terminal state", terminal)
	}
	if _, ok := restored.Claim(id, []model.LeaseState{model.LeasePending, model.LeaseActive}, model.LeaseExpired, 3000); ok {
		t.Fatalf("restored terminal lease %s claimed", terminal)
	}
	invalid := current
	invalid.ID = "lease-invalid"
	invalid.EndMillis = invalid.StartMillis - 1
	if err := lease.New().Restore([]model.Lease{invalid}); err == nil {
		t.Fatal("restore accepted terminal lease ending before start")
	}
}

func TestProductionPlanWindowsInvariants(t *testing.T) {
	// Active lease without a hard end must not be projected free at its
	// planned end, even after the scheduler clock passes that end.
	for _, now := range []int64{1000, 6000} {
		options := productionWindowOptions(now, []model.Card{productionCard("card-0")})
		options.Leases = []model.Lease{{
			ID: "active", Placement: model.Placement{Node: "node-a", CardID: "card-0"},
			State: model.LeaseActive, StartMillis: 1000, ActivationMillis: 1000,
			ScheduledStartMillis: 1000, ScheduledEndMillis: 5000,
			Slices: 4, MemoryMiB: 8192,
		}}
		bookings, errs := placement.PlanWindows([]placement.WindowRequest{
			productionWindowRequest("request-1", now, 1000, 2, 4096),
		}, options)
		if len(bookings) != 0 || len(errs) != 1 || !errors.Is(errs[0], placement.ErrNoWindow) {
			t.Fatalf("now=%d active lease without hard end was projected free: bookings=%+v errs=%v", now, bookings, errs)
		}
	}

	// An explicit hard end may bound the projection, and a new booking may
	// start at that hard end but not earlier.
	options := productionWindowOptions(1000, []model.Card{productionCard("card-0")})
	options.Leases = []model.Lease{{
		ID: "active-hard", Placement: model.Placement{Node: "node-a", CardID: "card-0"},
		State: model.LeaseActive, StartMillis: 1000, ActivationMillis: 1000,
		ScheduledStartMillis: 1000, ScheduledEndMillis: 5000, HardEndMillis: 5000,
		Slices: 4, MemoryMiB: 8192,
	}}
	bookings, errs := placement.PlanWindows([]placement.WindowRequest{
		productionWindowRequest("request-hard", 1000, 1000, 2, 4096),
	}, options)
	if len(errs) != 0 || len(bookings) != 1 || bookings[0].StartMillis < 5000 {
		t.Fatalf("hard-ended active lease projection = bookings=%+v errs=%v", bookings, errs)
	}

	// Enumerate small request sets, existing leases, and commitments. Every
	// accepted plan must fit card capacity over its committed hold window.
	leaseSets := [][]model.Lease{
		nil,
		{{
			ID: "active-full", Placement: model.Placement{Node: "node-a", CardID: "card-0"},
			State: model.LeaseActive, StartMillis: 1000, ActivationMillis: 1000,
			Slices: 4, MemoryMiB: 8192,
		}},
		{{
			ID: "pending-half", Placement: model.Placement{Node: "node-a", CardID: "card-0"},
			State: model.LeasePending, StartMillis: 1000,
			ScheduledStartMillis: 2000, ScheduledEndMillis: 4000,
			Slices: 2, MemoryMiB: 4096,
		}},
		{{
			ID: "active-hard", Placement: model.Placement{Node: "node-a", CardID: "card-0"},
			State: model.LeaseActive, StartMillis: 1000, ActivationMillis: 1000,
			ScheduledEndMillis: 3000, HardEndMillis: 3000,
			Slices: 2, MemoryMiB: 4096,
		}},
	}
	commitmentSets := [][]placement.WindowCommitment{
		nil,
		{{
			ID: "commitment", CardID: "card-0", StartMillis: 2000, EndMillis: 7000,
			Slices: 4, MemoryMiB: 8192,
		}},
		{{
			ID: "commitment-half", CardID: "card-1", StartMillis: 3000, EndMillis: 8000,
			Slices: 2, MemoryMiB: 4096,
		}},
	}
	requestSets := [][]placement.WindowRequest{
		{productionWindowRequest("request-a", 1000, 1000, 2, 4096)},
		{
			productionWindowRequest("request-a", 1000, 1000, 2, 4096),
			productionWindowRequest("request-b", 1000, 1000, 2, 4096),
		},
		{
			productionWindowRequest("request-a", 1000, 4000, 4, 8192),
			productionWindowRequest("request-b", 5000, 1000, 4, 8192),
		},
		{
			productionWindowRequest("request-long-a", 1000, 3000, 1, 2048),
			productionWindowRequest("request-long-b", 1000, 2000, 1, 2048),
			productionWindowRequest("request-long-c", 6000, 1000, 1, 2048),
		},
	}
	for _, inventory := range [][]model.Card{
		{productionCard("card-0")},
		{productionCard("card-0"), productionCard("card-1")},
	} {
		for leaseIndex, leases := range leaseSets {
			for commitmentIndex, commitments := range commitmentSets {
				for requestIndex, requests := range requestSets {
					options := productionWindowOptions(1000, inventory)
					options.Leases = leases
					filteredCommitments := filterWindowCommitments(commitments, inventory)
					options.Commitments = filteredCommitments
					bookings, errs := placement.PlanWindows(requests, options)
					if len(errs) != len(requests)-len(bookings) {
						t.Fatalf("inventory=%d leases=%d commitments=%d requests=%d: bookings=%d errs=%d",
							len(inventory), leaseIndex, commitmentIndex, requestIndex, len(bookings), len(errs))
					}
					assertPlanCapacity(t, inventory, leases, filteredCommitments, bookings, requestIndex)
				}
			}
		}
	}
}

func productionCard(id string) model.Card {
	return model.Card{
		ID: id, Node: "node-a", Form: model.FormWhole,
		SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192,
		MeasuredFreeMiB: 8192, MeasuredAtMillis: 1000,
	}
}

func productionWindowOptions(now int64, inventory []model.Card) placement.WindowOptions {
	return placement.WindowOptions{
		NowMillis: now, HoldBeforeMillis: 500, SearchHorizonMillis: 100_000,
		Gate:    reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 10_000},
		Checker: feasibility.Checker{},
		Policy: scheduling.Policy{
			Base: scoring.Scorer{Weights: scoring.Weights{Gap: 1, Packing: 1}},
		},
		Inventory: inventory,
	}
}

func productionWindowRequest(id string, earliest, duration int64, slices int, memoryMiB int64) placement.WindowRequest {
	return placement.WindowRequest{
		ID: id, EarliestStartMillis: earliest, DurationMillis: duration,
		Pod: model.Pod{
			ID: "ns/" + id, Slices: slices, MemoryMiB: memoryMiB,
			DurationMillis: duration,
		},
	}
}

func filterWindowCommitments(commitments []placement.WindowCommitment, inventory []model.Card) []placement.WindowCommitment {
	if len(commitments) == 0 {
		return commitments
	}
	known := make(map[string]bool, len(inventory))
	for _, card := range inventory {
		known[card.ID] = true
	}
	filtered := make([]placement.WindowCommitment, 0, len(commitments))
	for _, commitment := range commitments {
		if known[commitment.CardID] {
			filtered = append(filtered, commitment)
		}
	}
	return filtered
}

type capacityInterval struct {
	card      string
	start     int64
	end       int64
	slices    int
	memoryMiB int64
	label     string
}

func assertPlanCapacity(t *testing.T, inventory []model.Card, leases []model.Lease, commitments []placement.WindowCommitment, bookings []placement.WindowBooking, caseIndex int) {
	t.Helper()
	cardByID := make(map[string]model.Card, len(inventory))
	for _, card := range inventory {
		cardByID[card.ID] = card
	}
	// Start with occupancy that already exists before planning: live leases
	// and explicit commitments. PlanWindows must fit each accepted booking's
	// execution window against this set plus the commitments of bookings
	// accepted earlier in its deterministic order.
	intervals := make([]capacityInterval, 0, len(leases)+len(commitments)+len(bookings))
	for _, leaseValue := range leases {
		if leaseValue.State != model.LeasePending && leaseValue.State != model.LeaseActive {
			continue
		}
		if _, known := cardByID[leaseValue.Placement.CardID]; !known {
			continue
		}
		start, end, known := productionLeaseWindow(leaseValue, 1000)
		if !known {
			end = math.MaxInt64
		}
		if end <= start {
			continue
		}
		intervals = append(intervals, capacityInterval{
			card: leaseValue.Placement.CardID, start: start, end: end,
			slices: leaseValue.Slices, memoryMiB: leaseValue.MemoryMiB, label: "lease:" + leaseValue.ID,
		})
	}
	for _, commitment := range commitments {
		if _, known := cardByID[commitment.CardID]; !known {
			continue
		}
		if commitment.EndMillis > commitment.StartMillis {
			intervals = append(intervals, capacityInterval{
				card: commitment.CardID, start: commitment.StartMillis, end: commitment.EndMillis,
				slices: commitment.Slices, memoryMiB: commitment.MemoryMiB, label: "commitment:" + commitment.ID,
			})
		}
	}
	for _, booking := range bookings {
		if _, known := cardByID[booking.Placement.CardID]; !known {
			t.Fatalf("case %d booking %+v references unknown card", caseIndex, booking)
		}
		if booking.EndMillis <= booking.StartMillis || booking.StartMillis < 1000 {
			t.Fatalf("case %d booking %+v has invalid execution window", caseIndex, booking)
		}
		if booking.HoldStartMillis < 1000 || booking.HoldStartMillis > booking.StartMillis {
			t.Fatalf("case %d booking %+v has invalid hold start", caseIndex, booking)
		}
		execution := capacityInterval{
			card: booking.Placement.CardID, start: booking.StartMillis, end: booking.EndMillis,
			slices: booking.Pod.Slices, memoryMiB: booking.Pod.MemoryMiB, label: "booking:" + booking.RequestID,
		}
		assertCapacityIntervalFits(t, cardByID[execution.card], intervals, execution, caseIndex)
		commitmentStart := booking.HoldStartMillis
		if commitmentStart <= 0 || commitmentStart > booking.StartMillis {
			commitmentStart = booking.StartMillis
		}
		intervals = append(intervals, capacityInterval{
			card: booking.Placement.CardID, start: commitmentStart, end: booking.EndMillis,
			slices: booking.Pod.Slices, memoryMiB: booking.Pod.MemoryMiB, label: "booking-hold:" + booking.RequestID,
		})
	}
}

func assertCapacityIntervalFits(t *testing.T, card model.Card, intervals []capacityInterval, booking capacityInterval, caseIndex int) {
	t.Helper()
	sampleTimes := []int64{booking.start}
	for _, interval := range intervals {
		if interval.card == booking.card && interval.start > booking.start && interval.start < booking.end {
			sampleTimes = append(sampleTimes, interval.start)
		}
	}
	sort.Slice(sampleTimes, func(i, j int) bool { return sampleTimes[i] < sampleTimes[j] })
	for _, at := range sampleTimes {
		slices := booking.slices
		memoryMiB := booking.memoryMiB
		for _, interval := range intervals {
			if interval.card != booking.card || at < interval.start || at >= interval.end {
				continue
			}
			slices += interval.slices
			memoryMiB += interval.memoryMiB
		}
		if slices > card.SliceCount || memoryMiB > card.MemoryMiB {
			t.Fatalf("case %d card %s at %d over capacity for %s: slices=%d/%d memory=%d/%d existing=%+v",
				caseIndex, card.ID, at, booking.label, slices, card.SliceCount, memoryMiB, card.MemoryMiB, intervals)
		}
	}
}

// productionLeaseWindow mirrors the occupancy interval semantics exercised by
// PlanWindows for the live lease states used in these tests.
func productionLeaseWindow(leaseValue model.Lease, now int64) (int64, int64, bool) {
	start := leaseValue.ActivationMillis
	if start <= 0 {
		start = leaseValue.StartMillis
	}
	if leaseValue.State == model.LeaseActive {
		if leaseValue.HardEndMillis > 0 && leaseValue.HardEndMillis > now {
			if start <= 0 {
				start = now
			}
			return start, leaseValue.HardEndMillis, leaseValue.HardEndMillis >= start
		}
		return start, math.MaxInt64, false
	}
	if leaseValue.ScheduledEndMillis > 0 {
		if leaseValue.StartMillis > 0 {
			start = leaseValue.StartMillis
		}
		if start <= 0 {
			start = now
		}
		return start, leaseValue.ScheduledEndMillis, leaseValue.ScheduledEndMillis >= start
	}
	if leaseValue.DurationMillis <= 0 {
		return 0, math.MaxInt64, false
	}
	if start <= 0 {
		start = now
	}
	return start, start + leaseValue.DurationMillis, true
}

func TestProductionEvictionLifecycleRequiresBothEvidence(t *testing.T) {
	kinds := []preempt.EvictionObservationKind{
		preempt.EvictionObservationSubmissionAccepted,
		preempt.EvictionObservationPodTerminating,
		preempt.EvictionObservationPodGone,
		preempt.EvictionObservationDeviceReleased,
	}
	var visit func(prefix []preempt.EvictionObservationKind)
	visit = func(prefix []preempt.EvictionObservationKind) {
		verifyEvictionSequence(t, prefix)
		if len(prefix) == len(kinds) {
			return
		}
		for _, kind := range kinds {
			if containsKind(prefix, kind) {
				continue
			}
			visit(append(append([]preempt.EvictionObservationKind(nil), prefix...), kind))
		}
	}
	visit(nil)

	// Terminal failure and abort deny rebind and reject later observations.
	for _, terminal := range []struct {
		kind   preempt.EvictionObservationKind
		state  preempt.EvictionLifecycleState
		reason string
	}{
		{preempt.EvictionObservationFailed, preempt.EvictionStateFailed, preempt.EvictionRebindReasonFailed},
		{preempt.EvictionObservationAborted, preempt.EvictionStateAborted, preempt.EvictionRebindReasonAborted},
	} {
		lifecycle := newTestEvictionLifecycle(t, 1000)
		lifecycle, replayed, err := lifecycle.Observe(preempt.EvictionObservation{
			Kind: preempt.EvictionObservationSubmissionAccepted, RequestID: "request-0",
			AttemptID: "attempt-0", NowMillis: 1010,
		})
		if err != nil || replayed {
			t.Fatalf("submission accepted: replayed=%v err=%v", replayed, err)
		}
		lifecycle, replayed, err = lifecycle.Observe(preempt.EvictionObservation{
			Kind: terminal.kind, RequestID: "request-1", AttemptID: "attempt-0", NowMillis: 1020,
		})
		if err != nil || replayed || lifecycle.State() != terminal.state {
			t.Fatalf("terminal %s: state=%q replayed=%v err=%v", terminal.kind, lifecycle.State(), replayed, err)
		}
		if lifecycle.RebindAllowed() || lifecycle.RebindDecision().Reason != terminal.reason {
			t.Fatalf("terminal %s allowed rebind: %+v", terminal.kind, lifecycle.RebindDecision())
		}
		if _, _, err := lifecycle.Observe(preempt.EvictionObservation{
			Kind: preempt.EvictionObservationPodGone, RequestID: "request-2",
			AttemptID: "attempt-0", NowMillis: 1030,
		}); !errors.Is(err, preempt.ErrEvictionLifecycleRejected) ||
			evictionReason(err) != preempt.EvictionReasonTerminalState {
			t.Fatalf("terminal %s accepted later observation: %v", terminal.kind, err)
		}
	}

	// Replay is idempotent; conflicts, clock regression, attempt mismatch,
	// and zero-value lifecycles fail closed.
	lifecycle := newTestEvictionLifecycle(t, 1000)
	submission := preempt.EvictionObservation{
		Kind: preempt.EvictionObservationSubmissionAccepted, RequestID: "request-0",
		AttemptID: "attempt-0", NowMillis: 1010,
	}
	lifecycle, _, err := lifecycle.Observe(submission)
	if err != nil {
		t.Fatal(err)
	}
	replayed, replayFlag, err := lifecycle.Observe(submission)
	if err != nil || !replayFlag || replayed.State() != lifecycle.State() {
		t.Fatalf("replay failed: state=%q flag=%v err=%v", replayed.State(), replayFlag, err)
	}
	if _, _, err := lifecycle.Observe(preempt.EvictionObservation{
		Kind: preempt.EvictionObservationPodGone, RequestID: "request-0",
		AttemptID: "attempt-0", NowMillis: 1020,
	}); evictionReason(err) != preempt.EvictionReasonRequestIDConflict {
		t.Fatalf("request id conflict reason=%q err=%v", evictionReason(err), err)
	}
	if _, _, err := lifecycle.Observe(preempt.EvictionObservation{
		Kind: preempt.EvictionObservationPodGone, RequestID: "request-1",
		AttemptID: "attempt-0", NowMillis: 1000,
	}); evictionReason(err) != preempt.EvictionReasonClockRegression {
		t.Fatalf("clock regression reason=%q err=%v", evictionReason(err), err)
	}
	if _, _, err := lifecycle.Observe(preempt.EvictionObservation{
		Kind: preempt.EvictionObservationPodGone, RequestID: "request-2",
		AttemptID: "other-attempt", NowMillis: 1020,
	}); evictionReason(err) != preempt.EvictionReasonAttemptMismatch {
		t.Fatalf("attempt mismatch reason=%q err=%v", evictionReason(err), err)
	}
	zero := preempt.EvictionLifecycle{}
	if zero.RebindAllowed() || zero.RebindDecision().Reason != preempt.EvictionRebindReasonUninitialized {
		t.Fatalf("zero lifecycle allowed rebind: %+v", zero.RebindDecision())
	}
	if _, _, err := zero.Observe(submission); !errors.Is(err, preempt.ErrEvictionLifecycleUninitialized) {
		t.Fatalf("zero lifecycle observe err=%v", err)
	}
}

func verifyEvictionSequence(t *testing.T, kinds []preempt.EvictionObservationKind) {
	t.Helper()
	lifecycle := newTestEvictionLifecycle(t, 1000)
	submissionAccepted := false
	podGone := false
	deviceReleased := false
	updatedAt := int64(1000)
	for index, kind := range kinds {
		observation := preempt.EvictionObservation{
			Kind: kind, RequestID: fmt.Sprintf("request-%d", index),
			AttemptID: "attempt-0", NowMillis: 1000 + int64(index+1)*10,
		}
		before := lifecycle
		next, replayed, err := lifecycle.Observe(observation)
		if replayed {
			t.Fatalf("sequence %v: unexpected replay", kinds)
		}
		if err != nil {
			if !errors.Is(err, preempt.ErrEvictionLifecycleRejected) {
				t.Fatalf("sequence %v: observe %s err=%v", kinds, kind, err)
			}
			if next.State() != before.State() || next.Evidence() != before.Evidence() ||
				next.UpdatedAtMillis() != before.UpdatedAtMillis() {
				t.Fatalf("sequence %v: rejected observation changed lifecycle", kinds)
			}
			continue
		}
		switch kind {
		case preempt.EvictionObservationSubmissionAccepted:
			if submissionAccepted {
				t.Fatalf("sequence %v: duplicate submission accepted", kinds)
			}
			submissionAccepted = true
		case preempt.EvictionObservationPodTerminating:
			if !submissionAccepted || !before.Evidence().SubmissionAccepted {
				t.Fatalf("sequence %v: pod terminating accepted before submission", kinds)
			}
		case preempt.EvictionObservationPodGone:
			if !submissionAccepted {
				t.Fatalf("sequence %v: pod gone accepted before submission", kinds)
			}
			podGone = true
		case preempt.EvictionObservationDeviceReleased:
			if !submissionAccepted {
				t.Fatalf("sequence %v: device released accepted before submission", kinds)
			}
			deviceReleased = true
		default:
			t.Fatalf("sequence %v: unexpected kind %s", kinds, kind)
		}
		updatedAt = observation.NowMillis
		lifecycle = next
		if lifecycle.UpdatedAtMillis() != updatedAt {
			t.Fatalf("sequence %v: updatedAt=%d want %d", kinds, lifecycle.UpdatedAtMillis(), updatedAt)
		}
		evidence := lifecycle.Evidence()
		if evidence.SubmissionAccepted != submissionAccepted || evidence.PodGone != podGone ||
			evidence.DeviceReleased != deviceReleased {
			t.Fatalf("sequence %v: evidence=%+v flags=(%v,%v,%v)", kinds, evidence, submissionAccepted, podGone, deviceReleased)
		}
		bothEvidence := podGone && deviceReleased
		if bothEvidence && (lifecycle.State() != preempt.EvictionStateReleased || !lifecycle.RebindAllowed()) {
			t.Fatalf("sequence %v: both evidence did not release: state=%q decision=%+v",
				kinds, lifecycle.State(), lifecycle.RebindDecision())
		}
		if !bothEvidence && lifecycle.RebindAllowed() {
			t.Fatalf("sequence %v: rebind allowed without both evidence: state=%q decision=%+v",
				kinds, lifecycle.State(), lifecycle.RebindDecision())
		}
	}
	if podGone && deviceReleased {
		if lifecycle.State() != preempt.EvictionStateReleased ||
			lifecycle.RebindDecision().Reason != preempt.EvictionRebindReasonReleased {
			t.Fatalf("sequence %v: final release state=%q decision=%+v",
				kinds, lifecycle.State(), lifecycle.RebindDecision())
		}
	} else if lifecycle.RebindAllowed() {
		t.Fatalf("sequence %v: final rebind allowed", kinds)
	}
}

func newTestEvictionLifecycle(t *testing.T, now int64) preempt.EvictionLifecycle {
	t.Helper()
	lifecycle, err := preempt.NewEvictionLifecycle(preempt.EvictionLifecycleConfig{
		LeaseID: "lease-0", PodID: "pod-0", RequestID: "request-init",
		AttemptID: "attempt-0", NowMillis: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	return lifecycle
}

func evictionReason(err error) string {
	var lifecycleError *preempt.EvictionLifecycleError
	if errors.As(err, &lifecycleError) {
		return lifecycleError.Reason
	}
	return ""
}

func containsKind(kinds []preempt.EvictionObservationKind, target preempt.EvictionObservationKind) bool {
	for _, kind := range kinds {
		if kind == target {
			return true
		}
	}
	return false
}

func uniqueInt64(values ...int64) []int64 {
	seen := make(map[int64]bool, len(values))
	result := make([]int64, 0, len(values))
	for _, value := range values {
		if seen[value] {
			continue
		}
		seen[value] = true
		result = append(result, value)
	}
	return result
}

func maxInt64(left, right int64) int64 {
	if left > right {
		return left
	}
	return right
}
