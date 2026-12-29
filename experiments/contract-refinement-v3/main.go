// Command contract-refinement-v3 runs concrete-to-abstract refinement checks
// for the remaining API gap rows left after contract-refinement-v2, including
// deliberately unsafe legacy negative controls. It is a deterministic local
// matrix over exported Go APIs, not a machine-checked proof.
package main

import (
	"bytes"
	"encoding/csv"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/directory"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/evaluate"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/execute"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/placement"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/preempt"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

const (
	caseKindContract        = "contract"
	caseKindNegativeControl = "negative_control"
)

type row struct {
	CaseID          string
	Kind            string
	Component       string
	AbstractRule    string
	ConcreteProbe   string
	Expected        string
	Observed        string
	RefinementMatch int
	OracleViolation int
	Verdict         string
}

var csvHeader = []string{
	"case_id", "kind", "component", "abstract_rule", "concrete_probe",
	"expected", "observed", "refinement_match", "oracle_violation", "verdict",
}

type caseSpec struct {
	ID              string
	Kind            string
	Component       string
	Rule            string
	Probe           string
	ExpectsMismatch bool
}

func makeRow(spec caseSpec, expected, observed string) row {
	match := 0
	violation := 1
	if observed == expected {
		match = 1
		violation = 0
	}
	verdict := "contract_failed"
	if spec.ExpectsMismatch {
		verdict = "control_missed"
		if match == 0 {
			verdict = "violation_detected"
		}
	} else if match == 1 {
		verdict = "pass"
	}
	return row{
		CaseID: spec.ID, Kind: spec.Kind, Component: spec.Component,
		AbstractRule: spec.Rule, ConcreteProbe: spec.Probe,
		Expected: expected, Observed: observed,
		RefinementMatch: match, OracleViolation: violation, Verdict: verdict,
	}
}

func cardA() model.Card {
	return model.Card{
		ID: "card-a", Node: "node-a", Form: model.FormTimeSlice,
		SliceCount: 4, MemoryMiB: 4096, DeclaredFreeMiB: 4096,
		MeasuredFreeMiB: 4096, MeasuredAtMillis: 1000,
	}
}

func placementCard() model.Card {
	return model.Card{
		ID: "card-a", Node: "node-a", Form: model.FormTimeSlice,
		SliceCount: 4, MemoryMiB: 4096, DeclaredFreeMiB: 4096,
		MeasuredFreeMiB: 4096, MeasuredAtMillis: 1000,
	}
}

func liveLeaseCount(leases []model.Lease) int {
	count := 0
	for _, l := range leases {
		if l.State == model.LeaseActive || l.State == model.LeasePending {
			count++
		}
	}
	return count
}

func recoveryCapacityObservation(strict bool) string {
	dir, err := os.MkdirTemp("", "contract-refinement-v3-recovery-*")
	if err != nil {
		return "setup_error"
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "leases.json")
	store, err := lease.OpenStore(path)
	if err != nil {
		return "store_error"
	}
	if strict {
		if err := store.SetRequireTerminalEvidence(true); err != nil {
			return "policy_error"
		}
	}
	created, err := store.Admit(
		model.Pod{ID: "pod-recovery", Slices: 1, MemoryMiB: 1024},
		model.Placement{Node: "node-a", CardID: "card-a"}, cardA(), 1000,
	)
	if err != nil {
		return "admit_error"
	}

	if !strict {
		released, err := store.Complete(created.ID, 2000)
		if err != nil || released.State != model.LeaseReleased {
			return "unexpected"
		}
		reopened, err := lease.OpenStore(path)
		if err != nil {
			return "reopen_error"
		}
		current, ok := reopened.Manager().Get(created.ID)
		_, hasEvidence := reopened.TerminalEvidenceFor(created.ID)
		if ok && current.State == model.LeaseReleased &&
			liveLeaseCount(reopened.Manager().Snapshot()) == 0 && !hasEvidence {
			return "released_without_evidence;still_terminal_after_reopen"
		}
		return "unexpected"
	}

	if _, err := store.Complete(created.ID, 2000); !errors.Is(err, lease.ErrTerminalEvidenceRequired) {
		return "unexpected"
	}
	reopened, err := lease.OpenStore(path)
	if err != nil {
		return "reopen_error"
	}
	if !reopened.RequireTerminalEvidence() {
		return "policy_lost"
	}
	current, ok := reopened.Manager().Get(created.ID)
	if !ok || current.State != model.LeaseActive || liveLeaseCount(reopened.Manager().Snapshot()) != 1 {
		return "capacity_returned_without_evidence"
	}
	released, err := reopened.CompleteWithEvidence(created.ID, 2000, lease.TerminalEvidence{
		PodGone: true, DeviceReleased: true,
		ObservedAtMillis: 1500, PodGoneAtMillis: 1400, DeviceReleasedAtMillis: 1500,
	})
	if err != nil || released.State != model.LeaseReleased {
		return "evidence_release_failed"
	}
	afterRelease, err := lease.OpenStore(path)
	if err != nil {
		return "reopen_error"
	}
	if liveLeaseCount(afterRelease.Manager().Snapshot()) != 0 {
		return "resurrected_live"
	}
	terminal, ok := afterRelease.Manager().Get(created.ID)
	if !ok || terminal.State != model.LeaseReleased || terminal.EndMillis != 2000 {
		return "unexpected"
	}
	stored, has := afterRelease.TerminalEvidenceFor(created.ID)
	if !has || !stored.Complete() || stored.ObservedAtMillis != 1500 {
		return "evidence_lost"
	}
	if _, err := afterRelease.Complete(created.ID, 3000); err == nil {
		return "double_terminal"
	}
	final, err := lease.OpenStore(path)
	if err != nil {
		return "reopen_error"
	}
	if liveLeaseCount(final.Manager().Snapshot()) != 0 {
		return "resurrected_live"
	}
	return "held_after_reopen;released_after_evidence;no_resurrect"
}

func evidenceBoundsObservation(strict bool) string {
	if !strict {
		manager := lease.New()
		active := manager.Acquire(
			model.Pod{ID: "pod-bounds-legacy", Slices: 1, MemoryMiB: 1024},
			model.Placement{Node: "node-a", CardID: "card-a"}, 1000,
		)
		if active.ID == "" {
			return "setup_error"
		}
		released, ok := manager.Release(active.ID, model.LeaseReleased, 2000)
		if ok && released.State == model.LeaseReleased {
			if _, has := manager.TerminalEvidenceFor(active.ID); !has {
				return "released_without_evidence"
			}
		}
		return "unexpected"
	}

	dir, err := os.MkdirTemp("", "contract-refinement-v3-bounds-*")
	if err != nil {
		return "setup_error"
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "leases.json")
	store, err := lease.OpenStore(path)
	if err != nil {
		return "store_error"
	}
	if err := store.SetRequireTerminalEvidence(true); err != nil {
		return "policy_error"
	}
	created, err := store.Reserve(
		model.Pod{ID: "pod-bounds", Slices: 1, MemoryMiB: 1024},
		model.Placement{Node: "node-a", CardID: "card-a"}, cardA(), 500,
	)
	if err != nil {
		return "reserve_error"
	}
	activated, err := store.Activate(created.ID, 1500)
	if err != nil || activated.State != model.LeaseActive || activated.ActivationMillis != 1500 {
		return "activate_error"
	}
	rejected := []struct {
		label          string
		observed       int64
		podGone        int64
		deviceReleased int64
		wantErr        error
	}{
		{label: "zero_rejected", observed: 0, podGone: 0, deviceReleased: 0, wantErr: lease.ErrTerminalEvidenceRequired},
		{label: "prestart_rejected", observed: 400, podGone: 400, deviceReleased: 400, wantErr: lease.ErrInvalidTerminalEvidence},
		{label: "preactivation_rejected", observed: 1400, podGone: 1400, deviceReleased: 1500, wantErr: lease.ErrInvalidTerminalEvidence},
		{label: "future_rejected", observed: 2600, podGone: 1500, deviceReleased: 2600, wantErr: lease.ErrInvalidTerminalEvidence},
	}
	labels := make([]string, 0, len(rejected)+1)
	for _, tc := range rejected {
		_, err := store.CompleteWithEvidence(created.ID, 2500, lease.TerminalEvidence{
			PodGone: true, DeviceReleased: true, ObservedAtMillis: tc.observed,
			PodGoneAtMillis: tc.podGone, DeviceReleasedAtMillis: tc.deviceReleased,
		})
		if !errors.Is(err, tc.wantErr) {
			return tc.label + "_wrong_error"
		}
		current, ok := store.Manager().Get(created.ID)
		if !ok || current.State != model.LeaseActive {
			return tc.label + "_mutated"
		}
		labels = append(labels, tc.label)
	}
	released, err := store.CompleteWithEvidence(created.ID, 2500, lease.TerminalEvidence{
		PodGone: true, DeviceReleased: true,
		ObservedAtMillis: 1500, PodGoneAtMillis: 1500, DeviceReleasedAtMillis: 1500,
	})
	if err != nil || released.State != model.LeaseReleased {
		return "valid_rejected"
	}
	reopened, err := lease.OpenStore(path)
	if err != nil {
		return "reopen_error"
	}
	stored, ok := reopened.TerminalEvidenceFor(created.ID)
	if !ok || !stored.Complete() || stored.ObservedAtMillis != 1500 {
		return "evidence_lost"
	}
	if liveLeaseCount(reopened.Manager().Snapshot()) != 0 {
		return "unexpected"
	}
	labels = append(labels, "valid_released")
	return strings.Join(labels, ";")
}

func rebuildExecutor(leases []model.Lease, card model.Card) (*execute.Executor, error) {
	dir := directory.New([]model.Card{card})
	for _, l := range leases {
		if l.State != model.LeaseActive && l.State != model.LeasePending {
			continue
		}
		pod := model.Pod{
			ID: l.PodID, Slices: l.Slices, MemoryMiB: l.MemoryMiB,
			Tenant: l.Tenant, Sensitive: l.Sensitive,
		}
		if _, ok := dir.TryBind(l.Placement.CardID, pod); !ok {
			return nil, fmt.Errorf("rebuild capacity for lease %q failed", l.ID)
		}
	}
	manager := lease.New()
	if err := manager.Restore(leases); err != nil {
		return nil, fmt.Errorf("restore leases: %w", err)
	}
	return &execute.Executor{
		Directory: dir,
		Leases:    manager,
		Recorder:  &evaluate.Recorder{},
	}, nil
}

func evictionSnapshotObservation() string {
	dir, err := os.MkdirTemp("", "contract-refinement-v3-snapshot-*")
	if err != nil {
		return "setup_error"
	}
	defer func() { _ = os.RemoveAll(dir) }()

	card := model.Card{
		ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096,
		DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096,
	}
	sourceDir := directory.New([]model.Card{card})
	exec := &execute.Executor{
		Directory: sourceDir,
		Leases:    lease.New(),
		Recorder:  &evaluate.Recorder{},
	}
	placementRef := model.Placement{Node: "node-a", CardID: "card-a"}
	v1 := exec.Bind(model.Pod{ID: "victim-1", Slices: 1, MemoryMiB: 2048}, placementRef, 10)
	v2 := exec.Bind(model.Pod{ID: "victim-2", Slices: 1, MemoryMiB: 2048}, placementRef, 20)
	if v1.ID == "" || v2.ID == "" {
		return "setup_error"
	}
	cardView, ok := sourceDir.Card("card-a")
	if !ok {
		return "setup_error"
	}
	req := preempt.Request{
		Pod:  model.Pod{ID: "incoming", Slices: 1, MemoryMiB: 4096},
		Card: cardView,
		Victims: []preempt.Victim{
			{LeaseID: v1.ID, PodID: v1.PodID, CardID: "card-a", MemoryMiB: v1.MemoryMiB, Slices: v1.Slices},
			{LeaseID: v2.ID, PodID: v2.PodID, CardID: "card-a", MemoryMiB: v2.MemoryMiB, Slices: v2.Slices},
		},
		Gate: reconcile.Gate{MarginMiB: 0},
	}
	plan := preempt.Plan(req)
	if !plan.Feasible {
		return "plan_infeasible"
	}
	hooks := preempt.TwoPhaseHooks{
		SubmitEviction: func(model.Lease, string, string, int64) error { return nil },
	}
	coordinator, err := preempt.NewTwoPhaseEviction(exec, hooks)
	if err != nil {
		return "coordinator_error"
	}
	snapshot, err := coordinator.Start(req, plan, placementRef, preempt.TwoPhaseConfig{
		AttemptID: "attempt-1", RequestPrefix: "preempt-1",
	}, 1000)
	if err != nil || snapshot.Status != preempt.TwoPhaseStatusDraining || len(snapshot.Victims) != 2 {
		return "start_failed"
	}
	snapshot, err = coordinator.ObservePodGone(v1.ID, "pod-gone-v1", 1100)
	if err != nil {
		return "observe_failed"
	}
	path := filepath.Join(dir, "attempt.json")
	if err := preempt.SaveTwoPhaseSnapshot(path, snapshot); err != nil {
		return "save_failed"
	}
	loaded, err := preempt.LoadTwoPhaseSnapshot(path)
	if err != nil {
		return "load_failed"
	}
	if loaded.AttemptID != snapshot.AttemptID || loaded.Status != snapshot.Status ||
		len(loaded.Victims) != len(snapshot.Victims) {
		return "roundtrip_mismatch"
	}

	restartedExec, err := rebuildExecutor(exec.Leases.Snapshot(), card)
	if err != nil {
		return "rebuild_failed"
	}
	restarted, err := preempt.NewTwoPhaseEviction(restartedExec, hooks)
	if err != nil {
		return "coordinator_error"
	}
	if err := restarted.Restore(loaded); err != nil {
		return "restore_failed"
	}
	cardRestored, _ := restartedExec.Directory.Card("card-a")
	if cardRestored.UsedSlices != 2 || cardRestored.DeclaredFreeMiB != 0 || cardRestored.MeasuredFreeMiB != 0 {
		return "early_capacity_return"
	}
	for _, id := range []string{v1.ID, v2.ID} {
		current, ok := restartedExec.Leases.Get(id)
		if !ok || current.State != model.LeaseActive {
			return "resurrected_or_released"
		}
	}
	replayed, err := restarted.ObservePodGone(v1.ID, "pod-gone-v1", 1200)
	if err != nil || replayed.Victims[0].Phase != preempt.TwoPhaseVictimDraining {
		return "replay_failed"
	}
	if _, err := restarted.ObserveDeviceReleased(v1.ID, "device-released-v1", 1300); err != nil {
		return "release_failed"
	}
	cardMid, _ := restartedExec.Directory.Card("card-a")
	if cardMid.UsedSlices != 1 || cardMid.DeclaredFreeMiB != 2048 || cardMid.MeasuredFreeMiB != 2048 {
		return "release_accounting_wrong"
	}
	releasedV1, ok := restartedExec.Leases.Get(v1.ID)
	if !ok || releasedV1.State != model.LeaseFailed {
		return "victim_not_terminal"
	}
	stored, ok := restartedExec.Leases.TerminalEvidenceFor(v1.ID)
	if !ok || !stored.Complete() || stored.ObservedAtMillis != 1300 {
		return "evidence_missing"
	}
	if _, err := restarted.ObserveDeviceReleased(v2.ID, "device-released-v2", 1400); err != nil {
		return "release_failed"
	}
	releasedSnapshot, err := restarted.ObservePodGone(v2.ID, "pod-gone-v2", 1500)
	if err != nil || releasedSnapshot.Status != preempt.TwoPhaseStatusReleased {
		return "release_failed"
	}
	cardFinal, _ := restartedExec.Directory.Card("card-a")
	if cardFinal.UsedSlices != 0 || cardFinal.DeclaredFreeMiB != 4096 || cardFinal.MeasuredFreeMiB != 4096 {
		return "release_accounting_wrong"
	}
	if _, err := restarted.Rebind(1600); err != nil {
		return "rebind_failed"
	}
	for _, id := range []string{v1.ID, v2.ID} {
		current, ok := restartedExec.Leases.Get(id)
		if !ok || current.State != model.LeaseFailed {
			return "victim_resurrected"
		}
	}

	if _, err := preempt.LoadTwoPhaseSnapshot(filepath.Join(dir, "missing.json")); !errors.Is(err, preempt.ErrTwoPhaseSnapshotIO) || !errors.Is(err, os.ErrNotExist) {
		return "missing_not_rejected"
	}
	corruptPath := filepath.Join(dir, "corrupt.json")
	if err := os.WriteFile(corruptPath, []byte("{not-json"), 0o600); err != nil {
		return "write_error"
	}
	if _, err := preempt.LoadTwoPhaseSnapshot(corruptPath); !errors.Is(err, preempt.ErrTwoPhaseSnapshotIO) {
		return "corrupt_not_rejected"
	}
	invalid := loaded
	invalid.Victims = append([]preempt.TwoPhaseVictimSnapshot(nil), loaded.Victims...)
	invalid.Victims[0].Phase = preempt.TwoPhaseVictimReleased
	invalid.Victims[0].CapacityReturned = true
	invalid.Victims[0].ReleasedAtMillis = 1200
	freshExec, err := rebuildExecutor(exec.Leases.Snapshot(), card)
	if err != nil {
		return "rebuild_failed"
	}
	fresh, err := preempt.NewTwoPhaseEviction(freshExec, hooks)
	if err != nil {
		return "coordinator_error"
	}
	if err := fresh.Restore(invalid); !errors.Is(err, preempt.ErrTwoPhaseRestoreRejected) {
		return "invalid_restore_accepted"
	}
	if fresh.Snapshot().AttemptID != "" {
		return "invalid_restore_installed"
	}
	return "restored_no_early_return;replay_noop;released_once;missing_rejected;corrupt_rejected;invalid_restore_rejected"
}

func placementCapacityObservation() string {
	active := model.Lease{
		ID: "lease-capacity", PodID: "pod-capacity", PodUID: "uid-capacity",
		Placement: model.Placement{Node: "node-a", CardID: "card-a"},
		State:     model.LeaseActive, StartMillis: 500, ActivationMillis: 500,
		LastActiveMillis: 1000, Slices: 4, MemoryMiB: 4096,
	}
	released := active
	released.State = model.LeaseReleased
	released.EndMillis = 1500
	req := placement.WindowRequest{
		ID: "incoming", EarliestStartMillis: 1000, DurationMillis: 500,
		Pod: model.Pod{ID: "incoming", Slices: 1, MemoryMiB: 1024, DurationMillis: 500},
	}
	options := placement.WindowOptions{
		NowMillis: 1000, HoldBeforeMillis: 1500, SearchHorizonMillis: 20000,
		Gate: reconcile.Gate{
			MarginMiB: 0, MaxAgeMillis: 10000, NowMillis: 1000,
		},
		Checker:   feasibility.Checker{},
		Inventory: []model.Card{placementCard()},
		Leases:    []model.Lease{active},
	}
	activeBookings, _ := placement.PlanWindows([]placement.WindowRequest{req}, options)
	options.Leases = []model.Lease{released}
	releasedBookings, _ := placement.PlanWindows([]placement.WindowRequest{req}, options)
	activeLabel := "active_blocked"
	if len(activeBookings) > 0 {
		activeLabel = "active_booked"
	}
	releasedLabel := "terminal_booked"
	if len(releasedBookings) == 0 {
		releasedLabel = "terminal_blocked"
	}
	return activeLabel + ";" + releasedLabel
}

func restoreConflictObservation() string {
	base := func(id, podID string) model.Lease {
		return model.Lease{
			ID: id, PodID: podID, PodUID: "uid-" + id,
			Placement: model.Placement{Node: "node-a", CardID: "card-a"},
			State:     model.LeasePending, StartMillis: 1, LastActiveMillis: 1,
			Slices: 1, MemoryMiB: 1024,
		}
	}
	cases := []struct {
		label  string
		mutate func(a, b *model.Lease)
	}{
		{
			label: "claim_rejected",
			mutate: func(a, b *model.Lease) {
				a.ClaimID, b.ClaimID = "default/claim-1", "default/claim-1"
			},
		},
		{
			label: "claimuid_rejected",
			mutate: func(a, b *model.Lease) {
				a.ClaimID, b.ClaimID = "default/claim-a", "default/claim-b"
				a.ClaimUID, b.ClaimUID = "claim-uid-1", "claim-uid-1"
			},
		},
		{
			label: "allocation_rejected",
			mutate: func(a, b *model.Lease) {
				a.AllocationID, b.AllocationID = "alloc-1", "alloc-1"
			},
		},
		{
			label: "partition_rejected",
			mutate: func(a, b *model.Lease) {
				a.DeviceID, b.DeviceID = "node-a/gpu-0", "node-a/gpu-1"
				a.PartitionID, b.PartitionID = "mig-0", "mig-0"
			},
		},
	}
	labels := make([]string, 0, len(cases)+1)
	for _, tc := range cases {
		a := base("lease-1", "pod-1")
		b := base("lease-2", "pod-2")
		tc.mutate(&a, &b)
		if err := lease.New().Restore([]model.Lease{a, b}); err == nil {
			return tc.label + "_accepted"
		}
		labels = append(labels, tc.label)
	}
	a := base("lease-1", "pod-1")
	b := base("lease-2", "pod-2")
	for _, l := range []*model.Lease{&a, &b} {
		l.State = model.LeaseReleased
		l.EndMillis = 2
		l.DeviceID = "node-a/gpu-0"
		l.AllocationID = "alloc-1"
		l.ClaimID = "default/claim-1"
		l.ClaimUID = "claim-uid-1"
	}
	if err := lease.New().Restore([]model.Lease{a, b}); err != nil {
		return "terminal_history_rejected"
	}
	labels = append(labels, "terminal_history_allowed")
	return strings.Join(labels, ";")
}

var caseSpecs = []caseSpec{
	{ID: "recovery_capacity_terminal_durable", Kind: caseKindContract, Component: "pkg/lease",
		Rule:  "capacity returns only after durable evidence-gated terminalization and survives reopen",
		Probe: "file Store Admit -> Complete without evidence -> reopen -> CompleteWithEvidence -> reopen"},
	{ID: "recovery_capacity_legacy_control", Kind: caseKindNegativeControl, Component: "pkg/lease",
		Rule:  "capacity returns only after durable evidence-gated terminalization and survives reopen",
		Probe: "file Store Admit -> Complete without strict policy -> reopen", ExpectsMismatch: true},
	{ID: "evidence_bounds_zero_or_future", Kind: caseKindContract, Component: "pkg/lease",
		Rule:  "strict terminal evidence rejects zero, pre-lifetime, and future timestamps before release",
		Probe: "Store Reserve 500 -> Activate 1500 -> CompleteWithEvidence zero/prestart/preactivation/future/valid"},
	{ID: "evidence_bounds_legacy_control", Kind: caseKindNegativeControl, Component: "pkg/lease",
		Rule:  "strict terminal evidence rejects zero, pre-lifetime, and future timestamps before release",
		Probe: "Manager.Release active lease without evidence (legacy default)", ExpectsMismatch: true},
	{ID: "eviction_snapshot_restart", Kind: caseKindContract, Component: "pkg/preempt",
		Rule:  "two-phase snapshot restore fails closed and never releases early or resurrects a terminal victim",
		Probe: "TwoPhaseEviction Start/ObservePodGone -> Save/Load snapshot -> restart Adopt -> release/rebind -> corrupt/missing/invalid reject"},
	{ID: "restore_conflict_live_identity", Kind: caseKindContract, Component: "pkg/lease",
		Rule:  "restore rejects duplicate live claim, claim UID, allocation, and partition identities",
		Probe: "Manager.Restore duplicate live claim/claimuid/allocation/partition -> duplicate terminal history allowed"},
	{ID: "placement_terminal_capacity_projection", Kind: caseKindContract, Component: "pkg/placement",
		Rule:  "terminal occupancy no longer blocks planned capacity while live occupancy still blocks",
		Probe: "PlanWindows with active lease -> same lease Released"},
}

func runCase(spec caseSpec) (row, error) {
	var expected, observed string
	switch spec.ID {
	case "recovery_capacity_terminal_durable":
		expected = "held_after_reopen;released_after_evidence;no_resurrect"
		observed = recoveryCapacityObservation(true)
	case "recovery_capacity_legacy_control":
		expected = "held_after_reopen;released_after_evidence;no_resurrect"
		observed = recoveryCapacityObservation(false)
	case "evidence_bounds_zero_or_future":
		expected = "zero_rejected;prestart_rejected;preactivation_rejected;future_rejected;valid_released"
		observed = evidenceBoundsObservation(true)
	case "evidence_bounds_legacy_control":
		expected = "zero_rejected;prestart_rejected;preactivation_rejected;future_rejected;valid_released"
		observed = evidenceBoundsObservation(false)
	case "eviction_snapshot_restart":
		expected = "restored_no_early_return;replay_noop;released_once;missing_rejected;corrupt_rejected;invalid_restore_rejected"
		observed = evictionSnapshotObservation()
	case "restore_conflict_live_identity":
		expected = "claim_rejected;claimuid_rejected;allocation_rejected;partition_rejected;terminal_history_allowed"
		observed = restoreConflictObservation()
	case "placement_terminal_capacity_projection":
		expected = "active_blocked;terminal_booked"
		observed = placementCapacityObservation()
	default:
		return row{}, fmt.Errorf("unknown case %q", spec.ID)
	}
	return makeRow(spec, expected, observed), nil
}

func runExperiment() ([]row, error) {
	rows := make([]row, 0, len(caseSpecs))
	for _, spec := range caseSpecs {
		item, err := runCase(spec)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", spec.ID, err)
		}
		rows = append(rows, item)
	}
	return rows, nil
}

