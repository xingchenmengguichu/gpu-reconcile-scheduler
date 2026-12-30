package contract

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/extender"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

// The witness values below mirror the pre-registered model profiles in
// experiments/active-contract-model: one card with two slices and 2,048 MiB,
// one request with one slice and 1,536 MiB, a 128 MiB margin, a one-second
// maximum sample age, and clock tick three (3,000 ms).
const (
	refinementNowMillis     int64 = 3000
	refinementMaxAgeMillis  int64 = 1000
	refinementMarginMiB     int64 = 128
	refinementRequestMemory int64 = 1536
	refinementCardMemory    int64 = 2048
	refinementRequestSlices       = 1
	refinementCardSlices          = 2
)

const (
	refinementOwnerToken    = "owner-token"
	refinementObserverToken = "observer-token"
	refinementReaderToken   = "reader-token"
)

type refinementCardSource struct {
	cards []model.Card
}

func (source refinementCardSource) Cards(int64) ([]model.Card, error) {
	return append([]model.Card(nil), source.cards...), nil
}

func refinementPod() model.Pod {
	return model.Pod{
		ID:        "pod-refinement",
		PodUID:    "pod-uid-refinement",
		Slices:    refinementRequestSlices,
		MemoryMiB: refinementRequestMemory,
	}
}

func refinementCard() model.Card {
	return model.Card{
		ID:                      "card-a",
		Node:                    "node-a",
		Form:                    model.FormTimeSlice,
		SliceCount:              refinementCardSlices,
		UsedSlices:              0,
		MemoryMiB:               refinementCardMemory,
		DeclaredFreeMiB:         refinementCardMemory,
		MeasuredFreeMiB:         1664,
		MeasuredUsedMiB:         refinementCardMemory - 1664,
		MeasuredAtMillis:        refinementNowMillis,
		MeasuredSliceKnown:      true,
		MeasuredUsedSlices:      0,
		DeclaredSampledAtMillis: refinementNowMillis,
	}
}

func refinementSnapshotCard() model.Card {
	card := refinementCard()
	card.DeclaredFreeMiB = refinementCardMemory
	card.MeasuredFreeMiB = refinementCardMemory
	card.MeasuredUsedMiB = 0
	card.DeclaredSampledAtMillis = refinementNowMillis
	return card
}

func refinementPlacement() model.Placement {
	return model.Placement{Node: "node-a", CardID: "card-a"}
}

func refinementGate() reconcile.Gate {
	return reconcile.Gate{
		MarginMiB:    refinementMarginMiB,
		MaxAgeMillis: refinementMaxAgeMillis,
		NowMillis:    refinementNowMillis,
	}
}

func refinementScorer() scoring.Scorer {
	return scoring.Scorer{Weights: scoring.Weights{Interference: 1, Gap: 1, Packing: 1}}
}

func refinementEvidence(leaseID, podUID string, observedAtMillis int64) lease.TerminalEvidence {
	return lease.TerminalEvidence{
		PodGone:                true,
		DeviceReleased:         true,
		ObservedAtMillis:       observedAtMillis,
		PodGoneAtMillis:        observedAtMillis,
		DeviceReleasedAtMillis: observedAtMillis,
		LeaseID:                leaseID,
		PodUID:                 podUID,
		CardID:                 "card-a",
		Node:                   "node-a",
	}
}

func newRefinementHandler(t *testing.T, card model.Card) (*admission.Handler, *lease.Store) {
	t.Helper()
	store, err := lease.OpenActiveStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatalf("OpenActiveStore: %v", err)
	}
	handler, err := admission.NewActiveHandler(admission.Config{
		Store: store,
		Gate:  refinementGate(),
		Cards: refinementCardSource{cards: []model.Card{card}},
		Callers: []admission.Caller{
			{Name: "owner", Token: refinementOwnerToken},
			{Name: "observer", Token: refinementObserverToken, EvidenceObserver: true},
			{Name: "reader", Token: refinementReaderToken, ReadOnly: true},
		},
		EvidenceMaxAgeMillis: 1000,
		Now:                  func() int64 { return refinementNowMillis },
	})
	if err != nil {
		t.Fatalf("NewActiveHandler: %v", err)
	}
	return handler, store
}

func newRefinementHandlerWith(t *testing.T, store *lease.Store, cards admission.CardSource, now func() int64) *admission.Handler {
	t.Helper()
	handler, err := admission.NewActiveHandler(admission.Config{
		Store: store,
		Gate:  refinementGate(),
		Cards: cards,
		Callers: []admission.Caller{
			{Name: "owner", Token: refinementOwnerToken},
			{Name: "observer", Token: refinementObserverToken, EvidenceObserver: true},
			{Name: "reader", Token: refinementReaderToken, ReadOnly: true},
		},
		EvidenceMaxAgeMillis: 30_000,
		Now:                  now,
	})
	if err != nil {
		t.Fatalf("NewActiveHandler: %v", err)
	}
	return handler
}

type refinementLiveLeaseReader struct {
	leases []model.Lease
}

func (reader refinementLiveLeaseReader) LiveLeases(context.Context, string) ([]model.Lease, error) {
	return append([]model.Lease(nil), reader.leases...), nil
}

func refinementRequest(t *testing.T, handler *admission.Handler, method, path string, body any, token string) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader = bytes.NewReader(nil)
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal request body: %v", err)
		}
		reader = bytes.NewReader(data)
	}
	request := httptest.NewRequest(method, path, reader)
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	recorder := httptest.NewRecorder()
	handler.Mux().ServeHTTP(recorder, request)
	return recorder
}

func refinementDecodeLease(t *testing.T, recorder *httptest.ResponseRecorder) admission.LeaseResponse {
	t.Helper()
	var response admission.LeaseResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode lease response %q: %v", recorder.Body.String(), err)
	}
	return response
}

func refinementReserveActiveLease(t *testing.T, handler *admission.Handler, podID, podUID, requestPrefix string) admission.LeaseResponse {
	t.Helper()
	reservedRecorder := refinementRequest(t, handler, http.MethodPost, "/reserve", admission.AdmitRequest{
		Pod:       protocol.Pod{ID: podID, PodUID: podUID, Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory},
		CardID:    "card-a",
		Node:      "node-a",
		RequestID: requestPrefix + "-reserve",
	}, refinementOwnerToken)
	if reservedRecorder.Code != http.StatusOK {
		t.Fatalf("reserve %s = %d %s, want 200", podID, reservedRecorder.Code, reservedRecorder.Body.String())
	}
	reserved := refinementDecodeLease(t, reservedRecorder)
	activatedRecorder := refinementRequest(t, handler, http.MethodPost, "/activate", admission.LeaseIDRequest{
		LeaseID:   reserved.Lease.ID,
		RequestID: requestPrefix + "-activate",
	}, refinementOwnerToken)
	if activatedRecorder.Code != http.StatusOK {
		t.Fatalf("activate %s = %d %s, want 200", podID, activatedRecorder.Code, activatedRecorder.Body.String())
	}
	activated := refinementDecodeLease(t, activatedRecorder)
	if activated.Lease.State != string(model.LeaseActive) {
		t.Fatalf("activated lease = %+v, want active", activated.Lease)
	}
	return activated
}

func assertRefinementLeaseConsequence(t *testing.T, store *lease.Store, leaseID string, state model.LeaseState) {
	t.Helper()
	current, ok := store.Manager().Get(leaseID)
	if !ok || current.State != state {
		t.Fatalf("lease %s = %+v ok=%v, want state %s", leaseID, current, ok, state)
	}
}

type activeModelWitness struct {
	model            string
	arm              string
	expectedCounters []string
	run              func(t *testing.T)
}

var activeModelWitnesses = []activeModelWitness{
	{model: "gate_admission", arm: "contract", run: witnessGateContract},
	{model: "gate_admission", arm: "mutant_ignore_freshness", expectedCounters: []string{"gate_stale_measured", "gate_future_measured", "gate_missing_measured", "gate_true_shortfall"}, run: witnessGateIgnoreFreshness},
	{model: "gate_admission", arm: "mutant_ignore_margin", expectedCounters: []string{"gate_margin_shortfall", "gate_true_shortfall"}, run: witnessGateIgnoreMargin},
	{model: "gate_admission", arm: "mutant_ignore_feasibility", expectedCounters: []string{"gate_feasibility_shortfall", "gate_declared_unavailable"}, run: witnessGateIgnoreFeasibility},
	{model: "gate_admission", arm: "mutant_score_override", expectedCounters: []string{"gate_stale_measured", "gate_future_measured", "gate_missing_measured", "gate_margin_shortfall", "gate_feasibility_shortfall", "gate_declared_unavailable", "gate_true_shortfall", "gate_score_override"}, run: witnessGateScoreOverride},
	{model: "gate_admission", arm: "mutant_disable_gate", expectedCounters: []string{"gate_stale_measured", "gate_future_measured", "gate_missing_measured", "gate_margin_shortfall", "gate_true_shortfall", "gate_disabled_override"}, run: witnessGateDisableGate},
	{model: "gate_admission", arm: "mutant_declared_fallback", expectedCounters: []string{"gate_declared_unavailable"}, run: witnessGateDeclaredFallback},
	{model: "identity_recovery", arm: "contract", run: witnessIdentityContract},
	{model: "identity_recovery", arm: "mutant_identity_reinterpretation", expectedCounters: []string{"identity_reinterpretation"}, run: witnessIdentityReinterpretation},
	{model: "identity_recovery", arm: "mutant_terminal_resurrection", expectedCounters: []string{"identity_terminal_resurrection"}, run: witnessIdentityTerminalResurrection},
	{model: "identity_recovery", arm: "mutant_snapshot_free_live_capacity", expectedCounters: []string{"identity_snapshot_free_live_capacity"}, run: witnessIdentitySnapshotFreeLiveCapacity},
	{model: "identity_recovery", arm: "mutant_duplicate_live_occupancy", expectedCounters: []string{"identity_duplicate_live_occupancy"}, run: witnessIdentityDuplicateLiveOccupancy},
	{model: "evidence_binding", arm: "contract", run: witnessEvidenceContract},
	{model: "evidence_binding", arm: "mutant_timer_reclaim_active", expectedCounters: []string{"evidence_timer_reclaimed_active"}, run: witnessEvidenceTimerActive},
	{model: "evidence_binding", arm: "mutant_timer_reclaim_bound_pending", expectedCounters: []string{"evidence_timer_reclaimed_bound_pending"}, run: witnessEvidenceTimerBoundPending},
	{model: "evidence_binding", arm: "mutant_unbound_active", expectedCounters: []string{"evidence_unbound_active"}, run: witnessEvidenceUnboundActive},
	{model: "evidence_binding", arm: "mutant_incomplete_evidence", expectedCounters: []string{"evidence_missing", "evidence_incomplete"}, run: witnessEvidenceIncomplete},
	{model: "evidence_binding", arm: "mutant_wrong_identity_evidence", expectedCounters: []string{"evidence_wrong_identity"}, run: witnessEvidenceWrongIdentity},
	{model: "evidence_binding", arm: "mutant_unauthorized_observer", expectedCounters: []string{"evidence_unauthorized_observer"}, run: witnessEvidenceUnauthorizedObserver},
	{model: "evidence_binding", arm: "mutant_invalid_evidence_timestamp", expectedCounters: []string{"evidence_invalid_timestamp"}, run: witnessEvidenceInvalidTimestamp},
	{model: "evidence_binding", arm: "mutant_double_capacity_return", expectedCounters: []string{"evidence_double_capacity_return"}, run: witnessEvidenceDoubleReturn},
	{model: "evidence_binding", arm: "mutant_evidence_terminal_resurrection", expectedCounters: []string{"evidence_terminal_resurrection"}, run: witnessEvidenceTerminalResurrection},
	{model: "closed_loop", arm: "contract", run: witnessClosedLoopContract},
	{model: "closed_loop", arm: "mutant_observer_annotations_only", expectedCounters: []string{"closed_loop_observer_annotation_loss"}, run: witnessClosedLoopObserverAnnotationsOnly},
	{model: "closed_loop", arm: "mutant_annotation_conflict_ignored", expectedCounters: []string{"closed_loop_annotation_conflict_accepted"}, run: witnessClosedLoopAnnotationConflict},
	{model: "closed_loop", arm: "mutant_evidence_ordering", expectedCounters: []string{"closed_loop_evidence_ordering"}, run: witnessClosedLoopEvidenceOrdering},
	{model: "closed_loop", arm: "mutant_evidence_freshness", expectedCounters: []string{"closed_loop_evidence_freshness"}, run: witnessClosedLoopEvidenceFreshness},
	{model: "closed_loop", arm: "mutant_strict_path_bypass", expectedCounters: []string{"closed_loop_strict_path_bypass"}, run: witnessClosedLoopStrictPathBypass},
	{model: "closed_loop", arm: "mutant_preempt_bypass", expectedCounters: []string{"closed_loop_preempt_bypass"}, run: witnessClosedLoopPreemptBypass},
	{model: "closed_loop", arm: "mutant_double_capacity_return", expectedCounters: []string{"closed_loop_capacity_double_return"}, run: witnessClosedLoopDoubleCapacityReturn},
	{model: "closed_loop", arm: "mutant_capacity_early_return", expectedCounters: []string{"closed_loop_capacity_early_return"}, run: witnessClosedLoopCapacityEarlyReturn},
}

