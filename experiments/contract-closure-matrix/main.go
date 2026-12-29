// Command contract-closure-matrix runs a deterministic local full-chain matrix
// across the exported reconciliation, placement, admission HTTP, lease journal,
// DRA allocator, and two-phase eviction APIs. It is local loopback/file-journal
// evidence, not a real-cluster or machine-proof claim.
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
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/placement"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/preempt"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

type row struct {
	Scenario  string
	Seed      int64
	Stage     string
	Component string
	Property  string
	Expected  string
	Observed  string
	Pass      int
	Verdict   string
}

var csvHeader = []string{
	"scenario", "seed", "stage", "component", "property",
	"expected", "observed", "pass", "verdict",
}

var seedList = []int64{1, 2, 3}

type mutableCards struct {
	mu    sync.Mutex
	cards []model.Card
}

func (s *mutableCards) Cards(int64) ([]model.Card, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]model.Card(nil), s.cards...), nil
}

func (s *mutableCards) set(card model.Card) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cards = []model.Card{card}
}

func chainCard(base int64, stale bool) model.Card {
	return model.Card{
		ID: "card-a", Node: "node-a", Form: model.FormTimeSlice,
		SliceCount: 4, MemoryMiB: 4096, DeclaredFreeMiB: 4096,
		MeasuredFreeMiB: 4096, MeasuredAtMillis: base, Stale: stale,
	}
}

type chainEnv struct {
	dir         string
	journalPath string
	store       *lease.Store
	server      *httptest.Server
	source      *mutableCards
	now         *int64
}

func startChainEnv(dir, journalPath string, source *mutableCards, now *int64) (*chainEnv, error) {
	store, err := lease.OpenStore(journalPath)
	if err != nil {
		return nil, err
	}
	handler, err := admission.NewHandler(admission.Config{
		Store: store, Gate: reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 10000},
		Checker: feasibility.Checker{}, Cards: source,
		RequireFreshActivation: true, RequireTerminalEvidence: true,
		Now: func() int64 { return *now },
	})
	if err != nil {
		return nil, err
	}
	server := httptest.NewServer(handler.Mux())
	return &chainEnv{
		dir: dir, journalPath: journalPath, store: store, server: server,
		source: source, now: now,
	}, nil
}

func (e *chainEnv) close() {
	if e != nil && e.server != nil {
		e.server.Close()
	}
}

func (e *chainEnv) reopen() error {
	e.server.Close()
	opened, err := startChainEnv(e.dir, e.journalPath, e.source, e.now)
	if err != nil {
		return err
	}
	e.store = opened.store
	e.server = opened.server
	return nil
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

func leaseByID(store *lease.Store, leaseID string) (model.Lease, bool) {
	snapshot, err := store.Snapshot()
	if err != nil {
		return model.Lease{}, false
	}
	for _, item := range snapshot.Leases {
		if item.ID == leaseID {
			return item, true
		}
	}
	return model.Lease{}, false
}

func liveCount(store *lease.Store) (int, error) {
	snapshot, err := store.Snapshot()
	if err != nil {
		return 0, err
	}
	live := 0
	for _, item := range snapshot.Leases {
		if item.State == model.LeasePending || item.State == model.LeaseActive {
			live++
		}
	}
	return live, nil
}

func windowObservation(now int64, card model.Card, leases []model.Lease, strictHardEnd bool) string {
	opts := placement.WindowOptions{
		NowMillis: now, HoldBeforeMillis: 100, SearchHorizonMillis: 10000,
		Gate:    reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 10000, NowMillis: now},
		Checker: feasibility.Checker{}, Inventory: []model.Card{card}, Leases: leases,
		StrictHardEnd: strictHardEnd,
	}
	req := placement.WindowRequest{
		ID: "incoming", EarliestStartMillis: now, DurationMillis: 500,
		Pod: model.Pod{ID: "incoming", Slices: 1, MemoryMiB: 1024, DurationMillis: 500},
	}
	bookings, _ := placement.PlanWindows([]placement.WindowRequest{req}, opts)
	if len(bookings) == 0 {
		return "no_booking"
	}
	return "booked"
}

