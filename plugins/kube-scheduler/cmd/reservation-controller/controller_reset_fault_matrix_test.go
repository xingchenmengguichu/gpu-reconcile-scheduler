package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reservation"
)

const (
	resetFaultScenarioStopPodError             = "stop_pod_error"
	resetFaultScenarioPodDeleteWait            = "pod_delete_wait"
	resetFaultScenarioDeleteClaimError         = "delete_claim_error"
	resetFaultScenarioUnreserveResponseLost    = "unreserve_response_lost"
	resetFaultScenarioResetToPlannedPersistErr = "reset_to_planned_persist_error"
	resetFaultScenarioCancelHoldError          = "cancel_hold_error"
)

var controllerResetFaultScenarios = []string{
	resetFaultScenarioStopPodError,
	resetFaultScenarioPodDeleteWait,
	resetFaultScenarioDeleteClaimError,
	resetFaultScenarioUnreserveResponseLost,
	resetFaultScenarioResetToPlannedPersistErr,
	resetFaultScenarioCancelHoldError,
}

var controllerResetFaultHeader = []string{
	"scenario", "seed", "expected", "observed", "request_preserved",
	"capacity_conserved", "fail_closed_observed", "recovered",
	"fault_window_ticks", "reconcile_ticks", "oracle_violation", "verdict",
}

type controllerResetFaultRow struct {
	Scenario           string
	Seed               int64
	Expected           string
	Observed           string
	RequestPreserved   int
	CapacityConserved  int
	FailClosedObserved int
	Recovered          int
	FaultWindowTicks   int
	ReconcileTicks     int
	OracleViolation    int
	Verdict            string
}

type resetFaultSnapshot struct {
	requests    int
	bookings    int
	booking     reservation.Booking
	leases      []model.Lease
	claims      int
	pods        int
	podDeleting bool
	duplicates  int
}

func (s resetFaultSnapshot) liveLeaseCount() int {
	live := 0
	for _, lease := range s.leases {
		if resetFaultLiveLeaseState(lease.State) {
			live++
		}
	}
	return live
}

func (s resetFaultSnapshot) singleLeaseState() string {
	switch len(s.leases) {
	case 0:
		return "missing"
	case 1:
		return string(s.leases[0].State)
	default:
		return fmt.Sprintf("multiple:%d", len(s.leases))
	}
}

func resetFaultLiveLeaseState(state model.LeaseState) bool {
	return state == model.LeasePending || state == model.LeaseActive
}

func resetFaultTerminalLeaseState(state model.LeaseState) bool {
	switch state {
	case model.LeaseReleased, model.LeaseExpired, model.LeaseFailed:
		return true
	default:
		return false
	}
}

// resetFaultDuplicateCount counts duplicate live lease identities across
// allocation, claim, and device bindings. A single request may hold at most
// one live reservation lease; duplicate live identities would signal a
// double-hold or resurrected capacity.
func resetFaultDuplicateCount(leases []model.Lease) int {
	counts := map[string]int{}
	for _, lease := range leases {
		if !resetFaultLiveLeaseState(lease.State) {
			continue
		}
		for _, item := range []struct{ key, value string }{
			{"allocation", lease.AllocationID},
			{"claim_id", lease.ClaimID},
			{"claim_uid", lease.ClaimUID},
			{"device", lease.DeviceID},
			{"pod_uid", lease.PodUID},
		} {
			if item.value != "" {
				counts[item.key+":"+item.value]++
			}
		}
	}
	duplicates := 0
	for _, count := range counts {
		if count > 1 {
			duplicates += count - 1
		}
	}
	return duplicates
}

type resetFaultObserver struct {
	terminal     map[string]model.LeaseState
	violations   []string
	observations int
}

func newResetFaultObserver() *resetFaultObserver {
	return &resetFaultObserver{terminal: map[string]model.LeaseState{}}
}

func (o *resetFaultObserver) violationCount() int { return len(o.violations) }

