package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reservation"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/telemetry"
)

const (
	loopArmContract     = "contract"
	loopArmNoReplan     = "mutant_no_replan"
	loopArmNoSync       = "mutant_no_terminal_sync"
	loopArmNoCancel     = "mutant_no_cancel_followthrough"
	loopArmLegacy       = "legacy_default"
	loopHoldBefore      = int64(500)
	loopReminderLead    = int64(1000)
	loopSearchHorizon   = int64(100_000)
	loopStartOffset     = int64(1000)
	loopDurationMillis  = int64(1000)
	loopPodStartTimeout = int64(500)
)

type loopMatrixClient struct {
	mu             sync.Mutex
	leases         []model.Lease
	activateCalls  int
	unreserveCalls int
	activateErr    error
}

func (c *loopMatrixClient) Reserve(_ context.Context, req admission.AdmitRequest) (admission.LeaseResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, existing := range c.leases {
		if existing.AllocationID != "" && existing.AllocationID == req.AllocationID &&
			(existing.State == model.LeasePending || existing.State == model.LeaseActive) {
			return admission.LeaseResponse{Lease: loopLeaseView(existing)}, nil
		}
	}
	now := req.ScheduledStartMillis
	c.leases = append(c.leases, model.Lease{
		ID: fmt.Sprintf("lease-%d", len(c.leases)+1), PodID: req.Pod.ID, PodUID: req.Pod.PodUID,
		Placement: model.Placement{Node: req.Node, CardID: req.CardID}, State: model.LeasePending,
		DeviceID: req.DeviceID, PartitionID: req.PartitionID, ClaimID: req.ClaimID,
		AllocationID: req.AllocationID, ClaimUID: req.ClaimUID, Source: req.Source,
		ScheduledStartMillis: req.ScheduledStartMillis, ScheduledEndMillis: req.ScheduledEndMillis,
		HardEndMillis: req.HardEndMillis, Slices: req.Pod.Slices, MemoryMiB: req.Pod.MemoryMiB,
		DurationMillis: req.Pod.DurationMillis, StartMillis: now,
	})
	lease := c.leases[len(c.leases)-1]
	return admission.LeaseResponse{Lease: loopLeaseView(lease)}, nil
}

func (c *loopMatrixClient) UnreserveWithRequestID(_ context.Context, leaseID, _ string) (admission.LeaseResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.unreserveCalls++
	for i := range c.leases {
		if c.leases[i].ID == leaseID {
			if c.leases[i].State != model.LeasePending {
				return admission.LeaseResponse{}, fmt.Errorf("lease %s is %s, not pending", leaseID, c.leases[i].State)
			}
			c.leases[i].State = model.LeaseFailed
			return admission.LeaseResponse{Lease: loopLeaseView(c.leases[i])}, nil
		}
	}
	return admission.LeaseResponse{}, fmt.Errorf("lease %s not found", leaseID)
}

func (c *loopMatrixClient) ActivateLeaseWithRequestID(_ context.Context, leaseID, _ string) (model.Lease, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.activateCalls++
	if c.activateErr != nil {
		return model.Lease{}, c.activateErr
	}
	for i := range c.leases {
		if c.leases[i].ID == leaseID {
			if c.leases[i].State != model.LeasePending {
				return model.Lease{}, fmt.Errorf("lease %s is %s, not pending", leaseID, c.leases[i].State)
			}
			c.leases[i].State = model.LeaseActive
			c.leases[i].ActivationMillis = c.leases[i].ScheduledStartMillis
			return c.leases[i], nil
		}
	}
	return model.Lease{}, fmt.Errorf("lease %s not found", leaseID)
}

func (c *loopMatrixClient) StatusLeases(context.Context) ([]model.Lease, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]model.Lease(nil), c.leases...), nil
}

func (c *loopMatrixClient) addLease(lease model.Lease) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.leases = append(c.leases, lease)
}

