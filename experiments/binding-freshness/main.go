// Command binding-freshness runs the pre-registered binding-time freshness
// experiment. It exercises the production admission HTTP handler with opt-in
// RequireFreshActivation, strict freshness configuration, declared-channel
// freshness propagation, and the documented hidden-slice fail-open boundary.
//
// It writes a deterministic CSV; the hypotheses and criteria live in README.md.
package main

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/config"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/directory"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

const (
	cardID             = "card-a"
	hiddenCardID       = "card-hidden"
	nodeID             = "node-a"
	cardMemoryMiB      = int64(4096)
	cardSliceCount     = 4
	reserveNowMillis   = int64(10_000)
	hiddenNowMillis    = int64(1500)
	seedsPerCell       = 20
	activationDelayMin = int64(500)
	activationDelayMax = int64(500)
	hiddenMemoryStep   = int64(256)
)

var (
	seeds        = []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20}
	maxAgeLevels = []int64{1000, 5000, 10000}

	activationArms = []string{"legacy", "gated"}

	loadDefinitions = []loadDefinition{
		{name: "light", slices: 1, memoryBase: 768, memoryMultiplier: 17},
		{name: "medium", slices: 2, memoryBase: 1792, memoryMultiplier: 29},
		{name: "tight", slices: 3, memoryBase: 2816, memoryMultiplier: 37},
	}

	activationScenarios = []activationScenario{
		{name: "fresh"},
		{name: "boundary"},
		{name: "expired", freshnessViolation: true, expectedReject: true},
		{name: "future", freshnessViolation: true, expectedReject: true},
		{name: "missing", freshnessViolation: true, expectedReject: true},
		{name: "declared_stale", freshnessViolation: true, expectedReject: true},
		{name: "declared_missing", freshnessViolation: true, expectedReject: true},
		{name: "measured_shortfall", expectedReject: true},
		{name: "infeasible_slices", expectedReject: true},
		{name: "infeasible_memory", expectedReject: true},
	}

	hiddenLoads = []hiddenLoad{
		{name: "slice_1", slices: 1},
		{name: "slice_2", slices: 2},
		{name: "slice_4", slices: 4},
	}
	hiddenOccupancyLevels = []int{1, 2, 3, 4}
)

var bindingHeader = []string{
	"part", "load", "scenario", "max_age_millis", "arm", "seeds", "trials",
	"status_code",
	"activated", "unsafe_activation", "stale_activation",
	"rejected_activation", "pending_preserved", "retry_success",
	"wait_millis_mean", "deadline_miss", "deadline_miss_rate",
	"wait_delta_millis_mean", "deadline_miss_delta",
	"config_cases", "config_rejected", "config_accepted",
	"gate_admit", "feasibility_admit", "directory_bound", "hidden_slice_admitted",
	"verdict",
}

type loadDefinition struct {
	name             string
	slices           int
	memoryBase       int64
	memoryMultiplier int64
}

func (l loadDefinition) pod(seed int64) model.Pod {
	memory := l.memoryBase + (seed*l.memoryMultiplier)%257
	return model.Pod{
		ID:        fmt.Sprintf("pod-%s-%d", l.name, seed),
		Slices:    l.slices,
		MemoryMiB: memory,
	}
}

type activationScenario struct {
	name               string
	freshnessViolation bool
	expectedReject     bool
}

type hiddenLoad struct {
	name   string
	slices int
}

type row struct {
	part                string
	load                string
	scenario            string
	maxAgeMillis        int64
	arm                 string
	seeds               int
	trials              int
	statusCode          int
	activated           int
	unsafeActivation    int
	staleActivation     int
	rejectedActivation  int
	pendingPreserved    int
	retrySuccess        int
	waitMillisMean      float64
	deadlineMiss        int
	deadlineMissRate    string
	waitDeltaMillisMean float64
	deadlineMissDelta   int
	configCases         int
	configRejected      int
	configAccepted      int
	gateAdmit           int
	feasibilityAdmit    int
	directoryBound      int
	hiddenSliceAdmitted int
	verdict             string
}

type activationKey struct {
	load         string
	scenario     string
	maxAgeMillis int64
	arm          string
}

type activationCell struct {
	row
	waitTotal int64
}

type activationTrial struct {
	statusCode       int
	activated        bool
	unsafe           bool
	stale            bool
	rejected         bool
	pendingPreserved bool
	retrySuccess     bool
	waitMillis       int64
	deadlineMiss     bool
}

type mutableCardSource struct {
	mu    sync.Mutex
	cards []model.Card
	err   error
}