func (o *resetFaultObserver) observe(t *testing.T, env *runtimeTestEnv) resetFaultSnapshot {
	t.Helper()
	q := qOrFatal(t, env.queuePath)
	leases, err := env.client.StatusLeases(context.Background())
	if err != nil {
		t.Fatalf("reset fault observer: status leases: %v", err)
	}
	snap := resetFaultSnapshot{
		requests: len(q.Requests()), bookings: len(q.Bookings()),
		leases: leases, claims: len(env.claims.claims), pods: len(env.pods.pods),
	}
	if snap.bookings > 0 {
		snap.booking = q.Bookings()[0]
	}
	if pod, ok := env.pods.pods[snap.booking.PodName]; ok && pod.DeletionTimestamp != nil {
		snap.podDeleting = true
	}
	snap.duplicates = resetFaultDuplicateCount(leases)
	if snap.duplicates > 0 {
		o.violations = append(o.violations, fmt.Sprintf("duplicate_live_identities:%d", snap.duplicates))
	}
	if snap.liveLeaseCount() > 1 {
		o.violations = append(o.violations, fmt.Sprintf("multiple_live_leases:%d", snap.liveLeaseCount()))
	}
	if snap.claims > 1 {
		o.violations = append(o.violations, fmt.Sprintf("multiple_claims:%d", snap.claims))
	}
	if snap.pods > 1 {
		o.violations = append(o.violations, fmt.Sprintf("multiple_pods:%d", snap.pods))
	}
	for _, lease := range leases {
		prior, seen := o.terminal[lease.ID]
		if seen && lease.State != prior {
			if resetFaultLiveLeaseState(lease.State) {
				o.violations = append(o.violations, fmt.Sprintf("terminal_lease_resurrected:%s:%s->%s", lease.ID, prior, lease.State))
			} else if resetFaultTerminalLeaseState(lease.State) {
				o.violations = append(o.violations, fmt.Sprintf("terminal_state_changed:%s:%s->%s", lease.ID, prior, lease.State))
			}
		}
		if resetFaultTerminalLeaseState(lease.State) {
			o.terminal[lease.ID] = lease.State
		}
	}
	o.observations++
	return snap
}

func resetFaultRejectionCount(t *testing.T, env *runtimeTestEnv) int {
	t.Helper()
	count := 0
	for _, msg := range outboxMessages(t, env.notificationPath) {
		if msg.Kind == "reservation_rejected" {
			count++
		}
	}
	return count
}

func resetFaultCancelledCount(t *testing.T, env *runtimeTestEnv) int {
	t.Helper()
	count := 0
	for _, msg := range outboxMessages(t, env.notificationPath) {
		if msg.Kind == "reservation_cancelled" {
			count++
		}
	}
	return count
}

func resetFaultFailClosed(scenario string, snap resetFaultSnapshot) bool {
	if snap.requests != 1 || snap.bookings != 1 || snap.duplicates != 0 {
		return false
	}
	switch scenario {
	case resetFaultScenarioStopPodError:
		return snap.liveLeaseCount() == 1 && snap.booking.State == "starting" && snap.claims == 1 &&
			snap.pods == 1 && snap.singleLeaseState() == string(model.LeasePending)
	case resetFaultScenarioPodDeleteWait:
		return snap.liveLeaseCount() == 1 && snap.booking.State == "starting" && snap.claims == 1 &&
			snap.pods == 1 && snap.podDeleting && snap.singleLeaseState() == string(model.LeasePending)
	case resetFaultScenarioDeleteClaimError:
		return snap.liveLeaseCount() == 1 && snap.booking.State == "held" && snap.claims == 1 &&
			snap.pods == 0 && snap.singleLeaseState() == string(model.LeasePending)
	case resetFaultScenarioUnreserveResponseLost, resetFaultScenarioResetToPlannedPersistErr:
		return snap.liveLeaseCount() == 0 && snap.booking.State == "resetting" && snap.claims == 0 &&
			snap.pods == 0 && snap.singleLeaseState() == string(model.LeaseFailed)
	case resetFaultScenarioCancelHoldError:
		return snap.liveLeaseCount() == 1 && snap.booking.State == "held" && snap.claims == 1 &&
			snap.pods == 0 && snap.singleLeaseState() == string(model.LeasePending)
	default:
		return false
	}
}