func TestActiveModelRefinementWitnesses(t *testing.T) {
	csvPath := filepath.Join(repositoryRoot(t), "experiments", "active-contract-model", "data", "active-contract-model.csv")
	data, err := os.ReadFile(csvPath)
	if err != nil {
		t.Fatalf("read model CSV: %v", err)
	}
	records, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
	if err != nil {
		t.Fatalf("parse model CSV: %v", err)
	}
	if len(records) < 2 {
		t.Fatalf("model CSV has %d rows, want header plus arm rows", len(records))
	}
	columns := make(map[string]int, len(records[0]))
	for index, name := range records[0] {
		columns[name] = index
	}
	rows := make(map[string][]string, len(records)-1)
	for _, record := range records[1:] {
		key := record[columns["model"]] + "/" + record[columns["arm"]]
		rows[key] = record
	}
	if len(rows) != len(activeModelWitnesses) {
		t.Fatalf("model CSV has %d arms, witness table has %d", len(rows), len(activeModelWitnesses))
	}
	mainCounters := map[string]string{
		"gate_admission":    "gate_unsafe_admit",
		"identity_recovery": "identity_violation",
		"evidence_binding":  "evidence_violation",
		"closed_loop":       "closed_loop_violation",
	}
	allMainCounters := make(map[string]bool, len(mainCounters))
	for _, name := range mainCounters {
		allMainCounters[name] = true
	}
	metadataColumns := map[string]bool{
		"model": true, "arm": true, "verdict": true, "reachable_states": true,
		"transitions": true, "max_depth": true, "total_violations": true,
	}
	seen := make(map[string]bool, len(activeModelWitnesses))
	for _, witness := range activeModelWitnesses {
		key := witness.model + "/" + witness.arm
		if seen[key] {
			t.Fatalf("duplicate witness for %s", key)
		}
		seen[key] = true
		record, ok := rows[key]
		if !ok {
			t.Fatalf("witness %s has no model CSV row", key)
		}
		verdict := record[columns["verdict"]]
		total, err := strconv.Atoi(record[columns["total_violations"]])
		if err != nil {
			t.Fatalf("%s total_violations: %v", key, err)
		}
		if witness.arm == "contract" {
			if verdict != "pass" || total != 0 {
				t.Fatalf("%s contract row verdict=%s total=%d, want pass/0", key, verdict, total)
			}
			for name, index := range columns {
				if name == "model" || name == "arm" || name == "verdict" ||
					name == "reachable_states" || name == "transitions" || name == "max_depth" || name == "total_violations" {
					continue
				}
				if record[index] != "0" {
					t.Fatalf("%s contract counter %s = %s, want 0", key, name, record[index])
				}
			}
			if len(witness.expectedCounters) != 0 {
				t.Fatalf("%s contract witness has expected mutant counters", key)
			}
		} else {
			if verdict != "violation_detected" || total <= 0 {
				t.Fatalf("%s mutant row verdict=%s total=%d, want violation_detected/positive", key, verdict, total)
			}
			mainName, ok := mainCounters[witness.model]
			if !ok {
				t.Fatalf("%s has no main counter", key)
			}
			mainValue, err := strconv.Atoi(record[columns[mainName]])
			if err != nil || mainValue <= 0 {
				t.Fatalf("%s main counter %s = %q, want positive", key, mainName, record[columns[mainName]])
			}
			if total != mainValue {
				t.Fatalf("%s total_violations = %d, want main counter %s = %d", key, total, mainName, mainValue)
			}
			for otherMain := range allMainCounters {
				if otherMain == mainName {
					continue
				}
				if value, err := strconv.Atoi(record[columns[otherMain]]); err != nil || value != 0 {
					t.Fatalf("%s extra main counter %s = %q, want 0", key, otherMain, record[columns[otherMain]])
				}
			}
			if len(witness.expectedCounters) == 0 {
				t.Fatalf("%s mutant witness has no expected counters", key)
			}
			expected := make(map[string]bool, len(witness.expectedCounters))
			for _, counter := range witness.expectedCounters {
				index, ok := columns[counter]
				if !ok {
					t.Fatalf("%s expects unknown counter %s", key, counter)
				}
				expected[counter] = true
				value, err := strconv.Atoi(record[index])
				if err != nil || value <= 0 {
					t.Fatalf("%s expected counter %s = %q, want positive", key, counter, record[index])
				}
			}
			observed := make(map[string]bool)
			for name, index := range columns {
				if metadataColumns[name] || allMainCounters[name] {
					continue
				}
				value, err := strconv.Atoi(record[index])
				if err != nil {
					t.Fatalf("%s counter %s = %q: %v", key, name, record[index], err)
				}
				if value != 0 {
					observed[name] = true
				}
			}
			if len(observed) != len(expected) {
				t.Fatalf("%s nonzero detail counters = %v, want exactly %v", key, observed, expected)
			}
			for counter := range expected {
				if !observed[counter] {
					t.Fatalf("%s nonzero detail counters = %v, missing %s", key, observed, counter)
				}
			}
		}
		t.Run(key, witness.run)
	}
	for key := range rows {
		if !seen[key] {
			t.Fatalf("model CSV row %s has no production witness", key)
		}
	}
}

func assertRefinementReserveRejected(t *testing.T, card model.Card, wantMessage string) {
	t.Helper()
	handler, store := newRefinementHandler(t, card)
	revision := store.Revision()
	recorder := refinementRequest(t, handler, http.MethodPost, "/reserve", admission.AdmitRequest{
		Pod:       protocol.Pod{ID: "pod-refinement", PodUID: "pod-uid-refinement", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory},
		CardID:    "card-a",
		Node:      "node-a",
		RequestID: "reserve-rejected",
	}, refinementOwnerToken)
	if recorder.Code != http.StatusConflict {
		t.Fatalf("reserve with rejected card = %d %s, want 409", recorder.Code, recorder.Body.String())
	}
	if wantMessage != "" && !strings.Contains(recorder.Body.String(), wantMessage) {
		t.Fatalf("reserve error body %q does not contain %q", recorder.Body.String(), wantMessage)
	}
	if store.Revision() != revision || len(store.Manager().List()) != 0 {
		t.Fatalf("rejected reserve mutated store: revision=%d leases=%d", store.Revision(), len(store.Manager().List()))
	}
}

func witnessGateContract(t *testing.T) {
	gate := refinementGate()
	if err := gate.ValidateActive(); err != nil {
		t.Fatalf("contract gate rejected by ValidateActive: %v", err)
	}
	card := refinementCard()
	pod := refinementPod()
	if decision := gate.Check(pod, card); !decision.Admit || decision.Reason != reconcile.ReasonOK {
		t.Fatalf("safe contract gate = %+v, want admit", decision)
	}
	if decision := (feasibility.Checker{}).Check(pod, card); !decision.Admit || decision.Reason != feasibility.ReasonOK {
		t.Fatalf("safe contract feasibility = %+v, want admit", decision)
	}
	if score := refinementScorer().Score(pod, card); score <= 0 {
		t.Fatalf("safe contract score = %f, want > 0", score)
	}
	shortfall := refinementCard()
	shortfall.MeasuredFreeMiB = refinementRequestMemory
	shortfall.MeasuredUsedMiB = refinementCardMemory - refinementRequestMemory
	if decision := gate.Check(pod, shortfall); decision.Admit || decision.Reason != reconcile.ReasonMeasuredShortfall {
		t.Fatalf("measurement-error boundary shortfall = %+v, want measured shortfall", decision)
	}

	handler, store := newRefinementHandler(t, card)
	active := refinementReserveActiveLease(t, handler, "pod-contract", "pod-uid-contract", "contract-gate")
	evidence := refinementEvidence(active.Lease.ID, "pod-uid-contract", refinementNowMillis)
	recorder := refinementRequest(t, handler, http.MethodPost, "/complete", admission.LeaseIDRequest{
		LeaseID: active.Lease.ID, RequestID: "complete-contract-gate", TerminalEvidence: &evidence,
	}, refinementObserverToken)
	if recorder.Code != http.StatusOK {
		t.Fatalf("contract complete = %d %s, want 200", recorder.Code, recorder.Body.String())
	}
	completed := refinementDecodeLease(t, recorder)
	if completed.Lease.State != string(model.LeaseReleased) {
		t.Fatalf("contract completed lease = %+v, want released", completed.Lease)
	}
	assertRefinementLeaseConsequence(t, store, active.Lease.ID, model.LeaseReleased)
}

func witnessGateIgnoreFreshness(t *testing.T) {
	gate := refinementGate()
	pod := refinementPod()
	cases := []struct {
		name   string
		mutate func(*model.Card)
	}{
		{name: "stale flag", mutate: func(card *model.Card) { card.Stale = true }},
		{name: "old measured sample", mutate: func(card *model.Card) { card.MeasuredAtMillis = refinementNowMillis - 2*refinementMaxAgeMillis }},
		{name: "future measured sample", mutate: func(card *model.Card) { card.MeasuredAtMillis = refinementNowMillis + 1 }},
		{name: "missing measured sample", mutate: func(card *model.Card) { card.MeasuredAtMillis = 0 }},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			card := refinementCard()
			testCase.mutate(&card)
			if decision := gate.Check(pod, card); decision.Admit || decision.Reason != reconcile.ReasonStale {
				t.Fatalf("gate accepted stale snapshot %+v: %+v", card, decision)
			}
			if decision := (feasibility.Checker{}).Check(pod, card); decision.Admit && card.Stale {
				t.Fatalf("feasibility accepted stale flag snapshot: %+v", decision)
			}
			assertRefinementReserveRejected(t, card, "stale_telemetry")
		})
	}
}

func witnessGateIgnoreMargin(t *testing.T) {
	gate := refinementGate()
	pod := refinementPod()
	for _, measuredFree := range []int64{1536, 1152} {
		card := refinementCard()
		card.MeasuredFreeMiB = measuredFree
		card.MeasuredUsedMiB = refinementCardMemory - measuredFree
		if decision := gate.Check(pod, card); decision.Admit || decision.Reason != reconcile.ReasonMeasuredShortfall {
			t.Fatalf("gate accepted measured free %d with margin %d: %+v", measuredFree, refinementMarginMiB, decision)
		}
		if decision := (feasibility.Checker{}).Check(pod, card); !decision.Admit {
			t.Fatalf("declared feasibility unexpectedly rejected measured-short card %d: %+v", measuredFree, decision)
		}
		assertRefinementReserveRejected(t, card, reconcile.ReasonMeasuredShortfall)
	}
}

func witnessGateIgnoreFeasibility(t *testing.T) {
	gate := refinementGate()
	pod := refinementPod()
	cases := []struct {
		name     string
		mutate   func(*model.Card)
		wantText string
	}{
		{
			name:     "declared memory shortfall",
			mutate:   func(card *model.Card) { card.DeclaredFreeMiB = 1024 },
			wantText: feasibility.ReasonDeclaredMemory,
		},
		{
			name:     "declared slice shortfall",
			mutate:   func(card *model.Card) { card.UsedSlices = refinementCardSlices },
			wantText: feasibility.ReasonSlices,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			card := refinementCard()
			testCase.mutate(&card)
			if decision := gate.Check(pod, card); !decision.Admit {
				t.Fatalf("gate unexpectedly rejected declared-only shortfall: %+v", decision)
			}
			if decision := (feasibility.Checker{}).Check(pod, card); decision.Admit || decision.Reason != testCase.wantText {
				t.Fatalf("feasibility = %+v, want rejection %s", decision, testCase.wantText)
			}
			assertRefinementReserveRejected(t, card, testCase.wantText)
		})
	}
}

func witnessGateScoreOverride(t *testing.T) {
	gate := refinementGate()
	checker := feasibility.Checker{}
	scorer := refinementScorer()
	pod := refinementPod()

	marginShort := refinementCard()
	marginShort.MeasuredFreeMiB = 1536
	marginShort.MeasuredUsedMiB = refinementCardMemory - 1536
	if score := scorer.Score(pod, marginShort); score <= 0 {
		t.Fatalf("margin-short score = %f, want > 0 so only the gate rejects", score)
	}
	if decision := gate.Check(pod, marginShort); decision.Admit || decision.Reason != reconcile.ReasonMeasuredShortfall {
		t.Fatalf("margin-short gate = %+v, want measured shortfall", decision)
	}
	if decision := checker.Check(pod, marginShort); !decision.Admit {
		t.Fatalf("margin-short feasibility = %+v, want admit", decision)
	}
	assertRefinementReserveRejected(t, marginShort, reconcile.ReasonMeasuredShortfall)

	declaredShort := refinementCard()
	declaredShort.DeclaredFreeMiB = 1024
	if score := scorer.Score(pod, declaredShort); score != 0 {
		t.Fatalf("declared-short score = %f, want 0", score)
	}
	if decision := gate.Check(pod, declaredShort); !decision.Admit {
		t.Fatalf("declared-short gate = %+v, want admit", decision)
	}
	if decision := checker.Check(pod, declaredShort); decision.Admit || decision.Reason != feasibility.ReasonDeclaredMemory {
		t.Fatalf("declared-short feasibility = %+v, want declared memory rejection", decision)
	}
	assertRefinementReserveRejected(t, declaredShort, feasibility.ReasonDeclaredMemory)

	sliceShort := refinementCard()
	sliceShort.UsedSlices = refinementCardSlices
	if score := scorer.Score(pod, sliceShort); score != 0 {
		t.Fatalf("slice-short score = %f, want 0", score)
	}
	if decision := checker.Check(pod, sliceShort); decision.Admit || decision.Reason != feasibility.ReasonSlices {
		t.Fatalf("slice-short feasibility = %+v, want slice rejection", decision)
	}
}

func witnessGateDisableGate(t *testing.T) {
	disabled := refinementGate()
	disabled.Disabled = true
	if err := disabled.ValidateActive(); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("ValidateActive accepted a disabled gate: %v", err)
	}
	store, err := lease.OpenActiveStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatalf("OpenActiveStore: %v", err)
	}
	_, err = admission.NewActiveHandler(admission.Config{
		Store: store,
		Gate:  disabled,
		Cards: refinementCardSource{cards: []model.Card{refinementCard()}},
		Callers: []admission.Caller{
			{Name: "owner", Token: refinementOwnerToken},
			{Name: "observer", Token: refinementObserverToken, EvidenceObserver: true},
			{Name: "reader", Token: refinementReaderToken, ReadOnly: true},
		},
		Now: func() int64 { return refinementNowMillis },
	})
	if err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("NewActiveHandler accepted a disabled gate: %v", err)
	}
	stale := refinementCard()
	stale.Stale = true
	if decision := disabled.Check(refinementPod(), stale); !decision.Admit {
		t.Fatalf("legacy disabled gate bypass = %+v, want legacy admit", decision)
	}
}

func witnessIdentityContract(t *testing.T) {
	store, path := openRefinementActiveStore(t)
	pod := model.Pod{ID: "pod-1", PodUID: "pod-uid-1", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory}
	options := lease.CreateOptions{
		RequestID:    "reserve-identity-contract",
		ClaimID:      "ns/claim-1",
		ClaimUID:     "claim-uid-1",
		AllocationID: "allocation-1",
		DeviceID:     "node-a/gpu-0",
		PartitionID:  "part-0",
		Source:       "placement",
	}
	created, replayed, err := store.ReserveWithOptions(pod, refinementPlacement(), refinementCard(), refinementNowMillis, options)
	if err != nil || replayed {
		t.Fatalf("reserve contract identity = %+v replayed=%v err=%v", created, replayed, err)
	}
	if created.State != model.LeasePending || created.PodUID != pod.PodUID || created.ClaimID != options.ClaimID ||
		created.ClaimUID != options.ClaimUID || created.AllocationID != options.AllocationID ||
		created.DeviceID != options.DeviceID || created.PartitionID != options.PartitionID {
		t.Fatalf("created contract identity = %+v", created)
	}
	revision := store.Revision()
	replayedLease, replayed, err := store.ReserveWithOptions(pod, refinementPlacement(), refinementCard(), refinementNowMillis+100, options)
	if err != nil || !replayed || replayedLease.ID != created.ID || store.Revision() != revision {
		t.Fatalf("replay contract identity = %+v replayed=%v revision=%d err=%v", replayedLease, replayed, store.Revision(), err)
	}
	activated, err := store.Activate(created.ID, refinementNowMillis+200)
	if err != nil || activated.State != model.LeaseActive || activated.ActivationMillis != refinementNowMillis+200 {
		t.Fatalf("activate contract identity = %+v err=%v", activated, err)
	}
	effective := lease.EffectiveCard(refinementSnapshotCard(), []model.Lease{activated})
	if effective.UsedSlices < 1 || effective.MeasuredFreeMiB > refinementCardMemory-refinementRequestMemory {
		t.Fatalf("effective card with live identity = %+v, want committed capacity", effective)
	}
	evidence := refinementEvidence(created.ID, pod.PodUID, refinementNowMillis+300)
	evidence.DeviceID = options.DeviceID
	evidence.PartitionID = options.PartitionID
	evidence.ClaimUID = options.ClaimUID
	completed, replayed, err := store.CompleteWithOptions(created.ID, refinementNowMillis+400, lease.TransitionOptions{
		RequestID: "complete-identity-contract", Evidence: &evidence,
	})
	if err != nil || replayed || completed.State != model.LeaseReleased || completed.EndMillis != refinementNowMillis+400 {
		t.Fatalf("complete contract identity = %+v replayed=%v err=%v", completed, replayed, err)
	}
	reopened, err := lease.OpenActiveStore(path)
	if err != nil {
		t.Fatalf("reopen contract identity store: %v", err)
	}
	restored, ok := reopened.Manager().Get(created.ID)
	if !ok || restored.State != model.LeaseReleased || restored.EndMillis != refinementNowMillis+400 ||
		restored.ClaimID != options.ClaimID || restored.ClaimUID != options.ClaimUID ||
		restored.AllocationID != options.AllocationID || restored.DeviceID != options.DeviceID {
		t.Fatalf("restored contract identity = %+v ok=%v", restored, ok)
	}
	storedEvidence, ok := reopened.TerminalEvidenceFor(created.ID)
	if !ok || storedEvidence != evidence {
		t.Fatalf("restored contract evidence = %+v ok=%v, want %+v", storedEvidence, ok, evidence)
	}
}

