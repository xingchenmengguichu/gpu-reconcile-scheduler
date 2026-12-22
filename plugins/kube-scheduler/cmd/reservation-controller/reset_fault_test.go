package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reservation"
	resourceapi "k8s.io/api/resource/v1"
)

// faultRuntime wraps the real test WorkloadRuntime and injects deterministic
// errors by operation name and 1-based call index.
type faultRuntime struct {
	base WorkloadRuntime
	mu   sync.Mutex
	next map[string]int
	errf func(operation string, call int) error
}

func newFaultRuntime(base WorkloadRuntime, errf func(operation string, call int) error) *faultRuntime {
	return &faultRuntime{base: base, next: map[string]int{}, errf: errf}
}

func (r *faultRuntime) before(operation string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.next[operation]++
	call := r.next[operation]
	if r.errf == nil {
		return nil
	}
	return r.errf(operation, call)
}

func (r *faultRuntime) calls(operation string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.next[operation]
}

func (r *faultRuntime) AcquireHold(ctx context.Context, booking reservation.Booking, nowMillis int64) (reservation.HoldOutcome, error) {
	if err := r.before("acquire_hold"); err != nil {
		return reservation.HoldOutcome{}, err
	}
	return r.base.AcquireHold(ctx, booking, nowMillis)
}

func (r *faultRuntime) EnsurePod(ctx context.Context, booking reservation.Booking, nowMillis int64) (string, error) {
	if err := r.before("ensure_pod"); err != nil {
		return "", err
	}
	return r.base.EnsurePod(ctx, booking, nowMillis)
}

func (r *faultRuntime) ObservePod(ctx context.Context, booking reservation.Booking) (PodObservation, error) {
	if err := r.before("observe_pod"); err != nil {
		return PodObservation{}, err
	}
	return r.base.ObservePod(ctx, booking)
}

func (r *faultRuntime) StopPod(ctx context.Context, booking reservation.Booking) error {
	if err := r.before("stop_pod"); err != nil {
		return err
	}
	return r.base.StopPod(ctx, booking)
}

func (r *faultRuntime) CancelHold(ctx context.Context, booking reservation.Booking) error {
	if err := r.before("cancel_hold"); err != nil {
		return err
	}
	return r.base.CancelHold(ctx, booking)
}

func (r *faultRuntime) DeleteClaim(ctx context.Context, booking reservation.Booking) error {
	if err := r.before("delete_claim"); err != nil {
		return err
	}
	return r.base.DeleteClaim(ctx, booking)
}

func (r *faultRuntime) NodeReady(ctx context.Context, node string) (bool, error) {
	if err := r.before("node_ready"); err != nil {
		return false, err
	}
	return r.base.NodeReady(ctx, node)
}

// faultAdmissionClient injects deterministic Unreserve outcomes before or
// after delegating to the real admission client.
type faultAdmissionClient struct {
	AdmissionClient
	mu              sync.Mutex
	unreserveCalls  int
	unreserveBefore func(call int) error
	unreserveAfter  func(call int, resp admission.LeaseResponse, err error) (admission.LeaseResponse, error)
}

func (c *faultAdmissionClient) UnreserveWithRequestID(ctx context.Context, leaseID, requestID string) (admission.LeaseResponse, error) {
	c.mu.Lock()
	c.unreserveCalls++
	call := c.unreserveCalls
	before := c.unreserveBefore
	after := c.unreserveAfter
	c.mu.Unlock()
	if before != nil {
		if err := before(call); err != nil {
			return admission.LeaseResponse{}, err
		}
	}
	resp, err := c.AdmissionClient.UnreserveWithRequestID(ctx, leaseID, requestID)
	if after != nil {
		return after(call, resp, err)
	}
	return resp, err
}

func (c *faultAdmissionClient) calls() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.unreserveCalls
}

func baseRuntime(t *testing.T, env *runtimeTestEnv) WorkloadRuntime {
	t.Helper()
	base, ok := env.ctrl.Runtime.(WorkloadRuntime)
	if !ok || base == nil {
		t.Fatal("test env has no runtime")
	}
	if _, wrapped := base.(*faultRuntime); wrapped {
		t.Fatal("baseRuntime called with an already wrapped runtime")
	}
	return base
}