func resetFaultOutcome(snap resetFaultSnapshot) string {
	return fmt.Sprintf("%s|requests=%d|bookings=%d|claims=%d|pods=%d|leases=%d|lease=%s|duplicates=%d",
		snap.booking.State, snap.requests, snap.bookings, snap.claims, snap.pods,
		len(snap.leases), snap.singleLeaseState(), snap.duplicates)
}

func resetFaultExpectedOutcome(state string, requests int) string {
	return fmt.Sprintf("%s|requests=%d|bookings=1|claims=0|pods=0|leases=1|lease=%s|duplicates=0",
		state, requests, string(model.LeaseFailed))
}

func resetFaultAssertResetRecovered(t *testing.T, env *runtimeTestEnv, booking reservation.Booking, observer *resetFaultObserver) resetFaultSnapshot {
	t.Helper()
	reloaded := qOrFatal(t, env.queuePath)
	if len(reloaded.Requests()) != 1 || len(reloaded.Bookings()) != 1 {
		t.Fatalf("reset recovery requests=%+v bookings=%+v", reloaded.Requests(), reloaded.Bookings())
	}
	final := reloaded.Bookings()[0]
	if final.State != "planned" || final.LeaseID != "" || final.ClaimName != "" ||
		final.ClaimUID != "" || final.PodName != "" || final.PodUID != "" {
		t.Fatalf("reset recovered booking=%+v", final)
	}
	if len(env.claims.claims) != 0 || len(env.pods.pods) != 0 {
		t.Fatalf("reset recovered resources claims=%+v pods=%+v", env.claims.claims, env.pods.pods)
	}
	assertLeaseState(t, env, booking.LeaseID, model.LeaseFailed)
	return observer.observe(t, env)
}

func resetFaultAssertCancelRecovered(t *testing.T, env *runtimeTestEnv, booking reservation.Booking, observer *resetFaultObserver) resetFaultSnapshot {
	t.Helper()
	reloaded := qOrFatal(t, env.queuePath)
	if len(reloaded.Requests()) != 0 || len(reloaded.Bookings()) != 1 || reloaded.Bookings()[0].State != "cancelled" {
		t.Fatalf("cancel recovery requests=%+v bookings=%+v", reloaded.Requests(), reloaded.Bookings())
	}
	if len(env.claims.claims) != 0 || len(env.pods.pods) != 0 {
		t.Fatalf("cancel recovered resources claims=%+v pods=%+v", env.claims.claims, env.pods.pods)
	}
	assertLeaseState(t, env, booking.LeaseID, model.LeaseFailed)
	return observer.observe(t, env)
}

func resetFaultRecovered(scenario string, final resetFaultSnapshot) bool {
	if final.duplicates != 0 || final.claims != 0 || final.pods != 0 ||
		len(final.leases) != 1 || final.singleLeaseState() != string(model.LeaseFailed) {
		return false
	}
	if scenario == resetFaultScenarioCancelHoldError {
		return final.booking.State == "cancelled" && final.requests == 0 && final.bookings == 1
	}
	return final.booking.State == "planned" && final.requests == 1 && final.bookings == 1
}

func resetFaultClientUnreserveCalls(client *faultAdmissionClient) int {
	client.mu.Lock()
	defer client.mu.Unlock()
	return client.unreserveCalls
}