func validateCriteria(rows []row) error {
	if len(rows) != len(caseSpecs) {
		return fmt.Errorf("got %d rows, want %d", len(rows), len(caseSpecs))
	}
	contracts, controls := 0, 0
	for index, item := range rows {
		spec := caseSpecs[index]
		if item.CaseID != spec.ID || item.Kind != spec.Kind {
			return fmt.Errorf("row %d identity=%s/%s, want %s/%s", index+1, item.CaseID, item.Kind, spec.ID, spec.Kind)
		}
		if spec.ExpectsMismatch {
			controls++
			if item.RefinementMatch != 0 || item.OracleViolation != 1 || item.Verdict != "violation_detected" {
				return fmt.Errorf("negative control %s was not detected: %+v", item.CaseID, item)
			}
			continue
		}
		contracts++
		if item.RefinementMatch != 1 || item.OracleViolation != 0 || item.Verdict != "pass" {
			return fmt.Errorf("contract case %s failed refinement: %+v", item.CaseID, item)
		}
	}
	if contracts == 0 || controls == 0 {
		return fmt.Errorf("matrix needs contract and negative-control rows: contracts=%d controls=%d", contracts, controls)
	}
	return nil
}

func renderCSV(rows []row) ([]byte, error) {
	var buffer bytes.Buffer
	writer := csv.NewWriter(&buffer)
	if err := writer.Write(csvHeader); err != nil {
		return nil, err
	}
	for _, item := range rows {
		record := []string{
			item.CaseID, item.Kind, item.Component, item.AbstractRule, item.ConcreteProbe,
			item.Expected, item.Observed, strconv.Itoa(item.RefinementMatch),
			strconv.Itoa(item.OracleViolation), item.Verdict,
		}
		if err := writer.Write(record); err != nil {
			return nil, err
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func main() {
	out := flag.String("out", "experiments/contract-refinement-v3/data/contract-refinement-v3.csv", "CSV output path")
	flag.Parse()
	rows, err := runExperiment()
	if err != nil {
		fmt.Fprintf(os.Stderr, "contract-refinement-v3: %v\n", err)
		os.Exit(1)
	}
	if err := validateCriteria(rows); err != nil {
		fmt.Fprintf(os.Stderr, "contract-refinement-v3: %v\n", err)
		os.Exit(1)
	}
	data, err := renderCSV(rows)
	if err != nil {
		fmt.Fprintf(os.Stderr, "contract-refinement-v3: %v\n", err)
		os.Exit(1)
	}
	if err := os.WriteFile(*out, data, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "contract-refinement-v3: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("wrote %d rows to %s\n", len(rows), *out)
}
