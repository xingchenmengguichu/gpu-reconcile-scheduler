package main

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reservation"
)

const (
	restartV2KindNone       = "none"
	restartV2KindAdmission  = "admission"
	restartV2KindController = "controller"
	restartV2PreservedNA    = "na"
)

func restartV2LiveLeaseState(state model.LeaseState) bool {
	return state == model.LeasePending || state == model.LeaseActive
}

func restartV2TerminalLeaseState(state model.LeaseState) bool {
	switch state {
	case model.LeaseReleased, model.LeaseExpired, model.LeaseFailed:
		return true
	default:
		return false
	}
}

func restartV2LiveBookingState(state string) bool {
	switch state {
	case "held", "starting", "active", "cancelling", "resetting":
		return true
	default:
		return false
	}
}

func restartV2TerminalBookingState(state string) bool {
	return state == "completed" || state == "cancelled"
}

// restartV2SafetyViolations computes contract-safety violations from one real
// lease-store snapshot and one reservation-queue snapshot. previous carries the
// terminal lease states observed on earlier ticks so a terminal lease that
// becomes live again (or changes terminal state) is detected rather than
// forgotten. The function is pure and deterministic; negative-control tests
// feed it constructed duplicate/resurrected leases to prove it is not constant.
func restartV2SafetyViolations(previous map[string]model.LeaseState, leases []model.Lease, bookings []reservation.Booking) ([]string, map[string]model.LeaseState) {
	nextTerminal := make(map[string]model.LeaseState, len(previous)+len(leases))
	for id, state := range previous {
		nextTerminal[id] = state
	}
	sortedLeases := append([]model.Lease(nil), leases...)
	sort.Slice(sortedLeases, func(i, j int) bool { return sortedLeases[i].ID < sortedLeases[j].ID })
	sortedBookings := append([]reservation.Booking(nil), bookings...)
	sort.Slice(sortedBookings, func(i, j int) bool { return sortedBookings[i].RequestID < sortedBookings[j].RequestID })

	var violations []string
	liveAllocation := map[string][]string{}
	liveClaimID := map[string][]string{}
	liveClaimUID := map[string][]string{}
	liveDevice := map[string][]string{}
	livePodUID := map[string][]string{}
	leaseByID := make(map[string]model.Lease, len(sortedLeases))
	for _, item := range sortedLeases {
		leaseByID[item.ID] = item
		if prior, seen := previous[item.ID]; seen && restartV2TerminalLeaseState(prior) {
			if restartV2LiveLeaseState(item.State) {
				violations = append(violations, fmt.Sprintf("terminal_lease_resurrected:%s:%s->%s", item.ID, prior, item.State))
			} else if item.State != prior {
				violations = append(violations, fmt.Sprintf("terminal_state_changed:%s:%s->%s", item.ID, prior, item.State))
			}
		}
		if restartV2TerminalLeaseState(item.State) {
			nextTerminal[item.ID] = item.State
		}
		if !restartV2LiveLeaseState(item.State) {
			continue
		}
		if item.AllocationID != "" {
			liveAllocation[item.AllocationID] = append(liveAllocation[item.AllocationID], item.ID)
		}
		if item.ClaimID != "" {
			liveClaimID[item.ClaimID] = append(liveClaimID[item.ClaimID], item.ID)
		}
		if item.ClaimUID != "" {
			liveClaimUID[item.ClaimUID] = append(liveClaimUID[item.ClaimUID], item.ID)
		}
		if item.DeviceID != "" {
			liveDevice[item.DeviceID] = append(liveDevice[item.DeviceID], item.ID)
		}
		if item.PodUID != "" {
			livePodUID[item.PodUID] = append(livePodUID[item.PodUID], item.ID)
		}
	}
	appendDuplicates := func(label string, groups map[string][]string) {
		keys := make([]string, 0, len(groups))
		for key := range groups {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			ids := append([]string(nil), groups[key]...)
			if len(ids) < 2 {
				continue
			}
			sort.Strings(ids)
			violations = append(violations, fmt.Sprintf("%s:%s:%s", label, key, strings.Join(ids, ",")))
		}
	}
	appendDuplicates("duplicate_live_allocation", liveAllocation)
	appendDuplicates("duplicate_live_claim_id", liveClaimID)
	appendDuplicates("duplicate_live_claim_uid", liveClaimUID)
	appendDuplicates("duplicate_live_device", liveDevice)
	appendDuplicates("duplicate_live_pod_uid", livePodUID)

	for _, booking := range sortedBookings {
		current, hasLease := leaseByID[booking.LeaseID]
		if restartV2TerminalBookingState(booking.State) {
			if booking.LeaseID != "" && hasLease && restartV2LiveLeaseState(current.State) {
				violations = append(violations, fmt.Sprintf("terminal_booking_live_lease:%s:%s:%s", booking.RequestID, booking.LeaseID, current.State))
			}
			if booking.RequestID != "" && len(liveAllocation[booking.RequestID]) > 0 {
				ids := append([]string(nil), liveAllocation[booking.RequestID]...)
				sort.Strings(ids)
				violations = append(violations, fmt.Sprintf("terminal_booking_live_allocation:%s:%s", booking.RequestID, strings.Join(ids, ",")))
			}
			continue
		}
		if !restartV2LiveBookingState(booking.State) {
			continue
		}
		if booking.LeaseID == "" {
			violations = append(violations, fmt.Sprintf("live_booking_missing_lease_id:%s:%s", booking.RequestID, booking.State))
			continue
		}
		if !hasLease {
			violations = append(violations, fmt.Sprintf("booking_missing_lease:%s:%s:%s", booking.RequestID, booking.LeaseID, booking.State))
			continue
		}
		if booking.RequestID != "" && current.AllocationID != "" && current.AllocationID != booking.RequestID {
			violations = append(violations, fmt.Sprintf("booking_lease_allocation_mismatch:%s:%s:%s", booking.RequestID, booking.LeaseID, current.AllocationID))
		}
		if booking.ClaimUID != "" && current.ClaimUID != "" && booking.ClaimUID != current.ClaimUID {
			violations = append(violations, fmt.Sprintf("booking_lease_claim_uid_mismatch:%s:%s:%s!=%s", booking.RequestID, booking.LeaseID, booking.ClaimUID, current.ClaimUID))
		}
		if booking.PodUID != "" && current.PodUID != "" && booking.PodUID != current.PodUID {
			violations = append(violations, fmt.Sprintf("booking_lease_pod_uid_mismatch:%s:%s:%s!=%s", booking.RequestID, booking.LeaseID, booking.PodUID, current.PodUID))
		}
		if booking.ClaimName != "" && current.ClaimID != "" &&
			current.ClaimID != booking.ClaimName && current.ClaimID != "default/"+booking.ClaimName {
			violations = append(violations, fmt.Sprintf("booking_lease_claim_name_mismatch:%s:%s:%s", booking.RequestID, booking.LeaseID, current.ClaimID))
		}
	}
	sort.Strings(violations)
	return violations, nextTerminal
}