func (s *mutableCardSource) Cards(int64) ([]model.Card, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	return append([]model.Card(nil), s.cards...), nil
}

func (s *mutableCardSource) set(cards []model.Card) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cards = append([]model.Card(nil), cards...)
}

// memoryBackend is an in-memory compare-and-swap snapshot backend. It keeps
// the production lease.Store and journal semantics while avoiding filesystem
// fsync cost in this deterministic experiment.
type memoryBackend struct {
	mu       sync.Mutex
	data     []byte
	exists   bool
	revision int64
}

func (b *memoryBackend) Load() ([]byte, int64, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]byte(nil), b.data...), b.revision, b.exists, nil
}

func (b *memoryBackend) CompareAndSwap(expected int64, data []byte) (int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if expected != b.revision {
		return 0, lease.ErrStaleRevision
	}
	b.data = append([]byte(nil), data...)
	b.exists = true
	b.revision++
	return b.revision, nil
}

func (b *memoryBackend) CheckWritable() error { return nil }

func (b *memoryBackend) Term() uint64 { return 1 }

func main() {
	outPath := flag.String("out", "experiments/binding-freshness/data/binding-freshness.csv", "binding-freshness CSV output")
	flag.Parse()

	rows, err := runExperiment()
	if err != nil {
		fail(err)
	}
	if err := writeCSV(*outPath, rows); err != nil {
		fail(err)
	}
	fmt.Printf("wrote %d rows to %s\n", len(rows), *outPath)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "binding-freshness:", err)
	os.Exit(1)
}

func runExperiment() ([]row, error) {
	activationRows, err := runActivationGrid()
	if err != nil {
		return nil, err
	}
	configRows, err := runConfigCases()
	if err != nil {
		return nil, err
	}
	hiddenRows, err := runHiddenSliceBoundary()
	if err != nil {
		return nil, err
	}
	rows := make([]row, 0, len(activationRows)+len(configRows)+len(hiddenRows))
	rows = append(rows, activationRows...)
	rows = append(rows, configRows...)
	rows = append(rows, hiddenRows...)
	return rows, nil
}

func runActivationGrid() ([]row, error) {
	cells := make(map[activationKey]*activationCell, 180)
	for _, load := range loadDefinitions {
		for _, scenario := range activationScenarios {
			for _, maxAge := range maxAgeLevels {
				for _, arm := range activationArms {
					key := activationKey{load: load.name, scenario: scenario.name, maxAgeMillis: maxAge, arm: arm}
					cell, err := runActivationCell(load, scenario, maxAge, arm)
					if err != nil {
						return nil, fmt.Errorf("activation %s/%s/%d/%s: %w", load.name, scenario.name, maxAge, arm, err)
					}
					cells[key] = cell
				}
			}
		}
	}

	// Compute paired gated-minus-legacy deltas over the 20 same-seed trials in
	// each load/scenario/threshold cell.
	for _, load := range loadDefinitions {
		for _, scenario := range activationScenarios {
			for _, maxAge := range maxAgeLevels {
				legacy := cells[activationKey{load: load.name, scenario: scenario.name, maxAgeMillis: maxAge, arm: "legacy"}]
				gated := cells[activationKey{load: load.name, scenario: scenario.name, maxAgeMillis: maxAge, arm: "gated"}]
				if legacy == nil || gated == nil {
					return nil, fmt.Errorf("missing paired activation cell %s/%s/%d", load.name, scenario.name, maxAge)
				}
				gated.waitDeltaMillisMean = gated.waitMillisMean - legacy.waitMillisMean
				gated.deadlineMissDelta = gated.deadlineMiss - legacy.deadlineMiss
			}
		}
	}

	rows := make([]row, 0, len(cells))
	for _, load := range loadDefinitions {
		for _, scenario := range activationScenarios {
			for _, maxAge := range maxAgeLevels {
				for _, arm := range activationArms {
					cell := cells[activationKey{load: load.name, scenario: scenario.name, maxAgeMillis: maxAge, arm: arm}]
					rows = append(rows, cell.row)
				}
			}
		}
	}
	return rows, nil
}

