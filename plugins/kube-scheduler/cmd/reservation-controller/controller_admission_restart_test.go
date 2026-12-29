package main

import (
	"context"
	"encoding/csv"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reservation"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

type restartCardSource struct {
	mu    sync.Mutex
	cards []model.Card
}

func (s *restartCardSource) Cards(int64) ([]model.Card, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]model.Card(nil), s.cards...), nil
}

func (s *restartCardSource) set(cards ...model.Card) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cards = append([]model.Card(nil), cards...)
}

func restartCard(sampledAt int64) model.Card {
	return model.Card{
		ID: "card-a", Node: "node-a", Form: model.FormWhole, SliceCount: 4,
		MemoryMiB: 4096, DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096, MeasuredUsedMiB: 0,
		MeasuredAtMillis: sampledAt,
	}
}

type httpWorkloadRuntime struct {
	mu          sync.Mutex
	client      *admissionclient.Client
	requestID   string
	leaseID     string
	podUID      string
	podName     string
	podNode     string
	podPhase    string
	podExists   bool
	firstLease  string
	reserveSeen int
}

func (r *httpWorkloadRuntime) setClient(client *admissionclient.Client) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.client = client
}

func (r *httpWorkloadRuntime) AcquireHold(ctx context.Context, booking reservation.Booking, _ int64) (reservation.HoldOutcome, error) {
	r.mu.Lock()
	r.reserveSeen++
	attempt := r.reserveSeen
	client := r.client
	r.mu.Unlock()
	resp, err := client.Reserve(ctx, admission.AdmitRequest{
		Pod: protocol.Pod{
			ID: booking.Pod.ID, PodUID: booking.Pod.PodUID, Slices: booking.Pod.Slices,
			MemoryMiB: booking.Pod.MemoryMiB, DurationMillis: booking.Pod.DurationMillis,
			DeadlineMillis: booking.Pod.DeadlineMillis, Priority: booking.Pod.Priority,
			Tenant: booking.Pod.Tenant, Sensitive: booking.Pod.Sensitive,
		},
		CardID: booking.Placement.CardID, Node: booking.Placement.Node,
		AllocationID: booking.RequestID, Source: "reservation",
		ScheduledStartMillis: booking.StartMillis, ScheduledEndMillis: booking.EndMillis,
		RequestID: fmt.Sprintf("hold-%s-%d", booking.RequestID, attempt),
	})
	if err != nil {
		return reservation.HoldOutcome{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.leaseID = resp.Lease.ID
	if r.firstLease == "" {
		r.firstLease = resp.Lease.ID
	}
	return reservation.HoldOutcome{
		LeaseID: resp.Lease.ID, LeaseState: resp.Lease.State,
		ClaimName: "claim-" + booking.RequestID, ClaimUID: "claim-uid-" + booking.RequestID,
		PodName: "pod-" + booking.RequestID,
	}, nil
}

func (r *httpWorkloadRuntime) EnsurePod(_ context.Context, booking reservation.Booking, _ int64) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.podUID == "" {
		r.podUID = "pod-uid-" + booking.RequestID
	}
	if r.podName == "" {
		r.podName = "pod-" + booking.RequestID
	}
	r.podExists = true
	r.podNode = booking.Placement.Node
	r.podPhase = "Running"
	return r.podUID, nil
}

func (r *httpWorkloadRuntime) ObservePod(context.Context, reservation.Booking) (PodObservation, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.podExists {
		return PodObservation{}, nil
	}
	return PodObservation{Exists: true, UID: r.podUID, Phase: r.podPhase, NodeName: r.podNode}, nil
}

func (r *httpWorkloadRuntime) StopPod(context.Context, reservation.Booking) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.podExists = false
	r.podPhase = "Succeeded"
	return nil
}

func (r *httpWorkloadRuntime) CancelHold(context.Context, reservation.Booking) error  { return nil }
func (r *httpWorkloadRuntime) DeleteClaim(context.Context, reservation.Booking) error { return nil }
func (r *httpWorkloadRuntime) NodeReady(context.Context, string) (bool, error)        { return true, nil }

func (r *httpWorkloadRuntime) leaseIDValue() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.leaseID
}

func (r *httpWorkloadRuntime) firstLeaseID() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.firstLease
}

func (r *httpWorkloadRuntime) clearPod() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.podExists = false
}

type restartedAdmission struct {
	store  *lease.Store
	server *httptest.Server
	client *admissionclient.Client
}

