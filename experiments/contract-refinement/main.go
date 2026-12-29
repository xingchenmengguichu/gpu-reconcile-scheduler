// Command contract-refinement runs concrete-to-abstract refinement checks
// against the exported packages for the contract holes fixed in ADR 0023.
// It is a deterministic local matrix, not a machine-checked proof.
package main

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/dra"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

type row struct {
	CaseID          string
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
	"case_id", "component", "abstract_rule", "concrete_probe",
	"expected", "observed", "refinement_match", "oracle_violation", "verdict",
}

type cardSource []model.Card

func (s cardSource) Cards(int64) ([]model.Card, error) {
	return append([]model.Card(nil), s...), nil
}

type mutableDeviceSource struct {
	mu       sync.Mutex
	bindings []admission.DeviceBinding
}

func (s *mutableDeviceSource) Devices(int64) ([]admission.DeviceBinding, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]admission.DeviceBinding(nil), s.bindings...), nil
}

func (s *mutableDeviceSource) set(bindings ...admission.DeviceBinding) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bindings = append([]admission.DeviceBinding(nil), bindings...)
}

func testCard() model.Card {
	return model.Card{
		ID: "card-a", Node: "node-a", Form: model.FormTimeSlice, SliceCount: 4,
		MemoryMiB: 4096, DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096,
		MeasuredAtMillis: 1000,
	}
}

func makeRow(caseID, component, rule, probe, expected, observed string) row {
	match := 0
	violation := 1
	if observed == expected {
		match = 1
		violation = 0
	}
	verdict := "contract_failed"
	if match == 1 {
		verdict = "pass"
	}
	return row{
		CaseID: caseID, Component: component, AbstractRule: rule, ConcreteProbe: probe,
		Expected: expected, Observed: observed, RefinementMatch: match,
		OracleViolation: violation, Verdict: verdict,
	}
}

func postJSON(url string, body any, out any) (int, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return 0, err
	}
	response, err := http.Post(url, "application/json", bytes.NewReader(data))
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	if out != nil && response.StatusCode == http.StatusOK {
		if err := json.NewDecoder(response.Body).Decode(out); err != nil {
			return response.StatusCode, err
		}
	}
	return response.StatusCode, nil
}

