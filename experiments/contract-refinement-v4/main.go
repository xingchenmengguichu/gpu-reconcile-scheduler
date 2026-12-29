// Command contract-refinement-v4 runs concrete-to-abstract refinement checks
// for commit-time activation freshness/window, strict measured-slice
// accounting, and activation replay idempotency, including deliberately unsafe
// legacy/entry-clock negative controls. It is a deterministic local matrix over
// exported Go APIs, not a machine-checked proof.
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
	"strings"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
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

func refinementCard(sampleAt int64) model.Card {
	return model.Card{
		ID: "card-a", Node: "node-a", Form: model.FormTimeSlice,
		SliceCount: 4, MemoryMiB: 4096, DeclaredFreeMiB: 4096,
		MeasuredFreeMiB: 4096, MeasuredAtMillis: sampleAt,
	}
}

func newRefinementStore(prefix string) (*lease.Store, string, string, error) {
	dir, err := os.MkdirTemp("", prefix)
	if err != nil {
		return nil, "", "", err
	}
	path := filepath.Join(dir, "leases.json")
	store, err := lease.OpenStore(path)
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, "", "", err
	}
	return store, path, dir, nil
}

type refinementCardSource struct {
	cards []model.Card
	nows  []int64
}

func (s *refinementCardSource) Cards(now int64) ([]model.Card, error) {
	s.nows = append(s.nows, now)
	return append([]model.Card(nil), s.cards...), nil
}

type sequenceClock struct {
	values []int64
	index  int
}

func (c *sequenceClock) now() int64 {
	if len(c.values) == 0 {
		return 0
	}
	if c.index >= len(c.values) {
		return c.values[len(c.values)-1]
	}
	value := c.values[c.index]
	c.index++
	return value
}

func postActivate(handler *admission.Handler, leaseID, requestID string) (int, string, string, admission.LeaseView, error) {
	body, err := json.Marshal(admission.LeaseIDRequest{LeaseID: leaseID, RequestID: requestID})
	if err != nil {
		return 0, "", "", admission.LeaseView{}, err
	}
	req := httptest.NewRequest(http.MethodPost, "/activate", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	handler.Mux().ServeHTTP(rec, req)
	if rec.Code == http.StatusOK {
		var response admission.LeaseResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
			return 0, "", "", admission.LeaseView{}, err
		}
		return rec.Code, "", "", response.Lease, nil
	}
	var response admission.ErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		return 0, "", "", admission.LeaseView{}, err
	}
	return rec.Code, response.Error, response.Code, admission.LeaseView{}, nil
}

func commitFreshnessObservation(strict bool) string {
	store, _, dir, err := newRefinementStore("contract-refinement-v4-fresh-*")
	if err != nil {
		return "setup_error"
	}
	defer func() { _ = os.RemoveAll(dir) }()
	card := refinementCard(1000)
	created, err := store.Reserve(
		model.Pod{ID: "pod-commit-fresh", Slices: 1, MemoryMiB: 1024},
		model.Placement{Node: "node-a", CardID: "card-a"}, card, 1500,
	)
	if err != nil {
		return "reserve_error"
	}
	source := &refinementCardSource{cards: []model.Card{card}}
	clock := &sequenceClock{values: []int64{1500, 3000}}
	handler, err := admission.NewHandler(admission.Config{
		Store:                  store,
		Gate:                   reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		Cards:                  source,
		RequireFreshActivation: strict,
		Now:                    clock.now,
	})
	if err != nil {
		return "handler_error"
	}
	revision := store.Revision()
	status, errorText, code, view, err := postActivate(handler, created.ID, "activate-commit-fresh")
	if err != nil {
		return "decode_error"
	}
	current, ok := store.Manager().Get(created.ID)
	if !strict {
		if status == http.StatusOK && code == "" && errorText == "" &&
			view.State == string(model.LeaseActive) && ok && current.State == model.LeaseActive {
			return fmt.Sprintf("legacy_active;activation=%d", current.ActivationMillis)
		}
		return "unexpected"
	}
	if status == http.StatusConflict &&
		code == admission.ErrorCodeActivationRejected &&
		strings.Contains(errorText, reconcile.ReasonStale) &&
		ok && current.State == model.LeasePending && current.ActivationMillis == 0 &&
		store.Revision() == revision &&
		len(source.nows) > 0 && source.nows[len(source.nows)-1] == 3000 {
		return "stale_rejected_409;pending;cards_at_3000"
	}
	return "unexpected"
}

