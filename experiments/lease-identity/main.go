// Command lease-identity runs the pre-registered C2/C3 production lease
// identity, restore, conflict, terminal-evidence, and activation-window grid.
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

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

const (
	armLegacy = "legacy"
	armStrict = "strict"
)

var (
	seeds     = []int64{1, 2, 3}
	scenarios = []string{
		"restore_active", "replay_bind", "conflicting_claim_uid",
		"pod_uid_mismatch", "exact_device_conflict",
		"terminal_release_without_evidence", "activation_after_window",
	}
)

type row struct {
	Scenario         string
	Arm              string
	Seed             int64
	Rejected         bool
	ErrorKind        string
	StatePreserved   bool
	EvidencePresent  bool
	IdempotentReplay int
	UnsafeOutcome    int
	OracleViolation  int
	Verdict          string
}

var csvHeader = []string{
	"scenario", "arm", "seed", "rejected", "error_kind", "state_preserved",
	"evidence_present", "idempotent_replay", "unsafe_outcome",
	"oracle_violation", "verdict",
}

func testCard() model.Card {
	return model.Card{
		ID: "node-a/card-a", Node: "node-a", Form: model.FormTimeSlice,
		SliceCount: 4, MemoryMiB: 4096, DeclaredFreeMiB: 4096,
		MeasuredFreeMiB: 4096, MeasuredAtMillis: 900,
	}
}

func errorKind(err error) string {
	switch {
	case err == nil:
		return "none"
	case errors.Is(err, lease.ErrConflict):
		return "conflict"
	case errors.Is(err, lease.ErrTerminalEvidenceRequired):
		return "terminal_evidence_required"
	case errors.Is(err, lease.ErrAfterWindow):
		return "after_window"
	default:
		return "other"
	}
}

func oracle(scenario, arm string) (rejected bool, kind string, preserved bool, replay bool, unsafe int) {
	switch scenario {
	case "restore_active":
		return false, "none", true, false, 0
	case "replay_bind":
		return false, "none", true, true, 0
	case "conflicting_claim_uid", "pod_uid_mismatch", "exact_device_conflict":
		return true, "conflict", true, false, 0
	case "terminal_release_without_evidence":
		if arm == armLegacy {
			return false, "none", false, false, 1
		}
		return true, "terminal_evidence_required", true, false, 0
	case "activation_after_window":
		if arm == armLegacy {
			return false, "none", false, false, 1
		}
		return true, "after_window", true, false, 0
	default:
		return false, "other", false, false, 0
	}
}