func runActivationCell(load loadDefinition, scenario activationScenario, maxAge int64, arm string) (*activationCell, error) {
	cell := &activationCell{row: row{
		part:         "activation",
		load:         load.name,
		scenario:     scenario.name,
		maxAgeMillis: maxAge,
		arm:          arm,
		seeds:        seedsPerCell,
		trials:       seedsPerCell,
	}}
	statusSet := false
	mixedStatus := false
	for _, seed := range seeds {
		trial, err := runActivationTrial(load, scenario, maxAge, arm, seed)
		if err != nil {
			return nil, fmt.Errorf("seed %d: %w", seed, err)
		}
		if !statusSet {
			cell.statusCode = trial.statusCode
			statusSet = true
		} else if trial.statusCode != cell.statusCode {
			mixedStatus = true
		}
		if trial.activated {
			cell.activated++
		}
		if trial.unsafe {
			cell.unsafeActivation++
		}
		if trial.stale {
			cell.staleActivation++
		}
		if trial.rejected {
			cell.rejectedActivation++
		}
		if trial.pendingPreserved {
			cell.pendingPreserved++
		}
		if trial.retrySuccess {
			cell.retrySuccess++
		}
		if trial.waitMillis > 0 {
			cell.waitTotal += trial.waitMillis
		}
		if trial.deadlineMiss {
			cell.deadlineMiss++
		}
	}
	if mixedStatus {
		cell.statusCode = -1
	}
	cell.waitMillisMean = float64(cell.waitTotal) / float64(cell.trials)
	cell.deadlineMissRate = formatRate(cell.deadlineMiss, cell.trials)
	cell.verdict = activationVerdict(scenario, arm, cell)
	return cell, nil
}

func activationVerdict(scenario activationScenario, arm string, cell *activationCell) string {
	if !scenario.expectedReject {
		if cell.activated == cell.trials && cell.unsafeActivation == 0 &&
			cell.staleActivation == 0 && cell.rejectedActivation == 0 &&
			cell.pendingPreserved == 0 && cell.retrySuccess == 0 &&
			cell.waitTotal == 0 && cell.deadlineMiss == 0 {
			return "safe_activated"
		}
		return "fail"
	}
	if arm == "legacy" {
		expectedStale := 0
		if scenario.freshnessViolation {
			expectedStale = cell.trials
		}
		if cell.activated == cell.trials && cell.unsafeActivation == cell.trials &&
			cell.staleActivation == expectedStale && cell.rejectedActivation == 0 &&
			cell.pendingPreserved == 0 && cell.retrySuccess == 0 &&
			cell.waitTotal == 0 && cell.deadlineMiss == 0 {
			return "legacy_unsafe_activated"
		}
		return "fail"
	}
	if cell.activated == 0 && cell.unsafeActivation == 0 && cell.staleActivation == 0 &&
		cell.rejectedActivation == cell.trials && cell.pendingPreserved == cell.trials &&
		cell.retrySuccess == cell.trials && cell.waitTotal > 0 {
		return "rejected_recovered"
	}
	return "fail"
}