func (c *loopMatrixClient) completeAll() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range c.leases {
		if c.leases[i].State == model.LeaseActive || c.leases[i].State == model.LeasePending {
			c.leases[i].State = model.LeaseReleased
		}
	}
}

func (c *loopMatrixClient) liveLeaseCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	live := 0
	for _, item := range c.leases {
		if item.State == model.LeasePending || item.State == model.LeaseActive {
			live++
		}
	}
	return live
}

func (c *loopMatrixClient) lastLeaseState() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.leases) == 0 {
		return ""
	}
	return string(c.leases[len(c.leases)-1].State)
}

func loopLeaseView(lease model.Lease) admission.LeaseView {
	return admission.LeaseView{
		ID: lease.ID, PodID: lease.PodID, PodUID: lease.PodUID,
		CardID: lease.Placement.CardID, Node: lease.Placement.Node,
		DeviceID: lease.DeviceID, PartitionID: lease.PartitionID, Source: lease.Source,
		ScheduledStartMillis: lease.ScheduledStartMillis, ScheduledEndMillis: lease.ScheduledEndMillis,
		State: string(lease.State), DurationMillis: lease.DurationMillis,
		Slices: lease.Slices, MemoryMiB: lease.MemoryMiB,
	}
}

type loopMatrixRuntime struct {
	mu                  sync.Mutex
	client              *loopMatrixClient
	requestID           string
	startMillis         int64
	podCreated          bool
	podExists           bool
	podUID              string
	podName             string
	podNode             string
	podPhase            string
	podDeleting         bool
	firstPodUnscheduled bool
	unscheduledServed   bool
	stopCompletionAfter int
	acquireCalls        int
	ensureCalls         int
	stopCalls           int
	deleteClaimCalls    int
	cancelHoldCalls     int
}

func (r *loopMatrixRuntime) AcquireHold(_ context.Context, booking reservation.Booking, nowMillis int64) (reservation.HoldOutcome, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.acquireCalls++
	leaseID := booking.LeaseID
	if leaseID == "" {
		leaseID = fmt.Sprintf("lease-%d", r.acquireCalls)
	}
	claimName := booking.ClaimName
	if claimName == "" {
		claimName = "claim-" + booking.RequestID
	}
	claimUID := booking.ClaimUID
	if claimUID == "" {
		claimUID = "claim-uid-" + booking.RequestID
	}
	podName := booking.PodName
	if podName == "" {
		podName = "pod-" + booking.RequestID
	}
	r.client.addLease(model.Lease{
		ID: leaseID, PodID: booking.Pod.ID, PodUID: booking.PodUID,
		Placement: booking.Placement, State: model.LeasePending,
		AllocationID: booking.RequestID, ClaimID: booking.Namespace + "/" + claimName,
		ClaimUID: claimUID, Source: "reservation",
		ScheduledStartMillis: booking.StartMillis, ScheduledEndMillis: booking.EndMillis,
		Slices: booking.Pod.Slices, MemoryMiB: booking.Pod.MemoryMiB,
		DurationMillis: booking.Pod.DurationMillis, StartMillis: nowMillis,
	})
	return reservation.HoldOutcome{
		LeaseID: leaseID, LeaseState: string(model.LeasePending),
		ClaimName: claimName, ClaimUID: claimUID, PodName: podName,
	}, nil
}

func (r *loopMatrixRuntime) EnsurePod(_ context.Context, booking reservation.Booking, _ int64) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureCalls++
	if r.podUID == "" {
		r.podUID = "pod-uid-" + booking.RequestID
	}
	if r.podName == "" {
		r.podName = "pod-" + booking.RequestID
	}
	r.podCreated = true
	r.podExists = true
	r.podDeleting = false
	if r.firstPodUnscheduled && !r.unscheduledServed {
		r.unscheduledServed = true
		r.podNode = ""
		r.podPhase = "Pending"
	} else {
		r.podNode = booking.Placement.Node
		r.podPhase = "Running"
	}
	return r.podUID, nil
}