// restartV2SafetyObserver reads real lease-store and reservation-queue
// snapshots at each tick/restart boundary and accumulates violations.
type restartV2SafetyObserver struct {
	queuePath      string
	terminalStates map[string]model.LeaseState
	observations   int
	violations     []string
}

func newRestartV2SafetyObserver(queuePath string) *restartV2SafetyObserver {
	return &restartV2SafetyObserver{queuePath: queuePath, terminalStates: map[string]model.LeaseState{}}
}

func (o *restartV2SafetyObserver) ObserveStore(store *lease.Store) error {
	if store == nil {
		return errors.New("restart v2 observer: store is nil")
	}
	snapshot, err := store.Snapshot()
	if err != nil {
		return fmt.Errorf("restart v2 observer: lease snapshot: %w", err)
	}
	return o.observeLeases(snapshot.Leases)
}

func (o *restartV2SafetyObserver) observeLeases(leases []model.Lease) error {
	queue, err := reservation.NewQueue(o.queuePath)
	if err != nil {
		return fmt.Errorf("restart v2 observer: queue snapshot: %w", err)
	}
	found, next := restartV2SafetyViolations(o.terminalStates, leases, queue.Bookings())
	o.terminalStates = next
	o.observations++
	o.violations = append(o.violations, found...)
	return nil
}