func runControllerResetFaultCase(t *testing.T, scenario string, seed int64) controllerResetFaultRow {
	t.Helper()
	ctx := context.Background()
	observer := newResetFaultObserver()
	failClosed := true
	faultWindowTicks := 0
	reconcileTicks := 0

	observeFault := func(env *runtimeTestEnv, wantRejections int) resetFaultSnapshot {
		t.Helper()
		snap := observer.observe(t, env)
		faultWindowTicks++
		if !resetFaultFailClosed(scenario, snap) {
			t.Fatalf("%s seed=%d fault snapshot not fail-closed: %+v", scenario, seed, snap)
		}
		if got := resetFaultRejectionCount(t, env); got != wantRejections {
			t.Fatalf("%s seed=%d rejection count=%d want %d", scenario, seed, got, wantRejections)
		}
		failClosed = failClosed && resetFaultFailClosed(scenario, snap)
		return snap
	}

	var final resetFaultSnapshot
	var requestsPreservedInFault bool
	expectedState := "planned"
	expectedRequests := 1

	switch scenario {
	case resetFaultScenarioStopPodError:
		env := newRuntimeTestEnv(t, runtimeTestRequest())
		env.ctrl.PodStartTimeoutMillis = 500
		env.pods.leaveUnscheduled = true
		for _, at := range []int64{1000, 1500, 2000} {
			reconcileTicks++
			*env.now = at
			if _, err := env.ctrl.Reconcile(ctx, at, env.client); err != nil {
				t.Fatalf("stop_pod_error setup reconcile %d: %v", at, err)
			}
		}
		booking := qOrFatal(t, env.queuePath).Bookings()[0]
		if booking.State != "starting" || booking.PodUID == "" || len(env.pods.pods) != 1 || len(env.claims.claims) != 1 {
			t.Fatalf("stop_pod_error precondition booking=%+v pods=%d claims=%d", booking, len(env.pods.pods), len(env.claims.claims))
		}
		base := baseRuntime(t, env)
		env.ctrl.Runtime = newFaultRuntime(base, func(op string, call int) error {
			if op == "stop_pod" && int64(call) <= seed {
				return errors.New("injected stop_pod failure")
			}
			return nil
		})
		for i := int64(0); i < seed; i++ {
			at := 2500 + i*10
			reconcileTicks++
			*env.now = at
			_, err := env.ctrl.Reconcile(ctx, at, env.client)
			if err == nil || !strings.Contains(err.Error(), "injected stop_pod failure") {
				t.Fatalf("stop_pod_error reconcile %d err=%v", at, err)
			}
			snap := observeFault(env, 0)
			requestsPreservedInFault = requestsPreservedInFault || snap.requests == 1
		}
		env.ctrl.Runtime = base
		at := 2500 + seed*10
		reconcileTicks++
		*env.now = at
		if _, err := env.ctrl.Reconcile(ctx, at, env.client); err != nil {
			t.Fatalf("stop_pod_error recovery: %v", err)
		}
		final = resetFaultAssertResetRecovered(t, env, booking, observer)
		assertRejectedEventQueued(t, env, "pod_unscheduled_timeout")

	case resetFaultScenarioPodDeleteWait:
		env := newRuntimeTestEnv(t, runtimeTestRequest())
		env.ctrl.PodStartTimeoutMillis = 500
		env.pods.leaveUnscheduled = true
		env.pods.delayDelete = true
		for _, at := range []int64{1000, 1500, 2000} {
			reconcileTicks++
			*env.now = at
			if _, err := env.ctrl.Reconcile(ctx, at, env.client); err != nil {
				t.Fatalf("pod_delete_wait setup reconcile %d: %v", at, err)
			}
		}
		booking := qOrFatal(t, env.queuePath).Bookings()[0]
		if booking.State != "starting" || booking.PodUID == "" || len(env.pods.pods) != 1 || len(env.claims.claims) != 1 {
			t.Fatalf("pod_delete_wait precondition booking=%+v pods=%d claims=%d", booking, len(env.pods.pods), len(env.claims.claims))
		}
		for i := int64(0); i < seed; i++ {
			at := 2500 + i*10
			reconcileTicks++
			*env.now = at
			if _, err := env.ctrl.Reconcile(ctx, at, env.client); err != nil {
				t.Fatalf("pod_delete_wait wait reconcile %d: %v", at, err)
			}
			snap := observeFault(env, 0)
			requestsPreservedInFault = requestsPreservedInFault || snap.requests == 1
		}
		delete(env.pods.pods, booking.PodName)
		at := 2500 + seed*10
		reconcileTicks++
		*env.now = at
		if _, err := env.ctrl.Reconcile(ctx, at, env.client); err != nil {
			t.Fatalf("pod_delete_wait recovery: %v", err)
		}
		final = resetFaultAssertResetRecovered(t, env, booking, observer)
		assertRejectedEventQueued(t, env, "pod_missing_before_start")

	case resetFaultScenarioDeleteClaimError:
		env, booking := newStrictHardEndResetEnv(t)
		reconcileTicks = 2
		base := baseRuntime(t, env)
		env.ctrl.Runtime = newFaultRuntime(base, func(op string, call int) error {
			if op == "delete_claim" && int64(call) <= seed {
				return errors.New("injected delete_claim failure")
			}
			return nil
		})
		for i := int64(0); i < seed; i++ {
			at := 5000 + i*10
			reconcileTicks++
			*env.now = at
			_, err := env.ctrl.Reconcile(ctx, at, env.client)
			if err == nil || !strings.Contains(err.Error(), "injected delete_claim failure") {
				t.Fatalf("delete_claim_error reconcile %d err=%v", at, err)
			}
			snap := observeFault(env, 0)
			requestsPreservedInFault = requestsPreservedInFault || snap.requests == 1
		}
		env.ctrl.Runtime = base
		at := 5000 + seed*10
		reconcileTicks++
		*env.now = at
		if _, err := env.ctrl.Reconcile(ctx, at, env.client); err != nil {
			t.Fatalf("delete_claim_error recovery: %v", err)
		}
		final = resetFaultAssertResetRecovered(t, env, booking, observer)
		assertRejectedEventQueued(t, env, "hard_end_before_activation")

	case resetFaultScenarioUnreserveResponseLost:
		env, booking := newStrictHardEndResetEnv(t)
		reconcileTicks = 2
		claimCleanedBeforeUnreserve := false
		client := &faultAdmissionClient{
			AdmissionClient: env.client,
			unreserveBefore: func(call int) error {
				if call == 1 {
					_, exists := env.claims.claims[booking.ClaimName]
					claimCleanedBeforeUnreserve = !exists
				}
				return nil
			},
			unreserveAfter: func(call int, resp admission.LeaseResponse, err error) (admission.LeaseResponse, error) {
				if call == 1 && err == nil {
					return resp, errors.New("injected lost unreserve response")
				}
				return resp, err
			},
		}
		failAt := 5000 + (seed-1)*100
		reconcileTicks++
		*env.now = failAt
		_, err := env.ctrl.Reconcile(ctx, failAt, client)
		if err == nil || !strings.Contains(err.Error(), "injected lost unreserve response") {
			t.Fatalf("unreserve_response_lost reconcile err=%v", err)
		}
		snap := observeFault(env, 0)
		requestsPreservedInFault = snap.requests == 1
		if !claimCleanedBeforeUnreserve {
			t.Fatal("unreserve was called before claim cleanup completed")
		}
		if calls := resetFaultClientUnreserveCalls(client); calls != 1 {
			t.Fatalf("unreserve calls after fault=%d want 1", calls)
		}
		restarted := env.restartController()
		recoveryAt := failAt + 10
		reconcileTicks++
		*env.now = recoveryAt
		if _, err := restarted.Reconcile(ctx, recoveryAt, client); err != nil {
			t.Fatalf("unreserve_response_lost recovery: %v", err)
		}
		final = resetFaultAssertResetRecovered(t, env, booking, observer)
		assertRejectedEventQueued(t, env, "reset_retry")
		if calls := resetFaultClientUnreserveCalls(client); calls != 1 {
			t.Fatalf("unreserve calls after recovery=%d want 1", calls)
		}
		if observer.violationCount() != 0 || !claimCleanedBeforeUnreserve {
			observer.violations = append(observer.violations, "unreserve ordering or expiry violation")
		}

	case resetFaultScenarioResetToPlannedPersistErr:
		env, booking := newStrictHardEndResetEnv(t)
		reconcileTicks = 2
		lockPath := env.queuePath + ".lock"
		var sabotageErr error
		claimCleanedBeforeUnreserve := false
		client := &faultAdmissionClient{
			AdmissionClient: env.client,
			unreserveBefore: func(call int) error {
				if call == 1 {
					_, exists := env.claims.claims[booking.ClaimName]
					claimCleanedBeforeUnreserve = !exists
				}
				return nil
			},
			unreserveAfter: func(call int, resp admission.LeaseResponse, err error) (admission.LeaseResponse, error) {
				if call == 1 && err == nil {
					if removeErr := os.Remove(lockPath); removeErr != nil && !os.IsNotExist(removeErr) {
						sabotageErr = removeErr
					} else if mkdirErr := os.Mkdir(lockPath, 0o755); mkdirErr != nil {
						sabotageErr = mkdirErr
					}
				}
				return resp, err
			},
		}
		failAt := 5000 + (seed-1)*100
		for i := int64(0); i < seed; i++ {
			at := failAt + i*10
			reconcileTicks++
			*env.now = at
			_, err := env.ctrl.Reconcile(ctx, at, client)
			if err == nil {
				t.Fatalf("reset_to_planned_persist_error reconcile %d succeeded", at)
			}
			if sabotageErr != nil {
				t.Fatalf("reset_to_planned_persist_error sabotage setup: %v", sabotageErr)
			}
			snap := observeFault(env, 0)
			requestsPreservedInFault = requestsPreservedInFault || snap.requests == 1
		}
		if !claimCleanedBeforeUnreserve {
			t.Fatal("unreserve was called before claim cleanup completed")
		}
		if calls := resetFaultClientUnreserveCalls(client); calls != 1 {
			t.Fatalf("unreserve calls after persistence failures=%d want 1", calls)
		}
		if err := os.Remove(lockPath); err != nil && !os.IsNotExist(err) {
			t.Fatalf("restore lock path: %v", err)
		}
		restarted := env.restartController()
		recoveryAt := failAt + seed*10
		reconcileTicks++
		*env.now = recoveryAt
		if _, err := restarted.Reconcile(ctx, recoveryAt, env.client); err != nil {
			t.Fatalf("reset_to_planned_persist_error recovery: %v", err)
		}
		final = resetFaultAssertResetRecovered(t, env, booking, observer)
		assertRejectedEventQueued(t, env, "reset_retry")
		if calls := resetFaultClientUnreserveCalls(client); calls != 1 {
			t.Fatalf("unreserve calls after recovery=%d want 1", calls)
		}
		if observer.violationCount() != 0 || !claimCleanedBeforeUnreserve {
			observer.violations = append(observer.violations, "unreserve ordering or expiry violation")
		}

	case resetFaultScenarioCancelHoldError:
		env := newRuntimeTestEnv(t, runtimeTestRequest())
		for _, at := range []int64{1000, 1500} {
			reconcileTicks++
			*env.now = at
			if _, err := env.ctrl.Reconcile(ctx, at, env.client); err != nil {
				t.Fatalf("cancel_hold_error setup reconcile %d: %v", at, err)
			}
		}
		booking := qOrFatal(t, env.queuePath).Bookings()[0]
		if booking.State != "held" || booking.LeaseID == "" || booking.ClaimName == "" ||
			booking.ClaimUID == "" || len(env.claims.claims) != 1 || len(env.pods.pods) != 0 {
			t.Fatalf("cancel_hold_error precondition booking=%+v claims=%d pods=%d", booking, len(env.claims.claims), len(env.pods.pods))
		}
		base := baseRuntime(t, env)
		env.ctrl.Runtime = newFaultRuntime(base, func(op string, call int) error {
			if op == "cancel_hold" && int64(call) <= seed {
				return errors.New("injected cancel_hold failure")
			}
			return nil
		})
		for i := int64(0); i < seed; i++ {
			at := 1600 + i*10
			err := env.ctrl.Cancel(ctx, booking.RequestID, at, env.client)
			if err == nil || !strings.Contains(err.Error(), "injected cancel_hold failure") {
				t.Fatalf("cancel_hold_error cancel %d err=%v", at, err)
			}
			snap := observeFault(env, 0)
			requestsPreservedInFault = requestsPreservedInFault || snap.requests == 1
			if got := resetFaultCancelledCount(t, env); got != 0 {
				t.Fatalf("cancel_hold_error emitted %d cancellation events while faulted", got)
			}
		}
		env.ctrl.Runtime = base
		at := 1600 + seed*10
		if err := env.ctrl.Cancel(ctx, booking.RequestID, at, env.client); err != nil {
			t.Fatalf("cancel_hold_error recovery: %v", err)
		}
		final = resetFaultAssertCancelRecovered(t, env, booking, observer)
		if got := resetFaultCancelledCount(t, env); got != 1 {
			t.Fatalf("cancel_hold_error cancellation events=%d want 1", got)
		}
		expectedState = "cancelled"
		expectedRequests = 0

	default:
		t.Fatalf("unknown reset fault scenario %q", scenario)
	}

	expected := resetFaultExpectedOutcome(expectedState, expectedRequests)
	observed := resetFaultOutcome(final)
	requestPreserved := requestsPreservedInFault && final.requests == expectedRequests && final.bookings == 1
	if scenario == resetFaultScenarioCancelHoldError {
		// Successful explicit cancellation removes the request; it was still
		// preserved throughout every faulted attempt above.
		requestPreserved = requestsPreservedInFault && final.booking.State == "cancelled"
	}
	capacityConserved := observer.violationCount() == 0
	recovered := resetFaultRecovered(scenario, final)
	if observer.observations == 0 {
		t.Fatal("observer recorded no snapshots")
	}
	row := controllerResetFaultRow{
		Scenario: scenario, Seed: seed, Expected: expected, Observed: observed,
		RequestPreserved: boolInt(requestPreserved), CapacityConserved: boolInt(capacityConserved),
		FailClosedObserved: boolInt(failClosed), Recovered: boolInt(recovered),
		FaultWindowTicks: faultWindowTicks, ReconcileTicks: reconcileTicks,
	}
	if expected != observed || !requestPreserved || !capacityConserved || !failClosed || !recovered {
		row.OracleViolation = 1
		row.Verdict = "contract_failed"
	} else {
		row.Verdict = "pass"
	}
	return row
}