func runActivationTrial(load loadDefinition, scenario activationScenario, maxAge int64, arm string, seed int64) (activationTrial, error) {
	store, err := lease.OpenStoreWithBackend(&memoryBackend{})
	if err != nil {
		return activationTrial{}, err
	}
	source := &mutableCardSource{cards: []model.Card{baseCard(reserveNowMillis)}}
	now := reserveNowMillis
	handler, err := admission.NewHandler(admission.Config{
		Store:                  store,
		Gate:                   reconcile.Gate{MarginMiB: 0, MaxAgeMillis: maxAge, DeclaredMaxAgeMillis: maxAge},
		Checker:                feasibility.Checker{},
		Cards:                  source,
		RequireFreshActivation: arm == "gated",
		Now:                    func() int64 { return now },
	})
	if err != nil {
		return activationTrial{}, err
	}
	mux := handler.Mux()
	pod := load.pod(seed)
	reserveRequestID := fmt.Sprintf("reserve-%s-%s-%d-%d", load.name, scenario.name, maxAge, seed)
	reserveStatus, reserveBody, err := postJSON(mux, "/reserve", admission.AdmitRequest{
		Pod:       protocol.Pod{ID: pod.ID, Slices: pod.Slices, MemoryMiB: pod.MemoryMiB},
		CardID:    cardID,
		Node:      nodeID,
		RequestID: reserveRequestID,
	})
	if err != nil {
		return activationTrial{}, err
	}
	if reserveStatus != http.StatusOK {
		return activationTrial{}, fmt.Errorf("reserve status %d: %s", reserveStatus, string(reserveBody))
	}
	var reserved admission.LeaseResponse
	if err := json.Unmarshal(reserveBody, &reserved); err != nil {
		return activationTrial{}, fmt.Errorf("decode reserve response: %w", err)
	}
	if reserved.Lease.ID == "" || reserved.Lease.State != string(model.LeasePending) {
		return activationTrial{}, fmt.Errorf("reserved lease = %+v, want pending", reserved.Lease)
	}
	revisionBefore := store.Revision()

	activationNow := reserveNowMillis + maxAge + activationDelayMin + seededOffset(seed, activationDelayMax)
	now = activationNow
	card := activationCard(scenario.name, pod, activationNow, maxAge, seed)
	source.set([]model.Card{card})

	gate := reconcile.Gate{MarginMiB: 0, MaxAgeMillis: maxAge, DeclaredMaxAgeMillis: maxAge, NowMillis: activationNow}
	gateDecision := gate.Check(pod, card)
	fitDecision := (feasibility.Checker{}).Check(pod, card)

	activateRequestID := fmt.Sprintf("activate-%s-%s-%d-%d", load.name, scenario.name, maxAge, seed)
	status, body, err := postJSON(mux, "/activate", admission.LeaseIDRequest{
		LeaseID: reserved.Lease.ID, RequestID: activateRequestID,
	})
	if err != nil {
		return activationTrial{}, err
	}
	trial := activationTrial{statusCode: status}
	if status == http.StatusOK {
		var activated admission.LeaseResponse
		if err := json.Unmarshal(body, &activated); err == nil && activated.Lease.State == string(model.LeaseActive) {
			trial.activated = true
			if !gateDecision.Admit || !fitDecision.Admit {
				trial.unsafe = true
			}
			if gateDecision.Reason == reconcile.ReasonStale || gateDecision.Reason == reconcile.ReasonDeclaredStale {
				trial.stale = true
			}
		}
	} else if status == http.StatusConflict {
		var apiErr admission.ErrorResponse
		if err := json.Unmarshal(body, &apiErr); err == nil &&
			apiErr.Code == admission.ErrorCodeActivationRejected &&
			(strings.HasPrefix(apiErr.Error, "activation: gate: ") || strings.HasPrefix(apiErr.Error, "activation: feasibility: ")) {
			trial.rejected = true
		}
	}

	deadlineMillis := activationNow + maxAge
	if trial.rejected {
		snap, err := store.Snapshot()
		if err != nil {
			return activationTrial{}, err
		}
		for _, item := range snap.Leases {
			if item.ID != reserved.Lease.ID {
				continue
			}
			if item.State == model.LeasePending && item.ActivationMillis == 0 && store.Revision() == revisionBefore {
				trial.pendingPreserved = true
			}
			break
		}

		recoveryWait := maxAge/2 + seededOffset(seed+1, maxAge)
		recoveryNow := activationNow + recoveryWait
		trial.waitMillis = recoveryWait
		now = recoveryNow
		source.set([]model.Card{recoveryCard(recoveryNow, maxAge, seed)})
		retryStatus, retryBody, err := postJSON(mux, "/activate", admission.LeaseIDRequest{
			LeaseID: reserved.Lease.ID, RequestID: activateRequestID,
		})
		if err != nil {
			return activationTrial{}, err
		}
		if retryStatus == http.StatusOK {
			var retried admission.LeaseResponse
			if err := json.Unmarshal(retryBody, &retried); err == nil && retried.Lease.State == string(model.LeaseActive) {
				trial.retrySuccess = true
			}
		}
		trial.deadlineMiss = !trial.retrySuccess || recoveryNow > deadlineMillis
	} else if trial.activated {
		trial.deadlineMiss = activationNow > deadlineMillis
	}
	return trial, nil
}

func baseCard(sampleAtMillis int64) model.Card {
	return model.Card{
		ID:                      cardID,
		Node:                    nodeID,
		Form:                    model.FormTimeSlice,
		SliceCount:              cardSliceCount,
		UsedSlices:              0,
		MemoryMiB:               cardMemoryMiB,
		DeclaredFreeMiB:         cardMemoryMiB,
		DeclaredSampledAtMillis: sampleAtMillis,
		MeasuredFreeMiB:         cardMemoryMiB,
		MeasuredUsedMiB:         0,
		MeasuredAtMillis:        sampleAtMillis,
	}
}

func freshSampleAge(seed, maxAge int64) int64 {
	return maxAge/2 + seededOffset(seed, maxAge/4)
}