func openRefinementActiveStore(t *testing.T) (*lease.Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := lease.OpenActiveStore(path)
	if err != nil {
		t.Fatalf("OpenActiveStore: %v", err)
	}
	return store, path
}

func witnessIdentityReinterpretation(t *testing.T) {
	store, _ := openRefinementActiveStore(t)
	pod := model.Pod{ID: "pod-1", PodUID: "pod-uid-1", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory}
	options := lease.CreateOptions{
		RequestID:    "reserve-reinterpret",
		ClaimID:      "ns/claim-1",
		ClaimUID:     "claim-uid-1",
		AllocationID: "allocation-1",
		DeviceID:     "node-a/gpu-0",
	}
	created, _, err := store.ReserveWithOptions(pod, refinementPlacement(), refinementCard(), refinementNowMillis, options)
	if err != nil {
		t.Fatalf("reserve reinterpret lease: %v", err)
	}
	revision := store.Revision()

	changedPod := pod
	changedPod.PodUID = "pod-uid-2"
	if _, _, err := store.ReserveWithOptions(changedPod, refinementPlacement(), refinementCard(), refinementNowMillis+100, options); !errors.Is(err, lease.ErrConflict) {
		t.Fatalf("replayed create with changed pod identity err = %v, want ErrConflict", err)
	}
	changedOptions := options
	changedOptions.ClaimUID = "claim-uid-2"
	if _, _, err := store.ReserveWithOptions(pod, refinementPlacement(), refinementCard(), refinementNowMillis+100, changedOptions); !errors.Is(err, lease.ErrConflict) {
		t.Fatalf("replayed create with changed claim identity err = %v, want ErrConflict", err)
	}
	changedOptions = options
	changedOptions.DeviceID = "node-a/gpu-1"
	if _, _, err := store.ReserveWithOptions(pod, refinementPlacement(), refinementCard(), refinementNowMillis+100, changedOptions); !errors.Is(err, lease.ErrConflict) {
		t.Fatalf("replayed create with changed device identity err = %v, want ErrConflict", err)
	}
	if store.Revision() != revision {
		t.Fatalf("rejected create replays changed revision to %d, want %d", store.Revision(), revision)
	}
	current, _ := store.Manager().Get(created.ID)
	if current.PodUID != pod.PodUID || current.ClaimUID != options.ClaimUID || current.DeviceID != options.DeviceID {
		t.Fatalf("live identity after rejected replays = %+v", current)
	}

	bindStore, _ := openRefinementActiveStore(t)
	pending, _, err := bindStore.ReserveWithOptions(
		model.Pod{ID: "pod-bind", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory},
		refinementPlacement(), refinementCard(), refinementNowMillis,
		lease.CreateOptions{RequestID: "reserve-bind-once"},
	)
	if err != nil {
		t.Fatalf("reserve bind-once lease: %v", err)
	}
	bound, replayed, err := bindStore.BindWithOptions(pending.ID, refinementNowMillis+100, lease.BindOptions{
		ClaimID: "ns/claim-bind", ClaimUID: "claim-uid-bind", PodUID: "pod-uid-bind", RequestID: "bind-once",
	})
	if err != nil || replayed || bound.PodUID != "pod-uid-bind" || bound.ClaimID != "ns/claim-bind" || bound.ClaimUID != "claim-uid-bind" {
		t.Fatalf("bind once = %+v replayed=%v err=%v", bound, replayed, err)
	}
	bindRevision := bindStore.Revision()
	for name, options := range map[string]lease.BindOptions{
		"pod identity":   {PodUID: "pod-uid-other"},
		"claim identity": {ClaimID: "ns/claim-other"},
		"claim UID":      {ClaimUID: "claim-uid-other"},
	} {
		if _, _, err := bindStore.BindWithOptions(pending.ID, refinementNowMillis+200, options); !errors.Is(err, lease.ErrConflict) {
			t.Fatalf("bind changed %s err = %v, want ErrConflict", name, err)
		}
	}
	if _, _, err := bindStore.BindWithOptions(pending.ID, refinementNowMillis+200, lease.BindOptions{
		PodUID: "pod-uid-other", RequestID: "bind-once",
	}); !errors.Is(err, lease.ErrConflict) {
		t.Fatalf("bind replay with changed identity err = %v, want ErrConflict", err)
	}
	if bindStore.Revision() != bindRevision {
		t.Fatalf("rejected bind changed revision to %d, want %d", bindStore.Revision(), bindRevision)
	}
	boundCurrent, _ := bindStore.Manager().Get(pending.ID)
	if boundCurrent.PodUID != "pod-uid-bind" || boundCurrent.ClaimID != "ns/claim-bind" || boundCurrent.ClaimUID != "claim-uid-bind" {
		t.Fatalf("identity after rejected bind = %+v", boundCurrent)
	}
}

func witnessIdentityTerminalResurrection(t *testing.T) {
	store, path := openRefinementActiveStore(t)
	pod := model.Pod{ID: "pod-terminal", PodUID: "pod-uid-terminal", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory}
	created, err := store.Admit(pod, refinementPlacement(), refinementCard(), refinementNowMillis)
	if err != nil {
		t.Fatalf("admit terminal lease: %v", err)
	}
	evidence := refinementEvidence(created.ID, pod.PodUID, refinementNowMillis+300)
	completed, replayed, err := store.CompleteWithOptions(created.ID, refinementNowMillis+400, lease.TransitionOptions{
		RequestID: "complete-terminal", Evidence: &evidence,
	})
	if err != nil || replayed || completed.State != model.LeaseReleased || completed.EndMillis != refinementNowMillis+400 {
		t.Fatalf("complete terminal lease = %+v replayed=%v err=%v", completed, replayed, err)
	}
	revision := store.Revision()
	if _, err := store.Activate(created.ID, refinementNowMillis+500); !errors.Is(err, lease.ErrInvalidTransition) {
		t.Fatalf("activate terminal err = %v, want ErrInvalidTransition", err)
	}
	if _, _, err := store.CompleteWithOptions(created.ID, refinementNowMillis+500, lease.TransitionOptions{
		RequestID: "complete-terminal-again", Evidence: &evidence,
	}); !errors.Is(err, lease.ErrInvalidTransition) {
		t.Fatalf("complete terminal err = %v, want ErrInvalidTransition", err)
	}
	if _, err := store.AbortWithEvidence(created.ID, refinementNowMillis+500, evidence); !errors.Is(err, lease.ErrInvalidTransition) {
		t.Fatalf("abort terminal err = %v, want ErrInvalidTransition", err)
	}
	if _, err := store.Unreserve(created.ID, refinementNowMillis+500); !errors.Is(err, lease.ErrInvalidTransition) {
		t.Fatalf("unreserve terminal err = %v, want ErrInvalidTransition", err)
	}
	if _, err := store.MarkActive(created.ID, refinementNowMillis+500); !errors.Is(err, lease.ErrInvalidTransition) {
		t.Fatalf("heartbeat terminal err = %v, want ErrInvalidTransition", err)
	}
	if _, _, err := store.BindWithOptions(created.ID, refinementNowMillis+500, lease.BindOptions{PodUID: pod.PodUID}); !errors.Is(err, lease.ErrInvalidTransition) {
		t.Fatalf("bind terminal err = %v, want ErrInvalidTransition", err)
	}
	if reclaimed, err := store.Reclaim(100000, 1); err != nil || len(reclaimed) != 0 {
		t.Fatalf("reclaim terminal = %+v err=%v, want none", reclaimed, err)
	}
	if store.Revision() != revision {
		t.Fatalf("rejected terminal actions changed revision to %d, want %d", store.Revision(), revision)
	}
	reopened, err := lease.OpenActiveStore(path)
	if err != nil {
		t.Fatalf("reopen terminal store: %v", err)
	}
	restored, ok := reopened.Manager().Get(created.ID)
	if !ok || restored.State != model.LeaseReleased || restored.EndMillis != refinementNowMillis+400 {
		t.Fatalf("reopened terminal lease = %+v ok=%v", restored, ok)
	}
	if _, err := reopened.Activate(created.ID, refinementNowMillis+600); !errors.Is(err, lease.ErrInvalidTransition) {
		t.Fatalf("reopened activate terminal err = %v, want ErrInvalidTransition", err)
	}

	manager := lease.NewActive()
	terminal := model.Lease{
		ID: "lease-9", PodID: pod.ID, PodUID: pod.PodUID,
		Placement: refinementPlacement(), State: model.LeaseReleased,
		StartMillis: refinementNowMillis, LastActiveMillis: refinementNowMillis,
		ActivationMillis: refinementNowMillis, EndMillis: refinementNowMillis + 400,
		Slices: pod.Slices, MemoryMiB: pod.MemoryMiB,
	}
	if err := manager.Restore([]model.Lease{terminal}); err != nil {
		t.Fatalf("restore terminal manager lease: %v", err)
	}
	restoredManagerLease, ok := manager.Get(terminal.ID)
	if !ok || restoredManagerLease.State != model.LeaseReleased {
		t.Fatalf("manager restored terminal lease = %+v ok=%v", restoredManagerLease, ok)
	}
	if _, ok := manager.Activate(terminal.ID, refinementNowMillis+700); ok {
		t.Fatal("manager activated a restored terminal lease")
	}
	if _, err := manager.ClaimWithEvidence(terminal.ID, []model.LeaseState{model.LeaseActive, model.LeasePending}, model.LeaseExpired, refinementNowMillis+700, evidence); !errors.Is(err, lease.ErrInvalidTransition) {
		t.Fatalf("manager terminal claim err = %v, want ErrInvalidTransition", err)
	}
}

func witnessIdentitySnapshotFreeLiveCapacity(t *testing.T) {
	snapshot := refinementSnapshotCard()
	live := model.Lease{
		ID: "lease-live-snapshot", PodID: "pod-live", PodUID: "pod-uid-live",
		Placement: refinementPlacement(), State: model.LeaseActive,
		StartMillis: 1000, ActivationMillis: 1000, LastActiveMillis: 1000,
		Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory,
	}
	effective := lease.EffectiveCard(snapshot, []model.Lease{live})
	if effective.UsedSlices < refinementRequestSlices || effective.MeasuredUsedSlices < refinementRequestSlices ||
		effective.DeclaredFreeMiB > refinementCardMemory-refinementRequestMemory ||
		effective.MeasuredFreeMiB > refinementCardMemory-refinementRequestMemory {
		t.Fatalf("effective card with pre-sample active lease = %+v, want at most %d MiB free",
			effective, refinementCardMemory-refinementRequestMemory)
	}
	terminal := live
	terminal.State = model.LeaseReleased
	terminal.EndMillis = refinementNowMillis
	released := lease.EffectiveCard(snapshot, []model.Lease{terminal})
	if released.UsedSlices != 0 || released.DeclaredFreeMiB != refinementCardMemory || released.MeasuredFreeMiB != refinementCardMemory {
		t.Fatalf("effective card with terminal lease = %+v, want full capacity", released)
	}

	handler, store := newRefinementHandler(t, snapshot)
	active := refinementReserveActiveLease(t, handler, "pod-snapshot", "pod-uid-snapshot", "snapshot-live")
	revision := store.Revision()
	recorder := refinementRequest(t, handler, http.MethodPost, "/reserve", admission.AdmitRequest{
		Pod:       protocol.Pod{ID: "pod-snapshot-second", PodUID: "pod-uid-snapshot-second", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory},
		CardID:    "card-a",
		Node:      "node-a",
		RequestID: "snapshot-second",
	}, refinementOwnerToken)
	if recorder.Code != http.StatusConflict {
		t.Fatalf("second reserve against full snapshot with live lease = %d %s, want 409", recorder.Code, recorder.Body.String())
	}
	if store.Revision() != revision {
		t.Fatalf("rejected snapshot reserve changed revision to %d, want %d", store.Revision(), revision)
	}
	assertRefinementLeaseConsequence(t, store, active.Lease.ID, model.LeaseActive)
}

func witnessIdentityDuplicateLiveOccupancy(t *testing.T) {
	store, _ := openRefinementActiveStore(t)
	firstPod := model.Pod{ID: "pod-live", PodUID: "pod-uid-live", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory}
	first, _, err := store.ReserveWithOptions(firstPod, refinementPlacement(), refinementCard(), refinementNowMillis, lease.CreateOptions{
		RequestID: "reserve-live", DeviceID: "node-a/gpu-0", PartitionID: "part-0",
		ClaimID: "ns/claim-live", ClaimUID: "claim-uid-live", AllocationID: "allocation-live",
	})
	if err != nil {
		t.Fatalf("first live reserve: %v", err)
	}
	revision := store.Revision()
	if _, _, err := store.ReserveWithOptions(firstPod, refinementPlacement(), refinementCard(), refinementNowMillis+100, lease.CreateOptions{
		RequestID: "reserve-live-pod",
	}); !errors.Is(err, lease.ErrConflict) {
		t.Fatalf("duplicate pod identity err = %v, want ErrConflict", err)
	}
	if _, _, err := store.ReserveWithOptions(model.Pod{ID: "pod-live-claim", PodUID: "pod-uid-live-claim", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory},
		refinementPlacement(), refinementCard(), refinementNowMillis+100, lease.CreateOptions{
			RequestID: "reserve-live-claim", DeviceID: "node-a/gpu-0", PartitionID: "part-0",
			ClaimID: "ns/claim-live", ClaimUID: "claim-uid-live", AllocationID: "allocation-live",
		}); !errors.Is(err, lease.ErrConflict) {
		t.Fatalf("duplicate claim/device/allocation identity err = %v, want ErrConflict", err)
	}
	if store.Revision() != revision {
		t.Fatalf("rejected duplicate changed revision to %d, want %d", store.Revision(), revision)
	}
	leases := store.Manager().List()
	if len(leases) != 1 || leases[0].ID != first.ID || leases[0].State != model.LeasePending {
		t.Fatalf("leases after duplicate attempts = %+v", leases)
	}
}

