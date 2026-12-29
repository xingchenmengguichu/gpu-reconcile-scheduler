// Command contract-refinement-v2 runs concrete-to-abstract refinement checks
// for obligations added after ADR 0023, including deliberately unsafe negative
// controls. It is a deterministic local matrix, not a machine-checked proof.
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

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/dra"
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

func planCard() model.Card {
	return model.Card{
		ID: "card-a", Node: "node-a", Form: model.FormTimeSlice,
		SliceCount: 4, MemoryMiB: 4096, DeclaredFreeMiB: 4096,
		MeasuredFreeMiB: 4096, MeasuredAtMillis: 1000,
	}
}

func windowOptions(now int64, leases []model.Lease, commitments []placement.WindowCommitment, strictHardEnd, holdSafe bool) placement.WindowOptions {
	return placement.WindowOptions{
		NowMillis: now, HoldBeforeMillis: 1500, SearchHorizonMillis: 20000,
		Gate: reconcile.Gate{
			MarginMiB: 0, MaxAgeMillis: 10000, NowMillis: now,
		},
		Checker:              feasibility.Checker{},
		Inventory:            []model.Card{planCard()},
		Leases:               leases,
		Commitments:          commitments,
		StrictHardEnd:        strictHardEnd,
		RespectHoldIntervals: holdSafe,
	}
}

func strictHardEndObservation(strict bool) string {
	active := model.Lease{
		ID: "lease-hard", PodID: "old-pod", PodUID: "old-uid",
		Placement: model.Placement{Node: "node-a", CardID: "card-a"},
		State:     model.LeaseActive, StartMillis: 500, ActivationMillis: 500,
		LastActiveMillis: 1000, HardEndMillis: 2000,
		Slices: 4, MemoryMiB: 4096,
	}
	req := placement.WindowRequest{
		ID: "incoming", EarliestStartMillis: 1000, DurationMillis: 500,
		Pod: model.Pod{ID: "incoming", Slices: 1, MemoryMiB: 1024, DurationMillis: 500},
	}
	bookings, _ := placement.PlanWindows([]placement.WindowRequest{req},
		windowOptions(1000, []model.Lease{active}, nil, strict, false))
	if len(bookings) == 0 {
		return "no_booking"
	}
	return "booked"
}

func holdIntervalObservation(holdSafe bool) string {
	commitment := placement.WindowCommitment{
		ID: "existing", CardID: "card-a", StartMillis: 2000, EndMillis: 3000,
		Slices: 4, MemoryMiB: 4096,
	}
	req := placement.WindowRequest{
		ID: "incoming", EarliestStartMillis: 3000, DurationMillis: 1000,
		Pod: model.Pod{ID: "incoming", Slices: 1, MemoryMiB: 1024, DurationMillis: 1000},
	}
	bookings, errs := placement.PlanWindows([]placement.WindowRequest{req},
		windowOptions(1000, nil, []placement.WindowCommitment{commitment}, false, holdSafe))
	if len(bookings) == 0 {
		if len(errs) > 0 {
			return "no_booking"
		}
		return "no_booking"
	}
	if bookings[0].StartMillis < 4500 {
		return "hold_overlap"
	}
	return "hold_disjoint"
}

func evictionEvidenceObservation() string {
	lifecycle, err := preempt.NewEvictionLifecycle(preempt.EvictionLifecycleConfig{
		LeaseID: "lease-1", PodID: "pod-1", RequestID: "evict-1", AttemptID: "attempt-1", NowMillis: 1000,
	})
	if err != nil {
		return "error:" + err.Error()
	}
	observe := func(kind preempt.EvictionObservationKind, requestID string, now int64) error {
		next, _, observeErr := lifecycle.Observe(preempt.EvictionObservation{
			Kind: kind, RequestID: requestID, AttemptID: "attempt-1", NowMillis: now,
		})
		if observeErr == nil {
			lifecycle = next
		}
		return observeErr
	}
	if err := observe(preempt.EvictionObservationSubmissionAccepted, "submit", 1100); err != nil {
		return "submit_error"
	}
	if err := observe(preempt.EvictionObservationPodGone, "pod-gone", 1200); err != nil {
		return "pod_gone_error"
	}
	podGoneAllowed := lifecycle.RebindAllowed()
	if err := observe(preempt.EvictionObservationDeviceReleased, "device-released", 1300); err != nil {
		return "device_released_error"
	}
	if podGoneAllowed {
		return "podgone_allowed"
	}
	if !lifecycle.RebindAllowed() {
		return "released_blocked"
	}
	return "podgone_blocked;released_allowed"
}