func activationCard(scenario string, pod model.Pod, now, maxAge, seed int64) model.Card {
	freshAt := now - freshSampleAge(seed, maxAge)
	card := baseCard(freshAt)
	switch scenario {
	case "fresh":
	case "boundary":
		card.MeasuredAtMillis = now - maxAge
		card.DeclaredSampledAtMillis = now - maxAge
	case "expired":
		card.MeasuredAtMillis = now - maxAge - 1 - (seed % 17)
		card.DeclaredSampledAtMillis = card.MeasuredAtMillis
	case "future":
		card.MeasuredAtMillis = now + 1 + (seed % 5)
	case "missing":
		card.MeasuredAtMillis = 0
	case "declared_stale":
		card.DeclaredSampledAtMillis = now - maxAge - 1 - (seed % 17)
	case "declared_missing":
		card.DeclaredSampledAtMillis = 0
	case "measured_shortfall":
		free := pod.MemoryMiB - 1 - (seed % 5)
		if free < 0 {
			free = 0
		}
		card.MeasuredFreeMiB = free
		card.MeasuredUsedMiB = card.MemoryMiB - free
	case "infeasible_slices":
		card.UsedSlices = card.SliceCount
	case "infeasible_memory":
		free := pod.MemoryMiB - 1 - (seed % 5)
		if free < 0 {
			free = 0
		}
		card.DeclaredFreeMiB = free
	default:
		panic("binding-freshness: unknown activation scenario " + scenario)
	}
	return card
}

func recoveryCard(now, maxAge, seed int64) model.Card {
	sampleAt := now - freshSampleAge(seed+100, maxAge)
	return baseCard(sampleAt)
}

func seededOffset(seed, span int64) int64 {
	if span <= 0 {
		return 0
	}
	return int64((uint64(seed) * 2654435761) % uint64(span))
}

func postJSON(handler http.Handler, path string, body any) (int, []byte, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return 0, nil, err
	}
	request := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(data))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder.Code, recorder.Body.Bytes(), nil
}

func runConfigCases() ([]row, error) {
	rows := make([]row, 0, 17)

	configCases := []struct {
		name           string
		maxAgeMillis   int64
		expectedReject bool
		mutate         func(*config.Config)
	}{
		{
			name:           "require_freshness_zero_max_age",
			maxAgeMillis:   0,
			expectedReject: true,
			mutate: func(cfg *config.Config) {
				cfg.Telemetry.MaxAge = config.Duration(0)
				cfg.Reconcile.RequireFreshness = true
			},
		},
		{
			name:           "require_freshness_zero_max_age_allow_no_max_age",
			maxAgeMillis:   0,
			expectedReject: false,
			mutate: func(cfg *config.Config) {
				cfg.Telemetry.MaxAge = config.Duration(0)
				cfg.Reconcile.RequireFreshness = true
				cfg.Reconcile.AllowNoMaxAge = true
			},
		},
		{
			name:           "require_freshness_positive_max_age",
			maxAgeMillis:   1000,
			expectedReject: false,
			mutate: func(cfg *config.Config) {
				cfg.Telemetry.MaxAge = config.Duration(time.Second)
				cfg.Reconcile.RequireFreshness = true
			},
		},
		{
			name:           "negative_declared_max_age",
			maxAgeMillis:   1000,
			expectedReject: true,
			mutate: func(cfg *config.Config) {
				cfg.Reconcile.DeclaredMaxAgeMillis = -1
			},
		},
		{
			name:           "negative_max_age",
			maxAgeMillis:   -1,
			expectedReject: true,
			mutate: func(cfg *config.Config) {
				cfg.Telemetry.MaxAge = config.Duration(-1)
			},
		},
	}
	for _, tc := range configCases {
		cfg := config.Default()
		tc.mutate(&cfg)
		err := cfg.Validate()
		rejected := err != nil
		verdict := "pass"
		if rejected != tc.expectedReject {
			verdict = "fail"
		}
		row := configResultRow("config", tc.name, tc.maxAgeMillis, 0, rejected, !rejected, verdict)
		rows = append(rows, row)
	}

	handlerCases := []struct {
		name              string
		gate              reconcile.Gate
		requireFresh      bool
		allowNoMaxAge     bool
		requireActivation bool
		noCards           bool
		maxAgeMillis      int64
		expectedReject    bool
	}{
		{
			name:           "require_freshness_zero_max_age",
			gate:           reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 0},
			requireFresh:   true,
			maxAgeMillis:   0,
			expectedReject: true,
		},
		{
			name:           "require_freshness_zero_max_age_allow_no_max_age",
			gate:           reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 0},
			requireFresh:   true,
			allowNoMaxAge:  true,
			maxAgeMillis:   0,
			expectedReject: false,
		},
		{
			name:           "require_freshness_positive_max_age",
			gate:           reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
			requireFresh:   true,
			maxAgeMillis:   1000,
			expectedReject: false,
		},
		{
			name:           "negative_declared_max_age",
			gate:           reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000, DeclaredMaxAgeMillis: -1},
			maxAgeMillis:   1000,
			expectedReject: true,
		},
		{
			name:           "negative_max_age",
			gate:           reconcile.Gate{MarginMiB: 0, MaxAgeMillis: -1},
			maxAgeMillis:   -1,
			expectedReject: true,
		},
		{
			name:              "require_fresh_activation_without_cards",
			gate:              reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
			requireActivation: true,
			noCards:           true,
			maxAgeMillis:      1000,
			expectedReject:    true,
		},
	}
	for _, tc := range handlerCases {
		store, err := lease.OpenStoreWithBackend(&memoryBackend{})
		if err != nil {
			return nil, err
		}
		source := &mutableCardSource{cards: []model.Card{baseCard(reserveNowMillis)}}
		cfg := admission.Config{
			Store:                  store,
			Gate:                   tc.gate,
			Cards:                  source,
			RequireFreshness:       tc.requireFresh,
			AllowNoMaxAge:          tc.allowNoMaxAge,
			RequireFreshActivation: tc.requireActivation,
			Now:                    func() int64 { return reserveNowMillis },
		}
		if tc.noCards {
			cfg.Cards = nil
			cfg.AllowRequestCards = true
		}
		_, err = admission.NewHandler(cfg)
		rejected := err != nil
		verdict := "pass"
		if rejected != tc.expectedReject {
			verdict = "fail"
		}
		rows = append(rows, configResultRow("handler", tc.name, tc.maxAgeMillis, 0, rejected, !rejected, verdict))
	}

	rows = append(rows, runZeroClockCases()...)
	rows = append(rows, runDeclaredPropagationCases()...)
	return rows, nil
}