func runCase(dir, caseID string) (row, error) {
	switch caseID {
	case "dual_channel_declared_older":
		card := model.Card{
			ID: "card-a", Node: "node-a", SliceCount: 4, UsedSlices: 2,
			MeasuredSliceKnown: true, MeasuredUsedSlices: 2, MemoryMiB: 4096,
			DeclaredFreeMiB: 2048, DeclaredSampledAtMillis: 1000,
			MeasuredFreeMiB: 2048, MeasuredUsedMiB: 2048, MeasuredAtMillis: 2000,
		}
		active := model.Lease{
			ID: "lease-1", Placement: model.Placement{Node: "node-a", CardID: "card-a"},
			State: model.LeaseActive, StartMillis: 1000, ActivationMillis: 1500,
			Slices: 1, MemoryMiB: 1024,
		}
		effective := lease.EffectiveCard(card, []model.Lease{active})
		observed := fmt.Sprintf("declared=%d/%d;measured=%d/%d",
			effective.UsedSlices, effective.DeclaredFreeMiB,
			effective.MeasuredUsedSlices, effective.MeasuredFreeMiB)
		return makeRow(caseID, "pkg/lease", "declared and measured overlays use separate sample clocks",
			"lease.EffectiveCard", "declared=3/1024;measured=2/2048", observed), nil

	case "restore_duplicate_live_device":
		first := model.Lease{
			ID: "lease-1", PodID: "pod-1", PodUID: "uid-1",
			Placement: model.Placement{Node: "node-a", CardID: "card-a"},
			State:     model.LeasePending, StartMillis: 1, LastActiveMillis: 1,
			DeviceID: "node-a/gpu-0", Slices: 1, MemoryMiB: 1024,
		}
		second := first
		second.ID, second.PodID, second.PodUID = "lease-2", "pod-2", "uid-2"
		observed := "accepted"
		if err := lease.New().Restore([]model.Lease{first, second}); err != nil {
			observed = "reject"
		}
		return makeRow(caseID, "pkg/lease", "restore rejects duplicate live device occupancy",
			"Manager.Restore", "reject", observed), nil

	case "strict_policy_reopen_without_mutation":
		path := filepath.Join(dir, "policy.json")
		store, err := lease.OpenStore(path)
		if err != nil {
			return row{}, err
		}
		if err := store.SetRequireTerminalEvidence(true); err != nil {
			return row{}, err
		}
		reopened, err := lease.OpenStore(path)
		if err != nil {
			return row{}, err
		}
		observed := "strict=" + strconv.FormatBool(reopened.RequireTerminalEvidence())
		return makeRow(caseID, "pkg/lease", "durable strict policy is written before reopen",
			"OpenStore -> SetRequireTerminalEvidence(true) -> OpenStore", "strict=true", observed), nil

	case "replay_evidence_mismatch":
		path := filepath.Join(dir, "replay.json")
		store, err := lease.OpenStore(path)
		if err != nil {
			return row{}, err
		}
		created, err := store.Admit(
			model.Pod{ID: "pod-replay", Slices: 1, MemoryMiB: 1024},
			model.Placement{Node: "node-a", CardID: "card-a"}, testCard(), 1000,
		)
		if err != nil {
			return row{}, err
		}
		evidence := lease.TerminalEvidence{
			PodGone: true, DeviceReleased: true,
			ObservedAtMillis: 1500, PodGoneAtMillis: 1400, DeviceReleasedAtMillis: 1500,
		}
		opts := lease.TransitionOptions{RequestID: "complete-1", RequireEvidence: true, Evidence: &evidence}
		if _, _, err := store.CompleteWithOptions(created.ID, 2000, opts); err != nil {
			return row{}, err
		}
		altered := evidence
		altered.ObservedAtMillis = 1600
		altered.DeviceReleasedAtMillis = 1600
		badOpts := opts
		badOpts.Evidence = &altered
		_, _, replayErr := store.CompleteWithOptions(created.ID, 2001, badOpts)
		stored, ok := store.TerminalEvidenceFor(created.ID)
		observed := "accepted"
		if errors.Is(replayErr, lease.ErrInvalidTerminalEvidence) && ok && stored == evidence {
			observed = "reject;persisted"
		}
		return makeRow(caseID, "pkg/lease", "replay evidence must match persisted terminal evidence",
			"CompleteWithOptions replay with altered evidence", "reject;persisted", observed), nil

	case "pending_exact_device_reclaim":
		path := filepath.Join(dir, "reclaim.json")
		store, err := lease.OpenStore(path)
		if err != nil {
			return row{}, err
		}
		_, _, err = store.ReserveWithOptions(
			model.Pod{ID: "pod-exact", Slices: 1, MemoryMiB: 1024},
			model.Placement{Node: "node-a", CardID: "card-a"}, testCard(), 1000,
			lease.CreateOptions{RequestID: "reserve-exact", DeviceID: "node-a/gpu-0", AllocationID: "alloc-1"},
		)
		if err != nil {
			return row{}, err
		}
		reclaimed, err := store.Reclaim(100000, 1000)
		if err != nil {
			return row{}, err
		}
		observed := "reclaimed"
		if len(reclaimed) == 0 {
			observed = "preserved"
		}
		return makeRow(caseID, "pkg/lease", "pending exact-device leases are protected structurally",
			"Reserve exact device with empty Source -> Reclaim", "preserved", observed), nil

	case "dra_replacepool_stale_block":
		card := model.Card{
			ID: "card-a", Node: "node-a", Form: model.FormWhole, SliceCount: 1,
			MemoryMiB: 1024, DeclaredFreeMiB: 1024, MeasuredFreeMiB: 1024,
		}
		allocator, err := dra.New([]dra.Pool{{
			ID: "pool-a", Node: "node-a", Generation: 1,
			Devices: []dra.Device{{ID: "device-a", Healthy: true, Card: card}},
		}}, nil)
		if err != nil {
			return row{}, err
		}
		claim1 := dra.Claim{UID: "claim-1", Node: "node-a", Slices: 1, MemoryMiB: 1024}
		if _, err := allocator.Allocate(claim1, 1000); err != nil {
			return row{}, err
		}
		if _, err := allocator.ReplacePool("pool-a", dra.Pool{
			ID: "pool-a", Node: "node-a", Generation: 2,
			Devices: []dra.Device{{ID: "device-a", Healthy: true, Card: card}},
		}); err != nil {
			return row{}, err
		}
		claim2 := dra.Claim{UID: "claim-2", Node: "node-a", Slices: 1, MemoryMiB: 1024}
		_, blockedErr := allocator.Allocate(claim2, 1000)
		_, released := allocator.Release("claim-1")
		_, afterReleaseErr := allocator.Allocate(claim2, 1000)
		observed := "unexpected"
		if blockedErr != nil && released && afterReleaseErr == nil {
			observed = "blocked_then_released"
		}
		return makeRow(caseID, "pkg/dra", "stale generation claim blocks device until release",
			"Allocate -> ReplacePool -> Allocate -> Release -> Allocate", "blocked_then_released", observed), nil

	case "strict_activation_device_revalidation":
		path := filepath.Join(dir, "activation.json")
		store, err := lease.OpenStore(path)
		if err != nil {
			return row{}, err
		}
		devices := &mutableDeviceSource{bindings: []admission.DeviceBinding{{
			PoolID: "node-a", DeviceID: "gpu-0", CardID: "card-a",
		}}}
		var now int64 = 1500
		handler, err := admission.NewHandler(admission.Config{
			Store: store, Gate: reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
			Checker: feasibility.Checker{}, Cards: cardSource{testCard()}, Devices: devices,
			RequireFreshActivation: true, Now: func() int64 { return now },
		})
		if err != nil {
			return row{}, err
		}
		server := httptest.NewServer(handler.Mux())
		defer server.Close()
		var reserved admission.LeaseResponse
		status, err := postJSON(server.URL+"/reserve", admission.AdmitRequest{
			Pod:    protocol.Pod{ID: "pod-device", Slices: 1, MemoryMiB: 1024},
			CardID: "card-a", Node: "node-a", DeviceID: "node-a/gpu-0",
			RequestID: "reserve-device",
		}, &reserved)
		if err != nil || status != http.StatusOK {
			return row{}, fmt.Errorf("reserve status=%d err=%v", status, err)
		}
		devices.set()
		status, err = postJSON(server.URL+"/activate", admission.LeaseIDRequest{
			LeaseID: reserved.Lease.ID, RequestID: "activate-device",
		}, nil)
		if err != nil {
			return row{}, err
		}
		observed := "accepted"
		if status == http.StatusConflict {
			observed = "activation_rejected"
		}
		return makeRow(caseID, "pkg/admission", "activation revalidates device binding under the store lock",
			"HTTP reserve -> remove device inventory -> HTTP activate", "activation_rejected", observed), nil

	case "gate_disabled_with_strict_config":
		path := filepath.Join(dir, "disabled.json")
		store, err := lease.OpenStore(path)
		if err != nil {
			return row{}, err
		}
		_, err = admission.NewHandler(admission.Config{
			Store: store, Gate: reconcile.Gate{Disabled: true, MaxAgeMillis: 1000},
			Checker: feasibility.Checker{}, Cards: cardSource{testCard()},
			RequireFreshActivation: true,
		})
		observed := "accepted"
		if err != nil {
			observed = "config_rejected"
		}
		return makeRow(caseID, "pkg/admission", "Gate.Disabled cannot combine with strict checks",
			"NewHandler(Disabled + RequireFreshActivation)", "config_rejected", observed), nil

	case "strict_evidence_completion":
		path := filepath.Join(dir, "evidence.json")
		store, err := lease.OpenStore(path)
		if err != nil {
			return row{}, err
		}
		if err := store.SetRequireTerminalEvidence(true); err != nil {
			return row{}, err
		}
		created, err := store.Admit(
			model.Pod{ID: "pod-evidence", Slices: 1, MemoryMiB: 1024},
			model.Placement{Node: "node-a", CardID: "card-a"}, testCard(), 1000,
		)
		if err != nil {
			return row{}, err
		}
		_, noEvidenceErr := store.Complete(created.ID, 2000)
		released, withEvidenceErr := store.CompleteWithEvidence(created.ID, 2000, lease.TerminalEvidence{
			PodGone: true, DeviceReleased: true,
			ObservedAtMillis: 1500, PodGoneAtMillis: 1400, DeviceReleasedAtMillis: 1500,
		})
		observed := "unexpected"
		if errors.Is(noEvidenceErr, lease.ErrTerminalEvidenceRequired) && withEvidenceErr == nil && released.State == model.LeaseReleased {
			observed = "required_then_released"
		}
		return makeRow(caseID, "pkg/lease", "active terminalization requires evidence when strict",
			"Complete without evidence -> CompleteWithEvidence", "required_then_released", observed), nil

	case "activation_window_bounds":
		path := filepath.Join(dir, "window.json")
		store, err := lease.OpenStore(path)
		if err != nil {
			return row{}, err
		}
		created, _, err := store.ReserveWithOptions(
			model.Pod{ID: "pod-window", Slices: 1, MemoryMiB: 1024},
			model.Placement{Node: "node-a", CardID: "card-a"}, testCard(), 1000,
			lease.CreateOptions{RequestID: "reserve-window", ScheduledStartMillis: 2000, ScheduledEndMillis: 3000},
		)
		if err != nil {
			return row{}, err
		}
		_, _, earlyErr := store.ActivateWithOptions(created.ID, 1500, lease.TransitionOptions{
			RequestID: "early", EnforceActivationWindow: true,
		})
		_, _, lateErr := store.ActivateWithOptions(created.ID, 3000, lease.TransitionOptions{
			RequestID: "late", EnforceActivationWindow: true,
		})
		observed := "unexpected"
		if errors.Is(earlyErr, lease.ErrBeforeWindow) && errors.Is(lateErr, lease.ErrAfterWindow) {
			observed = "early=before;late=after"
		}
		return makeRow(caseID, "pkg/lease", "activation window enforces lower and upper bounds",
			"Reserve [2000,3000] -> activate 1500 -> activate 3000", "early=before;late=after", observed), nil
	}
	return row{}, fmt.Errorf("unknown case %q", caseID)
}