func witnessEvidenceContract(t *testing.T) {
	store, _ := openRefinementActiveStore(t)

	unbound := model.Pod{ID: "pod-unbound", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory}
	expiredLease, _, err := store.ReserveWithOptions(unbound, refinementPlacement(), refinementCard(), refinementNowMillis, lease.CreateOptions{RequestID: "reserve-unbound"})
	if err != nil {
		t.Fatalf("reserve unbound pending: %v", err)
	}
	reclaimed, err := store.Reclaim(100000, 1)
	if err != nil || len(reclaimed) != 1 || reclaimed[0].ID != expiredLease.ID || reclaimed[0].State != model.LeaseExpired {
		t.Fatalf("reclaim unbound pending = %+v err=%v", reclaimed, err)
	}

	bound := model.Pod{ID: "pod-bound", PodUID: "pod-uid-bound", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory}
	pending, _, err := store.ReserveWithOptions(bound, refinementPlacement(), refinementCard(), refinementNowMillis, lease.CreateOptions{RequestID: "reserve-bound"})
	if err != nil {
		t.Fatalf("reserve bound pending: %v", err)
	}
	if reclaimed, err := store.Reclaim(200000, 1); err != nil || len(reclaimed) != 0 {
		t.Fatalf("reclaim bound pending = %+v err=%v, want none", reclaimed, err)
	}
	aborted, err := store.AbortWithEvidence(pending.ID, refinementNowMillis+300, refinementEvidence(pending.ID, bound.PodUID, refinementNowMillis+200))
	if err != nil || aborted.State != model.LeaseFailed {
		t.Fatalf("abort bound pending with evidence = %+v err=%v", aborted, err)
	}

	activePod := model.Pod{ID: "pod-active", PodUID: "pod-uid-active", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory}
	active, err := store.Admit(activePod, refinementPlacement(), refinementCard(), refinementNowMillis)
	if err != nil {
		t.Fatalf("admit active lease: %v", err)
	}
	evidence := refinementEvidence(active.ID, activePod.PodUID, refinementNowMillis+300)
	released, replayed, err := store.CompleteWithOptions(active.ID, refinementNowMillis+400, lease.TransitionOptions{
		RequestID: "complete-contract-evidence", Evidence: &evidence,
	})
	if err != nil || replayed || released.State != model.LeaseReleased || released.EndMillis != refinementNowMillis+400 {
		t.Fatalf("complete contract evidence = %+v replayed=%v err=%v", released, replayed, err)
	}
	stored, ok := store.TerminalEvidenceFor(active.ID)
	if !ok || stored != evidence {
		t.Fatalf("stored contract evidence = %+v ok=%v, want %+v", stored, ok, evidence)
	}
	effective := lease.EffectiveCard(refinementSnapshotCard(), store.Manager().List())
	if effective.UsedSlices != 0 || effective.MeasuredFreeMiB != refinementCardMemory {
		t.Fatalf("effective card after contract terminal = %+v, want full capacity", effective)
	}
}

func witnessEvidenceTimerActive(t *testing.T) {
	manager := lease.NewActive()
	pod := model.Pod{ID: "pod-active-timer", PodUID: "pod-uid-active-timer", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory}
	acquired := manager.Acquire(pod, refinementPlacement(), refinementNowMillis)
	if acquired.ID == "" {
		t.Fatal("acquire active lease failed")
	}
	if reclaimed := manager.Reclaim(200000, 1); len(reclaimed) != 0 {
		t.Fatalf("manager reclaimed active lease: %+v", reclaimed)
	}
	current, ok := manager.Get(acquired.ID)
	if !ok || current.State != model.LeaseActive || current.EndMillis != 0 {
		t.Fatalf("manager active lease after reclaim = %+v ok=%v", current, ok)
	}

	legacy := lease.New()
	legacyActive := legacy.Acquire(pod, refinementPlacement(), refinementNowMillis)
	if reclaimed := legacy.ReclaimWithOptions(200000, 1, lease.ReclaimOptions{SkipActive: true}); len(reclaimed) != 0 {
		t.Fatalf("reclaim with SkipActive expired active lease: %+v", reclaimed)
	}
	if current, ok := legacy.Get(legacyActive.ID); !ok || current.State != model.LeaseActive {
		t.Fatalf("legacy active lease after skip-active reclaim = %+v ok=%v", current, ok)
	}

	store, _ := openRefinementActiveStore(t)
	created, err := store.Admit(pod, refinementPlacement(), refinementCard(), refinementNowMillis)
	if err != nil {
		t.Fatalf("admit active timer lease: %v", err)
	}
	revision := store.Revision()
	if reclaimed, err := store.Reclaim(200000, 1); err != nil || len(reclaimed) != 0 {
		t.Fatalf("store reclaim active = %+v err=%v, want none", reclaimed, err)
	}
	if store.Revision() != revision {
		t.Fatalf("reclaim active changed revision to %d, want %d", store.Revision(), revision)
	}
	assertRefinementLeaseConsequence(t, store, created.ID, model.LeaseActive)
}

func witnessEvidenceTimerBoundPending(t *testing.T) {
	cases := []struct {
		name      string
		pod       model.Pod
		options   lease.CreateOptions
		protected bool
	}{
		{
			name:      "bound pod UID",
			pod:       model.Pod{ID: "pod-bound-uid", PodUID: "pod-uid-bound-uid", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory},
			protected: true,
		},
		{
			name:      "bound claim identity",
			pod:       model.Pod{ID: "pod-bound-claim", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory},
			options:   lease.CreateOptions{ClaimID: "ns/claim-bound"},
			protected: true,
		},
		{
			name:      "bound device identity",
			pod:       model.Pod{ID: "pod-bound-device", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory},
			options:   lease.CreateOptions{DeviceID: "node-a/gpu-0"},
			protected: true,
		},
		{
			name:      "unbound pending control",
			pod:       model.Pod{ID: "pod-unbound-control", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory},
			protected: false,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			store, _ := openRefinementActiveStore(t)
			created, _, err := store.ReserveWithOptions(testCase.pod, refinementPlacement(), refinementCard(), refinementNowMillis, testCase.options)
			if err != nil {
				t.Fatalf("reserve pending: %v", err)
			}
			revision := store.Revision()
			reclaimed, err := store.Reclaim(100000, 1)
			if err != nil {
				t.Fatalf("store reclaim: %v", err)
			}
			if testCase.protected {
				if len(reclaimed) != 0 || store.Revision() != revision {
					t.Fatalf("reclaim expired protected pending = %+v revision=%d", reclaimed, store.Revision())
				}
				assertRefinementLeaseConsequence(t, store, created.ID, model.LeasePending)
				current, _ := store.Manager().Get(created.ID)
				if current.EndMillis != 0 {
					t.Fatalf("protected pending lease end = %d, want 0", current.EndMillis)
				}
				return
			}
			if len(reclaimed) != 1 || reclaimed[0].ID != created.ID || reclaimed[0].State != model.LeaseExpired {
				t.Fatalf("unbound pending reclaim = %+v, want expired lease", reclaimed)
			}
			assertRefinementLeaseConsequence(t, store, created.ID, model.LeaseExpired)
		})
	}
}

func witnessEvidenceUnboundActive(t *testing.T) {
	store, _ := openRefinementActiveStore(t)
	revision := store.Revision()
	if _, err := store.Admit(model.Pod{ID: "pod-no-uid", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory},
		refinementPlacement(), refinementCard(), refinementNowMillis); !errors.Is(err, lease.ErrPodUIDRequired) {
		t.Fatalf("active admit without pod UID err = %v, want ErrPodUIDRequired", err)
	}
	if store.Revision() != revision {
		t.Fatalf("rejected active admit changed revision to %d, want %d", store.Revision(), revision)
	}
	pending, _, err := store.ReserveWithOptions(model.Pod{ID: "pod-unbound-pending", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory},
		refinementPlacement(), refinementCard(), refinementNowMillis, lease.CreateOptions{RequestID: "reserve-unbound-pending"})
	if err != nil {
		t.Fatalf("reserve unbound pending: %v", err)
	}
	if _, err := store.Activate(pending.ID, refinementNowMillis+100); !errors.Is(err, lease.ErrPodUIDRequired) {
		t.Fatalf("activate unbound pending err = %v, want ErrPodUIDRequired", err)
	}
	assertRefinementLeaseConsequence(t, store, pending.ID, model.LeasePending)

	handler, handlerStore := newRefinementHandler(t, refinementCard())
	handlerRevision := handlerStore.Revision()
	recorder := refinementRequest(t, handler, http.MethodPost, "/admit", admission.AdmitRequest{
		Pod:       protocol.Pod{ID: "pod-admit-no-uid", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory},
		CardID:    "card-a",
		Node:      "node-a",
		RequestID: "admit-no-uid",
	}, refinementOwnerToken)
	if recorder.Code != http.StatusBadRequest || !strings.Contains(recorder.Body.String(), "pod_uid") {
		t.Fatalf("active admit without pod_uid = %d %s, want 400 pod_uid", recorder.Code, recorder.Body.String())
	}
	if handlerStore.Revision() != handlerRevision {
		t.Fatalf("rejected HTTP admit changed revision to %d, want %d", handlerStore.Revision(), handlerRevision)
	}
	reserved := refinementRequest(t, handler, http.MethodPost, "/reserve", admission.AdmitRequest{
		Pod:       protocol.Pod{ID: "pod-http-unbound", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory},
		CardID:    "card-a",
		Node:      "node-a",
		RequestID: "reserve-http-unbound",
	}, refinementOwnerToken)
	if reserved.Code != http.StatusOK {
		t.Fatalf("reserve unbound HTTP lease = %d %s", reserved.Code, reserved.Body.String())
	}
	reservedLease := refinementDecodeLease(t, reserved)
	activationRevision := handlerStore.Revision()
	activate := refinementRequest(t, handler, http.MethodPost, "/activate", admission.LeaseIDRequest{
		LeaseID: reservedLease.Lease.ID, RequestID: "activate-unbound",
	}, refinementOwnerToken)
	if activate.Code != http.StatusConflict || !strings.Contains(activate.Body.String(), "pod_uid") {
		t.Fatalf("activate unbound HTTP lease = %d %s, want 409 pod_uid", activate.Code, activate.Body.String())
	}
	if handlerStore.Revision() != activationRevision {
		t.Fatalf("rejected HTTP activation changed revision to %d, want %d", handlerStore.Revision(), activationRevision)
	}

	activeStore, _ := openRefinementActiveStore(t)
	boundPod := model.Pod{ID: "pod-bound-identity", PodUID: "pod-uid-bound-identity", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory}
	active, err := activeStore.Admit(boundPod, refinementPlacement(), refinementCard(), refinementNowMillis)
	if err != nil {
		t.Fatalf("admit bound active lease: %v", err)
	}
	missingUID := refinementEvidence(active.ID, "", refinementNowMillis+100)
	if _, err := activeStore.CompleteWithEvidence(active.ID, refinementNowMillis+200, missingUID); !errors.Is(err, lease.ErrInvalidTerminalEvidence) {
		t.Fatalf("complete active lease with empty evidence pod_uid err = %v, want ErrInvalidTerminalEvidence", err)
	}
	assertRefinementLeaseConsequence(t, activeStore, active.ID, model.LeaseActive)
}

func witnessEvidenceIncomplete(t *testing.T) {
	store, _ := openRefinementActiveStore(t)
	pod := model.Pod{ID: "pod-incomplete", PodUID: "pod-uid-incomplete", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory}
	active, err := store.Admit(pod, refinementPlacement(), refinementCard(), refinementNowMillis)
	if err != nil {
		t.Fatalf("admit incomplete lease: %v", err)
	}
	revision := store.Revision()
	if _, err := store.Complete(active.ID, refinementNowMillis+400); !errors.Is(err, lease.ErrTerminalEvidenceRequired) {
		t.Fatalf("complete without evidence err = %v, want ErrTerminalEvidenceRequired", err)
	}
	valid := refinementEvidence(active.ID, pod.PodUID, refinementNowMillis+300)
	partials := []lease.TerminalEvidence{
		{ObservedAtMillis: refinementNowMillis + 300, LeaseID: active.ID, PodUID: pod.PodUID, CardID: "card-a", Node: "node-a"},
		{PodGone: true, ObservedAtMillis: refinementNowMillis + 300, LeaseID: active.ID, PodUID: pod.PodUID, CardID: "card-a", Node: "node-a"},
		{DeviceReleased: true, ObservedAtMillis: refinementNowMillis + 300, LeaseID: active.ID, PodUID: pod.PodUID, CardID: "card-a", Node: "node-a"},
	}
	for _, partial := range partials {
		if _, err := store.CompleteWithEvidence(active.ID, refinementNowMillis+400, partial); !errors.Is(err, lease.ErrTerminalEvidenceRequired) {
			t.Fatalf("complete with partial evidence %+v err = %v, want ErrTerminalEvidenceRequired", partial, err)
		}
	}
	if store.Revision() != revision {
		t.Fatalf("rejected incomplete evidence changed revision to %d, want %d", store.Revision(), revision)
	}
	assertRefinementLeaseConsequence(t, store, active.ID, model.LeaseActive)
	if _, err := store.CompleteWithEvidence(active.ID, refinementNowMillis+400, valid); err != nil {
		t.Fatalf("complete with complete evidence: %v", err)
	}
	// Pending leases bound to an identity also need complete evidence; an
	// unbound pending lease remains abortable without evidence.
	boundPending, _, err := store.ReserveWithOptions(
		model.Pod{ID: "pod-bound-pending", PodUID: "pod-uid-bound-pending", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory},
		refinementPlacement(), refinementCard(), refinementNowMillis+500,
		lease.CreateOptions{RequestID: "reserve-bound-pending-evidence"},
	)
	if err != nil {
		t.Fatalf("reserve bound pending: %v", err)
	}
	boundRevision := store.Revision()
	partialPending := refinementEvidence(boundPending.ID, boundPending.PodUID, refinementNowMillis+600)
	partialPending.DeviceReleased = false
	if _, err := store.AbortWithEvidence(boundPending.ID, refinementNowMillis+700, partialPending); !errors.Is(err, lease.ErrTerminalEvidenceRequired) {
		t.Fatalf("abort bound pending with partial evidence err = %v, want ErrTerminalEvidenceRequired", err)
	}
	if store.Revision() != boundRevision {
		t.Fatalf("rejected pending abort changed revision to %d, want %d", store.Revision(), boundRevision)
	}

	handler, handlerStore := newRefinementHandler(t, refinementCard())
	activeHTTP := refinementReserveActiveLease(t, handler, "pod-http-incomplete", "pod-uid-http-incomplete", "incomplete")
	httpRevision := handlerStore.Revision()
	missingRecorder := refinementRequest(t, handler, http.MethodPost, "/complete", admission.LeaseIDRequest{
		LeaseID: activeHTTP.Lease.ID, RequestID: "complete-http-missing",
	}, refinementObserverToken)
	if missingRecorder.Code != http.StatusConflict {
		t.Fatalf("HTTP complete without evidence = %d %s, want 409", missingRecorder.Code, missingRecorder.Body.String())
	}
	if body := refinementDecodeError(t, missingRecorder); body.Code != admission.ErrorCodeTerminalEvidenceRequired {
		t.Fatalf("HTTP missing evidence code = %q, want %q", body.Code, admission.ErrorCodeTerminalEvidenceRequired)
	}
	partialHTTP := refinementEvidence(activeHTTP.Lease.ID, "pod-uid-http-incomplete", refinementNowMillis)
	partialHTTP.PodGone = true
	partialHTTP.DeviceReleased = false
	partialRecorder := refinementRequest(t, handler, http.MethodPost, "/complete", admission.LeaseIDRequest{
		LeaseID: activeHTTP.Lease.ID, RequestID: "complete-http-partial", TerminalEvidence: &partialHTTP,
	}, refinementObserverToken)
	if partialRecorder.Code != http.StatusConflict {
		t.Fatalf("HTTP complete with partial evidence = %d %s, want 409", partialRecorder.Code, partialRecorder.Body.String())
	}
	if body := refinementDecodeError(t, partialRecorder); body.Code != admission.ErrorCodeTerminalEvidenceRequired {
		t.Fatalf("HTTP partial evidence code = %q, want %q", body.Code, admission.ErrorCodeTerminalEvidenceRequired)
	}
	if handlerStore.Revision() != httpRevision {
		t.Fatalf("rejected HTTP completion changed revision to %d, want %d", handlerStore.Revision(), httpRevision)
	}
}