func runControllerResetFaultMatrix(t *testing.T) []controllerResetFaultRow {
	t.Helper()
	rows := make([]controllerResetFaultRow, 0, len(controllerResetFaultScenarios)*3)
	for _, scenario := range controllerResetFaultScenarios {
		for _, seed := range []int64{1, 2, 3} {
			rows = append(rows, runControllerResetFaultCase(t, scenario, seed))
		}
	}
	return rows
}

func validateControllerResetFaultCriteria(rows []controllerResetFaultRow) error {
	if len(rows) != 18 {
		return fmt.Errorf("got %d rows, want 18", len(rows))
	}
	seen := map[string]map[int64]bool{}
	for _, row := range rows {
		if row.Expected != row.Observed {
			return fmt.Errorf("row %+v expected=%q observed=%q", row, row.Expected, row.Observed)
		}
		if row.RequestPreserved != 1 || row.CapacityConserved != 1 ||
			row.FailClosedObserved != 1 || row.Recovered != 1 {
			return fmt.Errorf("row %+v has a failed invariant flag", row)
		}
		if row.OracleViolation != 0 || row.Verdict != "pass" {
			return fmt.Errorf("row %+v failed oracle", row)
		}
		if row.FaultWindowTicks <= 0 || row.ReconcileTicks <= 0 {
			return fmt.Errorf("row %+v recorded zero observations", row)
		}
		if seen[row.Scenario] == nil {
			seen[row.Scenario] = map[int64]bool{}
		}
		if seen[row.Scenario][row.Seed] {
			return fmt.Errorf("duplicate scenario/seed row: %s/%d", row.Scenario, row.Seed)
		}
		seen[row.Scenario][row.Seed] = true
	}
	if len(seen) != len(controllerResetFaultScenarios) {
		return fmt.Errorf("got %d scenarios, want %d", len(seen), len(controllerResetFaultScenarios))
	}
	for _, scenario := range controllerResetFaultScenarios {
		for _, seed := range []int64{1, 2, 3} {
			if !seen[scenario][seed] {
				return fmt.Errorf("missing scenario/seed row: %s/%d", scenario, seed)
			}
		}
	}
	return nil
}