// newStrictHardEndResetEnv advances a request to held, then jumps directly to
// the scheduled end so strict hard-end triggers the pre-activation reset path
// without creating a Pod.
func newStrictHardEndResetEnv(t *testing.T) (*runtimeTestEnv, reservation.Booking) {
	t.Helper()
	env := newRuntimeTestEnv(t, runtimeTestRequest())
	env.ctrl.StrictHardEnd = true
	for _, now := range []int64{1000, 1500} {
		reconcileRuntimeEnv(t, env.ctrl, env, now)
	}
	booking := qOrFatal(t, env.queuePath).Bookings()[0]
	if booking.State != "held" || booking.LeaseID == "" || booking.ClaimName == "" ||
		booking.ClaimUID == "" || booking.PodName == "" || booking.PodUID != "" {
		t.Fatalf("precondition held booking=%+v", booking)
	}
	if len(env.claims.claims) != 1 || len(env.pods.pods) != 0 {
		t.Fatalf("precondition claims=%d pods=%d", len(env.claims.claims), len(env.pods.pods))
	}
	leases, err := env.client.StatusLeases(context.Background())
	if err != nil || len(leases) != 1 || leases[0].State != model.LeasePending {
		t.Fatalf("precondition leases=%+v err=%v", leases, err)
	}
	return env, booking
}

func assertHoldIdentity(t *testing.T, env *runtimeTestEnv, want reservation.Booking) reservation.Booking {
	t.Helper()
	reloaded := qOrFatal(t, env.queuePath)
	if len(reloaded.Requests()) != 1 {
		t.Fatalf("reset path dropped request: requests=%+v", reloaded.Requests())
	}
	got := reloaded.Bookings()[0]
	if got.State == "planned" || got.State == "cancelled" || got.State == "completed" || got.State == "failed" {
		t.Fatalf("booking reached terminal/planned state prematurely: %+v", got)
	}
	if got.LeaseID != want.LeaseID || got.ClaimName != want.ClaimName ||
		got.ClaimUID != want.ClaimUID || got.PodName != want.PodName {
		t.Fatalf("booking identity mutated: got=%+v want=%+v", got, want)
	}
	return got
}