func (r *loopMatrixRuntime) ObservePod(_ context.Context, _ reservation.Booking) (PodObservation, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopCompletionAfter > 0 && r.stopCalls >= r.stopCompletionAfter {
		return PodObservation{}, nil
	}
	if !r.podCreated || !r.podExists {
		return PodObservation{}, nil
	}
	return PodObservation{
		Exists: true, UID: r.podUID, Phase: r.podPhase, NodeName: r.podNode,
		Deleting: r.podDeleting,
	}, nil
}

func (r *loopMatrixRuntime) StopPod(_ context.Context, _ reservation.Booking) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stopCalls++
	if r.stopCompletionAfter > 0 && r.stopCalls >= r.stopCompletionAfter {
		r.podExists = false
		r.podDeleting = false
		r.podPhase = "Succeeded"
		r.client.completeAll()
	}
	return nil
}

func (r *loopMatrixRuntime) CancelHold(_ context.Context, _ reservation.Booking) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cancelHoldCalls++
	return nil
}

func (r *loopMatrixRuntime) DeleteClaim(_ context.Context, _ reservation.Booking) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.deleteClaimCalls++
	return nil
}

func (r *loopMatrixRuntime) NodeReady(context.Context, string) (bool, error) { return true, nil }

type loopMatrixRow struct {
	Scenario         string
	Arm              string
	Seed             int64
	Ticks            int
	TerminalState    string
	Stuck            int
	LiveLeases       int
	LastLeaseState   string
	ActivateCalls    int
	UnreserveCalls   int
	StopCalls        int
	DeleteClaimCalls int
	PrematureRelease int
	SafetyViolation  int
	OracleViolation  int
	Verdict          string
}

var loopMatrixHeader = []string{
	"scenario", "arm", "seed", "ticks", "terminal_state", "stuck",
	"live_leases", "last_lease_state", "activate_calls", "unreserve_calls",
	"stop_calls", "delete_claim_calls", "premature_release",
	"safety_violation", "oracle_violation", "verdict",
}

var loopScenarios = []string{
	"normal_lifecycle", "pod_start_timeout", "crash_adoption",
	"active_cancel_unprepare", "strict_hard_end",
}

func loopArmsFor(scenario string) []string {
	switch scenario {
	case "normal_lifecycle":
		return []string{loopArmContract, loopArmNoSync}
	case "pod_start_timeout":
		return []string{loopArmContract, loopArmNoReplan}
	case "crash_adoption":
		return []string{loopArmContract}
	case "active_cancel_unprepare":
		return []string{loopArmContract, loopArmNoCancel}
	case "strict_hard_end":
		return []string{loopArmContract, loopArmLegacy}
	default:
		return nil
	}
}