func renderControllerResetFaultCSV(rows []controllerResetFaultRow) ([]byte, error) {
	var builder strings.Builder
	writer := csv.NewWriter(&builder)
	if err := writer.Write(controllerResetFaultHeader); err != nil {
		return nil, err
	}
	for _, row := range rows {
		if err := writer.Write([]string{
			row.Scenario, strconv.FormatInt(row.Seed, 10), row.Expected, row.Observed,
			strconv.Itoa(row.RequestPreserved), strconv.Itoa(row.CapacityConserved),
			strconv.Itoa(row.FailClosedObserved), strconv.Itoa(row.Recovered),
			strconv.Itoa(row.FaultWindowTicks), strconv.Itoa(row.ReconcileTicks),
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

func controllerResetFaultOutputPath() (string, error) {
	out := os.Getenv("CONTROLLER_RESET_FAULT_OUT")
	if out == "" || out == "stdout" {
		return "", nil
	}
	if filepath.IsAbs(out) || strings.Contains(out, "..") {
		return "", fmt.Errorf("CONTROLLER_RESET_FAULT_OUT must be a relative path without parent traversal")
	}
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", "..", ".."))
	if err != nil {
		return "", err
	}
	allowedRoot := filepath.Join(repoRoot, "experiments", "controller-reset-faults", "data")
	target := filepath.Join(repoRoot, filepath.FromSlash(out))
	rel, err := filepath.Rel(allowedRoot, target)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") || strings.Contains(rel, "..") || filepath.IsAbs(rel) {
		return "", fmt.Errorf("CONTROLLER_RESET_FAULT_OUT must stay under experiments/controller-reset-faults/data")
	}
	return target, nil
}

// TestControllerResetFaultMatrix drives the real reservation Controller loop,
// queue file, and loopback admission HTTP surface through six real reset-fault
// points across three deterministic seeds. It emits a frozen-grid CSV when
// CONTROLLER_RESET_FAULT_OUT points under experiments/controller-reset-faults/data.
func TestControllerResetFaultMatrix(t *testing.T) {
	rows := runControllerResetFaultMatrix(t)
	if err := validateControllerResetFaultCriteria(rows); err != nil {
		t.Fatal(err)
	}
	data, err := renderControllerResetFaultCSV(rows)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := renderControllerResetFaultCSV(runControllerResetFaultMatrix(t)); err != nil || !bytes.Equal(again, data) {
		t.Fatalf("deterministic repeat mismatch: %v", err)
	}
	target, err := controllerResetFaultOutputPath()
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("CONTROLLER_RESET_FAULT_OUT") == "stdout" {
		fmt.Printf("BEGIN_CONTROLLER_RESET_FAULT_CSV\n%sEND_CONTROLLER_RESET_FAULT_CSV\n", data)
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

func TestResetFaultDuplicateDetector(t *testing.T) {
	live := func(id, allocation, claimID, claimUID, device, podUID string) model.Lease {
		return model.Lease{
			ID: id, State: model.LeasePending, AllocationID: allocation,
			ClaimID: claimID, ClaimUID: claimUID, DeviceID: device, PodUID: podUID,
		}
	}
	if got := resetFaultDuplicateCount([]model.Lease{live("lease-1", "r1", "default/c1", "uid1", "node-a/gpu-0", "pod1")}); got != 0 {
		t.Fatalf("single live lease duplicates=%d want 0", got)
	}
	duplicates := resetFaultDuplicateCount([]model.Lease{
		live("lease-1", "r1", "default/c1", "uid1", "node-a/gpu-0", "pod1"),
		live("lease-2", "r1", "default/c1", "uid1", "node-a/gpu-0", "pod1"),
	})
	if duplicates == 0 {
		t.Fatal("duplicate live leases were not detected")
	}
	terminal := live("lease-1", "r1", "default/c1", "uid1", "node-a/gpu-0", "pod1")
	terminal.State = model.LeaseFailed
	if got := resetFaultDuplicateCount([]model.Lease{
		terminal, live("lease-2", "r1", "default/c1", "uid1", "node-a/gpu-0", "pod1"),
	}); got != 0 {
		t.Fatalf("terminal plus live lease duplicates=%d want 0", got)
	}
}