func runExperiment() ([]row, error) {
	dir, err := os.MkdirTemp("", "contract-refinement-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	cases := []string{
		"dual_channel_declared_older",
		"restore_duplicate_live_device",
		"strict_policy_reopen_without_mutation",
		"replay_evidence_mismatch",
		"pending_exact_device_reclaim",
		"dra_replacepool_stale_block",
		"strict_activation_device_revalidation",
		"gate_disabled_with_strict_config",
		"strict_evidence_completion",
		"activation_window_bounds",
	}
	rows := make([]row, 0, len(cases))
	for _, caseID := range cases {
		item, err := runCase(dir, caseID)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", caseID, err)
		}
		rows = append(rows, item)
	}
	return rows, nil
}

func validateCriteria(rows []row) error {
	if len(rows) != 10 {
		return fmt.Errorf("got %d rows, want 10", len(rows))
	}
	for _, item := range rows {
		if item.RefinementMatch != 1 || item.OracleViolation != 0 || item.Verdict != "pass" {
			return fmt.Errorf("case %s failed refinement: %+v", item.CaseID, item)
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
	for _, item := range rows {
		if err := writer.Write([]string{
			item.CaseID, item.Component, item.AbstractRule, item.ConcreteProbe,
			item.Expected, item.Observed, strconv.Itoa(item.RefinementMatch),
			strconv.Itoa(item.OracleViolation), item.Verdict,
		}); err != nil {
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
	out := flag.String("out", "experiments/contract-refinement/data/contract-refinement.csv", "CSV output path")
	flag.Parse()
	rows, err := runExperiment()
	if err != nil {
		fmt.Fprintf(os.Stderr, "contract-refinement: %v\n", err)
		os.Exit(1)
	}
	if err := validateCriteria(rows); err != nil {
		fmt.Fprintf(os.Stderr, "contract-refinement: %v\n", err)
		os.Exit(1)
	}
	data, err := renderCSV(rows)
	if err != nil {
		fmt.Fprintf(os.Stderr, "contract-refinement: %v\n", err)
		os.Exit(1)
	}
	if err := os.WriteFile(*out, data, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "contract-refinement: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("wrote %d rows to %s\n", len(rows), *out)
}