func (o *restartV2SafetyObserver) violationCount() int { return len(o.violations) }

// observedWorkloadRuntime is the v2 fake runtime. Unlike v1 it binds the
// created Pod UID to the real admission lease and reserves with explicit
// ClaimID/ClaimUID/DeviceID, so the observer checks populated identities.
type observedWorkloadRuntime struct {
	mu          sync.Mutex
	client      *admissionclient.Client
	requestID   string
	leaseID     string
	firstLease  string
	reserveSeen int
	podGen      int
	podUID      string
	podName     string
	podNode     string
	podPhase    string
	podExists   bool
}

func newObservedWorkloadRuntime(client *admissionclient.Client, requestID string) *observedWorkloadRuntime {
	return &observedWorkloadRuntime{client: client, requestID: requestID, podName: "pod-" + requestID}
}

func (r *observedWorkloadRuntime) setClient(client *admissionclient.Client) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.client = client
}

func (r *observedWorkloadRuntime) AcquireHold(ctx context.Context, booking reservation.Booking, _ int64) (reservation.HoldOutcome, error) {
	r.mu.Lock()
	r.reserveSeen++
	attempt := r.reserveSeen
	r.mu.Unlock()
	claimName := "claim-" + booking.RequestID
	claimUID := fmt.Sprintf("claim-uid-%s-%d", booking.RequestID, attempt)
	resp, err := r.client.Reserve(ctx, admission.AdmitRequest{
		Pod: protocol.Pod{
			ID: booking.Pod.ID, PodUID: booking.Pod.PodUID, Slices: booking.Pod.Slices,
			MemoryMiB: booking.Pod.MemoryMiB, DurationMillis: booking.Pod.DurationMillis,
			DeadlineMillis: booking.Pod.DeadlineMillis, Priority: booking.Pod.Priority,
			Tenant: booking.Pod.Tenant, Sensitive: booking.Pod.Sensitive,
		},
		CardID: booking.Placement.CardID, Node: booking.Placement.Node,
		DeviceID: fmt.Sprintf("%s/gpu-0", booking.Placement.Node),
		ClaimID:  "default/" + claimName, ClaimUID: claimUID,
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
		ClaimName: claimName, ClaimUID: claimUID, PodName: "pod-" + booking.RequestID,
	}, nil
}

func (r *observedWorkloadRuntime) EnsurePod(ctx context.Context, booking reservation.Booking, _ int64) (string, error) {
	r.mu.Lock()
	if !r.podExists {
		r.podGen++
		r.podUID = fmt.Sprintf("pod-uid-%s-%d", booking.RequestID, r.podGen)
		r.podName = "pod-" + booking.RequestID
		r.podNode = booking.Placement.Node
		r.podPhase = "Running"
		r.podExists = true
	}
	leaseID := booking.LeaseID
	if leaseID == "" {
		leaseID = r.leaseID
	}
	if leaseID == "" {
		r.mu.Unlock()
		return "", errors.New("observed runtime: no lease id to bind pod UID")
	}
	r.leaseID = leaseID
	podUID, podGen, client := r.podUID, r.podGen, r.client
	r.mu.Unlock()
	if client == nil {
		return "", errors.New("observed runtime: admission client is nil")
	}
	if _, err := client.BindWithRequestID(ctx, admission.BindRequest{
		LeaseID: leaseID, PodUID: podUID,
		RequestID: fmt.Sprintf("bind-pod-%s-%d", booking.RequestID, podGen),
	}); err != nil {
		return "", fmt.Errorf("observed runtime: bind pod UID: %w", err)
	}
	return podUID, nil
}

func (r *observedWorkloadRuntime) ObservePod(context.Context, reservation.Booking) (PodObservation, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.podExists {
		return PodObservation{}, nil
	}
	return PodObservation{Exists: true, UID: r.podUID, Phase: r.podPhase, NodeName: r.podNode}, nil
}

func (r *observedWorkloadRuntime) StopPod(_ context.Context, booking reservation.Booking) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.podExists {
		return nil
	}
	if r.podUID != "" && booking.PodUID != "" && r.podUID != booking.PodUID {
		return fmt.Errorf("observed runtime: pod UID %q does not match booking %q", r.podUID, booking.PodUID)
	}
	r.podExists = false
	r.podPhase = "Succeeded"
	return nil
}