func assertLeaseState(t *testing.T, env *runtimeTestEnv, leaseID string, want model.LeaseState) model.Lease {
	t.Helper()
	leases, err := env.client.StatusLeases(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(leases) != 1 || leases[0].ID != leaseID {
		t.Fatalf("leases=%+v want single %q", leases, leaseID)
	}
	if leases[0].State != want {
		t.Fatalf("lease %s state=%q want %q", leaseID, leases[0].State, want)
	}
	return leases[0]
}

func assertRejectedEventQueued(t *testing.T, env *runtimeTestEnv, reason string) {
	t.Helper()
	for _, msg := range outboxMessages(t, env.notificationPath) {
		if msg.Kind == "reservation_rejected" && (reason == "" || strings.Contains(msg.Body, reason)) {
			return
		}
	}
	t.Fatalf("missing reservation_rejected event reason=%q messages=%+v", reason, outboxMessages(t, env.notificationPath))
}

func TestResetFaultStopPodErrorKeepsHoldAndRecovers(t *testing.T) {
	for _, tc := range []struct {
		name          string
		failCall      int
		expectPodGone bool
		rejectReason  string
	}{
		{name: "stop_error_before_pod_delete", failCall: 1, expectPodGone: false, rejectReason: "pod_unscheduled_timeout"},
		{name: "stop_error_inside_reset", failCall: 2, expectPodGone: true, rejectReason: "pod_missing_before_start"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newRuntimeTestEnv(t, runtimeTestRequest())
			env.ctrl.PodStartTimeoutMillis = 500
			env.pods.leaveUnscheduled = true
			for _, now := range []int64{1000, 1500, 2000} {
				reconcileRuntimeEnv(t, env.ctrl, env, now)
			}
			booking := qOrFatal(t, env.queuePath).Bookings()[0]
			if booking.State != "starting" || booking.PodUID == "" || len(env.pods.pods) != 1 {
				t.Fatalf("precondition starting booking=%+v pods=%d", booking, len(env.pods.pods))
			}
			base := baseRuntime(t, env)
			env.ctrl.Runtime = newFaultRuntime(base, func(op string, call int) error {
				if op == "stop_pod" && call == tc.failCall {
					return errors.New("injected stop_pod failure")
				}
				return nil
			})
			ctx := context.Background()
			*env.now = 2500
			if _, err := env.ctrl.Reconcile(ctx, 2500, env.client); err == nil || !strings.Contains(err.Error(), "injected stop_pod failure") {
				t.Fatalf("reconcile err=%v, want injected stop_pod failure", err)
			}
			got := assertHoldIdentity(t, env, booking)
			if got.State != "starting" {
				t.Fatalf("state after StopPod error=%q want starting", got.State)
			}
			if _, ok := env.claims.claims[booking.ClaimName]; !ok {
				t.Fatalf("claim deleted despite StopPod error: %+v", env.claims.claims)
			}
			assertLeaseState(t, env, booking.LeaseID, model.LeasePending)
			_, podPresent := env.pods.pods[booking.PodName]
			if podPresent == tc.expectPodGone {
				t.Fatalf("pod present=%v want gone=%v pods=%+v", podPresent, tc.expectPodGone, env.pods.pods)
			}
			for _, msg := range outboxMessages(t, env.notificationPath) {
				if msg.Kind == "reservation_rejected" {
					t.Fatalf("rejection event emitted before reset success: %+v", msg)
				}
			}

			env.ctrl.Runtime = base
			reconcileRuntimeEnv(t, env.ctrl, env, 2510)
			reloaded := qOrFatal(t, env.queuePath)
			if len(reloaded.Requests()) != 1 || reloaded.Bookings()[0].State != "planned" {
				t.Fatalf("after recovery requests=%+v bookings=%+v", reloaded.Requests(), reloaded.Bookings())
			}
			if reloaded.Bookings()[0].LeaseID != "" || reloaded.Bookings()[0].ClaimName != "" ||
				reloaded.Bookings()[0].ClaimUID != "" || reloaded.Bookings()[0].PodName != "" ||
				reloaded.Bookings()[0].PodUID != "" {
				t.Fatalf("recovered planned booking still bound: %+v", reloaded.Bookings()[0])
			}
			if len(env.claims.claims) != 0 || len(env.pods.pods) != 0 {
				t.Fatalf("recovered reset leaked resources claims=%+v pods=%+v", env.claims.claims, env.pods.pods)
			}
			assertLeaseState(t, env, booking.LeaseID, model.LeaseFailed)
			assertRejectedEventQueued(t, env, tc.rejectReason)
		})
	}
}

func TestResetFaultWaitsForPodDeletionThenRecovers(t *testing.T) {
	env := newRuntimeTestEnv(t, runtimeTestRequest())
	env.ctrl.PodStartTimeoutMillis = 500
	env.pods.leaveUnscheduled = true
	env.pods.delayDelete = true
	for _, now := range []int64{1000, 1500, 2000} {
		reconcileRuntimeEnv(t, env.ctrl, env, now)
	}
	booking := qOrFatal(t, env.queuePath).Bookings()[0]
	if booking.State != "starting" || booking.PodUID == "" || len(env.pods.pods) != 1 || len(env.claims.claims) != 1 {
		t.Fatalf("precondition booking=%+v pods=%d claims=%d", booking, len(env.pods.pods), len(env.claims.claims))
	}
	reconcileRuntimeEnv(t, env.ctrl, env, 2500)
	got := assertHoldIdentity(t, env, booking)
	if got.State != "starting" {
		t.Fatalf("state while pod deleting=%q want starting", got.State)
	}
	if _, ok := env.claims.claims[booking.ClaimName]; !ok {
		t.Fatalf("claim deleted while pod still exists: %+v", env.claims.claims)
	}
	assertLeaseState(t, env, booking.LeaseID, model.LeasePending)
	pod, ok := env.pods.pods[booking.PodName]
	if !ok || pod.DeletionTimestamp == nil {
		t.Fatalf("pod deletion not in progress: present=%v pod=%+v", ok, pod)
	}
	for _, msg := range outboxMessages(t, env.notificationPath) {
		if msg.Kind == "reservation_rejected" {
			t.Fatalf("rejection event emitted while pod still exists: %+v", msg)
		}
	}

	// Pod disappearance is the observed unprepare-safe evidence; the next
	// reconcile finishes the reset.
	delete(env.pods.pods, booking.PodName)
	reconcileRuntimeEnv(t, env.ctrl, env, 2510)
	reloaded := qOrFatal(t, env.queuePath)
	if len(reloaded.Requests()) != 1 || reloaded.Bookings()[0].State != "planned" {
		t.Fatalf("after pod removal requests=%+v bookings=%+v", reloaded.Requests(), reloaded.Bookings())
	}
	if len(env.claims.claims) != 0 || len(env.pods.pods) != 0 {
		t.Fatalf("after pod removal claims=%+v pods=%+v", env.claims.claims, env.pods.pods)
	}
	assertLeaseState(t, env, booking.LeaseID, model.LeaseFailed)
	assertRejectedEventQueued(t, env, "pod_missing_before_start")
}