func activationWindowObservation(hardEnd bool) string {
	store, path, dir, err := newRefinementStore("contract-refinement-v4-window-*")
	if err != nil {
		return "setup_error"
	}
	defer func() { _ = os.RemoveAll(dir) }()
	card := refinementCard(1000)
	options := lease.CreateOptions{RequestID: "reserve-commit-window"}
	commitNow := int64(2000)
	if hardEnd {
		options.HardEndMillis = 2500
		commitNow = 2500
	} else {
		options.ScheduledStartMillis = 1500
		options.ScheduledEndMillis = 2000
	}
	created, _, err := store.ReserveWithOptions(
		model.Pod{ID: "pod-commit-window", Slices: 1, MemoryMiB: 1024},
		model.Placement{Node: "node-a", CardID: "card-a"}, card, 1500, options,
	)
	if err != nil {
		return "reserve_error"
	}
	beforeBytes, err := os.ReadFile(path)
	if err != nil {
		return "read_error"
	}
	revision := store.Revision()
	_, _, err = store.ActivateWithOptions(created.ID, 1500, lease.TransitionOptions{
		RequestID:               "activate-commit-window",
		EnforceActivationWindow: true,
		Now:                     func() int64 { return commitNow },
	})
	afterBytes, readErr := os.ReadFile(path)
	current, ok := store.Manager().Get(created.ID)
	if errors.Is(err, lease.ErrAfterWindow) && readErr == nil &&
		ok && current.State == model.LeasePending && current.ActivationMillis == 0 &&
		store.Revision() == revision && bytes.Equal(beforeBytes, afterBytes) {
		return "rejected_after_window;pending;unchanged"
	}
	return "unexpected"
}

func activationWindowEntryClockControl() string {
	store, _, dir, err := newRefinementStore("contract-refinement-v4-window-legacy-*")
	if err != nil {
		return "setup_error"
	}
	defer func() { _ = os.RemoveAll(dir) }()
	created, _, err := store.ReserveWithOptions(
		model.Pod{ID: "pod-entry-window", Slices: 1, MemoryMiB: 1024},
		model.Placement{Node: "node-a", CardID: "card-a"},
		refinementCard(1000), 1500, lease.CreateOptions{
			RequestID:            "reserve-entry-window",
			ScheduledStartMillis: 1500,
			ScheduledEndMillis:   2000,
		},
	)
	if err != nil {
		return "reserve_error"
	}
	activated, _, err := store.ActivateWithOptions(created.ID, 1500, lease.TransitionOptions{
		RequestID:               "activate-entry-window",
		EnforceActivationWindow: true,
	})
	if err == nil && activated.State == model.LeaseActive && activated.ActivationMillis == 1500 {
		return "entry_clock_active;activation=1500"
	}
	return "unexpected"
}

func strictSliceObservation(strict bool) string {
	gate := reconcile.Gate{
		MarginMiB: 0, MaxAgeMillis: 10000, NowMillis: 2000,
		RequireSliceAccounting: strict,
	}
	pod := model.Pod{ID: "pod-slice", Slices: 1, MemoryMiB: 1024}
	base := refinementCard(1000)
	unknown := base
	unknown.MeasuredSliceKnown = false
	unknown.MeasuredUsedSlices = 0
	negative := base
	negative.MeasuredSliceKnown = true
	negative.MeasuredUsedSlices = -1
	valid := base
	valid.MeasuredSliceKnown = true
	valid.MeasuredUsedSlices = 1
	unknownDecision := gate.Check(pod, unknown)
	negativeDecision := gate.Check(pod, negative)
	validDecision := gate.Check(pod, valid)
	if strict {
		if !unknownDecision.Admit && unknownDecision.Reason == reconcile.ReasonMeasuredSliceUnknown &&
			!negativeDecision.Admit && negativeDecision.Reason == reconcile.ReasonMeasuredSliceInvalid &&
			validDecision.Admit {
			return "unknown_rejected;negative_rejected;valid_admitted"
		}
		return "unexpected"
	}
	if unknownDecision.Admit && negativeDecision.Admit && validDecision.Admit {
		return "legacy_unknown_admitted;legacy_negative_admitted;valid_admitted"
	}
	return "unexpected"
}