func reserveRequest(base int64, hardEnd bool, requestID string) admission.AdmitRequest {
	start, end := base+1000, base+1500
	req := admission.AdmitRequest{
		Pod:    protocol.Pod{ID: "pod-" + requestID, Slices: 1, MemoryMiB: 1024, DurationMillis: 500},
		CardID: "card-a", Node: "node-a", RequestID: requestID,
		ScheduledStartMillis: start, ScheduledEndMillis: end,
	}
	if hardEnd {
		req.Pod.Slices = 4
		req.Pod.MemoryMiB = 4096
		req.ScheduledStartMillis = base
		req.ScheduledEndMillis = base + 1000
		req.HardEndMillis = base + 1000
	}
	return req
}

func appendRow(rows []row, scenario string, seed int64, stage, component, property, expected, observed string) []row {
	pass := 0
	verdict := "failed"
	if expected == observed {
		pass = 1
		verdict = "pass"
	}
	return append(rows, row{
		Scenario: scenario, Seed: seed, Stage: stage, Component: component,
		Property: property, Expected: expected, Observed: observed, Pass: pass, Verdict: verdict,
	})
}

func scenarioStrictClean(seed int64) ([]row, error) {
	base := int64(10000) + seed*1000
	dir, err := os.MkdirTemp("", "contract-closure-clean-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	source := &mutableCards{cards: []model.Card{chainCard(base, false)}}
	now := base
	env, err := startChainEnv(dir, filepath.Join(dir, "leases.json"), source, &now)
	if err != nil {
		return nil, err
	}
	defer env.close()
	rows := make([]row, 0, 5)
	rows = appendRow(rows, "strict_clean_reopen", seed, "plan_window", "pkg/placement",
		"C1 binding-time gate and placement", "booked", windowObservation(now, chainCard(base, false), nil, false))

	now = base + 1000
	var reserved admission.LeaseResponse
	status, err := postJSON(env.server.URL+"/reserve", reserveRequest(base, false, fmt.Sprintf("clean-%d", seed)), &reserved)
	observed := fmt.Sprintf("status=%d;state=%s", status, reserved.Lease.State)
	if err != nil {
		return nil, err
	}
	rows = appendRow(rows, "strict_clean_reopen", seed, "admission_reserve", "pkg/admission",
		"C1/C2 pending admission lease", "status=200;state=pending", observed)

	status, err = postJSON(env.server.URL+"/activate", admission.LeaseIDRequest{
		LeaseID: reserved.Lease.ID, RequestID: "activate-clean",
	}, nil)
	if err != nil {
		return nil, err
	}
	leaseNow, _ := leaseByID(env.store, reserved.Lease.ID)
	rows = appendRow(rows, "strict_clean_reopen", seed, "admission_activate", "pkg/admission",
		"C1 fresh activation", "status=200;state=active", fmt.Sprintf("status=%d;state=%s", status, leaseNow.State))

	now = base + 1500
	missingStatus, err := postJSON(env.server.URL+"/complete", admission.LeaseIDRequest{
		LeaseID: reserved.Lease.ID, RequestID: "complete-missing",
	}, nil)
	if err != nil {
		return nil, err
	}
	status, err = postJSON(env.server.URL+"/complete", admission.LeaseIDRequest{
		LeaseID: reserved.Lease.ID, RequestID: "complete-with-evidence",
		TerminalEvidence: &lease.TerminalEvidence{
			PodGone: true, DeviceReleased: true,
			ObservedAtMillis: base + 1400, PodGoneAtMillis: base + 1300, DeviceReleasedAtMillis: base + 1400,
		},
	}, nil)
	if err != nil {
		return nil, err
	}
	released, _ := leaseByID(env.store, reserved.Lease.ID)
	rows = appendRow(rows, "strict_clean_reopen", seed, "strict_evidence", "pkg/admission+pkg/lease",
		"C3 terminal evidence and conservation", "missing=409;with_evidence=200;state=released",
		fmt.Sprintf("missing=%d;with_evidence=%d;state=%s", missingStatus, status, released.State))

	if err := env.reopen(); err != nil {
		return nil, err
	}
	reopened, _ := leaseByID(env.store, reserved.Lease.ID)
	live, err := liveCount(env.store)
	if err != nil {
		return nil, err
	}
	rows = appendRow(rows, "strict_clean_reopen", seed, "restart_reopen", "pkg/lease",
		"C2/C3 journal terminal recovery", "state=released;live=0",
		fmt.Sprintf("state=%s;live=%d", reopened.State, live))
	return rows, nil
}

func scenarioStaleReplan(seed int64) ([]row, error) {
	base := int64(20000) + seed*1000
	dir, err := os.MkdirTemp("", "contract-closure-stale-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	source := &mutableCards{cards: []model.Card{chainCard(base, false)}}
	now := base
	env, err := startChainEnv(dir, filepath.Join(dir, "leases.json"), source, &now)
	if err != nil {
		return nil, err
	}
	defer env.close()
	rows := make([]row, 0, 6)
	rows = appendRow(rows, "stale_activation_replan", seed, "plan_window", "pkg/placement",
		"C1/C4 reservation window", "booked", windowObservation(now, chainCard(base, false), nil, false))

	now = base + 1000
	var reserved admission.LeaseResponse
	status, err := postJSON(env.server.URL+"/reserve", reserveRequest(base, false, fmt.Sprintf("stale-%d", seed)), &reserved)
	if err != nil {
		return nil, err
	}
	rows = appendRow(rows, "stale_activation_replan", seed, "admission_reserve", "pkg/admission",
		"C1 pending hold lease", "status=200;state=pending", fmt.Sprintf("status=%d;state=%s", status, reserved.Lease.State))

	source.set(chainCard(base, true))
	status, err = postJSON(env.server.URL+"/activate", admission.LeaseIDRequest{
		LeaseID: reserved.Lease.ID, RequestID: "activate-stale",
	}, nil)
	if err != nil {
		return nil, err
	}
	pending, _ := leaseByID(env.store, reserved.Lease.ID)
	rows = appendRow(rows, "stale_activation_replan", seed, "stale_activation_rejected", "pkg/admission",
		"C1 activation freshness", "status=409;state=pending",
		fmt.Sprintf("status=%d;state=%s", status, pending.State))

	now = base + 1100
	status, err = postJSON(env.server.URL+"/unreserve", admission.LeaseIDRequest{
		LeaseID: reserved.Lease.ID, RequestID: "unreserve-stale",
	}, nil)
	if err != nil {
		return nil, err
	}
	failed, _ := leaseByID(env.store, reserved.Lease.ID)
	rows = appendRow(rows, "stale_activation_replan", seed, "unreserve_pending", "pkg/admission+pkg/lease",
		"C4 rejection returns hold", "status=200;state=failed",
		fmt.Sprintf("status=%d;state=%s", status, failed.State))

	if err := env.reopen(); err != nil {
		return nil, err
	}
	reopened, _ := leaseByID(env.store, reserved.Lease.ID)
	live, err := liveCount(env.store)
	if err != nil {
		return nil, err
	}
	rows = appendRow(rows, "stale_activation_replan", seed, "restart_reopen", "pkg/lease",
		"C2/C3 no leaked live lease", "state=failed;live=0",
		fmt.Sprintf("state=%s;live=%d", reopened.State, live))

	now = base + 1200
	freshCard := chainCard(now, false)
	source.set(freshCard)
	rows = appendRow(rows, "stale_activation_replan", seed, "replan_window", "pkg/placement",
		"C4 replan after rejection", "booked", windowObservation(now, freshCard, nil, false))
	return rows, nil
}

func scenarioHardEndRestart(seed int64) ([]row, error) {
	base := int64(30000) + seed*1000
	dir, err := os.MkdirTemp("", "contract-closure-hardend-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	source := &mutableCards{cards: []model.Card{chainCard(base, false)}}
	now := base
	env, err := startChainEnv(dir, filepath.Join(dir, "leases.json"), source, &now)
	if err != nil {
		return nil, err
	}
	defer env.close()
	rows := make([]row, 0, 6)
	var reserved admission.LeaseResponse
	status, err := postJSON(env.server.URL+"/reserve", reserveRequest(base, true, fmt.Sprintf("hard-%d", seed)), &reserved)
	if err != nil {
		return nil, err
	}
	status2, err := postJSON(env.server.URL+"/activate", admission.LeaseIDRequest{
		LeaseID: reserved.Lease.ID, RequestID: "activate-hard",
	}, nil)
	if err != nil {
		return nil, err
	}
	active, _ := leaseByID(env.store, reserved.Lease.ID)
	rows = appendRow(rows, "strict_hard_end_restart", seed, "reserve_active", "pkg/admission",
		"C5 active lease with hard end", "status=200;activate=200;state=active",
		fmt.Sprintf("status=%d;activate=%d;state=%s", status, status2, active.State))

	now = base + 500
	rows = appendRow(rows, "strict_hard_end_restart", seed, "strict_hard_end_window", "pkg/placement",
		"C5 strict hard end blocks premature reuse", "no_booking",
		windowObservation(now, chainCard(now, false), []model.Lease{active}, true))

	now = base + 1200
	status, err = postJSON(env.server.URL+"/complete", admission.LeaseIDRequest{
		LeaseID: reserved.Lease.ID, RequestID: "complete-hard-missing",
	}, nil)
	if err != nil {
		return nil, err
	}
	stillActive, _ := leaseByID(env.store, reserved.Lease.ID)
	rows = appendRow(rows, "strict_hard_end_restart", seed, "strict_evidence_gate", "pkg/admission",
		"C3 missing evidence keeps active", "status=409;state=active",
		fmt.Sprintf("status=%d;state=%s", status, stillActive.State))

	now = base + 1300
	status, err = postJSON(env.server.URL+"/complete", admission.LeaseIDRequest{
		LeaseID: reserved.Lease.ID, RequestID: "complete-hard-evidence",
		TerminalEvidence: &lease.TerminalEvidence{
			PodGone: true, DeviceReleased: true,
			ObservedAtMillis: base + 1250, PodGoneAtMillis: base + 1200, DeviceReleasedAtMillis: base + 1250,
		},
	}, nil)
	if err != nil {
		return nil, err
	}
	released, _ := leaseByID(env.store, reserved.Lease.ID)
	rows = appendRow(rows, "strict_hard_end_restart", seed, "strict_evidence_complete", "pkg/admission+pkg/lease",
		"C3 evidence terminalizes once", "status=200;state=released",
		fmt.Sprintf("status=%d;state=%s", status, released.State))

	if err := env.reopen(); err != nil {
		return nil, err
	}
	reopened, _ := leaseByID(env.store, reserved.Lease.ID)
	live, err := liveCount(env.store)
	if err != nil {
		return nil, err
	}
	rows = appendRow(rows, "strict_hard_end_restart", seed, "restart_reopen", "pkg/lease",
		"C2/C3 terminal survives reopen", "state=released;live=0",
		fmt.Sprintf("state=%s;live=%d", reopened.State, live))

	now = base + 1400
	fresh := chainCard(now, false)
	source.set(fresh)
	rows = appendRow(rows, "strict_hard_end_restart", seed, "terminal_replan_window", "pkg/placement",
		"C5 capacity reusable after terminal", "booked", windowObservation(now, fresh, nil, false))
	return rows, nil
}

func scenarioDRAGeneration(seed int64) ([]row, error) {
	base := int64(40000) + seed*1000
	card := model.Card{
		ID: "card-a", Node: "node-a", Form: model.FormWhole, SliceCount: 1,
		MemoryMiB: 1024, DeclaredFreeMiB: 1024, MeasuredFreeMiB: 1024, MeasuredAtMillis: base,
	}
	allocator, err := dra.New([]dra.Pool{{
		ID: "pool-a", Node: "node-a", Generation: 1,
		Devices: []dra.Device{{ID: "device-a", Healthy: true, Card: card}},
	}}, nil)
	if err != nil {
		return nil, err
	}
	rows := make([]row, 0, 5)
	claim1 := dra.Claim{UID: "claim-1", Node: "node-a", Slices: 1, MemoryMiB: 1024}
	_, allocateErr := allocator.Allocate(claim1, base)
	observed := "failed"
	if allocateErr == nil {
		observed = "allocated"
	}
	rows = appendRow(rows, "dra_stale_generation", seed, "dra_allocate_gen1", "pkg/dra",
		"C2 exact device allocation", "allocated", observed)

	_, replaceErr := allocator.ReplacePool("pool-a", dra.Pool{
		ID: "pool-a", Node: "node-a", Generation: 2,
		Devices: []dra.Device{{ID: "device-a", Healthy: true, Card: card}},
	})
	observed = "failed"
	if replaceErr == nil {
		observed = "generation2"
	}
	rows = appendRow(rows, "dra_stale_generation", seed, "dra_replace_pool", "pkg/dra",
		"C2 replacement generation", "generation2", observed)

	claim2 := dra.Claim{UID: "claim-2", Node: "node-a", Slices: 1, MemoryMiB: 1024}
	_, blockedErr := allocator.Allocate(claim2, base)
	observed = "allocated"
	if blockedErr != nil {
		observed = "blocked"
	}
	rows = appendRow(rows, "dra_stale_generation", seed, "dra_stale_blocked", "pkg/dra",
		"C2 stale claim blocks device reuse", "blocked", observed)

	_, released := allocator.Release("claim-1")
	_, afterReleaseErr := allocator.Allocate(claim2, base)
	observed = "failed"
	if released && afterReleaseErr == nil {
		observed = "released_and_reallocated"
	}
	rows = appendRow(rows, "dra_stale_generation", seed, "dra_release_realloc", "pkg/dra",
		"C2 release unblocks device", "released_and_reallocated", observed)

	lifecycle, err := preempt.NewEvictionLifecycle(preempt.EvictionLifecycleConfig{
		LeaseID: "lease-1", PodID: "pod-1", RequestID: "evict-1", AttemptID: "attempt-1", NowMillis: base,
	})
	if err != nil {
		return nil, err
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
	orderObserved := "error"
	if observe(preempt.EvictionObservationSubmissionAccepted, "submit", base+100) == nil &&
		observe(preempt.EvictionObservationPodGone, "pod-gone", base+200) == nil && !lifecycle.RebindAllowed() {
		if observe(preempt.EvictionObservationDeviceReleased, "device-released", base+300) == nil && lifecycle.RebindAllowed() {
			orderObserved = "podgone_blocked;released_allowed"
		}
	}
	rows = appendRow(rows, "dra_stale_generation", seed, "eviction_evidence_order", "pkg/preempt",
		"C3 two-phase evidence order", "podgone_blocked;released_allowed", orderObserved)
	return rows, nil
}

func runExperiment() ([]row, error) {
	rows := make([]row, 0)
	for _, seed := range seedList {
		clean, err := scenarioStrictClean(seed)
		if err != nil {
			return nil, err
		}
		rows = append(rows, clean...)
		stale, err := scenarioStaleReplan(seed)
		if err != nil {
			return nil, err
		}
		rows = append(rows, stale...)
		hard, err := scenarioHardEndRestart(seed)
		if err != nil {
			return nil, err
		}
		rows = append(rows, hard...)
		draRows, err := scenarioDRAGeneration(seed)
		if err != nil {
			return nil, err
		}
		rows = append(rows, draRows...)
	}
	return rows, nil
}

func validateCriteria(rows []row) error {
	if len(rows) == 0 {
		return errors.New("empty closure matrix")
	}
	for _, item := range rows {
		if item.Pass != 1 || item.Verdict != "pass" || item.Expected != item.Observed {
			return fmt.Errorf("row %s/%d/%s failed: expected=%q observed=%q verdict=%s",
				item.Scenario, item.Seed, item.Stage, item.Expected, item.Observed, item.Verdict)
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
			item.Scenario, strconv.FormatInt(item.Seed, 10), item.Stage,
			item.Component, item.Property, item.Expected, item.Observed,
			strconv.Itoa(item.Pass), item.Verdict,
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
	out := flag.String("out", "experiments/contract-closure-matrix/data/contract-closure-matrix.csv", "CSV output path")
	flag.Parse()
	rows, err := runExperiment()
	if err != nil {
		fmt.Fprintf(os.Stderr, "contract-closure-matrix: %v\n", err)
		os.Exit(1)
	}
	if err := validateCriteria(rows); err != nil {
		fmt.Fprintf(os.Stderr, "contract-closure-matrix: %v\n", err)
		os.Exit(1)
	}
	data, err := renderCSV(rows)
	if err != nil {
		fmt.Fprintf(os.Stderr, "contract-closure-matrix: %v\n", err)
		os.Exit(1)
	}
	if err := os.WriteFile(*out, data, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "contract-closure-matrix: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("wrote %d rows to %s\n", len(rows), *out)
}