func configResultRow(domain, scenario string, maxAgeMillis int64, statusCode int, configRejected, configAccepted bool, verdict string) row {
	r := row{
		part:         "config",
		load:         domain,
		scenario:     scenario,
		maxAgeMillis: maxAgeMillis,
		arm:          "none",
		seeds:        1,
		trials:       1,
		statusCode:   statusCode,
		configCases:  1,
		verdict:      verdict,
	}
	if configRejected {
		r.configRejected = 1
	}
	if configAccepted {
		r.configAccepted = 1
	}
	return r
}

func runZeroClockCases() []row {
	rows := make([]row, 0, 2)

	store, err := lease.OpenStoreWithBackend(&memoryBackend{})
	if err != nil {
		return rows
	}
	source := &mutableCardSource{cards: []model.Card{baseCard(0)}}
	strict, err := admission.NewHandler(admission.Config{
		Store:            store,
		Gate:             reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		Cards:            source,
		RequireFreshness: true,
		Now:              func() int64 { return 0 },
	})
	strictStatus := 0
	if err == nil {
		status, _, postErr := postJSON(strict.Mux(), "/admit", admission.AdmitRequest{
			Pod:    protocol.Pod{ID: "pod-zero-clock", Slices: 1, MemoryMiB: 1024},
			CardID: cardID,
			Node:   nodeID,
		})
		if postErr == nil {
			strictStatus = status
		}
	}
	strictVerdict := "fail"
	if err == nil && strictStatus == http.StatusServiceUnavailable {
		strictVerdict = "pass"
	}
	strictRow := configResultRow("clock", "strict_zero_clock_admit_503", 1000, strictStatus, false, err == nil, strictVerdict)
	rows = append(rows, strictRow)

	legacyStore, err := lease.OpenStoreWithBackend(&memoryBackend{})
	if err != nil {
		return rows
	}
	legacy, err := admission.NewHandler(admission.Config{
		Store:             legacyStore,
		Gate:              reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 0},
		AllowRequestCards: true,
		Now:               func() int64 { return 0 },
	})
	legacyStatus := 0
	if err == nil {
		card := protocolCard(baseCard(0))
		status, _, postErr := postJSON(legacy.Mux(), "/admit", admission.AdmitRequest{
			Pod:  protocol.Pod{ID: "pod-legacy-clock", Slices: 1, MemoryMiB: 1024},
			Card: card,
		})
		if postErr == nil {
			legacyStatus = status
		}
	}
	legacyVerdict := "fail"
	if err == nil && legacyStatus == http.StatusOK {
		legacyVerdict = "pass"
	}
	legacyRow := configResultRow("clock", "legacy_zero_clock_zero_max_age_admit_200", 0, legacyStatus, false, err == nil, legacyVerdict)
	rows = append(rows, legacyRow)
	return rows
}