func draStaleReleaseObservation() string {
	card := model.Card{
		ID: "card-a", Node: "node-a", Form: model.FormWhole, SliceCount: 1,
		MemoryMiB: 1024, DeclaredFreeMiB: 1024, MeasuredFreeMiB: 1024,
	}
	allocator, err := dra.New([]dra.Pool{{
		ID: "pool-a", Node: "node-a", Generation: 1,
		Devices: []dra.Device{{ID: "device-a", Healthy: true, Card: card}},
	}}, nil)
	if err != nil {
		return "setup_error"
	}
	if _, err := allocator.Allocate(dra.Claim{UID: "claim-1", Node: "node-a", Slices: 1, MemoryMiB: 1024}, 1000); err != nil {
		return "first_allocate_error"
	}
	if _, err := allocator.ReplacePool("pool-a", dra.Pool{
		ID: "pool-a", Node: "node-a", Generation: 2,
		Devices: []dra.Device{{ID: "device-a", Healthy: true, Card: card}},
	}); err != nil {
		return "replace_error"
	}
	claim2 := dra.Claim{UID: "claim-2", Node: "node-a", Slices: 1, MemoryMiB: 1024}
	if _, err := allocator.Allocate(claim2, 1000); err == nil {
		return "stale_not_blocked"
	}
	if _, released := allocator.Release("claim-1"); !released {
		return "release_failed"
	}
	if _, err := allocator.Allocate(claim2, 1000); err != nil {
		return "not_allocated_after_release"
	}
	return "blocked_then_allocated"
}

func sliceAccountingObservation(strict bool) string {
	gate := reconcile.Gate{
		MarginMiB: 0, MaxAgeMillis: 10000, NowMillis: 2000,
		RequireSliceAccounting: strict,
	}
	pod := model.Pod{ID: "pod-slice", Slices: 1, MemoryMiB: 1024}
	unknown := planCard()
	unknown.MeasuredSliceKnown = false
	first := gate.Check(pod, unknown)
	valid := planCard()
	valid.MeasuredSliceKnown = true
	valid.MeasuredUsedSlices = 1
	second := gate.Check(pod, valid)
	firstLabel := "unknown_admitted"
	if !first.Admit {
		firstLabel = "unknown_rejected"
	}
	secondLabel := "valid_admitted"
	if !second.Admit {
		secondLabel = "valid_rejected"
	}
	return firstLabel + ";" + secondLabel
}

func strictEvidenceObservation(strict bool) string {
	dir, err := os.MkdirTemp("", "contract-refinement-v2-evidence-*")
	if err != nil {
		return "setup_error"
	}
	defer func() { _ = os.RemoveAll(dir) }()
	store, err := lease.OpenStore(filepath.Join(dir, "leases.json"))
	if err != nil {
		return "store_error"
	}
	created, err := store.Admit(
		model.Pod{ID: "pod-evidence", Slices: 1, MemoryMiB: 1024},
		model.Placement{Node: "node-a", CardID: "card-a"}, planCard(), 1000,
	)
	if err != nil {
		return "admit_error"
	}
	if strict {
		if err := store.SetRequireTerminalEvidence(true); err != nil {
			return "policy_error"
		}
		_, noEvidenceErr := store.Complete(created.ID, 2000)
		released, withEvidenceErr := store.CompleteWithEvidence(created.ID, 2000, lease.TerminalEvidence{
			PodGone: true, DeviceReleased: true,
			ObservedAtMillis: 1500, PodGoneAtMillis: 1400, DeviceReleasedAtMillis: 1500,
		})
		if errors.Is(noEvidenceErr, lease.ErrTerminalEvidenceRequired) && withEvidenceErr == nil && released.State == model.LeaseReleased {
			return "rejected_then_released"
		}
		return "unexpected"
	}
	released, err := store.Complete(created.ID, 2000)
	if err == nil && released.State == model.LeaseReleased {
		return "released_without_evidence"
	}
	return "unexpected"
}