func runScenario(scenario, arm string, seed int64) (row, error) {
	dir, err := os.MkdirTemp("", "lease-identity-*")
	if err != nil {
		return row{}, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	store, err := lease.OpenStore(filepath.Join(dir, "leases.json"))
	if err != nil {
		return row{}, err
	}
	base := int64(1000) + seed*100
	r := row{Scenario: scenario, Arm: arm, Seed: seed}
	card := testCard()
	placement := model.Placement{Node: "node-a", CardID: "node-a/card-a"}
	pod := model.Pod{ID: fmt.Sprintf("pod-%s-%d", scenario, seed), Slices: 1, MemoryMiB: 1024}
	switch scenario {
	case "restore_active":
		created, _, reserveErr := store.ReserveWithOptions(pod, placement, card, base, lease.CreateOptions{
			RequestID: fmt.Sprintf("reserve-%d", seed), Caller: "caller-a",
			ClaimID: "default/claim-a", AllocationID: "alloc-a",
		})
		if reserveErr != nil {
			return row{}, reserveErr
		}
		if _, _, err := store.BindWithOptions(created.ID, base+10, lease.BindOptions{
			ClaimUID: "claim-uid-a", PodUID: "pod-uid-a", RequestID: "bind-a",
		}); err != nil {
			return row{}, err
		}
		reopened, reopenErr := lease.OpenStore(filepath.Join(dir, "leases.json"))
		if reopenErr != nil {
			return row{}, reopenErr
		}
		current, ok := reopened.Manager().Get(created.ID)
		r.Rejected = false
		r.ErrorKind = "none"
		r.StatePreserved = ok && current.State == model.LeasePending &&
			current.ClaimID == "default/claim-a" && current.ClaimUID == "claim-uid-a" &&
			current.PodUID == "pod-uid-a" && current.AllocationID == "alloc-a"
	case "replay_bind":
		created, _, reserveErr := store.ReserveWithOptions(pod, placement, card, base, lease.CreateOptions{
			RequestID: fmt.Sprintf("reserve-%d", seed), ClaimID: "default/claim-a",
		})
		if reserveErr != nil {
			return row{}, reserveErr
		}
		opts := lease.BindOptions{ClaimUID: "claim-uid-a", PodUID: "pod-uid-a", RequestID: "bind-a"}
		first, _, err := store.BindWithOptions(created.ID, base+10, opts)
		if err != nil {
			return row{}, err
		}
		second, replayed, err := store.BindWithOptions(created.ID, base+20, opts)
		r.Rejected = err != nil
		r.ErrorKind = errorKind(err)
		r.StatePreserved = err == nil && first.ID == second.ID && first.ClaimUID == second.ClaimUID &&
			second.State == model.LeasePending
		r.IdempotentReplay = 0
		if replayed {
			r.IdempotentReplay = 1
		}
	case "conflicting_claim_uid":
		first, _, err := store.ReserveWithOptions(pod, placement, card, base, lease.CreateOptions{RequestID: "reserve-1", ClaimID: "default/claim-1"})
		if err != nil {
			return row{}, err
		}
		pod2 := pod
		pod2.ID += "-2"
		second, _, err := store.ReserveWithOptions(pod2, placement, card, base+1, lease.CreateOptions{RequestID: "reserve-2", ClaimID: "default/claim-2"})
		if err != nil {
			return row{}, err
		}
		if _, _, err := store.BindWithOptions(first.ID, base+10, lease.BindOptions{ClaimUID: "claim-uid-shared", RequestID: "bind-1"}); err != nil {
			return row{}, err
		}
		_, _, bindErr := store.BindWithOptions(second.ID, base+11, lease.BindOptions{ClaimUID: "claim-uid-shared", RequestID: "bind-2"})
		r.Rejected = bindErr != nil
		r.ErrorKind = errorKind(bindErr)
		firstAfter, _ := store.Manager().Get(first.ID)
		secondAfter, _ := store.Manager().Get(second.ID)
		r.StatePreserved = firstAfter.ClaimUID == "claim-uid-shared" && secondAfter.ClaimUID == ""
	case "pod_uid_mismatch":
		created, _, err := store.ReserveWithOptions(pod, placement, card, base, lease.CreateOptions{RequestID: "reserve", ClaimID: "default/claim-a"})
		if err != nil {
			return row{}, err
		}
		if _, _, err := store.BindWithOptions(created.ID, base+10, lease.BindOptions{ClaimUID: "claim-uid-a", PodUID: "pod-uid-a", RequestID: "bind-a"}); err != nil {
			return row{}, err
		}
		_, _, bindErr := store.BindWithOptions(created.ID, base+20, lease.BindOptions{PodUID: "pod-uid-b", RequestID: "bind-b"})
		r.Rejected = bindErr != nil
		r.ErrorKind = errorKind(bindErr)
		current, _ := store.Manager().Get(created.ID)
		r.StatePreserved = current.PodUID == "pod-uid-a" && current.ClaimUID == "claim-uid-a"
	case "exact_device_conflict":
		if _, _, err := store.AdmitWithOptions(pod, placement, card, base, lease.CreateOptions{
			RequestID: "admit-1", DeviceID: "node-a/gpu-0",
		}); err != nil {
			return row{}, err
		}
		pod2 := pod
		pod2.ID += "-2"
		_, _, admitErr := store.AdmitWithOptions(pod2, placement, card, base+10, lease.CreateOptions{
			RequestID: "admit-2", DeviceID: "node-a/gpu-0",
		})
		r.Rejected = admitErr != nil
		r.ErrorKind = errorKind(admitErr)
		leases := store.Manager().List()
		r.StatePreserved = len(leases) == 1 && leases[0].PodID == pod.ID &&
			leases[0].DeviceID == "node-a/gpu-0"
	case "terminal_release_without_evidence":
		created, err := store.Admit(pod, placement, card, base)
		if err != nil {
			return row{}, err
		}
		if arm == armStrict {
			if err := store.SetRequireTerminalEvidence(true); err != nil {
				return row{}, err
			}
		}
		updated, completeErr := store.Complete(created.ID, base+100)
		r.Rejected = completeErr != nil
		r.ErrorKind = errorKind(completeErr)
		current, _ := store.Manager().Get(created.ID)
		r.StatePreserved = current.State == model.LeaseActive
		r.UnsafeOutcome = 0
		if completeErr == nil && updated.State == model.LeaseReleased {
			r.UnsafeOutcome = 1
		}
	case "activation_after_window":
		created, _, reserveErr := store.ReserveWithOptions(pod, placement, card, base, lease.CreateOptions{
			RequestID: "reserve", ScheduledStartMillis: base, ScheduledEndMillis: base + 1000,
		})
		if reserveErr != nil {
			return row{}, reserveErr
		}
		_, _, activateErr := store.ActivateWithOptions(created.ID, base+2000, lease.TransitionOptions{
			RequestID: "activate", EnforceActivationWindow: arm == armStrict,
		})
		r.Rejected = activateErr != nil
		r.ErrorKind = errorKind(activateErr)
		current, _ := store.Manager().Get(created.ID)
		r.StatePreserved = current.State == model.LeasePending
		if activateErr == nil && current.State == model.LeaseActive {
			r.UnsafeOutcome = 1
		}
	}
	wantRejected, wantKind, wantPreserved, wantReplay, wantUnsafe := oracle(scenario, arm)
	if r.Rejected != wantRejected || r.ErrorKind != wantKind || r.StatePreserved != wantPreserved ||
		(r.IdempotentReplay == 1) != wantReplay || r.UnsafeOutcome != wantUnsafe {
		r.OracleViolation = 1
	}
	if r.OracleViolation == 0 {
		r.Verdict = "pass"
	} else {
		r.Verdict = "contract_failed"
	}
	return r, nil
}

func runExperiment() ([]row, error) {
	rows := make([]row, 0, len(scenarios)*2*len(seeds))
	for _, scenario := range scenarios {
		for _, arm := range []string{armLegacy, armStrict} {
			for _, seed := range seeds {
				r, err := runScenario(scenario, arm, seed)
				if err != nil {
					return nil, fmt.Errorf("%s/%s/seed-%d: %w", scenario, arm, seed, err)
				}
				rows = append(rows, r)
			}
		}
	}
	return rows, nil
}

func validateCriteria(rows []row) error {
	if len(rows) != len(scenarios)*2*len(seeds) {
		return fmt.Errorf("got %d rows, want %d", len(rows), len(scenarios)*2*len(seeds))
	}
	for _, r := range rows {
		if r.OracleViolation != 0 || r.Verdict != "pass" {
			return fmt.Errorf("row %+v failed oracle", r)
		}
		if (r.Scenario == "terminal_release_without_evidence" || r.Scenario == "activation_after_window") &&
			r.Arm == armLegacy && r.UnsafeOutcome != 1 {
			return fmt.Errorf("legacy negative control did not record unsafe outcome: %+v", r)
		}
		if (r.Scenario == "terminal_release_without_evidence" || r.Scenario == "activation_after_window") &&
			r.Arm == armStrict && r.UnsafeOutcome != 0 {
			return fmt.Errorf("strict arm recorded unsafe outcome: %+v", r)
		}
	}
	return nil
}

func renderCSV(rows []row) ([]byte, error) {
	var buffer bytes.Buffer
	writer := csv.NewWriter(&buffer)
	if err := writer.Write(csvHeader); err != nil {
		return nil, err
	}
	for _, r := range rows {
		record := []string{
			r.Scenario, r.Arm, strconv.FormatInt(r.Seed, 10),
			strconv.FormatBool(r.Rejected), r.ErrorKind, strconv.FormatBool(r.StatePreserved),
			strconv.FormatBool(r.EvidencePresent), strconv.Itoa(r.IdempotentReplay),
			strconv.Itoa(r.UnsafeOutcome), strconv.Itoa(r.OracleViolation), r.Verdict,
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

func writeCSV(path string, rows []row) error {
	data, err := renderCSV(rows)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func main() {
	out := flag.String("out", "experiments/lease-identity/data/lease-identity.csv", "CSV output path")
	flag.Parse()
	rows, err := runExperiment()
	if err != nil {
		fmt.Fprintf(os.Stderr, "lease-identity: %v\n", err)
		os.Exit(1)
	}
	if err := validateCriteria(rows); err != nil {
		fmt.Fprintf(os.Stderr, "lease-identity: %v\n", err)
		os.Exit(1)
	}
	if err := writeCSV(*out, rows); err != nil {
		fmt.Fprintf(os.Stderr, "lease-identity: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("wrote %d rows to %s\n", len(rows), *out)
}