func refinementDecodeError(t *testing.T, recorder *httptest.ResponseRecorder) admission.ErrorResponse {
	t.Helper()
	var body admission.ErrorResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode error response %q: %v", recorder.Body.String(), err)
	}
	return body
}

func witnessEvidenceWrongIdentity(t *testing.T) {
	store, _ := openRefinementActiveStore(t)
	pod := model.Pod{ID: "pod-identity", PodUID: "pod-uid-identity", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory}
	options := lease.CreateOptions{
		RequestID: "reserve-wrong-identity", DeviceID: "node-a/gpu-0", PartitionID: "part-0",
		ClaimID: "ns/claim-identity", ClaimUID: "claim-uid-identity", AllocationID: "allocation-identity",
	}
	created, _, err := store.ReserveWithOptions(pod, refinementPlacement(), refinementCard(), refinementNowMillis, options)
	if err != nil {
		t.Fatalf("reserve identity lease: %v", err)
	}
	if _, err := store.Activate(created.ID, refinementNowMillis+200); err != nil {
		t.Fatalf("activate identity lease: %v", err)
	}
	valid := refinementEvidence(created.ID, pod.PodUID, refinementNowMillis+300)
	valid.DeviceID = options.DeviceID
	valid.PartitionID = options.PartitionID
	valid.ClaimUID = options.ClaimUID
	revision := store.Revision()
	cases := []struct {
		name   string
		mutate func(*lease.TerminalEvidence)
	}{
		{name: "lease", mutate: func(evidence *lease.TerminalEvidence) { evidence.LeaseID = "lease-other" }},
		{name: "pod", mutate: func(evidence *lease.TerminalEvidence) { evidence.PodUID = "pod-uid-other" }},
		{name: "card", mutate: func(evidence *lease.TerminalEvidence) { evidence.CardID = "card-other" }},
		{name: "node", mutate: func(evidence *lease.TerminalEvidence) { evidence.Node = "node-other" }},
		{name: "device", mutate: func(evidence *lease.TerminalEvidence) { evidence.DeviceID = "node-a/gpu-9" }},
		{name: "partition", mutate: func(evidence *lease.TerminalEvidence) { evidence.PartitionID = "part-9" }},
		{name: "claim", mutate: func(evidence *lease.TerminalEvidence) { evidence.ClaimUID = "claim-uid-other" }},
	}
	for _, testCase := range cases {
		evidence := valid
		testCase.mutate(&evidence)
		if _, err := store.CompleteWithEvidence(created.ID, refinementNowMillis+400, evidence); !errors.Is(err, lease.ErrInvalidTerminalEvidence) {
			t.Fatalf("wrong %s evidence err = %v, want ErrInvalidTerminalEvidence", testCase.name, err)
		}
	}
	if store.Revision() != revision {
		t.Fatalf("wrong identity evidence changed revision to %d, want %d", store.Revision(), revision)
	}
	assertRefinementLeaseConsequence(t, store, created.ID, model.LeaseActive)
	if _, ok := store.TerminalEvidenceFor(created.ID); ok {
		t.Fatal("wrong identity evidence was stored")
	}
	if _, err := store.CompleteWithEvidence(created.ID, refinementNowMillis+400, valid); err != nil {
		t.Fatalf("valid identity evidence rejected: %v", err)
	}

	handler, handlerStore := newRefinementHandler(t, refinementCard())
	active := refinementReserveActiveLease(t, handler, "pod-http-identity", "pod-uid-http-identity", "wrong-identity")
	base := refinementEvidence(active.Lease.ID, "pod-uid-http-identity", refinementNowMillis)
	httpRevision := handlerStore.Revision()
	httpCases := []struct {
		name   string
		mutate func(*lease.TerminalEvidence)
	}{
		{name: "lease", mutate: func(evidence *lease.TerminalEvidence) { evidence.LeaseID = "lease-other" }},
		{name: "pod", mutate: func(evidence *lease.TerminalEvidence) { evidence.PodUID = "pod-uid-other" }},
		{name: "card", mutate: func(evidence *lease.TerminalEvidence) { evidence.CardID = "card-other" }},
		{name: "node", mutate: func(evidence *lease.TerminalEvidence) { evidence.Node = "node-other" }},
	}
	for _, testCase := range httpCases {
		evidence := base
		testCase.mutate(&evidence)
		recorder := refinementRequest(t, handler, http.MethodPost, "/complete", admission.LeaseIDRequest{
			LeaseID: active.Lease.ID, RequestID: "complete-wrong-" + testCase.name, TerminalEvidence: &evidence,
		}, refinementObserverToken)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("HTTP wrong %s evidence = %d %s, want 400", testCase.name, recorder.Code, recorder.Body.String())
		}
		if body := refinementDecodeError(t, recorder); body.Code != admission.ErrorCodeInvalidTerminalEvidence {
			t.Fatalf("HTTP wrong %s evidence code = %q", testCase.name, body.Code)
		}
	}
	if handlerStore.Revision() != httpRevision {
		t.Fatalf("rejected HTTP wrong identity changed revision to %d, want %d", handlerStore.Revision(), httpRevision)
	}
	assertRefinementLeaseConsequence(t, handlerStore, active.Lease.ID, model.LeaseActive)
}

func witnessEvidenceUnauthorizedObserver(t *testing.T) {
	if err := admission.ValidateActiveCallers([]admission.Caller{
		{Name: "owner", Token: refinementOwnerToken},
		{Name: "observer", Token: refinementObserverToken, EvidenceObserver: true},
	}); err != nil {
		t.Fatalf("valid active callers rejected: %v", err)
	}
	if err := admission.ValidateActiveCallers([]admission.Caller{{Name: "owner", Token: refinementOwnerToken}}); err == nil || !strings.Contains(err.Error(), "evidence_observer") {
		t.Fatalf("active callers without observer err = %v, want evidence_observer requirement", err)
	}
	if err := admission.ValidateActiveCallers([]admission.Caller{
		{Name: "observer", Token: refinementObserverToken, EvidenceObserver: true},
	}); err == nil || !strings.Contains(err.Error(), "creator") {
		t.Fatalf("active callers without creator err = %v, want creator requirement", err)
	}

	handler, store := newRefinementHandler(t, refinementCard())
	active := refinementReserveActiveLease(t, handler, "pod-observer", "pod-uid-observer", "observer")
	evidence := refinementEvidence(active.Lease.ID, "pod-uid-observer", refinementNowMillis)
	revision := store.Revision()
	ownerComplete := refinementRequest(t, handler, http.MethodPost, "/complete", admission.LeaseIDRequest{
		LeaseID: active.Lease.ID, RequestID: "complete-owner", TerminalEvidence: &evidence,
	}, refinementOwnerToken)
	if ownerComplete.Code != http.StatusForbidden {
		t.Fatalf("owner-attested complete = %d %s, want 403", ownerComplete.Code, ownerComplete.Body.String())
	}
	if store.Revision() != revision {
		t.Fatalf("owner-attested complete changed revision to %d, want %d", store.Revision(), revision)
	}
	if _, ok := store.TerminalEvidenceFor(active.Lease.ID); ok {
		t.Fatal("owner-attested evidence was stored")
	}

	observerCreate := refinementRequest(t, handler, http.MethodPost, "/reserve", admission.AdmitRequest{
		Pod:       protocol.Pod{ID: "pod-observer-route", PodUID: "pod-uid-observer-route", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory},
		CardID:    "card-a",
		Node:      "node-a",
		RequestID: "observer-reserve",
	}, refinementObserverToken)
	if observerCreate.Code != http.StatusForbidden {
		t.Fatalf("observer reserve = %d %s, want 403", observerCreate.Code, observerCreate.Body.String())
	}
	observerStatus := refinementRequest(t, handler, http.MethodGet, "/status", nil, refinementObserverToken)
	if observerStatus.Code != http.StatusForbidden {
		t.Fatalf("observer status = %d %s, want 403", observerStatus.Code, observerStatus.Body.String())
	}
	if store.Revision() != revision {
		t.Fatalf("observer route denials changed revision to %d, want %d", store.Revision(), revision)
	}

	spoofed := evidence
	spoofed.ObservedBy = "owner"
	spoofRecorder := refinementRequest(t, handler, http.MethodPost, "/complete", admission.LeaseIDRequest{
		LeaseID: active.Lease.ID, RequestID: "complete-spoof", TerminalEvidence: &spoofed,
	}, refinementObserverToken)
	if spoofRecorder.Code != http.StatusForbidden || !strings.Contains(spoofRecorder.Body.String(), "observed_by") {
		t.Fatalf("spoofed observed_by complete = %d %s, want 403", spoofRecorder.Code, spoofRecorder.Body.String())
	}
	if store.Revision() != revision {
		t.Fatalf("spoofed complete changed revision to %d, want %d", store.Revision(), revision)
	}

	accepted := refinementRequest(t, handler, http.MethodPost, "/complete", admission.LeaseIDRequest{
		LeaseID: active.Lease.ID, RequestID: "complete-observer", TerminalEvidence: &evidence,
	}, refinementObserverToken)
	if accepted.Code != http.StatusOK {
		t.Fatalf("observer complete = %d %s, want 200", accepted.Code, accepted.Body.String())
	}
	completed := refinementDecodeLease(t, accepted)
	if completed.Lease.State != string(model.LeaseReleased) {
		t.Fatalf("observer completed lease = %+v, want released", completed.Lease)
	}
	stored, ok := store.TerminalEvidenceFor(active.Lease.ID)
	if !ok || stored.ObservedBy != "observer" {
		t.Fatalf("stored observer evidence = %+v ok=%v, want observed_by=observer", stored, ok)
	}
}

func witnessEvidenceInvalidTimestamp(t *testing.T) {
	store, _ := openRefinementActiveStore(t)
	pod := model.Pod{ID: "pod-timestamp", PodUID: "pod-uid-timestamp", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory}
	created, _, err := store.ReserveWithOptions(pod, refinementPlacement(), refinementCard(), refinementNowMillis, lease.CreateOptions{RequestID: "reserve-timestamp"})
	if err != nil {
		t.Fatalf("reserve timestamp lease: %v", err)
	}
	if _, err := store.Activate(created.ID, refinementNowMillis+200); err != nil {
		t.Fatalf("activate timestamp lease: %v", err)
	}
	valid := refinementEvidence(created.ID, pod.PodUID, refinementNowMillis+300)
	revision := store.Revision()
	for _, testCase := range []struct {
		name           string
		podGone        int64
		deviceReleased int64
	}{
		{name: "negative", podGone: -1, deviceReleased: refinementNowMillis + 300},
		{name: "before activation", podGone: refinementNowMillis + 199, deviceReleased: refinementNowMillis + 300},
		{name: "device release before pod gone", podGone: refinementNowMillis + 300, deviceReleased: refinementNowMillis + 299},
		{name: "future", podGone: refinementNowMillis + 300, deviceReleased: refinementNowMillis + 401},
	} {
		evidence := valid
		evidence.PodGoneAtMillis = testCase.podGone
		evidence.DeviceReleasedAtMillis = testCase.deviceReleased
		if _, err := store.CompleteWithEvidence(created.ID, refinementNowMillis+400, evidence); !errors.Is(err, lease.ErrInvalidTerminalEvidence) {
			t.Fatalf("%s timestamp err = %v, want ErrInvalidTerminalEvidence", testCase.name, err)
		}
	}
	if store.Revision() != revision {
		t.Fatalf("invalid timestamp evidence changed revision to %d, want %d", store.Revision(), revision)
	}
	assertRefinementLeaseConsequence(t, store, created.ID, model.LeaseActive)

	pendingStore, _ := openRefinementActiveStore(t)
	pending, _, err := pendingStore.ReserveWithOptions(
		model.Pod{ID: "pod-timestamp-pending", PodUID: "pod-uid-timestamp-pending", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory},
		refinementPlacement(), refinementCard(), refinementNowMillis,
		lease.CreateOptions{RequestID: "reserve-timestamp-pending"},
	)
	if err != nil {
		t.Fatalf("reserve pending timestamp lease: %v", err)
	}
	pendingEvidence := refinementEvidence(pending.ID, pending.PodUID, refinementNowMillis+100)
	if _, err := pendingStore.AbortWithEvidence(pending.ID, refinementNowMillis+50, pendingEvidence); !errors.Is(err, lease.ErrInvalidTerminalEvidence) {
		t.Fatalf("pending future evidence err = %v, want ErrInvalidTerminalEvidence", err)
	}

	handler, handlerStore := newRefinementHandler(t, refinementCard())
	active := refinementReserveActiveLease(t, handler, "pod-http-timestamp", "pod-uid-http-timestamp", "timestamp")
	httpBase := refinementEvidence(active.Lease.ID, "pod-uid-http-timestamp", refinementNowMillis)
	httpRevision := handlerStore.Revision()
	for _, testCase := range []struct {
		name           string
		podGone        int64
		deviceReleased int64
	}{
		{name: "negative", podGone: -1, deviceReleased: refinementNowMillis},
		{name: "before activation", podGone: refinementNowMillis - 1, deviceReleased: refinementNowMillis},
		{name: "device release before pod gone", podGone: refinementNowMillis, deviceReleased: refinementNowMillis - 1},
		{name: "future", podGone: refinementNowMillis, deviceReleased: refinementNowMillis + 1},
	} {
		evidence := httpBase
		evidence.PodGoneAtMillis = testCase.podGone
		evidence.DeviceReleasedAtMillis = testCase.deviceReleased
		recorder := refinementRequest(t, handler, http.MethodPost, "/complete", admission.LeaseIDRequest{
			LeaseID: active.Lease.ID, RequestID: "complete-timestamp-" + strings.ReplaceAll(testCase.name, " ", "-"), TerminalEvidence: &evidence,
		}, refinementObserverToken)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("HTTP %s timestamp = %d %s, want 400", testCase.name, recorder.Code, recorder.Body.String())
		}
		if body := refinementDecodeError(t, recorder); body.Code != admission.ErrorCodeInvalidTerminalEvidence {
			t.Fatalf("HTTP %s timestamp code = %q", testCase.name, body.Code)
		}
	}
	if handlerStore.Revision() != httpRevision {
		t.Fatalf("invalid HTTP timestamp changed revision to %d, want %d", handlerStore.Revision(), httpRevision)
	}

	journalPath := filepath.Join(t.TempDir(), "leases.json")
	terminalLease := model.Lease{
		ID: "lease-1", PodID: "pod-stored", PodUID: "pod-uid-stored",
		Placement: refinementPlacement(), State: model.LeaseReleased,
		StartMillis: refinementNowMillis, PodBoundMillis: refinementNowMillis,
		ActivationMillis: refinementNowMillis, LastActiveMillis: refinementNowMillis,
		EndMillis: refinementNowMillis + 400, Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory,
	}
	invalidEvidence := refinementEvidence(terminalLease.ID, terminalLease.PodUID, refinementNowMillis+500)
	journalBytes, err := json.Marshal(map[string]any{
		"version":                   1,
		"revision":                  1,
		"next_seq":                  1,
		"leases":                    []model.Lease{terminalLease},
		"terminal_evidence":         map[string]lease.TerminalEvidence{terminalLease.ID: invalidEvidence},
		"require_terminal_evidence": true,
		"active_policy":             true,
	})
	if err != nil {
		t.Fatalf("marshal invalid evidence journal: %v", err)
	}
	if err := os.WriteFile(journalPath, journalBytes, 0o600); err != nil {
		t.Fatalf("write invalid evidence journal: %v", err)
	}
	if _, err := lease.OpenActiveStore(journalPath); err == nil || !strings.Contains(err.Error(), "after terminal end") {
		t.Fatalf("OpenActiveStore accepted stored evidence after terminal end: %v", err)
	}
}