var caseSpecs = []caseSpec{
	{ID: "strict_hard_end_projection", Kind: caseKindContract, Component: "pkg/placement",
		Rule: "strict hard end keeps active occupancy blocking", Probe: "PlanWindows(StrictHardEnd=true) after hard end"},
	{ID: "strict_hard_end_legacy_control", Kind: caseKindNegativeControl, Component: "pkg/placement",
		Rule: "strict hard end keeps active occupancy blocking", Probe: "PlanWindows(StrictHardEnd=false) after hard end", ExpectsMismatch: true},
	{ID: "hold_interval_planning", Kind: caseKindContract, Component: "pkg/placement",
		Rule: "hold-safe planning validates pre-start hold interval", Probe: "PlanWindows(RespectHoldIntervals=true) with overlapping hold"},
	{ID: "hold_interval_legacy_control", Kind: caseKindNegativeControl, Component: "pkg/placement",
		Rule: "hold-safe planning validates pre-start hold interval", Probe: "PlanWindows(RespectHoldIntervals=false) with overlapping hold", ExpectsMismatch: true},
	{ID: "eviction_evidence_order", Kind: caseKindContract, Component: "pkg/preempt",
		Rule: "two-phase eviction requires PodGone and DeviceReleased before rebind", Probe: "EvictionLifecycle.Observe submission -> PodGone -> DeviceReleased"},
	{ID: "dra_stale_release_reuse", Kind: caseKindContract, Component: "pkg/dra",
		Rule: "stale generation claim blocks device until explicit release", Probe: "Allocate -> ReplacePool -> Allocate -> Release -> Allocate"},
	{ID: "slice_accounting_fail_closed", Kind: caseKindContract, Component: "pkg/reconcile",
		Rule: "strict slice accounting fails closed on unknown measured slices", Probe: "Gate.Check(RequireSliceAccounting=true)"},
	{ID: "slice_accounting_legacy_control", Kind: caseKindNegativeControl, Component: "pkg/reconcile",
		Rule: "strict slice accounting fails closed on unknown measured slices", Probe: "Gate.Check(RequireSliceAccounting=false)", ExpectsMismatch: true},
	{ID: "strict_evidence_completion", Kind: caseKindContract, Component: "pkg/lease",
		Rule: "strict terminal evidence is required before active lease release", Probe: "Store.Complete without evidence -> CompleteWithEvidence"},
	{ID: "strict_evidence_legacy_control", Kind: caseKindNegativeControl, Component: "pkg/lease",
		Rule: "strict terminal evidence is required before active lease release", Probe: "Store.Complete without strict policy", ExpectsMismatch: true},
}

func runCase(spec caseSpec) (row, error) {
	var expected, observed string
	switch spec.ID {
	case "strict_hard_end_projection":
		expected = "no_booking"
		observed = strictHardEndObservation(true)
	case "strict_hard_end_legacy_control":
		expected = "no_booking"
		observed = strictHardEndObservation(false)
	case "hold_interval_planning":
		expected = "hold_disjoint"
		observed = holdIntervalObservation(true)
	case "hold_interval_legacy_control":
		expected = "hold_disjoint"
		observed = holdIntervalObservation(false)
	case "eviction_evidence_order":
		expected = "podgone_blocked;released_allowed"
		observed = evictionEvidenceObservation()
	case "dra_stale_release_reuse":
		expected = "blocked_then_allocated"
		observed = draStaleReleaseObservation()
	case "slice_accounting_fail_closed":
		expected = "unknown_rejected;valid_admitted"
		observed = sliceAccountingObservation(true)
	case "slice_accounting_legacy_control":
		expected = "unknown_rejected;valid_admitted"
		observed = sliceAccountingObservation(false)
	case "strict_evidence_completion":
		expected = "rejected_then_released"
		observed = strictEvidenceObservation(true)
	case "strict_evidence_legacy_control":
		expected = "rejected_then_released"
		observed = strictEvidenceObservation(false)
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
	out := flag.String("out", "experiments/contract-refinement-v2/data/contract-refinement-v2.csv", "CSV output path")
	flag.Parse()
	rows, err := runExperiment()
	if err != nil {
		fmt.Fprintf(os.Stderr, "contract-refinement-v2: %v\n", err)
		os.Exit(1)
	}
	if err := validateCriteria(rows); err != nil {
		fmt.Fprintf(os.Stderr, "contract-refinement-v2: %v\n", err)
		os.Exit(1)
	}
	data, err := renderCSV(rows)
	if err != nil {
		fmt.Fprintf(os.Stderr, "contract-refinement-v2: %v\n", err)
		os.Exit(1)
	}
	if err := os.WriteFile(*out, data, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "contract-refinement-v2: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("wrote %d rows to %s\n", len(rows), *out)
}