func activationReplayObservation() string {
	store, _, dir, err := newRefinementStore("contract-refinement-v4-replay-*")
	if err != nil {
		return "setup_error"
	}
	defer func() { _ = os.RemoveAll(dir) }()
	created, _, err := store.ReserveWithOptions(
		model.Pod{ID: "pod-replay-v4", Slices: 1, MemoryMiB: 1024},
		model.Placement{Node: "node-a", CardID: "card-a"},
		refinementCard(1000), 1000, lease.CreateOptions{
			RequestID:            "reserve-replay-v4",
			ScheduledStartMillis: 1000,
			ScheduledEndMillis:   2000,
		},
	)
	if err != nil {
		return "reserve_error"
	}
	firstClockCalls := 0
	firstCheckCalls := 0
	first, replayed, err := store.ActivateWithCheckAt(created.ID, 1500, lease.TransitionOptions{
		RequestID:               "activate-replay-v4",
		EnforceActivationWindow: true,
		Now: func() int64 {
			firstClockCalls++
			return 1500
		},
	}, func(model.Lease, []model.Lease, int64) error {
		firstCheckCalls++
		return nil
	})
	if err != nil || replayed || first.State != model.LeaseActive ||
		first.ActivationMillis != 1500 || firstClockCalls != 1 || firstCheckCalls != 1 {
		return "first_activation_failed"
	}
	revision := store.Revision()
	replayClockCalls := 0
	replayCheckCalls := 0
	replay, replayed, err := store.ActivateWithCheckAt(created.ID, 5000, lease.TransitionOptions{
		RequestID:               "activate-replay-v4",
		EnforceActivationWindow: true,
		Now: func() int64 {
			replayClockCalls++
			return 5000
		},
	}, func(model.Lease, []model.Lease, int64) error {
		replayCheckCalls++
		return errors.New("replay ran activation check")
	})
	if err != nil || !replayed || replay.State != model.LeaseActive ||
		replay.ActivationMillis != 1500 || store.Revision() != revision ||
		replayClockCalls != 0 || replayCheckCalls != 0 {
		return "unexpected"
	}
	return "replayed_active;activation=1500;clock_calls=0;check_calls=0"
}

func activationReplayLegacyControl() string {
	store, _, dir, err := newRefinementStore("contract-refinement-v4-replay-legacy-*")
	if err != nil {
		return "setup_error"
	}
	defer func() { _ = os.RemoveAll(dir) }()
	created, _, err := store.ReserveWithOptions(
		model.Pod{ID: "pod-replay-legacy", Slices: 1, MemoryMiB: 1024},
		model.Placement{Node: "node-a", CardID: "card-a"},
		refinementCard(1000), 1000, lease.CreateOptions{
			RequestID:            "reserve-replay-legacy",
			ScheduledStartMillis: 1000,
			ScheduledEndMillis:   2000,
		},
	)
	if err != nil {
		return "reserve_error"
	}
	if _, _, err := store.ActivateWithOptions(created.ID, 1500, lease.TransitionOptions{
		RequestID: "activate-replay-legacy",
	}); err != nil {
		return "first_activation_failed"
	}
	_, _, err = store.ActivateWithOptions(created.ID, 5000, lease.TransitionOptions{
		EnforceActivationWindow: true,
	})
	if errors.Is(err, lease.ErrInvalidTransition) {
		return "retry_rejected;no_replay"
	}
	return "unexpected"
}