func TestResetFaultDeleteClaimErrorKeepsHoldAndRecovers(t *testing.T) {
	t.Run("injected_error", func(t *testing.T) {
		env, booking := newStrictHardEndResetEnv(t)
		base := baseRuntime(t, env)
		env.ctrl.Runtime = newFaultRuntime(base, func(op string, call int) error {
			if op == "delete_claim" && call == 1 {
				return errors.New("injected delete_claim failure")
			}
			return nil
		})
		ctx := context.Background()
		*env.now = 5000
		if _, err := env.ctrl.Reconcile(ctx, 5000, env.client); err == nil || !strings.Contains(err.Error(), "injected delete_claim failure") {
			t.Fatalf("reconcile err=%v, want injected delete_claim failure", err)
		}
		got := assertHoldIdentity(t, env, booking)
		if got.State != "held" {
			t.Fatalf("state after DeleteClaim error=%q want held", got.State)
		}
		if _, ok := env.claims.claims[booking.ClaimName]; !ok {
			t.Fatalf("claim changed despite DeleteClaim error: %+v", env.claims.claims)
		}
		assertLeaseState(t, env, booking.LeaseID, model.LeasePending)
		if len(env.pods.pods) != 0 {
			t.Fatalf("pods created during reset: %+v", env.pods.pods)
		}

		env.ctrl.Runtime = base
		reconcileRuntimeEnv(t, env.ctrl, env, 5010)
		reloaded := qOrFatal(t, env.queuePath)
		if len(reloaded.Requests()) != 1 || reloaded.Bookings()[0].State != "planned" {
			t.Fatalf("after recovery requests=%+v bookings=%+v", reloaded.Requests(), reloaded.Bookings())
		}
		if len(env.claims.claims) != 0 || len(env.pods.pods) != 0 {
			t.Fatalf("after recovery claims=%+v pods=%+v", env.claims.claims, env.pods.pods)
		}
		assertLeaseState(t, env, booking.LeaseID, model.LeaseFailed)
		assertRejectedEventQueued(t, env, "hard_end_before_activation")
	})

	t.Run("allocated_claim", func(t *testing.T) {
		env, booking := newStrictHardEndResetEnv(t)
		env.claims.claims[booking.ClaimName].Status.Allocation = &resourceapi.AllocationResult{}
		ctx := context.Background()
		*env.now = 5000
		if _, err := env.ctrl.Reconcile(ctx, 5000, env.client); err == nil || !strings.Contains(err.Error(), "allocated") {
			t.Fatalf("reconcile err=%v, want allocated-claim refusal", err)
		}
		assertHoldIdentity(t, env, booking)
		if _, ok := env.claims.claims[booking.ClaimName]; !ok {
			t.Fatalf("allocated claim deleted: %+v", env.claims.claims)
		}
		assertLeaseState(t, env, booking.LeaseID, model.LeasePending)

		env.claims.claims[booking.ClaimName].Status.Allocation = nil
		reconcileRuntimeEnv(t, env.ctrl, env, 5010)
		reloaded := qOrFatal(t, env.queuePath)
		if len(reloaded.Requests()) != 1 || reloaded.Bookings()[0].State != "planned" {
			t.Fatalf("after claim release requests=%+v bookings=%+v", reloaded.Requests(), reloaded.Bookings())
		}
		if len(env.claims.claims) != 0 || len(env.pods.pods) != 0 {
			t.Fatalf("after claim release claims=%+v pods=%+v", env.claims.claims, env.pods.pods)
		}
		assertLeaseState(t, env, booking.LeaseID, model.LeaseFailed)
		assertRejectedEventQueued(t, env, "hard_end_before_activation")
	})
}