func witnessEvidenceDoubleReturn(t *testing.T) {
	store, _ := openRefinementActiveStore(t)
	pod := model.Pod{ID: "pod-return-once", PodUID: "pod-uid-return-once", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory}
	active, err := store.Admit(pod, refinementPlacement(), refinementCard(), refinementNowMillis)
	if err != nil {
		t.Fatalf("admit return-once lease: %v", err)
	}
	evidence := refinementEvidence(active.ID, pod.PodUID, refinementNowMillis+300)
	options := lease.TransitionOptions{RequestID: "complete-return-once", Evidence: &evidence}
	completed, replayed, err := store.CompleteWithOptions(active.ID, refinementNowMillis+400, options)
	if err != nil || replayed || completed.State != model.LeaseReleased || completed.EndMillis != refinementNowMillis+400 {
		t.Fatalf("first complete = %+v replayed=%v err=%v", completed, replayed, err)
	}
	revision := store.Revision()
	again, replayed, err := store.CompleteWithOptions(active.ID, refinementNowMillis+500, options)
	if err != nil || !replayed || again.EndMillis != completed.EndMillis || store.Revision() != revision {
		t.Fatalf("replayed complete = %+v replayed=%v revision=%d err=%v", again, replayed, store.Revision(), err)
	}
	if _, _, err := store.CompleteWithOptions(active.ID, refinementNowMillis+500, lease.TransitionOptions{
		RequestID: "complete-return-once-again", Evidence: &evidence,
	}); !errors.Is(err, lease.ErrInvalidTransition) {
		t.Fatalf("second terminal completion err = %v, want ErrInvalidTransition", err)
	}
	if _, err := store.AbortWithEvidence(active.ID, refinementNowMillis+500, evidence); !errors.Is(err, lease.ErrInvalidTransition) {
		t.Fatalf("terminal abort err = %v, want ErrInvalidTransition", err)
	}
	if store.Revision() != revision {
		t.Fatalf("duplicate terminal actions changed revision to %d, want %d", store.Revision(), revision)
	}
	snapshot := store.Manager().TerminalEvidenceSnapshot()
	if len(snapshot) != 1 || snapshot[active.ID] != evidence {
		t.Fatalf("terminal evidence snapshot = %+v, want one record", snapshot)
	}
	if reclaimed, err := store.Reclaim(100000, 1); err != nil || len(reclaimed) != 0 {
		t.Fatalf("terminal reclaim = %+v err=%v, want none", reclaimed, err)
	}
	effective := lease.EffectiveCard(refinementSnapshotCard(), store.Manager().List())
	if effective.UsedSlices != 0 || effective.MeasuredFreeMiB != refinementCardMemory {
		t.Fatalf("effective card after terminal = %+v, want full capacity", effective)
	}

	nextPod := model.Pod{ID: "pod-return-next", PodUID: "pod-uid-return-next", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory}
	if _, _, err := store.ReserveWithOptions(nextPod, refinementPlacement(), refinementCard(), refinementNowMillis+600,
		lease.CreateOptions{RequestID: "reserve-return-next"}); err != nil {
		t.Fatalf("reserve after capacity return: %v", err)
	}
	if _, _, err := store.ReserveWithOptions(
		model.Pod{ID: "pod-return-third", PodUID: "pod-uid-return-third", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory},
		refinementPlacement(), refinementCard(), refinementNowMillis+700,
		lease.CreateOptions{RequestID: "reserve-return-third"},
	); !errors.Is(err, lease.ErrConflict) {
		t.Fatalf("reserve beyond returned capacity err = %v, want ErrConflict", err)
	}

	handler, handlerStore := newRefinementHandler(t, refinementCard())
	httpActive := refinementReserveActiveLease(t, handler, "pod-http-return", "pod-uid-http-return", "http-return")
	httpEvidence := refinementEvidence(httpActive.Lease.ID, "pod-uid-http-return", refinementNowMillis)
	first := refinementRequest(t, handler, http.MethodPost, "/complete", admission.LeaseIDRequest{
		LeaseID: httpActive.Lease.ID, RequestID: "complete-http-once", TerminalEvidence: &httpEvidence,
	}, refinementObserverToken)
	if first.Code != http.StatusOK {
		t.Fatalf("HTTP first complete = %d %s", first.Code, first.Body.String())
	}
	httpRevision := handlerStore.Revision()
	duplicate := refinementRequest(t, handler, http.MethodPost, "/complete", admission.LeaseIDRequest{
		LeaseID: httpActive.Lease.ID, RequestID: "complete-http-twice", TerminalEvidence: &httpEvidence,
	}, refinementObserverToken)
	if duplicate.Code != http.StatusConflict {
		t.Fatalf("HTTP duplicate complete = %d %s, want 409", duplicate.Code, duplicate.Body.String())
	}
	if handlerStore.Revision() != httpRevision {
		t.Fatalf("HTTP duplicate complete changed revision to %d, want %d", handlerStore.Revision(), httpRevision)
	}
}

func witnessEvidenceTerminalResurrection(t *testing.T) {
	store, path := openRefinementActiveStore(t)
	pod := model.Pod{ID: "pod-evidence-resurrect", PodUID: "pod-uid-evidence-resurrect", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory}
	active, err := store.Admit(pod, refinementPlacement(), refinementCard(), refinementNowMillis)
	if err != nil {
		t.Fatalf("admit resurrection lease: %v", err)
	}
	evidence := refinementEvidence(active.ID, pod.PodUID, refinementNowMillis+300)
	completed, replayed, err := store.CompleteWithOptions(active.ID, refinementNowMillis+400, lease.TransitionOptions{
		RequestID: "complete-resurrect", Evidence: &evidence,
	})
	if err != nil || replayed || completed.State != model.LeaseReleased {
		t.Fatalf("complete resurrection lease = %+v replayed=%v err=%v", completed, replayed, err)
	}
	reopened, err := lease.OpenActiveStore(path)
	if err != nil {
		t.Fatalf("reopen resurrection store: %v", err)
	}
	restored, ok := reopened.Manager().Get(active.ID)
	if !ok || restored.State != model.LeaseReleased || restored.EndMillis != refinementNowMillis+400 {
		t.Fatalf("restored terminal lease = %+v ok=%v", restored, ok)
	}
	stored, ok := reopened.TerminalEvidenceFor(active.ID)
	if !ok || stored != evidence {
		t.Fatalf("restored terminal evidence = %+v ok=%v, want %+v", stored, ok, evidence)
	}
	revision := reopened.Revision()
	if _, err := reopened.Activate(active.ID, refinementNowMillis+600); !errors.Is(err, lease.ErrInvalidTransition) {
		t.Fatalf("reopen activate terminal err = %v, want ErrInvalidTransition", err)
	}
	if _, err := reopened.AbortWithEvidence(active.ID, refinementNowMillis+600, evidence); !errors.Is(err, lease.ErrInvalidTransition) {
		t.Fatalf("reopen abort terminal err = %v, want ErrInvalidTransition", err)
	}
	if _, _, err := reopened.CompleteWithOptions(active.ID, refinementNowMillis+600, lease.TransitionOptions{
		RequestID: "complete-resurrect-again", Evidence: &evidence,
	}); !errors.Is(err, lease.ErrInvalidTransition) {
		t.Fatalf("reopen complete terminal err = %v, want ErrInvalidTransition", err)
	}
	if _, _, err := reopened.BindWithOptions(active.ID, refinementNowMillis+600, lease.BindOptions{PodUID: pod.PodUID}); !errors.Is(err, lease.ErrInvalidTransition) {
		t.Fatalf("reopen bind terminal err = %v, want ErrInvalidTransition", err)
	}
	if reclaimed, err := reopened.Reclaim(100000, 1); err != nil || len(reclaimed) != 0 {
		t.Fatalf("reopen terminal reclaim = %+v err=%v, want none", reclaimed, err)
	}
	if reopened.Revision() != revision {
		t.Fatalf("terminal resurrect actions changed revision to %d, want %d", reopened.Revision(), revision)
	}

	manager := lease.NewActive()
	if err := manager.RestoreWithEvidence([]model.Lease{restored}, map[string]lease.TerminalEvidence{active.ID: evidence}); err != nil {
		t.Fatalf("restore terminal lease with evidence: %v", err)
	}
	managerLease, ok := manager.Get(active.ID)
	if !ok || managerLease.State != model.LeaseReleased {
		t.Fatalf("manager restored terminal lease = %+v ok=%v", managerLease, ok)
	}
	if _, ok := manager.Activate(active.ID, refinementNowMillis+700); ok {
		t.Fatal("manager activated restored terminal lease")
	}
	if _, err := manager.ClaimWithEvidence(active.ID, []model.LeaseState{model.LeaseActive, model.LeasePending}, model.LeaseExpired, refinementNowMillis+700, evidence); !errors.Is(err, lease.ErrInvalidTransition) {
		t.Fatalf("manager terminal claim err = %v, want ErrInvalidTransition", err)
	}
	managerEvidence, ok := manager.TerminalEvidenceFor(active.ID)
	if !ok || managerEvidence != evidence {
		t.Fatalf("manager restored evidence = %+v ok=%v, want %+v", managerEvidence, ok, evidence)
	}
}

func witnessGateDeclaredFallback(t *testing.T) {
	gate := refinementGate()
	pod := refinementPod()
	card := refinementCard()
	card.DeclaredFreeMiB = 0
	card.DeclaredKnown = false
	card.DeclaredSampledAtMillis = 0
	if decision := gate.Check(pod, card); !decision.Admit || decision.Reason != reconcile.ReasonOK {
		t.Fatalf("measured-only gate = %+v, want admit before feasibility", decision)
	}
	if decision := (feasibility.Checker{}).Check(pod, card); decision.Admit || decision.Reason != feasibility.ReasonDeclaredMemory {
		t.Fatalf("declared-unknown feasibility = %+v, want declared_memory rejection", decision)
	}
	assertRefinementReserveRejected(t, card, feasibility.ReasonDeclaredMemory)
}

func refinementReserveBindActivate(t *testing.T, handler *admission.Handler, podID, podUID, prefix string) admission.LeaseResponse {
	t.Helper()
	reservedRecorder := refinementRequest(t, handler, http.MethodPost, "/reserve", admission.AdmitRequest{
		Pod:       protocol.Pod{ID: podID, Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory},
		CardID:    "card-a",
		Node:      "node-a",
		RequestID: prefix + "-reserve",
	}, refinementOwnerToken)
	if reservedRecorder.Code != http.StatusOK {
		t.Fatalf("reserve %s = %d %s, want 200", podID, reservedRecorder.Code, reservedRecorder.Body.String())
	}
	reserved := refinementDecodeLease(t, reservedRecorder)
	if reserved.Lease.PodUID != "" || reserved.Lease.State != string(model.LeasePending) {
		t.Fatalf("reserved lease = %+v, want unbound pending", reserved.Lease)
	}
	bindRecorder := refinementRequest(t, handler, http.MethodPost, "/bind", admission.BindRequest{
		LeaseID:   reserved.Lease.ID,
		PodUID:    podUID,
		RequestID: prefix + "-bind",
	}, refinementOwnerToken)
	if bindRecorder.Code != http.StatusOK {
		t.Fatalf("bind %s = %d %s, want 200", podID, bindRecorder.Code, bindRecorder.Body.String())
	}
	bound := refinementDecodeLease(t, bindRecorder)
	if bound.Lease.PodUID != podUID || bound.Lease.State != string(model.LeasePending) {
		t.Fatalf("bound lease = %+v, want bound pending", bound.Lease)
	}
	activateRecorder := refinementRequest(t, handler, http.MethodPost, "/activate", admission.LeaseIDRequest{
		LeaseID:   reserved.Lease.ID,
		RequestID: prefix + "-activate",
	}, refinementOwnerToken)
	if activateRecorder.Code != http.StatusOK {
		t.Fatalf("activate %s = %d %s, want 200", podID, activateRecorder.Code, activateRecorder.Body.String())
	}
	activated := refinementDecodeLease(t, activateRecorder)
	if activated.Lease.State != string(model.LeaseActive) || activated.Lease.PodUID != podUID {
		t.Fatalf("activated lease = %+v, want active with pod UID %q", activated.Lease, podUID)
	}
	return activated
}