func (r *observedWorkloadRuntime) CancelHold(context.Context, reservation.Booking) error  { return nil }
func (r *observedWorkloadRuntime) DeleteClaim(context.Context, reservation.Booking) error { return nil }
func (r *observedWorkloadRuntime) NodeReady(context.Context, string) (bool, error)        { return true, nil }

func (r *observedWorkloadRuntime) leaseIDValue() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.leaseID
}

func (r *observedWorkloadRuntime) firstLeaseID() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.firstLease
}

func (r *observedWorkloadRuntime) clearPod() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.podExists = false
}

func startRestartAdmissionV2(t *testing.T, journalPath string, cards admission.CardSource, now *int64, strictActivation, strictEvidence bool) *restartedAdmission {
	t.Helper()
	store, err := lease.OpenStore(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := admission.NewHandler(admission.Config{
		Store:   store,
		Gate:    reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		Checker: feasibility.Checker{},
		Cards:   cards,
		Devices: admission.StaticDeviceSource{{
			PoolID: "node-a", DeviceID: "gpu-0", CardID: "card-a", Slices: 4, MemoryMiB: 4096,
		}},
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

func restartV2LeasePreserved(store *lease.Store, queuePath, leaseID string) (bool, error) {
	if leaseID == "" {
		return false, nil
	}
	snapshot, err := store.Snapshot()
	if err != nil {
		return false, err
	}
	live := false
	for _, item := range snapshot.Leases {
		if item.ID == leaseID && restartV2LiveLeaseState(item.State) {
			live = true
			break
		}
	}
	if !live {
		return false, nil
	}
	queue, err := reservation.NewQueue(queuePath)
	if err != nil {
		return false, err
	}
	for _, booking := range queue.Bookings() {
		if booking.RequestID != "" && booking.LeaseID == leaseID {
			return true, nil
		}
	}
	return false, nil
}

func restartV2LeaseState(store *lease.Store, leaseID string) (model.LeaseState, bool, error) {
	snapshot, err := store.Snapshot()
	if err != nil {
		return "", false, err
	}
	for _, item := range snapshot.Leases {
		if item.ID == leaseID {
			return item.State, true, nil
		}
	}
	return "", false, nil
}

type controllerRestartV2Row struct {
	Scenario         string
	Seed             int64
	Ticks            int
	TerminalState    string
	Stuck            int
	RestartKind      string
	RestartPreserved string
	RejectionHandled int
	Observations     int
	SafetyViolation  int
	OracleViolation  int
	Verdict          string
}

var controllerRestartV2Header = []string{
	"scenario", "seed", "ticks", "terminal_state", "stuck",
	"restart_kind", "restart_preserved", "rejection_handled", "observations",
	"safety_violation", "oracle_violation", "verdict",
}

var controllerRestartV2Scenarios = []string{
	"normal_http_journal", "admission_restart", "controller_restart",
	"strict_activation_replan", "strict_evidence_completion",
}

func restartV2PreservedField(preserved bool) string {
	if preserved {
		return "1"
	}
	return "0"
}

func runControllerRestartV2Case(t *testing.T, scenario string, seed int64) controllerRestartV2Row {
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
	admissionState := startRestartAdmissionV2(t, journalPath, source, &now, strictActivation, strictEvidence)
	defer admissionState.server.Close()

	runtime := newObservedWorkloadRuntime(admissionState.client, requestID)
	ctrl := newRestartController(dir, snapshotPath, queuePath, runtime, &now)
	observer := newRestartV2SafetyObserver(queuePath)
	ticks := 0
	observe := func(store *lease.Store) {
		if err := observer.ObserveStore(store); err != nil {
			t.Fatalf("safety observer: %v", err)
		}
	}
	tick := func(controller *Controller, client AdmissionClient, store *lease.Store, at int64) {
		now = at
		controller.Gate.NowMillis = at
		reconcileRestart(t, controller, client, at, &ticks)
		observe(store)
	}
	ctx := context.Background()
	restartKind := restartV2KindNone
	restartPreserved := restartV2PreservedNA
	rejectionHandled := false

	switch scenario {
	case "normal_http_journal", "strict_evidence_completion":
		for _, at := range []int64{base, base + 500, base + 1000} {
			tick(ctrl, admissionState.client, admissionState.store, at)
		}
		leaseID := runtime.leaseIDValue()
		if leaseID == "" {
			t.Fatal("no lease created before completion")
		}
		now = base + 1100
		if scenario == "strict_evidence_completion" {
			if _, err := admissionState.client.CompleteLeaseWithRequestID(ctx, leaseID, "complete-no-evidence"); err == nil {
				t.Fatal("strict evidence completion without evidence succeeded")
			}
			observe(admissionState.store)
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
		observe(admissionState.store)
		runtime.clearPod()
		tick(ctrl, admissionState.client, admissionState.store, base+1100)
	case "admission_restart":
		restartKind = restartV2KindAdmission
		for _, at := range []int64{base, base + 500} {
			tick(ctrl, admissionState.client, admissionState.store, at)
		}
		leaseID := runtime.leaseIDValue()
		if leaseID == "" {
			t.Fatal("no pending lease before admission restart")
		}
		admissionState.server.Close()
		now = base + 500
		restarted := startRestartAdmissionV2(t, journalPath, source, &now, false, false)
		defer restarted.server.Close()
		preserved, err := restartV2LeasePreserved(restarted.store, queuePath, leaseID)
		if err != nil {
			t.Fatalf("check preserved lease: %v", err)
		}
		restartPreserved = restartV2PreservedField(preserved)
		observe(restarted.store)
		runtime.setClient(restarted.client)
		tick(ctrl, restarted.client, restarted.store, base+1000)
		if _, err := restarted.client.CompleteLeaseWithRequestID(ctx, leaseID, "complete-after-restart"); err != nil {
			t.Fatalf("complete after admission restart: %v", err)
		}
		observe(restarted.store)
		runtime.clearPod()
		tick(ctrl, restarted.client, restarted.store, base+1100)
	case "controller_restart":
		restartKind = restartV2KindController
		for _, at := range []int64{base, base + 500} {
			tick(ctrl, admissionState.client, admissionState.store, at)
		}
		oldLeaseID := runtime.leaseIDValue()
		if oldLeaseID == "" {
			t.Fatal("no pending lease before controller restart")
		}
		restartedRuntime := newObservedWorkloadRuntime(admissionState.client, requestID)
		now = base + 1000
		restartedController := newRestartController(dir, snapshotPath, queuePath, restartedRuntime, &now)
		tick(restartedController, admissionState.client, admissionState.store, base+1000)
		preserved, err := restartV2LeasePreserved(admissionState.store, queuePath, oldLeaseID)
		if err != nil {
			t.Fatalf("check preserved lease: %v", err)
		}
		restartPreserved = restartV2PreservedField(preserved)
		leaseID := restartedRuntime.leaseIDValue()
		if leaseID == "" {
			leaseID = oldLeaseID
		}
		if _, err := admissionState.client.CompleteLeaseWithRequestID(ctx, leaseID, "complete-after-controller-restart"); err != nil {
			t.Fatalf("complete after controller restart: %v", err)
		}
		observe(admissionState.store)
		restartedRuntime.clearPod()
		tick(restartedController, admissionState.client, admissionState.store, base+1100)
	case "strict_activation_replan":
		for _, at := range []int64{base, base + 500} {
			tick(ctrl, admissionState.client, admissionState.store, at)
		}
		firstLease := runtime.firstLeaseID()
		if firstLease == "" {
			firstLease = runtime.leaseIDValue()
		}
		source.set(restartCard(base - 5000))
		tick(ctrl, admissionState.client, admissionState.store, base+1000)
		state, found, err := restartV2LeaseState(admissionState.store, firstLease)
		if err != nil {
			t.Fatalf("read first lease state: %v", err)
		}
		rejectionHandled = found && state == model.LeaseFailed
		for i := 0; i < 6; i++ {
			next := base + 1000 + int64(i+1)*500
			source.set(restartCard(next))
			tick(ctrl, admissionState.client, admissionState.store, next)
			if loopBookingState(queuePath) == "active" {
				break
			}
		}
		if loopBookingState(queuePath) == "active" {
			leaseID := runtime.leaseIDValue()
			if leaseID != "" {
				now = base + 1000 + 6*500 + 100
				if _, err := admissionState.client.CompleteLeaseWithRequestID(ctx, leaseID, "complete-after-replan"); err != nil {
					t.Fatalf("complete after strict replan: %v", err)
				}
				observe(admissionState.store)
				runtime.clearPod()
				tick(ctrl, admissionState.client, admissionState.store, now)
			}
		}
	default:
		t.Fatalf("unknown scenario %q", scenario)
	}
	terminal := loopBookingState(queuePath)
	safety := observer.violationCount()
	row := controllerRestartV2Row{
		Scenario: scenario, Seed: seed, Ticks: ticks, TerminalState: terminal,
		RestartKind: restartKind, RestartPreserved: restartPreserved,
		RejectionHandled: boolInt(rejectionHandled), Observations: observer.observations,
		SafetyViolation: safety,
	}
	if terminal != "completed" && terminal != "cancelled" {
		row.Stuck = 1
	}
	if terminal != "completed" || safety != 0 {
		row.OracleViolation = 1
		row.Verdict = "contract_failed"
	} else {
		row.Verdict = "pass"
	}
	if restartKind != restartV2KindNone && restartPreserved != "1" {
		row.OracleViolation = 1
		row.Verdict = "contract_failed"
	}
	if scenario == "strict_activation_replan" && !rejectionHandled {
		row.OracleViolation = 1
		row.Verdict = "contract_failed"
	}
	if observer.observations == 0 {
		row.OracleViolation = 1
		row.Verdict = "contract_failed"
	}
	return row
}

func runControllerRestartV2Matrix(t *testing.T) []controllerRestartV2Row {
	t.Helper()
	rows := make([]controllerRestartV2Row, 0, len(controllerRestartV2Scenarios)*3)
	for _, scenario := range controllerRestartV2Scenarios {
		for _, seed := range []int64{1, 2, 3} {
			rows = append(rows, runControllerRestartV2Case(t, scenario, seed))
		}
	}
	return rows
}

func validateControllerRestartV2Criteria(rows []controllerRestartV2Row) error {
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
		if row.Observations == 0 {
			return fmt.Errorf("row %+v recorded zero safety observations", row)
		}
		switch row.RestartKind {
		case restartV2KindNone:
			if row.RestartPreserved != restartV2PreservedNA {
				return fmt.Errorf("non-restart row %+v reported restart_preserved=%q", row, row.RestartPreserved)
			}
		case restartV2KindAdmission, restartV2KindController:
			if row.RestartPreserved != "1" {
				return fmt.Errorf("restarted row %+v did not preserve lease", row)
			}
		default:
			return fmt.Errorf("row %+v has unknown restart_kind %q", row, row.RestartKind)
		}
		if row.Scenario == "strict_activation_replan" && row.RejectionHandled != 1 {
			return fmt.Errorf("row %+v did not handle rejection", row)
		}
		if row.Scenario != "strict_activation_replan" && row.RejectionHandled != 0 {
			return fmt.Errorf("row %+v unexpectedly recorded rejection handling", row)
		}
	}
	return nil
}

func renderControllerRestartV2CSV(rows []controllerRestartV2Row) ([]byte, error) {
	var builder strings.Builder
	writer := csv.NewWriter(&builder)
	if err := writer.Write(controllerRestartV2Header); err != nil {
		return nil, err
	}
	for _, row := range rows {
		if err := writer.Write([]string{
			row.Scenario, strconv.FormatInt(row.Seed, 10), strconv.Itoa(row.Ticks),
			row.TerminalState, strconv.Itoa(row.Stuck), row.RestartKind, row.RestartPreserved,
			strconv.Itoa(row.RejectionHandled), strconv.Itoa(row.Observations),
			strconv.Itoa(row.SafetyViolation), strconv.Itoa(row.OracleViolation), row.Verdict,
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

func controllerRestartV2OutputPath() (string, error) {
	out := os.Getenv("CONTROLLER_RESTART_V2_OUT")
	if out == "" || out == "stdout" {
		return "", nil
	}
	if filepath.IsAbs(out) || strings.Contains(out, "..") {
		return "", fmt.Errorf("CONTROLLER_RESTART_V2_OUT must be a relative path without parent traversal")
	}
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", "..", ".."))
	if err != nil {
		return "", err
	}
	allowedRoot := filepath.Join(repoRoot, "experiments", "controller-admission-restart-v2", "data")
	target := filepath.Join(repoRoot, filepath.FromSlash(out))
	rel, err := filepath.Rel(allowedRoot, target)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") || strings.Contains(rel, "..") || filepath.IsAbs(rel) {
		return "", fmt.Errorf("CONTROLLER_RESTART_V2_OUT must stay under experiments/controller-admission-restart-v2/data")
	}
	return target, nil
}

func TestControllerAdmissionRestartV2Matrix(t *testing.T) {
	rows := runControllerRestartV2Matrix(t)
	if err := validateControllerRestartV2Criteria(rows); err != nil {
		t.Fatal(err)
	}
	data, err := renderControllerRestartV2CSV(rows)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := renderControllerRestartV2CSV(runControllerRestartV2Matrix(t)); err != nil || string(again) != string(data) {
		t.Fatalf("deterministic repeat mismatch: %v", err)
	}
	target, err := controllerRestartV2OutputPath()
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("CONTROLLER_RESTART_V2_OUT") == "stdout" {
		fmt.Printf("BEGIN_CONTROLLER_RESTART_V2_CSV\n%sEND_CONTROLLER_RESTART_V2_CSV\n", data)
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

func TestRestartV2SafetyObserverNegativeControls(t *testing.T) {
	makeLease := func(id string, state model.LeaseState, allocation, claimID, claimUID, device, podUID string) model.Lease {
		return model.Lease{
			ID: id, State: state, AllocationID: allocation, ClaimID: claimID,
			ClaimUID: claimUID, DeviceID: device, PodUID: podUID,
		}
	}
	t.Run("duplicate_live_leases_detected", func(t *testing.T) {
		queuePath := filepath.Join(t.TempDir(), "reservations.json")
		observer := newRestartV2SafetyObserver(queuePath)
		leases := []model.Lease{
			makeLease("lease-1", model.LeaseActive, "alloc-1", "default/claim-1", "claim-uid-1", "node-a/gpu-0", "pod-uid-1"),
			makeLease("lease-2", model.LeaseActive, "alloc-1", "default/claim-1", "claim-uid-1", "node-a/gpu-0", "pod-uid-1"),
		}
		if err := observer.observeLeases(leases); err != nil {
			t.Fatal(err)
		}
		joined := strings.Join(observer.violations, "\n")
		for _, want := range []string{
			"duplicate_live_allocation", "duplicate_live_claim_id", "duplicate_live_claim_uid",
			"duplicate_live_device", "duplicate_live_pod_uid",
		} {
			if !strings.Contains(joined, want) {
				t.Fatalf("duplicate live control missed %q: %v", want, observer.violations)
			}
		}
		if observer.violationCount() == 0 || observer.observations != 1 {
			t.Fatalf("observer count=%d observations=%d, want >0 and 1", observer.violationCount(), observer.observations)
		}
	})

	t.Run("terminal_resurrection_detected", func(t *testing.T) {
		queuePath := filepath.Join(t.TempDir(), "reservations.json")
		observer := newRestartV2SafetyObserver(queuePath)
		terminal := makeLease("lease-1", model.LeaseFailed, "alloc-1", "default/claim-1", "claim-uid-1", "node-a/gpu-0", "pod-uid-1")
		if err := observer.observeLeases([]model.Lease{terminal}); err != nil {
			t.Fatal(err)
		}
		if observer.violationCount() != 0 {
			t.Fatalf("clean terminal observation reported %v", observer.violations)
		}
		resurrected := makeLease("lease-1", model.LeaseActive, "alloc-1", "default/claim-1", "claim-uid-1", "node-a/gpu-0", "pod-uid-1")
		if err := observer.observeLeases([]model.Lease{resurrected}); err != nil {
			t.Fatal(err)
		}
		if observer.violationCount() == 0 || !strings.Contains(strings.Join(observer.violations, "\n"), "terminal_lease_resurrected") {
			t.Fatalf("terminal resurrection control missed: %v", observer.violations)
		}
		if observer.observations != 2 {
			t.Fatalf("observations=%d, want 2", observer.observations)
		}
	})

	t.Run("booking_inconsistency_detected", func(t *testing.T) {
		queuePath := filepath.Join(t.TempDir(), "reservations.json")
		queue, err := reservation.NewQueue(queuePath)
		if err != nil {
			t.Fatal(err)
		}
		if err := queue.AddRequest(reservation.Request{
			ID: "req-1", Pod: model.Pod{ID: "ns/req-1", Slices: 1, MemoryMiB: 4096, DurationMillis: 1000},
			EarliestStartMillis: 1000, DurationMillis: 1000, Contact: "user@example.invalid",
		}); err != nil {
			t.Fatal(err)
		}
		observer := newRestartV2SafetyObserver(queuePath)
		live := makeLease("lease-1", model.LeaseActive, "req-1", "default/claim-req-1", "claim-uid-1", "node-a/gpu-0", "pod-uid-1")
		if err := observer.observeLeases([]model.Lease{live}); err != nil {
			t.Fatal(err)
		}
		if observer.violationCount() != 0 {
			t.Fatalf("clean snapshot reported %v", observer.violations)
		}
		// Construct a completed booking that still points at a live lease.
		bookings := []reservation.Booking{{
			RequestID: "req-1", State: "completed", LeaseID: "lease-1",
			ClaimName: "claim-req-1", ClaimUID: "claim-uid-other", PodUID: "pod-uid-other",
		}}
		violations, _ := restartV2SafetyViolations(nil, []model.Lease{live}, bookings)
		joined := strings.Join(violations, "\n")
		for _, want := range []string{"terminal_booking_live_lease", "terminal_booking_live_allocation"} {
			if !strings.Contains(joined, want) {
				t.Fatalf("booking inconsistency control missed %q: %v", want, violations)
			}
		}
	})
}