func TestResetFaultUnreserveErrorAfterClaimDeleteKeepsConsistentState(t *testing.T) {
	env, booking := newStrictHardEndResetEnv(t)
	ctx := context.Background()
	client := &faultAdmissionClient{
		AdmissionClient: env.client,
		unreserveBefore: func(call int) error {
			if call == 1 {
				return errors.New("injected unreserve failure")
			}
			return nil
		},
	}
	*env.now = 5000
	if _, err := env.ctrl.Reconcile(ctx, 5000, client); err == nil || !strings.Contains(err.Error(), "injected unreserve failure") {
		t.Fatalf("reconcile err=%v, want injected unreserve failure", err)
	}
	got := assertHoldIdentity(t, env, booking)
	if got.State == "planned" {
		t.Fatalf("booking reset to planned while pending lease still held: %+v", got)
	}
	if len(env.claims.claims) != 0 {
		t.Fatalf("claim not deleted before unreserve failure: %+v", env.claims.claims)
	}
	if len(env.pods.pods) != 0 {
		t.Fatalf("pods created during reset failure: %+v", env.pods.pods)
	}
	assertLeaseState(t, env, booking.LeaseID, model.LeasePending)

	// Simulate a controller restart against the same queue file/journal and
	// admission state; the pending lease must be unreserved exactly once and
	// the request must return to planned without duplicate resources.
	restarted := env.restartController()
	*env.now = 5010
	reconcileRuntimeEnv(t, restarted, env, 5010)
	reloaded := qOrFatal(t, env.queuePath)
	if len(reloaded.Requests()) != 1 || len(reloaded.Bookings()) != 1 {
		t.Fatalf("after restart requests=%+v bookings=%+v", reloaded.Requests(), reloaded.Bookings())
	}
	final := reloaded.Bookings()[0]
	if final.State != "planned" || final.LeaseID != "" || final.ClaimName != "" ||
		final.ClaimUID != "" || final.PodName != "" || final.PodUID != "" {
		t.Fatalf("after restart booking=%+v", final)
	}
	if len(env.claims.claims) != 0 || len(env.pods.pods) != 0 {
		t.Fatalf("after restart claims=%+v pods=%+v", env.claims.claims, env.pods.pods)
	}
	assertLeaseState(t, env, booking.LeaseID, model.LeaseFailed)
	assertRejectedEventQueued(t, env, "")
}