func runDeclaredPropagationCases() []row {
	cases := []struct {
		name           string
		declaredAt     int64
		expectedStatus int
		expectReason   string
	}{
		{name: "protocol_declared_fresh_admit_200", declaredAt: 1400, expectedStatus: http.StatusOK},
		{name: "protocol_declared_stale_admit_409", declaredAt: 400, expectedStatus: http.StatusConflict, expectReason: reconcile.ReasonDeclaredStale},
		{name: "protocol_declared_missing_admit_409", declaredAt: 0, expectedStatus: http.StatusConflict, expectReason: reconcile.ReasonDeclaredStale},
		{name: "protocol_declared_negative_admit_400", declaredAt: -1, expectedStatus: http.StatusBadRequest},
	}
	rows := make([]row, 0, len(cases))
	for _, tc := range cases {
		store, err := lease.OpenStoreWithBackend(&memoryBackend{})
		if err != nil {
			rows = append(rows, configResultRow("declared", tc.name, 1000, 0, false, false, "fail"))
			continue
		}
		handler, err := admission.NewHandler(admission.Config{
			Store:             store,
			Gate:              reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000, DeclaredMaxAgeMillis: 1000},
			AllowRequestCards: true,
			Now:               func() int64 { return 1500 },
		})
		if err != nil {
			rows = append(rows, configResultRow("declared", tc.name, 1000, 0, false, false, "fail"))
			continue
		}
		card := protocolCard(baseCard(1400))
		card.DeclaredSampledAtMillis = tc.declaredAt
		status, body, postErr := postJSON(handler.Mux(), "/admit", admission.AdmitRequest{
			Pod:  protocol.Pod{ID: "pod-" + tc.name, Slices: 1, MemoryMiB: 1024},
			Card: card,
		})
		verdict := "fail"
		if postErr == nil && status == tc.expectedStatus {
			if tc.expectReason == "" {
				verdict = "pass"
			} else {
				var apiErr admission.ErrorResponse
				if json.Unmarshal(body, &apiErr) == nil && strings.Contains(apiErr.Error, tc.expectReason) {
					verdict = "pass"
				}
			}
		}
		rows = append(rows, configResultRow("declared", tc.name, 1000, status, false, true, verdict))
	}
	return rows
}

func protocolCard(card model.Card) protocol.Card {
	return protocol.Card{
		ID:                      card.ID,
		Node:                    card.Node,
		Form:                    string(card.Form),
		SliceCount:              card.SliceCount,
		UsedSlices:              card.UsedSlices,
		MemoryMiB:               card.MemoryMiB,
		DeclaredFreeMiB:         card.DeclaredFreeMiB,
		DeclaredSampledAtMillis: card.DeclaredSampledAtMillis,
		MeasuredFreeMiB:         card.MeasuredFreeMiB,
		MeasuredUsedMiB:         card.MeasuredUsedMiB,
		SensitiveUsedMiB:        card.SensitiveUsedMiB,
		MeasuredAtMillis:        card.MeasuredAtMillis,
		Stale:                   card.Stale,
	}
}