func witnessClosedLoopContract(t *testing.T) {
	handler, store := newRefinementHandler(t, refinementSnapshotCard())
	active := refinementReserveBindActivate(t, handler, "pod-closed-loop", "pod-uid-closed-loop", "closed-loop")
	server := httptest.NewServer(handler.Mux())
	t.Cleanup(server.Close)
	reader, err := admissionclient.New(server.URL, refinementReaderToken)
	if err != nil {
		t.Fatalf("admission client: %v", err)
	}
	hydrated, err := reader.LiveLeases(context.Background(), "node-a")
	if err != nil || len(hydrated) != 1 || hydrated[0].ID != active.Lease.ID ||
		hydrated[0].PodUID != "pod-uid-closed-loop" || hydrated[0].Placement != refinementPlacement() ||
		hydrated[0].State != model.LeaseActive {
		t.Fatalf("live lease hydration = %+v err=%v", hydrated, err)
	}
	observerClient, err := admissionclient.New(server.URL, refinementObserverToken)
	if err != nil {
		t.Fatalf("observer client: %v", err)
	}
	if _, err := observerClient.LiveLeases(context.Background(), ""); err == nil {
		t.Fatal("evidence observer read live leases without a separate read_only credential")
	}
	evidence := refinementEvidence(active.Lease.ID, "pod-uid-closed-loop", refinementNowMillis)
	completedRecorder := refinementRequest(t, handler, http.MethodPost, "/complete", admission.LeaseIDRequest{
		LeaseID: active.Lease.ID, RequestID: "closed-loop-complete", TerminalEvidence: &evidence,
	}, refinementObserverToken)
	if completedRecorder.Code != http.StatusOK {
		t.Fatalf("closed loop complete = %d %s, want 200", completedRecorder.Code, completedRecorder.Body.String())
	}
	completed := refinementDecodeLease(t, completedRecorder)
	if completed.Lease.State != string(model.LeaseReleased) {
		t.Fatalf("closed loop completed lease = %+v, want released", completed.Lease)
	}
	assertRefinementLeaseConsequence(t, store, active.Lease.ID, model.LeaseReleased)
	effective := lease.EffectiveCard(refinementSnapshotCard(), store.Manager().List())
	if effective.UsedSlices != 0 || effective.MeasuredUsedSlices != 0 ||
		effective.DeclaredFreeMiB != refinementCardMemory || effective.MeasuredFreeMiB != refinementCardMemory {
		t.Fatalf("effective card after terminal = %+v, want full capacity", effective)
	}
	next := refinementRequest(t, handler, http.MethodPost, "/reserve", admission.AdmitRequest{
		Pod:       protocol.Pod{ID: "pod-closed-loop-next", PodUID: "pod-uid-closed-loop-next", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory},
		CardID:    "card-a",
		Node:      "node-a",
		RequestID: "closed-loop-next",
	}, refinementOwnerToken)
	if next.Code != http.StatusOK {
		t.Fatalf("reserve after capacity return = %d %s, want 200", next.Code, next.Body.String())
	}
	third := refinementRequest(t, handler, http.MethodPost, "/reserve", admission.AdmitRequest{
		Pod:       protocol.Pod{ID: "pod-closed-loop-third", PodUID: "pod-uid-closed-loop-third", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory},
		CardID:    "card-a",
		Node:      "node-a",
		RequestID: "closed-loop-third",
	}, refinementOwnerToken)
	if third.Code != http.StatusConflict {
		t.Fatalf("third reserve after capacity return = %d %s, want 409", third.Code, third.Body.String())
	}
}

func witnessClosedLoopObserverAnnotationsOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := lease.OpenActiveStore(path)
	if err != nil {
		t.Fatalf("OpenActiveStore: %v", err)
	}
	now := refinementNowMillis
	handler := newRefinementHandlerWith(t, store, refinementCardSource{cards: []model.Card{refinementCard()}}, func() int64 { return now })
	active := refinementReserveBindActivate(t, handler, "pod-observer-restart", "pod-uid-observer-restart", "observer-restart")
	reopened, err := lease.OpenActiveStore(path)
	if err != nil {
		t.Fatalf("reopen active store after observer restart: %v", err)
	}
	restarted := newRefinementHandlerWith(t, reopened, refinementCardSource{cards: []model.Card{refinementCard()}}, func() int64 { return now })
	server := httptest.NewServer(restarted.Mux())
	t.Cleanup(server.Close)
	reader, err := admissionclient.New(server.URL, refinementReaderToken)
	if err != nil {
		t.Fatalf("admission client: %v", err)
	}
	hydrated, err := reader.LiveLeases(context.Background(), "")
	if err != nil || len(hydrated) != 1 || hydrated[0].ID != active.Lease.ID ||
		hydrated[0].PodUID != "pod-uid-observer-restart" || hydrated[0].State != model.LeaseActive {
		t.Fatalf("observer hydration from admission state = %+v err=%v", hydrated, err)
	}
	observerClient, err := admissionclient.New(server.URL, refinementObserverToken)
	if err != nil {
		t.Fatalf("observer client: %v", err)
	}
	if _, err := observerClient.LiveLeases(context.Background(), ""); err == nil {
		t.Fatal("evidence observer credential read live leases; a separate read_only credential is required")
	}
}

func witnessClosedLoopAnnotationConflict(t *testing.T) {
	handler, store := newRefinementHandler(t, refinementCard())
	active := refinementReserveActiveLease(t, handler, "pod-annotation-conflict", "pod-uid-annotation-conflict", "annotation-conflict")
	revision := store.Revision()
	conflicting := refinementEvidence(active.Lease.ID, "pod-uid-annotation-conflict", refinementNowMillis)
	conflicting.CardID = "card-conflicting"
	rejected := refinementRequest(t, handler, http.MethodPost, "/complete", admission.LeaseIDRequest{
		LeaseID: active.Lease.ID, RequestID: "complete-conflicting", TerminalEvidence: &conflicting,
	}, refinementObserverToken)
	if rejected.Code != http.StatusBadRequest {
		t.Fatalf("conflicting annotation evidence = %d %s, want 400", rejected.Code, rejected.Body.String())
	}
	if body := refinementDecodeError(t, rejected); body.Code != admission.ErrorCodeInvalidTerminalEvidence {
		t.Fatalf("conflicting annotation error code = %q, want %q", body.Code, admission.ErrorCodeInvalidTerminalEvidence)
	}
	if store.Revision() != revision {
		t.Fatalf("conflicting annotation evidence changed revision to %d, want %d", store.Revision(), revision)
	}
	assertRefinementLeaseConsequence(t, store, active.Lease.ID, model.LeaseActive)
	valid := refinementEvidence(active.Lease.ID, "pod-uid-annotation-conflict", refinementNowMillis)
	accepted := refinementRequest(t, handler, http.MethodPost, "/complete", admission.LeaseIDRequest{
		LeaseID: active.Lease.ID, RequestID: "complete-consistent", TerminalEvidence: &valid,
	}, refinementObserverToken)
	if accepted.Code != http.StatusOK {
		t.Fatalf("consistent annotation evidence = %d %s, want 200", accepted.Code, accepted.Body.String())
	}
	assertRefinementLeaseConsequence(t, store, active.Lease.ID, model.LeaseReleased)
}

func witnessClosedLoopEvidenceOrdering(t *testing.T) {
	store, _ := openRefinementActiveStore(t)
	pod := model.Pod{ID: "pod-order-evidence", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory}
	created, _, err := store.ReserveWithOptions(pod, refinementPlacement(), refinementCard(), 1000, lease.CreateOptions{RequestID: "sequence-order-reserve"})
	if err != nil {
		t.Fatalf("reserve order lease: %v", err)
	}
	if _, _, err := store.BindWithOptions(created.ID, 1100, lease.BindOptions{PodUID: "pod-uid-order-evidence", RequestID: "sequence-order-bind"}); err != nil {
		t.Fatalf("bind order lease: %v", err)
	}
	if _, err := store.Activate(created.ID, 1200); err != nil {
		t.Fatalf("activate order lease: %v", err)
	}
	early := refinementEvidence(created.ID, "pod-uid-order-evidence", 1150)
	revision := store.Revision()
	if _, err := store.CompleteWithEvidence(created.ID, 1300, early); !errors.Is(err, lease.ErrInvalidTerminalEvidence) {
		t.Fatalf("evidence observed between bind and activate err = %v, want ErrInvalidTerminalEvidence", err)
	}
	if store.Revision() != revision {
		t.Fatalf("rejected interleaved evidence changed revision to %d, want %d", store.Revision(), revision)
	}
	assertRefinementLeaseConsequence(t, store, created.ID, model.LeaseActive)
	valid := refinementEvidence(created.ID, "pod-uid-order-evidence", 1250)
	released, err := store.CompleteWithEvidence(created.ID, 1300, valid)
	if err != nil || released.State != model.LeaseReleased {
		t.Fatalf("valid post-activation evidence = %+v err=%v", released, err)
	}
}

func witnessClosedLoopEvidenceFreshness(t *testing.T) {
	store, _ := openRefinementActiveStore(t)
	pod := model.Pod{ID: "pod-fresh-evidence", PodUID: "pod-uid-fresh-evidence", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory}
	active, err := store.Admit(pod, refinementPlacement(), refinementCard(), 1000)
	if err != nil {
		t.Fatalf("admit freshness lease: %v", err)
	}
	valid := refinementEvidence(active.ID, pod.PodUID, 1500)
	future := valid
	future.ObservedAtMillis = 2001
	future.PodGoneAtMillis = 2001
	future.DeviceReleasedAtMillis = 2001
	zero := valid
	zero.ObservedAtMillis = 0
	zero.PodGoneAtMillis = 0
	zero.DeviceReleasedAtMillis = 0
	revision := store.Revision()
	for name, testCase := range map[string]struct {
		evidence lease.TerminalEvidence
		want     error
	}{
		"future": {evidence: future, want: lease.ErrInvalidTerminalEvidence},
		"zero":   {evidence: zero, want: lease.ErrTerminalEvidenceRequired},
	} {
		if _, err := store.CompleteWithEvidence(active.ID, 2000, testCase.evidence); !errors.Is(err, testCase.want) {
			t.Fatalf("%s evidence err = %v, want %v", name, err, testCase.want)
		}
	}
	if store.Revision() != revision {
		t.Fatalf("rejected freshness evidence changed revision to %d, want %d", store.Revision(), revision)
	}
	assertRefinementLeaseConsequence(t, store, active.ID, model.LeaseActive)
	if released, err := store.CompleteWithEvidence(active.ID, 2000, valid); err != nil || released.State != model.LeaseReleased {
		t.Fatalf("valid freshness evidence = %+v err=%v", released, err)
	}
}

func witnessClosedLoopStrictPathBypass(t *testing.T) {
	if err := extender.ValidateActiveOptions(extender.Options{MaxAge: time.Second, RequireLease: true}); err == nil || !strings.Contains(err.Error(), "lease admission URL") {
		t.Fatalf("strict options without lease URL err = %v, want lease admission URL refusal", err)
	}
	options := extender.Options{
		MaxAge: time.Second, DeclaredMaxAgeMillis: 1000, RequireLease: true,
		LeaseAdmissionURL: "http://127.0.0.1:1", LeaseAdmissionToken: "read-token",
	}
	if err := extender.ValidateActiveOptions(options); err != nil {
		t.Fatalf("valid strict lease-aware options rejected: %v", err)
	}
	handler, err := extender.NewHandlerChecked(reconcile.Gate{MarginMiB: refinementMarginMiB, MaxAgeMillis: refinementMaxAgeMillis}, nil)
	if err != nil {
		t.Fatalf("NewHandlerChecked: %v", err)
	}
	if err := handler.ConfigureLease(nil, true); err == nil || !strings.Contains(err.Error(), "live lease reader") {
		t.Fatalf("ConfigureLease nil reader err = %v, want live lease reader refusal", err)
	}
	if err := handler.ConfigureLease(refinementLiveLeaseReader{}, true); err != nil {
		t.Fatalf("ConfigureLease strict reader: %v", err)
	}
}

func witnessClosedLoopPreemptBypass(t *testing.T) {
	options := extender.Options{
		MaxAge: time.Second, DeclaredMaxAgeMillis: 1000, RequireLease: true,
		LeaseAdmissionURL: "http://127.0.0.1:1", LeaseAdmissionToken: "read-token",
	}
	if err := extender.ValidateActiveOptions(options); err != nil {
		t.Fatalf("valid strict lease-aware options rejected: %v", err)
	}
	options.LeaseAdmissionToken = ""
	if err := extender.ValidateActiveOptions(options); err == nil || !strings.Contains(err.Error(), "lease admission token") {
		t.Fatalf("strict options without token err = %v, want lease admission token refusal", err)
	}
	handler, err := extender.NewHandlerChecked(reconcile.Gate{MarginMiB: refinementMarginMiB, MaxAgeMillis: refinementMaxAgeMillis}, nil)
	if err != nil {
		t.Fatalf("NewHandlerChecked: %v", err)
	}
	leaseRecord := model.Lease{
		ID: "lease-preempt", PodUID: "pod-uid-preempt",
		Placement: refinementPlacement(), State: model.LeaseActive,
		StartMillis: refinementNowMillis, ActivationMillis: refinementNowMillis,
		Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory,
	}
	if err := handler.ConfigureLease(refinementLiveLeaseReader{leases: []model.Lease{leaseRecord}}, true); err != nil {
		t.Fatalf("ConfigureLease strict reader: %v", err)
	}
}

func witnessClosedLoopDoubleCapacityReturn(t *testing.T) {
	store, _ := openRefinementActiveStore(t)
	pod := model.Pod{ID: "pod-double-return", PodUID: "pod-uid-double-return", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory}
	active, err := store.Admit(pod, refinementPlacement(), refinementCard(), 1000)
	if err != nil {
		t.Fatalf("admit double return lease: %v", err)
	}
	evidence := refinementEvidence(active.ID, pod.PodUID, 1500)
	options := lease.TransitionOptions{RequestID: "complete-double-once", Evidence: &evidence}
	completed, replayed, err := store.CompleteWithOptions(active.ID, 2000, options)
	if err != nil || replayed || completed.State != model.LeaseReleased {
		t.Fatalf("first terminal transition = %+v replayed=%v err=%v", completed, replayed, err)
	}
	revision := store.Revision()
	again, replayed, err := store.CompleteWithOptions(active.ID, 2100, options)
	if err != nil || !replayed || again.EndMillis != completed.EndMillis || store.Revision() != revision {
		t.Fatalf("idempotent terminal replay = %+v replayed=%v revision=%d err=%v", again, replayed, store.Revision(), err)
	}
	if _, _, err := store.CompleteWithOptions(active.ID, 2100, lease.TransitionOptions{RequestID: "complete-double-twice", Evidence: &evidence}); !errors.Is(err, lease.ErrInvalidTransition) {
		t.Fatalf("second terminal transition err = %v, want ErrInvalidTransition", err)
	}
	if store.Revision() != revision {
		t.Fatalf("duplicate terminal transition changed revision to %d, want %d", store.Revision(), revision)
	}
	effective := lease.EffectiveCard(refinementSnapshotCard(), store.Manager().List())
	if effective.UsedSlices != 0 || effective.MeasuredUsedSlices != 0 ||
		effective.DeclaredFreeMiB != refinementCardMemory || effective.MeasuredFreeMiB != refinementCardMemory {
		t.Fatalf("effective card after return = %+v, want full capacity", effective)
	}
	nextPod := model.Pod{ID: "pod-double-return-next", PodUID: "pod-uid-double-return-next", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory}
	if _, _, err := store.ReserveWithOptions(nextPod, refinementPlacement(), refinementCard(), 2200, lease.CreateOptions{RequestID: "reserve-double-next"}); err != nil {
		t.Fatalf("reserve after capacity return: %v", err)
	}
	thirdPod := model.Pod{ID: "pod-double-return-third", PodUID: "pod-uid-double-return-third", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory}
	if _, _, err := store.ReserveWithOptions(thirdPod, refinementPlacement(), refinementCard(), 2300, lease.CreateOptions{RequestID: "reserve-double-third"}); !errors.Is(err, lease.ErrConflict) {
		t.Fatalf("third reserve after capacity return err = %v, want ErrConflict", err)
	}
}