var caseSpecs = []caseSpec{
	{ID: "activation_commit_freshness", Kind: caseKindContract, Component: "pkg/admission",
		Rule:  "activation freshness is evaluated at the commit clock sampled under the writer lock",
		Probe: "HTTP /activate with entry clock 1500, commit clock 3000, card sample 1000, MaxAge 1000"},
	{ID: "activation_commit_freshness_legacy_control", Kind: caseKindNegativeControl, Component: "pkg/admission",
		Rule:  "activation freshness is evaluated at the commit clock sampled under the writer lock",
		Probe: "HTTP /activate without RequireFreshActivation at commit clock 3000", ExpectsMismatch: true},
	{ID: "activation_commit_scheduled_window", Kind: caseKindContract, Component: "pkg/lease",
		Rule:  "activation window rejects at/after scheduled end using the commit clock",
		Probe: "Store ActivateWithOptions entry 1500, commit clock 2000, scheduled end 2000"},
	{ID: "activation_commit_hard_window", Kind: caseKindContract, Component: "pkg/lease",
		Rule:  "activation window rejects at/after hard end using the commit clock",
		Probe: "Store ActivateWithOptions entry 1500, commit clock 2500, hard end 2500"},
	{ID: "activation_commit_window_legacy_control", Kind: caseKindNegativeControl, Component: "pkg/lease",
		Rule:  "activation window rejects at/after scheduled end using the commit clock",
		Probe: "Store ActivateWithOptions entry 1500 with no commit clock, scheduled end 2000", ExpectsMismatch: true},
	{ID: "strict_slice_unknown_negative", Kind: caseKindContract, Component: "pkg/reconcile",
		Rule:  "strict measured-slice accounting fails closed on unknown and negative occupancy",
		Probe: "Gate.Check(RequireSliceAccounting=true) on unknown, negative, and valid cards"},
	{ID: "strict_slice_unknown_negative_legacy_control", Kind: caseKindNegativeControl, Component: "pkg/reconcile",
		Rule:  "strict measured-slice accounting fails closed on unknown and negative occupancy",
		Probe: "Gate.Check(RequireSliceAccounting=false) on unknown, negative, and valid cards", ExpectsMismatch: true},
	{ID: "activation_replay_idempotency", Kind: caseKindContract, Component: "pkg/lease",
		Rule:  "committed activation replay is idempotent and does not resample the commit clock or rerun checks",
		Probe: "Store ActivateWithCheckAt with RequestID at 1500, then replay at advanced clock 5000"},
	{ID: "activation_replay_legacy_control", Kind: caseKindNegativeControl, Component: "pkg/lease",
		Rule:  "committed activation replay is idempotent and does not resample the commit clock or rerun checks",
		Probe: "Store ActivateWithOptions retry after activation without RequestID", ExpectsMismatch: true},
}

func runCase(spec caseSpec) (row, error) {
	var expected, observed string
	switch spec.ID {
	case "activation_commit_freshness":
		expected = "stale_rejected_409;pending;cards_at_3000"
		observed = commitFreshnessObservation(true)
	case "activation_commit_freshness_legacy_control":
		expected = "stale_rejected_409;pending;cards_at_3000"
		observed = commitFreshnessObservation(false)
	case "activation_commit_scheduled_window":
		expected = "rejected_after_window;pending;unchanged"
		observed = activationWindowObservation(false)
	case "activation_commit_hard_window":
		expected = "rejected_after_window;pending;unchanged"
		observed = activationWindowObservation(true)
	case "activation_commit_window_legacy_control":
		expected = "rejected_after_window;pending;unchanged"
		observed = activationWindowEntryClockControl()
	case "strict_slice_unknown_negative":
		expected = "unknown_rejected;negative_rejected;valid_admitted"
		observed = strictSliceObservation(true)
	case "strict_slice_unknown_negative_legacy_control":
		expected = "unknown_rejected;negative_rejected;valid_admitted"
		observed = strictSliceObservation(false)
	case "activation_replay_idempotency":
		expected = "replayed_active;activation=1500;clock_calls=0;check_calls=0"
		observed = activationReplayObservation()
	case "activation_replay_legacy_control":
		expected = "replayed_active;activation=1500;clock_calls=0;check_calls=0"
		observed = activationReplayLegacyControl()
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
	out := flag.String("out", "experiments/contract-refinement-v4/data/contract-refinement-v4.csv", "CSV output path")
	flag.Parse()
	rows, err := runExperiment()
	if err != nil {
		fmt.Fprintf(os.Stderr, "contract-refinement-v4: %v\n", err)
		os.Exit(1)
	}
	if err := validateCriteria(rows); err != nil {
		fmt.Fprintf(os.Stderr, "contract-refinement-v4: %v\n", err)
		os.Exit(1)
	}
	data, err := renderCSV(rows)
	if err != nil {
		fmt.Fprintf(os.Stderr, "contract-refinement-v4: %v\n", err)
		os.Exit(1)
	}
	if err := os.WriteFile(*out, data, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "contract-refinement-v4: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("wrote %d rows to %s\n", len(rows), *out)
}