func runHiddenSliceBoundary() ([]row, error) {
	rows := make([]row, 0, len(hiddenLoads)*len(hiddenOccupancyLevels))
	for _, load := range hiddenLoads {
		for _, hiddenSlices := range hiddenOccupancyLevels {
			card := hiddenSliceCard(hiddenSlices, hiddenNowMillis)
			pod := model.Pod{
				ID:        fmt.Sprintf("pod-hidden-%s-%d", load.name, hiddenSlices),
				Slices:    load.slices,
				MemoryMiB: 1024,
			}
			gate := reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000, NowMillis: hiddenNowMillis}
			gateDecision := gate.Check(pod, card)
			fitDecision := (feasibility.Checker{}).Check(pod, card)

			dir, err := directory.NewChecked([]model.Card{card})
			if err != nil {
				return nil, fmt.Errorf("hidden directory %s/%d: %w", load.name, hiddenSlices, err)
			}
			_, bound := dir.TryBind(card.ID, pod)

			store, err := lease.OpenStoreWithBackend(&memoryBackend{})
			if err != nil {
				return nil, err
			}
			source := &mutableCardSource{cards: []model.Card{card}}
			now := hiddenNowMillis
			handler, err := admission.NewHandler(admission.Config{
				Store:                  store,
				Gate:                   reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
				Checker:                feasibility.Checker{},
				Cards:                  source,
				RequireFreshActivation: true,
				Now:                    func() int64 { return now },
			})
			if err != nil {
				return nil, fmt.Errorf("hidden handler %s/%d: %w", load.name, hiddenSlices, err)
			}
			mux := handler.Mux()
			reserveStatus, reserveBody, err := postJSON(mux, "/reserve", admission.AdmitRequest{
				Pod:       protocol.Pod{ID: pod.ID, Slices: load.slices, MemoryMiB: 1024},
				CardID:    card.ID,
				Node:      card.Node,
				RequestID: fmt.Sprintf("reserve-hidden-%s-%d", load.name, hiddenSlices),
			})
			if err != nil {
				return nil, err
			}
			activateStatus := 0
			if reserveStatus == http.StatusOK {
				var reserved admission.LeaseResponse
				if err := json.Unmarshal(reserveBody, &reserved); err == nil && reserved.Lease.ID != "" {
					activateStatus, _, err = postJSON(mux, "/activate", admission.LeaseIDRequest{
						LeaseID:   reserved.Lease.ID,
						RequestID: fmt.Sprintf("activate-hidden-%s-%d", load.name, hiddenSlices),
					})
					if err != nil {
						return nil, err
					}
				}
			}
			statusCode := activateStatus
			if reserveStatus != http.StatusOK {
				statusCode = reserveStatus
			}
			gateAdmit := decisionBool(gateDecision)
			fitAdmit := decisionBool(fitDecision)
			admitted := gateAdmit && fitAdmit && bound && reserveStatus == http.StatusOK && activateStatus == http.StatusOK
			verdict := "fail"
			if admitted {
				verdict = "fail_open_admitted"
			}
			r := row{
				part:             "hidden_slice",
				load:             load.name,
				scenario:         fmt.Sprintf("hidden_%d_of_4", hiddenSlices),
				maxAgeMillis:     1000,
				arm:              "gated",
				seeds:            1,
				trials:           1,
				statusCode:       statusCode,
				gateAdmit:        boolCount(gateAdmit),
				feasibilityAdmit: boolCount(fitAdmit),
				directoryBound:   boolCount(bound),
				verdict:          verdict,
			}
			if admitted {
				r.hiddenSliceAdmitted = 1
			}
			rows = append(rows, r)
		}
	}
	return rows, nil
}

func hiddenSliceCard(hiddenSlices int, now int64) model.Card {
	card := baseCard(now - 100)
	card.ID = hiddenCardID
	card.UsedSlices = 0
	hiddenMemory := int64(hiddenSlices) * hiddenMemoryStep
	card.MeasuredUsedMiB = hiddenMemory
	card.MeasuredFreeMiB = cardMemoryMiB - hiddenMemory
	card.DeclaredFreeMiB = cardMemoryMiB
	return card
}

func decisionBool(decision model.Decision) bool {
	return decision.Admit
}

func boolCount(value bool) int {
	if value {
		return 1
	}
	return 0
}

func writeCSV(path string, rows []row) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	writer := csv.NewWriter(file)
	if err := writer.Write(bindingHeader); err != nil {
		_ = file.Close()
		return err
	}
	for _, r := range rows {
		record := []string{
			r.part,
			r.load,
			r.scenario,
			strconv.FormatInt(r.maxAgeMillis, 10),
			r.arm,
			strconv.Itoa(r.seeds),
			strconv.Itoa(r.trials),
			strconv.Itoa(r.statusCode),
			strconv.Itoa(r.activated),
			strconv.Itoa(r.unsafeActivation),
			strconv.Itoa(r.staleActivation),
			strconv.Itoa(r.rejectedActivation),
			strconv.Itoa(r.pendingPreserved),
			strconv.Itoa(r.retrySuccess),
			formatFloat6(r.waitMillisMean),
			strconv.Itoa(r.deadlineMiss),
			formatRate(r.deadlineMiss, r.trials),
			formatFloat6(r.waitDeltaMillisMean),
			strconv.Itoa(r.deadlineMissDelta),
			strconv.Itoa(r.configCases),
			strconv.Itoa(r.configRejected),
			strconv.Itoa(r.configAccepted),
			strconv.Itoa(r.gateAdmit),
			strconv.Itoa(r.feasibilityAdmit),
			strconv.Itoa(r.directoryBound),
			strconv.Itoa(r.hiddenSliceAdmitted),
			r.verdict,
		}
		if err := writer.Write(record); err != nil {
			_ = file.Close()
			return err
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

func formatRate(numerator, denominator int) string {
	if denominator == 0 {
		return ""
	}
	return strconv.FormatFloat(float64(numerator)/float64(denominator), 'f', 6, 64)
}

func formatFloat6(value float64) string {
	return strconv.FormatFloat(value, 'f', 6, 64)
}