func witnessClosedLoopCapacityEarlyReturn(t *testing.T) {
	store, _ := openRefinementActiveStore(t)
	pod := model.Pod{ID: "pod-early-return", PodUID: "pod-uid-early-return", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory}
	active, err := store.Admit(pod, refinementPlacement(), refinementCard(), 1000)
	if err != nil {
		t.Fatalf("admit early return lease: %v", err)
	}
	revision := store.Revision()
	if reclaimed, err := store.Reclaim(100_000, 1); err != nil || len(reclaimed) != 0 {
		t.Fatalf("active reclaim = %+v err=%v, want none", reclaimed, err)
	}
	if _, err := store.Complete(active.ID, 2000); !errors.Is(err, lease.ErrTerminalEvidenceRequired) {
		t.Fatalf("un-evidenced terminal transition err = %v, want ErrTerminalEvidenceRequired", err)
	}
	if store.Revision() != revision {
		t.Fatalf("rejected terminal transition changed revision to %d, want %d", store.Revision(), revision)
	}
	effective := lease.EffectiveCard(refinementSnapshotCard(), store.Manager().List())
	if effective.UsedSlices != 1 || effective.MeasuredUsedSlices != 1 ||
		effective.DeclaredFreeMiB != refinementCardMemory-refinementRequestMemory ||
		effective.MeasuredFreeMiB != refinementCardMemory-refinementRequestMemory {
		t.Fatalf("effective card before return = %+v, want committed capacity", effective)
	}
	secondPod := model.Pod{ID: "pod-early-return-second", PodUID: "pod-uid-early-return-second", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory}
	if _, _, err := store.ReserveWithOptions(secondPod, refinementPlacement(), refinementCard(), 2100, lease.CreateOptions{RequestID: "reserve-early-second"}); !errors.Is(err, lease.ErrConflict) {
		t.Fatalf("reserve before capacity return err = %v, want ErrConflict", err)
	}
	evidence := refinementEvidence(active.ID, pod.PodUID, 1500)
	if released, err := store.CompleteWithEvidence(active.ID, 2200, evidence); err != nil || released.State != model.LeaseReleased {
		t.Fatalf("evidence-gated terminal transition = %+v err=%v", released, err)
	}
	after := lease.EffectiveCard(refinementSnapshotCard(), store.Manager().List())
	if after.UsedSlices != 0 || after.MeasuredFreeMiB != refinementCardMemory {
		t.Fatalf("effective card after capacity return = %+v, want full capacity", after)
	}
	if _, _, err := store.ReserveWithOptions(secondPod, refinementPlacement(), refinementCard(), 2300, lease.CreateOptions{RequestID: "reserve-early-after"}); err != nil {
		t.Fatalf("reserve after capacity return: %v", err)
	}
}

func TestActiveModelSequenceReserveClockAdvanceActivationRejection(t *testing.T) {
	now := int64(10_000)
	card := refinementCard()
	card.MeasuredAtMillis = now
	card.DeclaredSampledAtMillis = now
	source := &refinementCardSource{cards: []model.Card{card}}
	store, err := lease.OpenActiveStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatalf("OpenActiveStore: %v", err)
	}
	handler := newRefinementHandlerWith(t, store, source, func() int64 { return now })
	reservedRecorder := refinementRequest(t, handler, http.MethodPost, "/reserve", admission.AdmitRequest{
		Pod:       protocol.Pod{ID: "pod-sequence-activation", PodUID: "pod-uid-sequence-activation", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory},
		CardID:    "card-a",
		Node:      "node-a",
		RequestID: "sequence-reserve",
	}, refinementOwnerToken)
	if reservedRecorder.Code != http.StatusOK {
		t.Fatalf("sequence reserve = %d %s, want 200", reservedRecorder.Code, reservedRecorder.Body.String())
	}
	reserved := refinementDecodeLease(t, reservedRecorder)
	revision := store.Revision()
	now += 2 * refinementMaxAgeMillis
	rejectedRecorder := refinementRequest(t, handler, http.MethodPost, "/activate", admission.LeaseIDRequest{
		LeaseID: reserved.Lease.ID, RequestID: "sequence-activate-stale",
	}, refinementOwnerToken)
	if rejectedRecorder.Code != http.StatusConflict {
		t.Fatalf("stale activation = %d %s, want 409", rejectedRecorder.Code, rejectedRecorder.Body.String())
	}
	if body := refinementDecodeError(t, rejectedRecorder); body.Code != admission.ErrorCodeActivationRejected || !strings.Contains(body.Error, reconcile.ReasonStale) {
		t.Fatalf("stale activation error = %+v, want %s %s", body, admission.ErrorCodeActivationRejected, reconcile.ReasonStale)
	}
	if store.Revision() != revision {
		t.Fatalf("rejected activation changed revision to %d, want %d", store.Revision(), revision)
	}
	current, ok := store.Manager().Get(reserved.Lease.ID)
	if !ok || current.State != model.LeasePending || current.ActivationMillis != 0 {
		t.Fatalf("lease after rejected activation = %+v ok=%v, want pending", current, ok)
	}
	refreshed := card
	refreshed.MeasuredAtMillis = now
	refreshed.DeclaredSampledAtMillis = now
	source.cards = []model.Card{refreshed}
	activatedRecorder := refinementRequest(t, handler, http.MethodPost, "/activate", admission.LeaseIDRequest{
		LeaseID: reserved.Lease.ID, RequestID: "sequence-activate-fresh",
	}, refinementOwnerToken)
	if activatedRecorder.Code != http.StatusOK {
		t.Fatalf("refreshed activation = %d %s, want 200", activatedRecorder.Code, activatedRecorder.Body.String())
	}
	activated := refinementDecodeLease(t, activatedRecorder)
	if activated.Lease.State != string(model.LeaseActive) || activated.Lease.ActivationMillis != now {
		t.Fatalf("refreshed activation lease = %+v", activated.Lease)
	}
}

func TestActiveModelSequenceBindActivateIdentityCollisions(t *testing.T) {
	store, _ := openRefinementActiveStore(t)
	card := model.Card{
		ID: "card-a", Node: "node-a", Form: model.FormTimeSlice,
		SliceCount: 2, MemoryMiB: 4096, DeclaredFreeMiB: 4096,
		MeasuredFreeMiB: 4096, MeasuredUsedMiB: 0, MeasuredAtMillis: 1000,
	}
	first, _, err := store.ReserveWithOptions(
		model.Pod{ID: "pod-bind-first", Slices: 1, MemoryMiB: 1024},
		refinementPlacement(), card, 1000,
		lease.CreateOptions{RequestID: "sequence-bind-first-reserve"},
	)
	if err != nil {
		t.Fatalf("reserve first bind lease: %v", err)
	}
	second, _, err := store.ReserveWithOptions(
		model.Pod{ID: "pod-bind-second", Slices: 1, MemoryMiB: 1024},
		refinementPlacement(), card, 1000,
		lease.CreateOptions{RequestID: "sequence-bind-second-reserve"},
	)
	if err != nil {
		t.Fatalf("reserve second bind lease: %v", err)
	}
	firstBound, replayed, err := store.BindWithOptions(first.ID, 1100, lease.BindOptions{
		PodUID: "pod-uid-first", ClaimID: "ns/claim-first", ClaimUID: "claim-uid-first", RequestID: "sequence-bind-first",
	})
	if err != nil || replayed || firstBound.PodUID != "pod-uid-first" ||
		firstBound.ClaimID != "ns/claim-first" || firstBound.ClaimUID != "claim-uid-first" {
		t.Fatalf("first bind = %+v replayed=%v err=%v", firstBound, replayed, err)
	}
	revision := store.Revision()
	if _, _, err := store.BindWithOptions(first.ID, 1200, lease.BindOptions{PodUID: "pod-uid-other"}); !errors.Is(err, lease.ErrConflict) {
		t.Fatalf("bind changed pod identity err = %v, want ErrConflict", err)
	}
	if _, _, err := store.BindWithOptions(second.ID, 1200, lease.BindOptions{
		PodUID: "pod-uid-second", ClaimID: "ns/claim-first", RequestID: "sequence-bind-second-claim-id",
	}); !errors.Is(err, lease.ErrConflict) {
		t.Fatalf("bind duplicate claim id err = %v, want ErrConflict", err)
	}
	if _, _, err := store.BindWithOptions(second.ID, 1200, lease.BindOptions{
		PodUID: "pod-uid-second", ClaimID: "ns/claim-second", ClaimUID: "claim-uid-first", RequestID: "sequence-bind-second-claim-uid",
	}); !errors.Is(err, lease.ErrConflict) {
		t.Fatalf("bind duplicate claim uid err = %v, want ErrConflict", err)
	}
	if store.Revision() != revision {
		t.Fatalf("rejected identity collisions changed revision to %d, want %d", store.Revision(), revision)
	}
	if _, err := store.Activate(second.ID, 1200); !errors.Is(err, lease.ErrPodUIDRequired) {
		t.Fatalf("activate after rejected bind collisions err = %v, want ErrPodUIDRequired", err)
	}
	secondCurrent, ok := store.Manager().Get(second.ID)
	if !ok || secondCurrent.PodUID != "" || secondCurrent.ClaimID != "" || secondCurrent.ClaimUID != "" || secondCurrent.State != model.LeasePending {
		t.Fatalf("second lease after rejected collisions = %+v ok=%v", secondCurrent, ok)
	}
	secondBound, replayed, err := store.BindWithOptions(second.ID, 1200, lease.BindOptions{
		PodUID: "pod-uid-second", ClaimID: "ns/claim-second", ClaimUID: "claim-uid-second", RequestID: "sequence-bind-second",
	})
	if err != nil || replayed || secondBound.PodUID != "pod-uid-second" ||
		secondBound.ClaimID != "ns/claim-second" || secondBound.ClaimUID != "claim-uid-second" {
		t.Fatalf("distinct bind = %+v replayed=%v err=%v", secondBound, replayed, err)
	}
	active, err := store.Activate(second.ID, 1300)
	if err != nil || active.State != model.LeaseActive || active.ActivationMillis != 1300 ||
		active.PodUID != "pod-uid-second" || active.ClaimUID != "claim-uid-second" {
		t.Fatalf("activated collided lease = %+v err=%v", active, err)
	}
	if _, _, err := store.BindWithOptions(second.ID, 1400, lease.BindOptions{ClaimUID: "claim-uid-other"}); !errors.Is(err, lease.ErrConflict) {
		t.Fatalf("post-activation claim identity change err = %v, want ErrConflict", err)
	}
}

func TestActiveModelSequenceEvidenceInterleavedBindActivate(t *testing.T) {
	store, _ := openRefinementActiveStore(t)
	pod := model.Pod{ID: "pod-interleaved-evidence", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory}
	created, _, err := store.ReserveWithOptions(pod, refinementPlacement(), refinementCard(), 1000, lease.CreateOptions{RequestID: "sequence-interleaved-reserve"})
	if err != nil {
		t.Fatalf("reserve interleaved lease: %v", err)
	}
	if _, _, err := store.BindWithOptions(created.ID, 1100, lease.BindOptions{PodUID: "pod-uid-interleaved", RequestID: "sequence-interleaved-bind"}); err != nil {
		t.Fatalf("bind interleaved lease: %v", err)
	}
	if _, err := store.Activate(created.ID, 1200); err != nil {
		t.Fatalf("activate interleaved lease: %v", err)
	}
	interleaved := refinementEvidence(created.ID, "pod-uid-interleaved", 1150)
	revision := store.Revision()
	if _, err := store.CompleteWithEvidence(created.ID, 1300, interleaved); !errors.Is(err, lease.ErrInvalidTerminalEvidence) {
		t.Fatalf("interleaved evidence err = %v, want ErrInvalidTerminalEvidence", err)
	}
	if store.Revision() != revision {
		t.Fatalf("rejected interleaved evidence changed revision to %d, want %d", store.Revision(), revision)
	}
	current, ok := store.Manager().Get(created.ID)
	if !ok || current.State != model.LeaseActive || current.ActivationMillis != 1200 {
		t.Fatalf("lease after interleaved evidence = %+v ok=%v", current, ok)
	}
	valid := refinementEvidence(created.ID, "pod-uid-interleaved", 1250)
	released, err := store.CompleteWithEvidence(created.ID, 1300, valid)
	if err != nil || released.State != model.LeaseReleased {
		t.Fatalf("post-activation evidence = %+v err=%v", released, err)
	}
}

func TestActiveModelSequenceRestoreSnapshotRefresh(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := lease.OpenActiveStore(path)
	if err != nil {
		t.Fatalf("OpenActiveStore: %v", err)
	}
	pod := model.Pod{ID: "pod-restore-refresh", PodUID: "pod-uid-restore-refresh", Slices: refinementRequestSlices, MemoryMiB: refinementRequestMemory}
	active, err := store.Admit(pod, refinementPlacement(), refinementSnapshotCard(), 1000)
	if err != nil {
		t.Fatalf("admit restore refresh lease: %v", err)
	}
	restoredStore, err := lease.OpenActiveStore(path)
	if err != nil {
		t.Fatalf("reopen restore refresh store: %v", err)
	}
	restored, ok := restoredStore.Manager().Get(active.ID)
	if !ok || restored.State != model.LeaseActive || restored.PodUID != pod.PodUID ||
		restored.ActivationMillis != active.ActivationMillis || restored.Placement != refinementPlacement() {
		t.Fatalf("restored active lease = %+v ok=%v", restored, ok)
	}
	refreshed := refinementSnapshotCard()
	refreshed.MeasuredAtMillis = 5000
	refreshed.DeclaredSampledAtMillis = 5000
	effective := lease.EffectiveCard(refreshed, restoredStore.Manager().List())
	wantCommittedFree := refinementCardMemory - refinementRequestMemory
	if effective.UsedSlices != refinementRequestSlices || effective.MeasuredUsedSlices != refinementRequestSlices ||
		effective.DeclaredFreeMiB != wantCommittedFree || effective.MeasuredFreeMiB != wantCommittedFree {
		t.Fatalf("effective card after restore and snapshot refresh = %+v, want committed capacity %d MiB", effective, wantCommittedFree)
	}
	evidence := refinementEvidence(restored.ID, pod.PodUID, 4000)
	released, replayed, err := restoredStore.CompleteWithOptions(restored.ID, 6000, lease.TransitionOptions{RequestID: "sequence-restore-complete", Evidence: &evidence})
	if err != nil || replayed || released.State != model.LeaseReleased || released.EndMillis != 6000 {
		t.Fatalf("restored evidence-gated terminal transition = %+v replayed=%v err=%v", released, replayed, err)
	}
	refreshedAfter := refinementSnapshotCard()
	refreshedAfter.MeasuredAtMillis = 6000
	refreshedAfter.DeclaredSampledAtMillis = 6000
	after := lease.EffectiveCard(refreshedAfter, restoredStore.Manager().List())
	if after.UsedSlices != 0 || after.MeasuredUsedSlices != 0 ||
		after.DeclaredFreeMiB != refinementCardMemory || after.MeasuredFreeMiB != refinementCardMemory {
		t.Fatalf("effective card after restored terminal = %+v, want full capacity", after)
	}
}