func TestResetFaultUnreserveAppliedThenErrorRecoversWithoutDroppingRequest(t *testing.T) {
	env, booking := newStrictHardEndResetEnv(t)
	ctx := context.Background()
	client := &faultAdmissionClient{
		AdmissionClient: env.client,
		unreserveAfter: func(call int, resp admission.LeaseResponse, err error) (admission.LeaseResponse, error) {
			if call == 1 && err == nil {
				// The server committed the unreserve but the response is lost.
				return resp, errors.New("injected lost unreserve response")
			}
			return resp, err
		},
	}
	*env.now = 5000
	if _, err := env.ctrl.Reconcile(ctx, 5000, client); err == nil || !strings.Contains(err.Error(), "injected lost unreserve response") {
		t.Fatalf("reconcile err=%v, want injected lost response", err)
	}
	got := assertHoldIdentity(t, env, booking)
	if got.State == "planned" {
		t.Fatalf("booking planned despite failed reset persistence: %+v", got)
	}
	if len(env.claims.claims) != 0 {
		t.Fatalf("claim still present after committed unreserve: %+v", env.claims.claims)
	}
	assertLeaseState(t, env, booking.LeaseID, model.LeaseFailed)

	// A new controller must reconcile the persisted reset marker into planned
	// instead of misreading the failed lease as an external cancellation.
	restarted := env.restartController()
	reconcileRuntimeEnv(t, restarted, env, 5010)
	reloaded := qOrFatal(t, env.queuePath)
	if len(reloaded.Requests()) != 1 || len(reloaded.Bookings()) != 1 {
		t.Fatalf("request dropped after crash recovery requests=%+v bookings=%+v", reloaded.Requests(), reloaded.Bookings())
	}
	final := reloaded.Bookings()[0]
	if final.State != "planned" || final.LeaseID != "" || final.ClaimName != "" ||
		final.ClaimUID != "" || final.PodName != "" || final.PodUID != "" {
		t.Fatalf("recovered booking=%+v", final)
	}
	if len(env.claims.claims) != 0 || len(env.pods.pods) != 0 {
		t.Fatalf("recovered resources claims=%+v pods=%+v", env.claims.claims, env.pods.pods)
	}
	assertLeaseState(t, env, booking.LeaseID, model.LeaseFailed)
	assertRejectedEventQueued(t, env, "")
}

func TestResetFaultResetToPlannedErrorRecoversWithoutDroppingRequest(t *testing.T) {
	env, booking := newStrictHardEndResetEnv(t)
	ctx := context.Background()
	lockPath := env.queuePath + ".lock"
	var sabotageErr error
	client := &faultAdmissionClient{
		AdmissionClient: env.client,
		unreserveAfter: func(call int, resp admission.LeaseResponse, err error) (admission.LeaseResponse, error) {
			if call == 1 && err == nil {
				// Make the queue's save lock path unusable so ResetToPlanned
				// fails after Unreserve already committed.
				if removeErr := os.Remove(lockPath); removeErr != nil && !os.IsNotExist(removeErr) {
					sabotageErr = removeErr
				} else if mkdirErr := os.Mkdir(lockPath, 0o755); mkdirErr != nil {
					sabotageErr = mkdirErr
				}
			}
			return resp, err
		},
	}
	*env.now = 5000
	if _, err := env.ctrl.Reconcile(ctx, 5000, client); err == nil {
		t.Fatal("reconcile succeeded despite ResetToPlanned save failure")
	}
	if sabotageErr != nil {
		t.Fatalf("sabotage setup failed: %v", sabotageErr)
	}
	got := assertHoldIdentity(t, env, booking)
	if got.State == "planned" {
		t.Fatalf("booking planned despite failed persistence: %+v", got)
	}
	if len(env.claims.claims) != 0 {
		t.Fatalf("claim still present after reset cleanup: %+v", env.claims.claims)
	}
	assertLeaseState(t, env, booking.LeaseID, model.LeaseFailed)
	if err := os.Remove(lockPath); err != nil {
		t.Fatalf("restore lock path: %v", err)
	}

	restarted := env.restartController()
	reconcileRuntimeEnv(t, restarted, env, 5010)
	reloaded := qOrFatal(t, env.queuePath)
	if len(reloaded.Requests()) != 1 || len(reloaded.Bookings()) != 1 {
		t.Fatalf("request dropped after reset-save recovery requests=%+v bookings=%+v", reloaded.Requests(), reloaded.Bookings())
	}
	final := reloaded.Bookings()[0]
	if final.State != "planned" || final.LeaseID != "" || final.ClaimName != "" ||
		final.ClaimUID != "" || final.PodName != "" || final.PodUID != "" {
		t.Fatalf("recovered booking=%+v", final)
	}
	if len(env.claims.claims) != 0 || len(env.pods.pods) != 0 {
		t.Fatalf("recovered resources claims=%+v pods=%+v", env.claims.claims, env.pods.pods)
	}
	assertLeaseState(t, env, booking.LeaseID, model.LeaseFailed)
	assertRejectedEventQueued(t, env, "")
}