func writeLoopSnapshot(t *testing.T, path string, sampledAt int64) {
	t.Helper()
	data, err := json.Marshal(telemetry.Snapshot{
		SampledAtMillis: sampledAt,
		Cards: []telemetry.Card{{
			ID: "card-a", Node: "node-a", Form: "whole", SliceCount: 1,
			MemoryMiB: 4096, FreeMiB: 4096, UsedMiB: 0, SampledAtMillis: sampledAt,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func newLoopController(runtime *loopMatrixRuntime, dir, snapshotPath, queuePath string, strict bool) *Controller {
	return &Controller{
		QueueFile: queuePath, NotificationFile: filepath.Join(dir, "notifications.json"),
		SnapshotPath:     snapshotPath,
		Gate:             reconcile.Gate{MarginMiB: 0, MaxAgeMillis: loopSearchHorizon},
		Scorer:           scoring.Scorer{Weights: scoring.Weights{Gap: 1, Packing: 1}},
		HoldBeforeMillis: loopHoldBefore, ReminderLead: loopReminderLead,
		SearchHorizon: loopSearchHorizon, Registry: metrics.New(), KeepTerminal: 20,
		Runtime: runtime, PodStartTimeoutMillis: loopPodStartTimeout,
		StrictHardEnd: strict,
	}
}

func addLoopRequest(t *testing.T, queuePath, requestID string, start int64) {
	t.Helper()
	q, err := reservation.NewQueue(queuePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := q.AddRequest(reservation.Request{
		ID: requestID,
		Pod: model.Pod{
			ID: "ns/" + requestID, Slices: 1, MemoryMiB: 4096,
			DurationMillis: loopDurationMillis, Tenant: "tenant-a",
		},
		EarliestStartMillis: start, DurationMillis: loopDurationMillis,
		Contact: "user@example.invalid",
	}); err != nil {
		t.Fatal(err)
	}
}

func loopReconcile(t *testing.T, ctrl *Controller, client AdmissionClient, now int64, ticks *int) {
	t.Helper()
	if _, err := ctrl.Reconcile(context.Background(), now, client); err != nil {
		t.Fatalf("reconcile at %d: %v", now, err)
	}
	*ticks++
}

func loopBookingState(queuePath string) string {
	q, err := reservation.NewQueue(queuePath)
	if err != nil {
		return "load_error"
	}
	bookings := q.Bookings()
	if len(bookings) == 0 {
		if len(q.Requests()) > 0 {
			return "queued"
		}
		return "none"
	}
	return bookings[0].State
}

func runLoopMatrixCase(t *testing.T, scenario, arm string, seed int64) loopMatrixRow {
	t.Helper()
	base := int64(10_000) + seed*1_000
	start := base + loopStartOffset
	requestID := fmt.Sprintf("req-%d", seed)
	dir := t.TempDir()
	snapshotPath := filepath.Join(dir, "snapshot.json")
	queuePath := filepath.Join(dir, "reservations.json")
	writeLoopSnapshot(t, snapshotPath, base)
	addLoopRequest(t, queuePath, requestID, start)

	client := &loopMatrixClient{}
	runtime := &loopMatrixRuntime{client: client, requestID: requestID, startMillis: start}
	strict := scenario == "strict_hard_end" && arm != loopArmLegacy
	ctrl := newLoopController(runtime, dir, snapshotPath, queuePath, strict)
	ticks := 0

	switch scenario {
	case "normal_lifecycle":
		for _, now := range []int64{base, base + 500, base + 1000} {
			loopReconcile(t, ctrl, client, now, &ticks)
		}
		if arm == loopArmContract {
			runtime.mu.Lock()
			runtime.podExists = false
			runtime.mu.Unlock()
			client.completeAll()
			loopReconcile(t, ctrl, client, base+1100, &ticks)
		}
	case "pod_start_timeout":
		runtime.firstPodUnscheduled = true
		for _, now := range []int64{base, base + 500, base + 1000, base + 1500} {
			loopReconcile(t, ctrl, client, now, &ticks)
		}
		if arm == loopArmContract {
			for _, now := range []int64{base + 2000, base + 2500, base + 3000, base + 3500, base + 4000} {
				loopReconcile(t, ctrl, client, now, &ticks)
				if loopBookingState(queuePath) == "active" {
					break
				}
			}
			if loopBookingState(queuePath) == "active" {
				runtime.mu.Lock()
				runtime.podExists = false
				runtime.mu.Unlock()
				client.completeAll()
				loopReconcile(t, ctrl, client, base+4500, &ticks)
			}
		}
	case "crash_adoption":
		client.addLease(model.Lease{
			ID: "lease-adopted", PodID: "ns/" + requestID,
			Placement: model.Placement{Node: "node-a", CardID: "card-a"},
			State:     model.LeasePending, AllocationID: requestID,
			ClaimID: "default/claim-" + requestID, ClaimUID: "claim-uid-" + requestID,
			Source: "reservation", ScheduledStartMillis: start,
			ScheduledEndMillis: start + loopDurationMillis,
			Slices:             1, MemoryMiB: 4096, DurationMillis: loopDurationMillis,
			StartMillis: base + 500,
		})
		for _, now := range []int64{base, base + 500, base + 1000} {
			loopReconcile(t, ctrl, client, now, &ticks)
			if loopBookingState(queuePath) == "active" {
				break
			}
		}
		if loopBookingState(queuePath) == "active" {
			runtime.mu.Lock()
			runtime.podExists = false
			runtime.mu.Unlock()
			client.completeAll()
			loopReconcile(t, ctrl, client, base+1100, &ticks)
		}
	case "active_cancel_unprepare":
		for _, now := range []int64{base, base + 500, base + 1000} {
			loopReconcile(t, ctrl, client, now, &ticks)
		}
		runtime.mu.Lock()
		runtime.stopCompletionAfter = 2
		runtime.mu.Unlock()
		if err := ctrl.Cancel(context.Background(), requestID, base+1100, client); err != nil {
			t.Fatalf("cancel at %d: %v", base+1100, err)
		}
		if arm == loopArmContract {
			loopReconcile(t, ctrl, client, base+1200, &ticks)
			loopReconcile(t, ctrl, client, base+1300, &ticks)
		}
	case "strict_hard_end":
		for _, now := range []int64{base, base + 500, base + 1000} {
			loopReconcile(t, ctrl, client, now, &ticks)
		}
		runtime.mu.Lock()
		runtime.stopCompletionAfter = 1
		runtime.mu.Unlock()
		loopReconcile(t, ctrl, client, start+loopDurationMillis, &ticks)
		if strict {
			loopReconcile(t, ctrl, client, start+loopDurationMillis+100, &ticks)
		}
	}

	terminal := loopBookingState(queuePath)
	runtime.mu.Lock()
	stopCalls := runtime.stopCalls
	deleteClaimCalls := runtime.deleteClaimCalls
	podExists := runtime.podExists
	runtime.mu.Unlock()
	live := client.liveLeaseCount()
	premature := 0
	if (terminal == "completed" || terminal == "cancelled") && podExists {
		premature++
	}
	if (terminal == "completed" || terminal == "cancelled") && live > 0 {
		premature++
	}
	safety := premature
	if live > 1 {
		safety++
	}
	stuck := 0
	if terminal != "completed" && terminal != "cancelled" {
		stuck = 1
	}
	expectedTerminal, expectedLive := loopOracle(scenario, arm)
	row := loopMatrixRow{
		Scenario: scenario, Arm: arm, Seed: seed, Ticks: ticks,
		TerminalState: terminal, Stuck: stuck, LiveLeases: live,
		LastLeaseState: client.lastLeaseState(), ActivateCalls: client.activateCalls,
		UnreserveCalls: client.unreserveCalls, StopCalls: stopCalls,
		DeleteClaimCalls: deleteClaimCalls, PrematureRelease: premature,
		SafetyViolation: safety,
	}
	if terminal != expectedTerminal || live != expectedLive || safety != 0 {
		row.OracleViolation = 1
	}
	if row.OracleViolation == 0 {
		row.Verdict = "pass"
	} else if arm == loopArmContract {
		row.Verdict = "contract_failed"
	} else {
		row.Verdict = "mutant_missed"
	}
	return row
}

func loopOracle(scenario, arm string) (terminal string, liveLeases int) {
	switch scenario {
	case "normal_lifecycle":
		if arm == loopArmContract {
			return "completed", 0
		}
		return "active", 1
	case "pod_start_timeout":
		if arm == loopArmContract {
			return "completed", 0
		}
		return "planned", 0
	case "crash_adoption":
		return "completed", 0
	case "active_cancel_unprepare":
		if arm == loopArmContract {
			return "cancelled", 0
		}
		return "cancelling", 1
	case "strict_hard_end":
		if arm == loopArmContract {
			return "completed", 0
		}
		return "active", 1
	default:
		return "none", 0
	}
}

func runLoopMatrix(t *testing.T) []loopMatrixRow {
	t.Helper()
	var rows []loopMatrixRow
	for _, scenario := range loopScenarios {
		for _, arm := range loopArmsFor(scenario) {
			for _, seed := range []int64{1, 2, 3} {
				rows = append(rows, runLoopMatrixCase(t, scenario, arm, seed))
			}
		}
	}
	return rows
}

func validateLoopCriteria(rows []loopMatrixRow) error {
	if len(rows) != 27 {
		return fmt.Errorf("got %d rows, want 27", len(rows))
	}
	for _, row := range rows {
		if row.OracleViolation != 0 || row.Verdict != "pass" {
			return fmt.Errorf("row %+v failed oracle", row)
		}
		if row.SafetyViolation != 0 || row.PrematureRelease != 0 {
			return fmt.Errorf("row %+v recorded safety violation", row)
		}
		if row.Arm == loopArmContract && row.Stuck != 0 {
			return fmt.Errorf("contract row stuck: %+v", row)
		}
		if row.Arm != loopArmContract && row.Stuck != 1 {
			return fmt.Errorf("mutant/legacy row unexpectedly terminal: %+v", row)
		}
	}
	return nil
}

func renderLoopCSV(rows []loopMatrixRow) ([]byte, error) {
	var buffer bytes.Buffer
	writer := csv.NewWriter(&buffer)
	if err := writer.Write(loopMatrixHeader); err != nil {
		return nil, err
	}
	for _, row := range rows {
		record := []string{
			row.Scenario, row.Arm, strconv.FormatInt(row.Seed, 10),
			strconv.Itoa(row.Ticks), row.TerminalState, strconv.Itoa(row.Stuck),
			strconv.Itoa(row.LiveLeases), row.LastLeaseState,
			strconv.Itoa(row.ActivateCalls), strconv.Itoa(row.UnreserveCalls),
			strconv.Itoa(row.StopCalls), strconv.Itoa(row.DeleteClaimCalls),
			strconv.Itoa(row.PrematureRelease), strconv.Itoa(row.SafetyViolation),
			strconv.Itoa(row.OracleViolation), row.Verdict,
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

func controllerLoopOutputPath() (string, error) {
	out := os.Getenv("CONTROLLER_LOOP_OUT")
	if out == "" || out == "stdout" {
		return "", nil
	}
	if filepath.IsAbs(out) || strings.Contains(out, "..") {
		return "", fmt.Errorf("CONTROLLER_LOOP_OUT must be a relative path without parent traversal")
	}
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", "..", ".."))
	if err != nil {
		return "", err
	}
	allowedRoot := filepath.Join(repoRoot, "experiments", "controller-loop", "data")
	target := filepath.Join(repoRoot, filepath.FromSlash(out))
	rel, err := filepath.Rel(allowedRoot, target)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") || strings.Contains(rel, "..") || filepath.IsAbs(rel) {
		return "", fmt.Errorf("CONTROLLER_LOOP_OUT must stay under experiments/controller-loop/data")
	}
	return target, nil
}

// TestControllerLoopMatrix drives the real reservation Controller.Reconcile
// loop against deterministic fake Kubernetes/admission surfaces. When
// CONTROLLER_LOOP_OUT is set to a path relative to the repository root under
// experiments/controller-loop/data, it writes the frozen-grid CSV there;
// ordinary test runs never write the repository.
func TestControllerLoopMatrix(t *testing.T) {
	rows := runLoopMatrix(t)
	if err := validateLoopCriteria(rows); err != nil {
		t.Fatal(err)
	}
	data, err := renderLoopCSV(rows)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := renderLoopCSV(runLoopMatrix(t)); err != nil || string(again) != string(data) {
		t.Fatalf("deterministic repeat mismatch: %v", err)
	}
	target, err := controllerLoopOutputPath()
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("CONTROLLER_LOOP_OUT") == "stdout" {
		fmt.Printf("BEGIN_CONTROLLER_LOOP_CSV\n%sEND_CONTROLLER_LOOP_CSV\n", data)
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