func startRestartAdmission(t *testing.T, journalPath string, cards admission.CardSource, now *int64, strictActivation, strictEvidence bool) *restartedAdmission {
	t.Helper()
	store, err := lease.OpenStore(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := admission.NewHandler(admission.Config{
		Store:                   store,
		Gate:                    reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		Checker:                 feasibility.Checker{},
		Cards:                   cards,
		RequireFreshActivation:  strictActivation,
		RequireTerminalEvidence: strictEvidence,
		Now:                     func() int64 { return *now },
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler.Mux())
	client, err := admissionclient.New(server.URL, "")
	if err != nil {
		server.Close()
		t.Fatal(err)
	}
	return &restartedAdmission{store: store, server: server, client: client}
}

func newRestartController(dir, snapshotPath, queuePath string, runtime WorkloadRuntime, now *int64) *Controller {
	return &Controller{
		QueueFile: queuePath, NotificationFile: filepath.Join(dir, "notifications.json"),
		SnapshotPath:     snapshotPath,
		Gate:             reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 100000, NowMillis: *now},
		Scorer:           scoring.Scorer{Weights: scoring.Weights{Gap: 1, Packing: 1}},
		HoldBeforeMillis: 500, ReminderLead: 1000, SearchHorizon: 100000,
		Registry: metrics.New(), KeepTerminal: 20, Runtime: runtime,
		PodStartTimeoutMillis: 500,
	}
}

type controllerRestartRow struct {
	Scenario         string
	Seed             int64
	Ticks            int
	TerminalState    string
	Stuck            int
	RestartPreserved int
	RejectionHandled int
	SafetyViolation  int
	OracleViolation  int
	Verdict          string
}

var controllerRestartHeader = []string{
	"scenario", "seed", "ticks", "terminal_state", "stuck",
	"restart_preserved", "rejection_handled", "safety_violation",
	"oracle_violation", "verdict",
}

var controllerRestartScenarios = []string{
	"normal_http_journal", "admission_restart", "controller_restart",
	"strict_activation_replan", "strict_evidence_completion",
}

func reconcileRestart(t *testing.T, ctrl *Controller, client AdmissionClient, now int64, ticks *int) {
	t.Helper()
	if _, err := ctrl.Reconcile(context.Background(), now, client); err != nil {
		t.Fatalf("reconcile at %d: %v", now, err)
	}
	*ticks++
}

func runControllerRestartCase(t *testing.T, scenario string, seed int64) controllerRestartRow {
	t.Helper()
	base := int64(20_000) + seed*1_000
	start := base + 1000
	requestID := fmt.Sprintf("restart-req-%d", seed)
	dir := t.TempDir()
	snapshotPath := filepath.Join(dir, "snapshot.json")
	queuePath := filepath.Join(dir, "reservations.json")
	journalPath := filepath.Join(dir, "leases.json")
	writeLoopSnapshot(t, snapshotPath, base)
	addLoopRequest(t, queuePath, requestID, start)

	source := &restartCardSource{}
	source.set(restartCard(base))
	now := base
	strictActivation := scenario == "strict_activation_replan"
	strictEvidence := scenario == "strict_evidence_completion"
	admissionState := startRestartAdmission(t, journalPath, source, &now, strictActivation, strictEvidence)
	defer admissionState.server.Close()

	runtime := &httpWorkloadRuntime{client: admissionState.client, requestID: requestID}
	ctrl := newRestartController(dir, snapshotPath, queuePath, runtime, &now)
	ticks := 0
	ctx := context.Background()

	switch scenario {
	case "normal_http_journal", "strict_evidence_completion":
		for _, tick := range []int64{base, base + 500, base + 1000} {
			now = tick
			ctrl.Gate.NowMillis = now
			reconcileRestart(t, ctrl, admissionState.client, now, &ticks)
		}
		leaseID := runtime.leaseIDValue()
		now = base + 1100
		if scenario == "strict_evidence_completion" {
			if _, err := admissionState.client.CompleteLeaseWithRequestID(ctx, leaseID, "complete-no-evidence"); err == nil {
				t.Fatal("strict evidence completion without evidence succeeded")
			}
			if _, err := admissionState.client.CompleteLeaseWithEvidence(ctx, leaseID, "complete-with-evidence", lease.TerminalEvidence{
				PodGone: true, DeviceReleased: true,
				ObservedAtMillis: base + 1100, PodGoneAtMillis: base + 1050, DeviceReleasedAtMillis: base + 1100,
			}); err != nil {
				t.Fatalf("complete with evidence: %v", err)
			}
		} else {
			if _, err := admissionState.client.CompleteLeaseWithRequestID(ctx, leaseID, "complete-ok"); err != nil {
				t.Fatalf("complete: %v", err)
			}
		}
		runtime.clearPod()
		now = base + 1100
		ctrl.Gate.NowMillis = now
		reconcileRestart(t, ctrl, admissionState.client, now, &ticks)
	case "admission_restart":
		for _, tick := range []int64{base, base + 500} {
			now = tick
			ctrl.Gate.NowMillis = now
			reconcileRestart(t, ctrl, admissionState.client, now, &ticks)
		}
		leaseID := runtime.leaseIDValue()
		oldServer := admissionState.server
		oldServer.Close()
		now = base + 500
		restarted := startRestartAdmission(t, journalPath, source, &now, false, false)
		defer restarted.server.Close()
		snap, err := restarted.store.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		preserved := false
		for _, item := range snap.Leases {
			if item.ID == leaseID && item.State == model.LeasePending {
				preserved = true
			}
		}
		runtime.setClient(restarted.client)
		now = base + 1000
		ctrl.Gate.NowMillis = now
		reconcileRestart(t, ctrl, restarted.client, now, &ticks)
		if _, err := restarted.client.CompleteLeaseWithRequestID(ctx, leaseID, "complete-after-restart"); err != nil {
			t.Fatalf("complete after admission restart: %v", err)
		}
		runtime.clearPod()
		now = base + 1100
		ctrl.Gate.NowMillis = now
		reconcileRestart(t, ctrl, restarted.client, now, &ticks)
		return makeControllerRestartRow(t, scenario, seed, ticks, loopBookingState(queuePath), preserved, false, 0)
	case "controller_restart":
		for _, tick := range []int64{base, base + 500} {
			now = tick
			ctrl.Gate.NowMillis = now
			reconcileRestart(t, ctrl, admissionState.client, now, &ticks)
		}
		oldRuntime := runtime
		restartedRuntime := &httpWorkloadRuntime{client: admissionState.client, requestID: requestID}
		now = base + 1000
		restartedController := newRestartController(dir, snapshotPath, queuePath, restartedRuntime, &now)
		restartedController.Gate.NowMillis = now
		reconcileRestart(t, restartedController, admissionState.client, now, &ticks)
		leaseID := restartedRuntime.leaseIDValue()
		if leaseID == "" {
			leaseID = oldRuntime.leaseIDValue()
		}
		preserved := leaseID != "" && leaseID == oldRuntime.leaseIDValue()
		if _, err := admissionState.client.CompleteLeaseWithRequestID(ctx, leaseID, "complete-after-controller-restart"); err != nil {
			t.Fatalf("complete after controller restart: %v", err)
		}
		restartedRuntime.clearPod()
		now = base + 1100
		restartedController.Gate.NowMillis = now
		reconcileRestart(t, restartedController, admissionState.client, now, &ticks)
		return makeControllerRestartRow(t, scenario, seed, ticks, loopBookingState(queuePath), preserved, false, 0)
	case "strict_activation_replan":
		for _, tick := range []int64{base, base + 500} {
			now = tick
			ctrl.Gate.NowMillis = now
			reconcileRestart(t, ctrl, admissionState.client, now, &ticks)
		}
		firstLease := runtime.firstLeaseID()
		// Make the trusted card sample stale at activation time; the controller
		// must receive the strict activation rejection, reset, replan, and finish
		// after a fresh card is available again.
		source.set(restartCard(base - 5000))
		now = base + 1000
		ctrl.Gate.NowMillis = now
		reconcileRestart(t, ctrl, admissionState.client, now, &ticks)
		rejectionHandled := false
		if snap, err := admissionState.store.Snapshot(); err == nil {
			for _, item := range snap.Leases {
				if item.ID == firstLease && item.State == model.LeaseFailed {
					rejectionHandled = true
				}
			}
		}
		for i := 0; i < 6; i++ {
			now += 500
			source.set(restartCard(now))
			ctrl.Gate.NowMillis = now
			reconcileRestart(t, ctrl, admissionState.client, now, &ticks)
			if loopBookingState(queuePath) == "active" {
				break
			}
		}
		leaseID := runtime.leaseIDValue()
		if leaseID != "" && loopBookingState(queuePath) == "active" {
			if _, err := admissionState.client.CompleteLeaseWithRequestID(ctx, leaseID, "complete-after-replan"); err != nil {
				t.Fatalf("complete after strict replan: %v", err)
			}
			runtime.clearPod()
			now += 100
			ctrl.Gate.NowMillis = now
			reconcileRestart(t, ctrl, admissionState.client, now, &ticks)
		}
		return makeControllerRestartRow(t, scenario, seed, ticks, loopBookingState(queuePath), true, rejectionHandled, 0)
	default:
		t.Fatalf("unknown scenario %q", scenario)
	}
	terminal := loopBookingState(queuePath)
	preserved := true
	return makeControllerRestartRow(t, scenario, seed, ticks, terminal, preserved, false, 0)
}

func makeControllerRestartRow(t *testing.T, scenario string, seed int64, ticks int, terminal string, restartPreserved, rejectionHandled bool, safety int) controllerRestartRow {
	t.Helper()
	stuck := 0
	if terminal != "completed" && terminal != "cancelled" {
		stuck = 1
	}
	row := controllerRestartRow{
		Scenario: scenario, Seed: seed, Ticks: ticks, TerminalState: terminal, Stuck: stuck,
		RestartPreserved: boolInt(restartPreserved), RejectionHandled: boolInt(rejectionHandled),
		SafetyViolation: safety,
	}
	if terminal != "completed" || safety != 0 {
		row.OracleViolation = 1
		row.Verdict = "contract_failed"
	} else {
		row.Verdict = "pass"
	}
	if scenario == "strict_activation_replan" && !rejectionHandled {
		row.OracleViolation = 1
		row.Verdict = "contract_failed"
	}
	return row
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func runControllerRestartMatrix(t *testing.T) []controllerRestartRow {
	t.Helper()
	rows := make([]controllerRestartRow, 0, len(controllerRestartScenarios)*3)
	for _, scenario := range controllerRestartScenarios {
		for _, seed := range []int64{1, 2, 3} {
			rows = append(rows, runControllerRestartCase(t, scenario, seed))
		}
	}
	return rows
}

func validateControllerRestartCriteria(rows []controllerRestartRow) error {
	if len(rows) != 15 {
		return fmt.Errorf("got %d rows, want 15", len(rows))
	}
	for _, row := range rows {
		if row.OracleViolation != 0 || row.Verdict != "pass" {
			return fmt.Errorf("row %+v failed oracle", row)
		}
		if row.Stuck != 0 || row.SafetyViolation != 0 {
			return fmt.Errorf("row %+v stuck or unsafe", row)
		}
	}
	return nil
}

func renderControllerRestartCSV(rows []controllerRestartRow) ([]byte, error) {
	var builder strings.Builder
	writer := csv.NewWriter(&builder)
	if err := writer.Write(controllerRestartHeader); err != nil {
		return nil, err
	}
	for _, row := range rows {
		if err := writer.Write([]string{
			row.Scenario, strconv.FormatInt(row.Seed, 10), strconv.Itoa(row.Ticks),
			row.TerminalState, strconv.Itoa(row.Stuck), strconv.Itoa(row.RestartPreserved),
			strconv.Itoa(row.RejectionHandled), strconv.Itoa(row.SafetyViolation),
			strconv.Itoa(row.OracleViolation), row.Verdict,
		}); err != nil {
			return nil, err
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return nil, err
	}
	return []byte(builder.String()), nil
}

func controllerRestartOutputPath() (string, error) {
	out := os.Getenv("CONTROLLER_RESTART_OUT")
	if out == "" || out == "stdout" {
		return "", nil
	}
	if filepath.IsAbs(out) || strings.Contains(out, "..") {
		return "", fmt.Errorf("CONTROLLER_RESTART_OUT must be a relative path without parent traversal")
	}
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", "..", ".."))
	if err != nil {
		return "", err
	}
	allowedRoot := filepath.Join(repoRoot, "experiments", "controller-admission-restart", "data")
	target := filepath.Join(repoRoot, filepath.FromSlash(out))
	rel, err := filepath.Rel(allowedRoot, target)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") || strings.Contains(rel, "..") || filepath.IsAbs(rel) {
		return "", fmt.Errorf("CONTROLLER_RESTART_OUT must stay under experiments/controller-admission-restart/data")
	}
	return target, nil
}

func TestControllerAdmissionRestartMatrix(t *testing.T) {
	rows := runControllerRestartMatrix(t)
	if err := validateControllerRestartCriteria(rows); err != nil {
		t.Fatal(err)
	}
	data, err := renderControllerRestartCSV(rows)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := renderControllerRestartCSV(runControllerRestartMatrix(t)); err != nil || string(again) != string(data) {
		t.Fatalf("deterministic repeat mismatch: %v", err)
	}
	target, err := controllerRestartOutputPath()
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("CONTROLLER_RESTART_OUT") == "stdout" {
		fmt.Printf("BEGIN_CONTROLLER_RESTART_CSV\n%sEND_CONTROLLER_RESTART_CSV\n", data)
	}
	if target != "" {
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
