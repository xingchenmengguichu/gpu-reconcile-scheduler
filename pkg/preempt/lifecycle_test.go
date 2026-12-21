package preempt

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

const (
	testEvictionLeaseID   = "lease-1"
	testEvictionPodID     = "namespace/pod-1"
	testEvictionRequestID = "eviction-request-1"
	testEvictionAttemptID = "attempt-1"
)

type fakeEvictionClock struct {
	nowMillis int64
}

func newFakeEvictionClock(nowMillis int64) *fakeEvictionClock {
	return &fakeEvictionClock{nowMillis: nowMillis}
}

func (c *fakeEvictionClock) now() int64 { return c.nowMillis }

func (c *fakeEvictionClock) advance(millis int64) int64 {
	c.nowMillis += millis
	return c.nowMillis
}

func newEvictionLifecycleFixture(t *testing.T, clock *fakeEvictionClock) EvictionLifecycle {
	t.Helper()
	lifecycle, err := NewEvictionLifecycle(EvictionLifecycleConfig{
		LeaseID:   testEvictionLeaseID,
		PodID:     testEvictionPodID,
		RequestID: testEvictionRequestID,
		AttemptID: testEvictionAttemptID,
		NowMillis: clock.now(),
	})
	if err != nil {
		t.Fatalf("NewEvictionLifecycle: %v", err)
	}
	return lifecycle
}

func evictionObservation(kind EvictionObservationKind, requestID string, nowMillis int64) EvictionObservation {
	return EvictionObservation{
		Kind:      kind,
		RequestID: requestID,
		AttemptID: testEvictionAttemptID,
		NowMillis: nowMillis,
	}
}

func observeEvictionLifecycle(t *testing.T, lifecycle EvictionLifecycle, kind EvictionObservationKind, requestID string, clock *fakeEvictionClock) (EvictionLifecycle, bool) {
	t.Helper()
	next, replayed, err := lifecycle.Observe(evictionObservation(kind, requestID, clock.now()))
	if err != nil {
		t.Fatalf("Observe(%s, %s): %v", kind, requestID, err)
	}
	return next, replayed
}

func requireRejectedEvictionObservation(t *testing.T, lifecycle EvictionLifecycle, observation EvictionObservation, wantReason string, wantSentinel error) {
	t.Helper()
	next, replayed, err := lifecycle.Observe(observation)
	if err == nil {
		t.Fatalf("observation %+v was accepted, want rejection %q", observation, wantReason)
	}
	if replayed {
		t.Fatalf("rejected observation %+v reported replayed=true", observation)
	}
	if !errors.Is(err, wantSentinel) {
		t.Fatalf("observation %+v error = %v, want errors.Is(%v)", observation, err, wantSentinel)
	}
	var lifecycleError *EvictionLifecycleError
	if !errors.As(err, &lifecycleError) {
		t.Fatalf("observation %+v error type = %T, want *EvictionLifecycleError", observation, err)
	}
	if lifecycleError.Reason != wantReason {
		t.Fatalf("observation %+v reason = %q, want %q", observation, lifecycleError.Reason, wantReason)
	}
	if !reflect.DeepEqual(next, lifecycle) {
		t.Fatalf("rejected observation corrupted lifecycle: got %+v, want %+v", next, lifecycle)
	}
}

func requireRebindDecision(t *testing.T, lifecycle EvictionLifecycle, wantAllowed bool, wantReason string) {
	t.Helper()
	decision := lifecycle.RebindDecision()
	if decision.Allowed != wantAllowed || decision.Reason != wantReason {
		t.Fatalf("RebindDecision() = %+v, want allowed=%v reason=%q", decision, wantAllowed, wantReason)
	}
	if lifecycle.RebindAllowed() != wantAllowed {
		t.Fatalf("RebindAllowed() = %v, want %v", lifecycle.RebindAllowed(), wantAllowed)
	}
}

func TestEvictionLifecycleHappyPathRequiresBothEvidenceBeforeRebind(t *testing.T) {
	clock := newFakeEvictionClock(1_000)
	lifecycle := newEvictionLifecycleFixture(t, clock)

	if lifecycle.State() != EvictionStateRequested {
		t.Fatalf("initial state = %q, want %q", lifecycle.State(), EvictionStateRequested)
	}
	if lifecycle.Identity() != (EvictionLifecycleIdentity{
		LeaseID: testEvictionLeaseID, PodID: testEvictionPodID,
		RequestID: testEvictionRequestID, AttemptID: testEvictionAttemptID,
	}) {
		t.Fatalf("identity = %+v", lifecycle.Identity())
	}
	if lifecycle.CreatedAtMillis() != 1_000 || lifecycle.UpdatedAtMillis() != 1_000 {
		t.Fatalf("timestamps = created %d updated %d, want 1000/1000",
			lifecycle.CreatedAtMillis(), lifecycle.UpdatedAtMillis())
	}
	if lifecycle.Evidence() != (EvictionEvidence{}) {
		t.Fatalf("initial evidence = %+v, want zero", lifecycle.Evidence())
	}
	if lifecycle.Evidence().ReleaseConfirmed() {
		t.Fatal("zero evidence reported release confirmed")
	}
	requireRebindDecision(t, lifecycle, false, EvictionRebindReasonSubmissionNotAccepted)

	steps := []struct {
		kind        EvictionObservationKind
		requestID   string
		wantState   EvictionLifecycleState
		wantAllowed bool
		wantReason  string
	}{
		{EvictionObservationSubmissionAccepted, "transition-submit", EvictionStateSubmitted, false, EvictionRebindReasonPodNotTerminated},
		{EvictionObservationPodTerminating, "transition-terminating", EvictionStatePodTerminating, false, EvictionRebindReasonPodNotTerminated},
		{EvictionObservationPodGone, "transition-pod-gone", EvictionStateAwaitingRelease, false, EvictionRebindReasonDeviceNotReleased},
		{EvictionObservationDeviceReleased, "transition-device-released", EvictionStateReleased, true, EvictionRebindReasonReleased},
	}
	for _, step := range steps {
		clock.advance(100)
		next, replayed := observeEvictionLifecycle(t, lifecycle, step.kind, step.requestID, clock)
		if replayed {
			t.Fatalf("first observation of %s reported replayed=true", step.kind)
		}
		if next.State() != step.wantState {
			t.Fatalf("state after %s = %q, want %q", step.kind, next.State(), step.wantState)
		}
		if next.UpdatedAtMillis() != clock.now() {
			t.Fatalf("updated timestamp after %s = %d, want %d", step.kind, next.UpdatedAtMillis(), clock.now())
		}
		requireRebindDecision(t, next, step.wantAllowed, step.wantReason)
		if step.wantState == EvictionStateReleased {
			if !next.Evidence().ReleaseConfirmed() || !next.Evidence().PodGone || !next.Evidence().DeviceReleased {
				t.Fatalf("released evidence = %+v, want pod gone and device released", next.Evidence())
			}
		} else {
			if next.State() == EvictionStateReleased || next.RebindAllowed() || next.Evidence().ReleaseConfirmed() {
				t.Fatalf("released state exposed early after %s: state=%q evidence=%+v", step.kind, next.State(), next.Evidence())
			}
		}
		lifecycle = next
	}
	if lifecycle.CreatedAtMillis() != 1_000 || lifecycle.UpdatedAtMillis() != 1_400 {
		t.Fatalf("final timestamps = created %d updated %d, want 1000/1400",
			lifecycle.CreatedAtMillis(), lifecycle.UpdatedAtMillis())
	}
	if lifecycle.Evidence() != (EvictionEvidence{
		SubmissionAccepted: true, PodTerminating: true, PodGone: true, DeviceReleased: true,
	}) {
		t.Fatalf("final evidence = %+v", lifecycle.Evidence())
	}
}

func TestEvictionLifecycleOutOfOrderObservations(t *testing.T) {
	t.Run("pod gone before pod terminating", func(t *testing.T) {
		clock := newFakeEvictionClock(100)
		lifecycle := newEvictionLifecycleFixture(t, clock)
		clock.advance(10)
		lifecycle, _ = observeEvictionLifecycle(t, lifecycle, EvictionObservationSubmissionAccepted, "req-submit", clock)
		clock.advance(10)
		lifecycle, _ = observeEvictionLifecycle(t, lifecycle, EvictionObservationPodGone, "req-pod-gone", clock)
		if lifecycle.State() != EvictionStateAwaitingRelease {
			t.Fatalf("state after pod gone = %q, want %q", lifecycle.State(), EvictionStateAwaitingRelease)
		}
		requireRebindDecision(t, lifecycle, false, EvictionRebindReasonDeviceNotReleased)
		if lifecycle.Evidence().PodGone != true || lifecycle.Evidence().PodTerminating != false {
			t.Fatalf("evidence after pod gone = %+v", lifecycle.Evidence())
		}
		clock.advance(10)
		lifecycle, replayed := observeEvictionLifecycle(t, lifecycle, EvictionObservationPodTerminating, "req-terminating-late", clock)
		if replayed {
			t.Fatal("late pod terminating reported replayed=true")
		}
		if lifecycle.State() != EvictionStateAwaitingRelease {
			t.Fatalf("state after late pod terminating = %q, want %q", lifecycle.State(), EvictionStateAwaitingRelease)
		}
		if !lifecycle.Evidence().PodTerminating {
			t.Fatal("late pod terminating evidence was not recorded")
		}
		requireRebindDecision(t, lifecycle, false, EvictionRebindReasonDeviceNotReleased)
		clock.advance(10)
		lifecycle, _ = observeEvictionLifecycle(t, lifecycle, EvictionObservationDeviceReleased, "req-device-released", clock)
		if lifecycle.State() != EvictionStateReleased || !lifecycle.RebindAllowed() {
			t.Fatalf("lifecycle after both evidences = state %q allowed %v", lifecycle.State(), lifecycle.RebindAllowed())
		}
	})

	t.Run("device released before pod gone", func(t *testing.T) {
		clock := newFakeEvictionClock(100)
		lifecycle := newEvictionLifecycleFixture(t, clock)
		clock.advance(10)
		lifecycle, _ = observeEvictionLifecycle(t, lifecycle, EvictionObservationSubmissionAccepted, "req-submit", clock)
		clock.advance(10)
		lifecycle, _ = observeEvictionLifecycle(t, lifecycle, EvictionObservationDeviceReleased, "req-device-released", clock)
		if lifecycle.State() != EvictionStateAwaitingPodGone {
			t.Fatalf("state after early device release = %q, want %q", lifecycle.State(), EvictionStateAwaitingPodGone)
		}
		if lifecycle.State() == EvictionStateReleased || lifecycle.RebindAllowed() || lifecycle.Evidence().ReleaseConfirmed() {
			t.Fatalf("released state exposed without pod gone: state=%q evidence=%+v", lifecycle.State(), lifecycle.Evidence())
		}
		requireRebindDecision(t, lifecycle, false, EvictionRebindReasonPodNotTerminated)
		clock.advance(10)
		lifecycle, _ = observeEvictionLifecycle(t, lifecycle, EvictionObservationPodTerminating, "req-terminating-late", clock)
		if lifecycle.State() != EvictionStateAwaitingPodGone {
			t.Fatalf("state after late terminating = %q, want %q", lifecycle.State(), EvictionStateAwaitingPodGone)
		}
		requireRebindDecision(t, lifecycle, false, EvictionRebindReasonPodNotTerminated)
		clock.advance(10)
		lifecycle, _ = observeEvictionLifecycle(t, lifecycle, EvictionObservationPodGone, "req-pod-gone", clock)
		if lifecycle.State() != EvictionStateReleased || !lifecycle.RebindAllowed() {
			t.Fatalf("state after pod gone = %q allowed=%v, want released", lifecycle.State(), lifecycle.RebindAllowed())
		}
	})

	t.Run("pod gone skips pod terminating progress observation", func(t *testing.T) {
		clock := newFakeEvictionClock(100)
		lifecycle := newEvictionLifecycleFixture(t, clock)
		clock.advance(10)
		lifecycle, _ = observeEvictionLifecycle(t, lifecycle, EvictionObservationSubmissionAccepted, "req-submit", clock)
		clock.advance(10)
		lifecycle, _ = observeEvictionLifecycle(t, lifecycle, EvictionObservationDeviceReleased, "req-device-released", clock)
		clock.advance(10)
		lifecycle, _ = observeEvictionLifecycle(t, lifecycle, EvictionObservationPodGone, "req-pod-gone", clock)
		if lifecycle.State() != EvictionStateReleased || !lifecycle.RebindAllowed() {
			t.Fatalf("state = %q allowed=%v, want released", lifecycle.State(), lifecycle.RebindAllowed())
		}
		if lifecycle.Evidence().PodTerminating {
			t.Fatal("pod terminating evidence reported without observation")
		}
	})
}

func TestEvictionLifecycleMissingEvidenceStaysFailClosed(t *testing.T) {
	t.Run("submission alone frees nothing", func(t *testing.T) {
		clock := newFakeEvictionClock(100)
		lifecycle := newEvictionLifecycleFixture(t, clock)
		clock.advance(10)
		lifecycle, _ = observeEvictionLifecycle(t, lifecycle, EvictionObservationSubmissionAccepted, "req-submit", clock)
		if lifecycle.State() != EvictionStateSubmitted {
			t.Fatalf("state = %q, want submitted", lifecycle.State())
		}
		requireRebindDecision(t, lifecycle, false, EvictionRebindReasonPodNotTerminated)
		clock.advance(10_000)
		if lifecycle.State() != EvictionStateSubmitted || lifecycle.RebindAllowed() {
			t.Fatalf("time passage changed state: state=%q allowed=%v", lifecycle.State(), lifecycle.RebindAllowed())
		}
		if lifecycle.UpdatedAtMillis() != 110 {
			t.Fatalf("updated timestamp = %d, want 110", lifecycle.UpdatedAtMillis())
		}
	})

	t.Run("pod gone without device release", func(t *testing.T) {
		clock := newFakeEvictionClock(100)
		lifecycle := newEvictionLifecycleFixture(t, clock)
		clock.advance(10)
		lifecycle, _ = observeEvictionLifecycle(t, lifecycle, EvictionObservationSubmissionAccepted, "req-submit", clock)
		clock.advance(10)
		lifecycle, _ = observeEvictionLifecycle(t, lifecycle, EvictionObservationPodTerminating, "req-terminating", clock)
		clock.advance(10)
		lifecycle, _ = observeEvictionLifecycle(t, lifecycle, EvictionObservationPodGone, "req-pod-gone", clock)
		if lifecycle.State() != EvictionStateAwaitingRelease {
			t.Fatalf("state = %q, want awaiting_release", lifecycle.State())
		}
		requireRebindDecision(t, lifecycle, false, EvictionRebindReasonDeviceNotReleased)
		if lifecycle.Evidence().ReleaseConfirmed() || lifecycle.RebindAllowed() {
			t.Fatalf("release confirmed without device evidence: %+v", lifecycle.Evidence())
		}
		clock.advance(10_000)
		if lifecycle.State() != EvictionStateAwaitingRelease || lifecycle.RebindAllowed() {
			t.Fatalf("time passage released without device evidence: state=%q allowed=%v", lifecycle.State(), lifecycle.RebindAllowed())
		}
	})

	t.Run("device release without pod gone", func(t *testing.T) {
		clock := newFakeEvictionClock(100)
		lifecycle := newEvictionLifecycleFixture(t, clock)
		clock.advance(10)
		lifecycle, _ = observeEvictionLifecycle(t, lifecycle, EvictionObservationSubmissionAccepted, "req-submit", clock)
		clock.advance(10)
		lifecycle, _ = observeEvictionLifecycle(t, lifecycle, EvictionObservationDeviceReleased, "req-device-released", clock)
		if lifecycle.State() != EvictionStateAwaitingPodGone {
			t.Fatalf("state = %q, want awaiting_pod_gone", lifecycle.State())
		}
		requireRebindDecision(t, lifecycle, false, EvictionRebindReasonPodNotTerminated)
		if lifecycle.Evidence().ReleaseConfirmed() || lifecycle.RebindAllowed() {
			t.Fatalf("release confirmed without pod evidence: %+v", lifecycle.Evidence())
		}
		clock.advance(10_000)
		if lifecycle.State() != EvictionStateAwaitingPodGone || lifecycle.RebindAllowed() {
			t.Fatalf("time passage released without pod evidence: state=%q allowed=%v", lifecycle.State(), lifecycle.RebindAllowed())
		}
	})

	t.Run("termination evidence requires submission acceptance", func(t *testing.T) {
		clock := newFakeEvictionClock(100)
		lifecycle := newEvictionLifecycleFixture(t, clock)
		for i, kind := range []EvictionObservationKind{
			EvictionObservationPodTerminating,
			EvictionObservationPodGone,
			EvictionObservationDeviceReleased,
		} {
			clock.advance(10)
			observation := evictionObservation(kind, "premature-observation-"+string(rune('a'+i)), clock.now())
			requireRejectedEvictionObservation(t, lifecycle, observation, EvictionReasonSubmissionNotAccepted, ErrEvictionLifecycleRejected)
			if lifecycle.State() != EvictionStateRequested || lifecycle.Evidence() != (EvictionEvidence{}) {
				t.Fatalf("premature %s changed state: state=%q evidence=%+v", kind, lifecycle.State(), lifecycle.Evidence())
			}
			requireRebindDecision(t, lifecycle, false, EvictionRebindReasonSubmissionNotAccepted)
		}
	})
}

func TestEvictionLifecycleIdempotentReplayAndConflicts(t *testing.T) {
	clock := newFakeEvictionClock(100)
	lifecycle := newEvictionLifecycleFixture(t, clock)
	clock.advance(50)
	submitted, replayed := observeEvictionLifecycle(t, lifecycle, EvictionObservationSubmissionAccepted, "transition-submit", clock)
	if replayed {
		t.Fatal("first submission accepted observation reported replayed=true")
	}
	submittedSnapshot := submitted

	// Exact replay, including the original timestamp after the clock moved on.
	clock.advance(100)
	next, replayed, err := submitted.Observe(evictionObservation(EvictionObservationSubmissionAccepted, "transition-submit", 150))
	if err != nil {
		t.Fatalf("exact replay: %v", err)
	}
	if !replayed {
		t.Fatal("exact replay reported replayed=false")
	}
	if !reflect.DeepEqual(next, submitted) {
		t.Fatalf("exact replay changed lifecycle: got %+v, want %+v", next, submitted)
	}
	if next.UpdatedAtMillis() != 150 {
		t.Fatalf("exact replay moved timestamp to %d, want 150", next.UpdatedAtMillis())
	}

	// Same request ID, kind, and attempt with a later transport timestamp is
	// still a replay and does not move the lifecycle clock.
	next, replayed, err = submitted.Observe(evictionObservation(EvictionObservationSubmissionAccepted, "transition-submit", 9_999))
	if err != nil {
		t.Fatalf("replay with later timestamp: %v", err)
	}
	if !replayed || !reflect.DeepEqual(next, submitted) {
		t.Fatalf("replay with later timestamp = replayed %v lifecycle %+v, want unchanged replay", replayed, next)
	}
	if next.UpdatedAtMillis() != 150 {
		t.Fatalf("later-timestamp replay moved timestamp to %d, want 150", next.UpdatedAtMillis())
	}

	// Same request ID reused for another kind is a conflict.
	requireRejectedEvictionObservation(t, submitted,
		evictionObservation(EvictionObservationPodGone, "transition-submit", 300),
		EvictionReasonRequestIDConflict, ErrEvictionLifecycleRejected)
	// Same request ID reused for another attempt is a conflict.
	requireRejectedEvictionObservation(t, submitted,
		EvictionObservation{
			Kind: EvictionObservationSubmissionAccepted, RequestID: "transition-submit",
			AttemptID: "attempt-2", NowMillis: 300,
		},
		EvictionReasonRequestIDConflict, ErrEvictionLifecycleRejected)
	// A fresh request ID with another attempt is an attempt mismatch.
	requireRejectedEvictionObservation(t, submitted,
		EvictionObservation{
			Kind: EvictionObservationPodTerminating, RequestID: "fresh-request",
			AttemptID: "attempt-2", NowMillis: 300,
		},
		EvictionReasonAttemptMismatch, ErrEvictionLifecycleRejected)

	// Advance to pod terminating, then replay the older submission request.
	clock.advance(50)
	terminating, replayed := observeEvictionLifecycle(t, submitted, EvictionObservationPodTerminating, "transition-terminating", clock)
	if replayed {
		t.Fatal("pod terminating observation reported replayed=true")
	}
	if terminating.State() != EvictionStatePodTerminating {
		t.Fatalf("state = %q, want pod_terminating", terminating.State())
	}
	next, replayed, err = terminating.Observe(evictionObservation(EvictionObservationSubmissionAccepted, "transition-submit", 150))
	if err != nil {
		t.Fatalf("older replay after state advance: %v", err)
	}
	if !replayed || !reflect.DeepEqual(next, terminating) {
		t.Fatalf("older replay = replayed %v lifecycle %+v, want unchanged", replayed, next)
	}

	// A semantic duplicate under a new request ID is rejected without moving
	// state or the timestamp.
	clock.advance(25)
	requireRejectedEvictionObservation(t, terminating,
		evictionObservation(EvictionObservationPodTerminating, "transition-terminating-again", clock.now()),
		EvictionReasonDuplicateObservation, ErrEvictionLifecycleRejected)
	requireRejectedEvictionObservation(t, terminating,
		evictionObservation(EvictionObservationSubmissionAccepted, "transition-submit-again", clock.now()),
		EvictionReasonDuplicateObservation, ErrEvictionLifecycleRejected)
	if terminating.UpdatedAtMillis() != 300 {
		t.Fatalf("duplicate rejection moved timestamp to %d, want 300", terminating.UpdatedAtMillis())
	}

	// The original snapshot remains unchanged after all derived transitions.
	if !reflect.DeepEqual(submitted, submittedSnapshot) || submitted.State() != EvictionStateSubmitted {
		t.Fatalf("original snapshot mutated: %+v", submitted)
	}
	if submitted.Evidence().PodTerminating || submitted.UpdatedAtMillis() != 150 {
		t.Fatalf("original snapshot evidence/timestamp mutated: %+v at %d", submitted.Evidence(), submitted.UpdatedAtMillis())
	}
}

func TestEvictionLifecycleValueCopiesAreIndependent(t *testing.T) {
	clock := newFakeEvictionClock(100)
	lifecycle := newEvictionLifecycleFixture(t, clock)
	clock.advance(10)
	submitted, _ := observeEvictionLifecycle(t, lifecycle, EvictionObservationSubmissionAccepted, "transition-submit", clock)

	clock.advance(10)
	podGone, _ := observeEvictionLifecycle(t, submitted, EvictionObservationPodGone, "branch-pod-gone", clock)
	clock.advance(10)
	deviceReleased, _ := observeEvictionLifecycle(t, submitted, EvictionObservationDeviceReleased, "branch-device-released", clock)

	if podGone.State() != EvictionStateAwaitingRelease || podGone.Evidence().DeviceReleased {
		t.Fatalf("pod-gone branch = state %q evidence %+v", podGone.State(), podGone.Evidence())
	}
	if deviceReleased.State() != EvictionStateAwaitingPodGone || deviceReleased.Evidence().PodGone {
		t.Fatalf("device-released branch = state %q evidence %+v", deviceReleased.State(), deviceReleased.Evidence())
	}
	if submitted.State() != EvictionStateSubmitted ||
		submitted.Evidence().PodGone || submitted.Evidence().DeviceReleased ||
		submitted.UpdatedAtMillis() != 110 {
		t.Fatalf("parent snapshot mutated: state=%q evidence=%+v updated=%d",
			submitted.State(), submitted.Evidence(), submitted.UpdatedAtMillis())
	}
	if podGone.RebindAllowed() || deviceReleased.RebindAllowed() {
		t.Fatal("partial branch reported rebind allowed")
	}
}

func TestEvictionLifecycleTerminalIrreversibility(t *testing.T) {
	t.Run("failed", func(t *testing.T) {
		clock := newFakeEvictionClock(100)
		lifecycle := newEvictionLifecycleFixture(t, clock)
		clock.advance(10)
		lifecycle, _ = observeEvictionLifecycle(t, lifecycle, EvictionObservationSubmissionAccepted, "transition-submit", clock)
		clock.advance(10)
		failed, replayed := observeEvictionLifecycle(t, lifecycle, EvictionObservationFailed, "transition-failed", clock)
		if replayed {
			t.Fatal("failed observation reported replayed=true")
		}
		if failed.State() != EvictionStateFailed {
			t.Fatalf("state = %q, want failed", failed.State())
		}
		requireRebindDecision(t, failed, false, EvictionRebindReasonFailed)
		failedSnapshot := failed

		for _, kind := range []EvictionObservationKind{
			EvictionObservationAborted,
			EvictionObservationSubmissionAccepted,
			EvictionObservationPodTerminating,
			EvictionObservationPodGone,
			EvictionObservationDeviceReleased,
			EvictionObservationFailed,
		} {
			clock.advance(10)
			observation := evictionObservation(kind, "after-failed-"+string(kind), clock.now())
			requireRejectedEvictionObservation(t, failed, observation, EvictionReasonTerminalState, ErrEvictionLifecycleRejected)
			if failed.State() != EvictionStateFailed || failed.RebindAllowed() {
				t.Fatalf("failed state changed after %s: state=%q allowed=%v", kind, failed.State(), failed.RebindAllowed())
			}
		}
		if !reflect.DeepEqual(failed, failedSnapshot) {
			t.Fatalf("failed lifecycle mutated after terminal observations: %+v", failed)
		}

		// The original failed request remains idempotent after terminal.
		next, replayed, err := failed.Observe(evictionObservation(EvictionObservationFailed, "transition-failed", 120))
		if err != nil || !replayed || !reflect.DeepEqual(next, failed) {
			t.Fatalf("failed replay = replayed %v err %v lifecycle %+v", replayed, err, next)
		}
	})

	t.Run("failed from requested is allowed but still terminal", func(t *testing.T) {
		clock := newFakeEvictionClock(100)
		lifecycle := newEvictionLifecycleFixture(t, clock)
		clock.advance(10)
		failed, _ := observeEvictionLifecycle(t, lifecycle, EvictionObservationFailed, "submit-failed", clock)
		if failed.State() != EvictionStateFailed || failed.RebindAllowed() {
			t.Fatalf("failed from requested = state %q allowed %v", failed.State(), failed.RebindAllowed())
		}
		clock.advance(10)
		requireRejectedEvictionObservation(t, failed,
			evictionObservation(EvictionObservationSubmissionAccepted, "after-failed-submit", clock.now()),
			EvictionReasonTerminalState, ErrEvictionLifecycleRejected)
	})

	t.Run("aborted", func(t *testing.T) {
		clock := newFakeEvictionClock(100)
		lifecycle := newEvictionLifecycleFixture(t, clock)
		clock.advance(10)
		lifecycle, _ = observeEvictionLifecycle(t, lifecycle, EvictionObservationSubmissionAccepted, "transition-submit", clock)
		clock.advance(10)
		lifecycle, _ = observeEvictionLifecycle(t, lifecycle, EvictionObservationPodGone, "transition-pod-gone", clock)
		clock.advance(10)
		aborted, _ := observeEvictionLifecycle(t, lifecycle, EvictionObservationAborted, "transition-aborted", clock)
		if aborted.State() != EvictionStateAborted {
			t.Fatalf("state = %q, want aborted", aborted.State())
		}
		requireRebindDecision(t, aborted, false, EvictionRebindReasonAborted)
		abortedSnapshot := aborted

		for _, kind := range []EvictionObservationKind{
			EvictionObservationDeviceReleased,
			EvictionObservationPodGone,
			EvictionObservationFailed,
			EvictionObservationAborted,
		} {
			clock.advance(10)
			requireRejectedEvictionObservation(t, aborted,
				evictionObservation(kind, "after-aborted-"+string(kind), clock.now()),
				EvictionReasonTerminalState, ErrEvictionLifecycleRejected)
		}
		if !reflect.DeepEqual(aborted, abortedSnapshot) || aborted.RebindAllowed() {
			t.Fatalf("aborted lifecycle mutated: %+v allowed=%v", aborted, aborted.RebindAllowed())
		}
	})

	t.Run("released", func(t *testing.T) {
		clock := newFakeEvictionClock(100)
		lifecycle := newEvictionLifecycleFixture(t, clock)
		clock.advance(10)
		lifecycle, _ = observeEvictionLifecycle(t, lifecycle, EvictionObservationSubmissionAccepted, "transition-submit", clock)
		clock.advance(10)
		lifecycle, _ = observeEvictionLifecycle(t, lifecycle, EvictionObservationPodGone, "transition-pod-gone", clock)
		clock.advance(10)
		released, _ := observeEvictionLifecycle(t, lifecycle, EvictionObservationDeviceReleased, "transition-device-released", clock)
		if released.State() != EvictionStateReleased || !released.RebindAllowed() {
			t.Fatalf("state = %q allowed=%v, want released", released.State(), released.RebindAllowed())
		}
		releasedSnapshot := released

		for _, kind := range []EvictionObservationKind{
			EvictionObservationFailed,
			EvictionObservationAborted,
			EvictionObservationPodTerminating,
			EvictionObservationDeviceReleased,
			EvictionObservationSubmissionAccepted,
		} {
			clock.advance(10)
			requireRejectedEvictionObservation(t, released,
				evictionObservation(kind, "after-released-"+string(kind), clock.now()),
				EvictionReasonTerminalState, ErrEvictionLifecycleRejected)
			if released.State() != EvictionStateReleased || !released.RebindAllowed() {
				t.Fatalf("released state changed after %s: state=%q allowed=%v", kind, released.State(), released.RebindAllowed())
			}
		}
		if !reflect.DeepEqual(released, releasedSnapshot) {
			t.Fatalf("released lifecycle mutated: %+v", released)
		}

		// Replaying an earlier accepted request still succeeds without changing
		// the terminal state.
		next, replayed, err := released.Observe(evictionObservation(EvictionObservationPodGone, "transition-pod-gone", 120))
		if err != nil || !replayed || !reflect.DeepEqual(next, released) {
			t.Fatalf("released replay = replayed %v err %v lifecycle %+v", replayed, err, next)
		}
	})
}

func TestEvictionLifecycleClockValidation(t *testing.T) {
	t.Run("negative configuration timestamp", func(t *testing.T) {
		_, err := NewEvictionLifecycle(EvictionLifecycleConfig{
			LeaseID: testEvictionLeaseID, PodID: testEvictionPodID,
			RequestID: testEvictionRequestID, AttemptID: testEvictionAttemptID,
			NowMillis: -1,
		})
		if !errors.Is(err, ErrEvictionLifecycleInvalid) {
			t.Fatalf("error = %v, want ErrEvictionLifecycleInvalid", err)
		}
		var lifecycleError *EvictionLifecycleError
		if !errors.As(err, &lifecycleError) || lifecycleError.Reason != EvictionReasonNegativeTime {
			t.Fatalf("error = %#v, want reason %q", err, EvictionReasonNegativeTime)
		}
	})

	t.Run("negative observation timestamp", func(t *testing.T) {
		clock := newFakeEvictionClock(100)
		lifecycle := newEvictionLifecycleFixture(t, clock)
		clock.advance(10)
		lifecycle, _ = observeEvictionLifecycle(t, lifecycle, EvictionObservationSubmissionAccepted, "transition-submit", clock)
		snapshot := lifecycle
		requireRejectedEvictionObservation(t, lifecycle,
			evictionObservation(EvictionObservationPodTerminating, "negative-time", -1),
			EvictionReasonNegativeTime, ErrEvictionLifecycleRejected)
		if !reflect.DeepEqual(lifecycle, snapshot) {
			t.Fatalf("negative time mutated lifecycle: %+v", lifecycle)
		}
	})

	t.Run("clock regression and equal timestamps", func(t *testing.T) {
		clock := newFakeEvictionClock(100)
		lifecycle := newEvictionLifecycleFixture(t, clock)
		clock.advance(50)
		lifecycle, _ = observeEvictionLifecycle(t, lifecycle, EvictionObservationSubmissionAccepted, "transition-submit", clock)
		snapshot := lifecycle

		requireRejectedEvictionObservation(t, lifecycle,
			evictionObservation(EvictionObservationPodTerminating, "regressed-terminating", 149),
			EvictionReasonClockRegression, ErrEvictionLifecycleRejected)
		requireRejectedEvictionObservation(t, lifecycle,
			evictionObservation(EvictionObservationPodGone, "regressed-pod-gone", 100),
			EvictionReasonClockRegression, ErrEvictionLifecycleRejected)
		if !reflect.DeepEqual(lifecycle, snapshot) {
			t.Fatalf("regressed observation mutated lifecycle: %+v", lifecycle)
		}

		// Equal timestamps are monotonic and accepted.
		lifecycle, _ = observeEvictionLifecycle(t, lifecycle, EvictionObservationPodTerminating, "same-time-terminating", clock)
		if lifecycle.State() != EvictionStatePodTerminating || lifecycle.UpdatedAtMillis() != 150 {
			t.Fatalf("state = %q updated = %d, want pod_terminating at 150", lifecycle.State(), lifecycle.UpdatedAtMillis())
		}
		requireRejectedEvictionObservation(t, lifecycle,
			evictionObservation(EvictionObservationPodGone, "regressed-after-terminating", 149),
			EvictionReasonClockRegression, ErrEvictionLifecycleRejected)
		lifecycle, _ = observeEvictionLifecycle(t, lifecycle, EvictionObservationPodGone, "same-time-pod-gone", clock)
		lifecycle, _ = observeEvictionLifecycle(t, lifecycle, EvictionObservationDeviceReleased, "same-time-device-released", clock)
		if lifecycle.State() != EvictionStateReleased || !lifecycle.RebindAllowed() {
			t.Fatalf("same-time observations did not release: state=%q allowed=%v", lifecycle.State(), lifecycle.RebindAllowed())
		}
	})
}

func TestEvictionLifecycleIdentifierValidation(t *testing.T) {
	validConfig := func() EvictionLifecycleConfig {
		return EvictionLifecycleConfig{
			LeaseID:   testEvictionLeaseID,
			PodID:     testEvictionPodID,
			RequestID: testEvictionRequestID,
			AttemptID: testEvictionAttemptID,
			NowMillis: 100,
		}
	}

	t.Run("configuration", func(t *testing.T) {
		cases := []struct {
			name       string
			mutate     func(*EvictionLifecycleConfig)
			wantReason string
		}{
			{"empty lease", func(c *EvictionLifecycleConfig) { c.LeaseID = "" }, EvictionReasonInvalidConfig},
			{"oversized lease", func(c *EvictionLifecycleConfig) { c.LeaseID = strings.Repeat("l", MaxEvictionSubjectIDBytes+1) }, EvictionReasonInvalidConfig},
			{"lease with space", func(c *EvictionLifecycleConfig) { c.LeaseID = "lease 1" }, EvictionReasonInvalidConfig},
			{"lease with newline", func(c *EvictionLifecycleConfig) { c.LeaseID = "lease\n1" }, EvictionReasonInvalidConfig},
			{"empty pod", func(c *EvictionLifecycleConfig) { c.PodID = "" }, EvictionReasonInvalidConfig},
			{"oversized pod", func(c *EvictionLifecycleConfig) { c.PodID = strings.Repeat("p", MaxEvictionSubjectIDBytes+1) }, EvictionReasonInvalidConfig},
			{"pod with non-ascii", func(c *EvictionLifecycleConfig) { c.PodID = "namespace/pöd" }, EvictionReasonInvalidConfig},
			{"empty request id", func(c *EvictionLifecycleConfig) { c.RequestID = "" }, EvictionReasonInvalidRequestID},
			{"oversized request id", func(c *EvictionLifecycleConfig) { c.RequestID = strings.Repeat("r", MaxEvictionRequestIDBytes+1) }, EvictionReasonInvalidRequestID},
			{"request id with space", func(c *EvictionLifecycleConfig) { c.RequestID = "request id" }, EvictionReasonInvalidRequestID},
			{"request id with newline", func(c *EvictionLifecycleConfig) { c.RequestID = "request\nid" }, EvictionReasonInvalidRequestID},
			{"request id with tab", func(c *EvictionLifecycleConfig) { c.RequestID = "request\tid" }, EvictionReasonInvalidRequestID},
			{"request id with non-ascii", func(c *EvictionLifecycleConfig) { c.RequestID = "request-é" }, EvictionReasonInvalidRequestID},
			{"empty attempt id", func(c *EvictionLifecycleConfig) { c.AttemptID = "" }, EvictionReasonInvalidAttemptID},
			{"oversized attempt id", func(c *EvictionLifecycleConfig) { c.AttemptID = strings.Repeat("a", MaxEvictionAttemptIDBytes+1) }, EvictionReasonInvalidAttemptID},
			{"attempt id with space", func(c *EvictionLifecycleConfig) { c.AttemptID = "attempt 1" }, EvictionReasonInvalidAttemptID},
			{"attempt id with null byte", func(c *EvictionLifecycleConfig) { c.AttemptID = "attempt\x001" }, EvictionReasonInvalidAttemptID},
			{"attempt id with non-ascii", func(c *EvictionLifecycleConfig) { c.AttemptID = "attempt-é" }, EvictionReasonInvalidAttemptID},
		}
		for _, testCase := range cases {
			t.Run(testCase.name, func(t *testing.T) {
				config := validConfig()
				testCase.mutate(&config)
				lifecycle, err := NewEvictionLifecycle(config)
				if err == nil {
					t.Fatalf("configuration accepted: %+v", config)
				}
				if !errors.Is(err, ErrEvictionLifecycleInvalid) {
					t.Fatalf("error = %v, want ErrEvictionLifecycleInvalid", err)
				}
				var lifecycleError *EvictionLifecycleError
				if !errors.As(err, &lifecycleError) {
					t.Fatalf("error type = %T, want *EvictionLifecycleError", err)
				}
				if lifecycleError.Reason != testCase.wantReason {
					t.Fatalf("reason = %q, want %q", lifecycleError.Reason, testCase.wantReason)
				}
				if lifecycleError.State != EvictionStateUnknown || lifecycleError.Detail == "" {
					t.Fatalf("error = %+v, want unknown state and detail", lifecycleError)
				}
				if lifecycle.State() != EvictionStateUnknown || lifecycle.RebindAllowed() {
					t.Fatalf("failed constructor returned unsafe lifecycle: state=%q allowed=%v", lifecycle.State(), lifecycle.RebindAllowed())
				}
			})
		}
	})

	t.Run("max length identifiers accepted", func(t *testing.T) {
		config := EvictionLifecycleConfig{
			LeaseID:   strings.Repeat("l", MaxEvictionSubjectIDBytes),
			PodID:     strings.Repeat("p", MaxEvictionSubjectIDBytes),
			RequestID: strings.Repeat("r", MaxEvictionRequestIDBytes),
			AttemptID: strings.Repeat("a", MaxEvictionAttemptIDBytes),
			NowMillis: 100,
		}
		lifecycle, err := NewEvictionLifecycle(config)
		if err != nil {
			t.Fatalf("max length configuration rejected: %v", err)
		}
		next, replayed, err := lifecycle.Observe(EvictionObservation{
			Kind:      EvictionObservationSubmissionAccepted,
			RequestID: strings.Repeat("q", MaxEvictionRequestIDBytes),
			AttemptID: strings.Repeat("a", MaxEvictionAttemptIDBytes),
			NowMillis: 100,
		})
		if err != nil || replayed || next.State() != EvictionStateSubmitted {
			t.Fatalf("max length observation = state %q replayed %v err %v", next.State(), replayed, err)
		}
	})

	t.Run("observation", func(t *testing.T) {
		clock := newFakeEvictionClock(100)
		lifecycle := newEvictionLifecycleFixture(t, clock)

		cases := []struct {
			name        string
			observation EvictionObservation
			wantReason  string
		}{
			{"empty kind", EvictionObservation{Kind: "", RequestID: "req-1", AttemptID: testEvictionAttemptID, NowMillis: 100}, EvictionReasonInvalidObservation},
			{"unknown kind", EvictionObservation{Kind: "mystery", RequestID: "req-1", AttemptID: testEvictionAttemptID, NowMillis: 100}, EvictionReasonInvalidObservation},
			{"empty request id", EvictionObservation{Kind: EvictionObservationSubmissionAccepted, RequestID: "", AttemptID: testEvictionAttemptID, NowMillis: 100}, EvictionReasonInvalidRequestID},
			{"oversized request id", EvictionObservation{Kind: EvictionObservationSubmissionAccepted, RequestID: strings.Repeat("r", MaxEvictionRequestIDBytes+1), AttemptID: testEvictionAttemptID, NowMillis: 100}, EvictionReasonInvalidRequestID},
			{"request id with space", EvictionObservation{Kind: EvictionObservationSubmissionAccepted, RequestID: "request id", AttemptID: testEvictionAttemptID, NowMillis: 100}, EvictionReasonInvalidRequestID},
			{"request id with control character", EvictionObservation{Kind: EvictionObservationSubmissionAccepted, RequestID: "request\x7fid", AttemptID: testEvictionAttemptID, NowMillis: 100}, EvictionReasonInvalidRequestID},
			{"request id with non-ascii", EvictionObservation{Kind: EvictionObservationSubmissionAccepted, RequestID: "request-é", AttemptID: testEvictionAttemptID, NowMillis: 100}, EvictionReasonInvalidRequestID},
			{"empty attempt id", EvictionObservation{Kind: EvictionObservationSubmissionAccepted, RequestID: "req-1", AttemptID: "", NowMillis: 100}, EvictionReasonInvalidAttemptID},
			{"oversized attempt id", EvictionObservation{Kind: EvictionObservationSubmissionAccepted, RequestID: "req-1", AttemptID: strings.Repeat("a", MaxEvictionAttemptIDBytes+1), NowMillis: 100}, EvictionReasonInvalidAttemptID},
			{"attempt id with space", EvictionObservation{Kind: EvictionObservationSubmissionAccepted, RequestID: "req-1", AttemptID: "attempt 1", NowMillis: 100}, EvictionReasonInvalidAttemptID},
			{"attempt id with newline", EvictionObservation{Kind: EvictionObservationSubmissionAccepted, RequestID: "req-1", AttemptID: "attempt\n1", NowMillis: 100}, EvictionReasonInvalidAttemptID},
			{"attempt id with non-ascii", EvictionObservation{Kind: EvictionObservationSubmissionAccepted, RequestID: "req-1", AttemptID: "attempt-é", NowMillis: 100}, EvictionReasonInvalidAttemptID},
			{"attempt mismatch", EvictionObservation{Kind: EvictionObservationSubmissionAccepted, RequestID: "req-1", AttemptID: "attempt-2", NowMillis: 100}, EvictionReasonAttemptMismatch},
		}
		for _, testCase := range cases {
			t.Run(testCase.name, func(t *testing.T) {
				requireRejectedEvictionObservation(t, lifecycle, testCase.observation, testCase.wantReason, ErrEvictionLifecycleRejected)
				if lifecycle.State() != EvictionStateRequested || lifecycle.Evidence() != (EvictionEvidence{}) {
					t.Fatalf("rejected observation changed lifecycle: state=%q evidence=%+v", lifecycle.State(), lifecycle.Evidence())
				}
			})
		}
	})
}

func TestEvictionLifecycleZeroValueFailsClosed(t *testing.T) {
	var lifecycle EvictionLifecycle
	if lifecycle.State() != EvictionStateUnknown {
		t.Fatalf("zero-value state = %q, want unknown", lifecycle.State())
	}
	if lifecycle.State().IsValid() || lifecycle.State().IsTerminal() {
		t.Fatalf("zero-value state valid=%v terminal=%v, want false/false",
			lifecycle.State().IsValid(), lifecycle.State().IsTerminal())
	}
	if lifecycle.Identity() != (EvictionLifecycleIdentity{}) {
		t.Fatalf("zero-value identity = %+v", lifecycle.Identity())
	}
	if lifecycle.Evidence() != (EvictionEvidence{}) || lifecycle.Evidence().ReleaseConfirmed() {
		t.Fatalf("zero-value evidence = %+v", lifecycle.Evidence())
	}
	if lifecycle.CreatedAtMillis() != 0 || lifecycle.UpdatedAtMillis() != 0 {
		t.Fatalf("zero-value timestamps = %d/%d", lifecycle.CreatedAtMillis(), lifecycle.UpdatedAtMillis())
	}
	requireRebindDecision(t, lifecycle, false, EvictionRebindReasonUninitialized)

	observation := evictionObservation(EvictionObservationSubmissionAccepted, "req-submit", 100)
	next, replayed, err := lifecycle.Observe(observation)
	if err == nil {
		t.Fatal("zero-value lifecycle accepted observation")
	}
	if replayed {
		t.Fatal("zero-value rejection reported replayed=true")
	}
	if !errors.Is(err, ErrEvictionLifecycleUninitialized) {
		t.Fatalf("error = %v, want ErrEvictionLifecycleUninitialized", err)
	}
	var lifecycleError *EvictionLifecycleError
	if !errors.As(err, &lifecycleError) || lifecycleError.Reason != EvictionReasonUninitialized {
		t.Fatalf("error = %#v, want reason %q", err, EvictionReasonUninitialized)
	}
	if lifecycleError.State != EvictionStateUnknown {
		t.Fatalf("error state = %q, want unknown", lifecycleError.State)
	}
	if !reflect.DeepEqual(next, lifecycle) {
		t.Fatalf("zero-value rejection returned %+v, want unchanged zero value", next)
	}
	if next.State() != EvictionStateUnknown || next.RebindAllowed() {
		t.Fatalf("zero-value lifecycle became unsafe: state=%q allowed=%v", next.State(), next.RebindAllowed())
	}
}

func TestEvictionLifecycleStateClassification(t *testing.T) {
	validStates := []EvictionLifecycleState{
		EvictionStateRequested,
		EvictionStateSubmitted,
		EvictionStatePodTerminating,
		EvictionStateAwaitingPodGone,
		EvictionStateAwaitingRelease,
		EvictionStateReleased,
		EvictionStateFailed,
		EvictionStateAborted,
	}
	for _, state := range validStates {
		if !state.IsValid() {
			t.Fatalf("state %q reported invalid", state)
		}
	}
	if EvictionStateUnknown.IsValid() {
		t.Fatal("unknown state reported valid")
	}
	for _, state := range []EvictionLifecycleState{EvictionStateReleased, EvictionStateFailed, EvictionStateAborted} {
		if !state.IsTerminal() {
			t.Fatalf("state %q reported non-terminal", state)
		}
	}
	for _, state := range []EvictionLifecycleState{
		EvictionStateUnknown,
		EvictionStateRequested,
		EvictionStateSubmitted,
		EvictionStatePodTerminating,
		EvictionStateAwaitingPodGone,
		EvictionStateAwaitingRelease,
	} {
		if state.IsTerminal() {
			t.Fatalf("state %q reported terminal", state)
		}
	}
	validKinds := []EvictionObservationKind{
		EvictionObservationSubmissionAccepted,
		EvictionObservationPodTerminating,
		EvictionObservationPodGone,
		EvictionObservationDeviceReleased,
		EvictionObservationFailed,
		EvictionObservationAborted,
	}
	for _, kind := range validKinds {
		if !kind.IsValid() {
			t.Fatalf("kind %q reported invalid", kind)
		}
	}
	if EvictionObservationKind("").IsValid() || EvictionObservationKind("mystery").IsValid() {
		t.Fatal("unknown observation kind reported valid")
	}
	if (EvictionEvidence{PodGone: true}).ReleaseConfirmed() {
		t.Fatal("pod gone alone confirmed release")
	}
	if (EvictionEvidence{DeviceReleased: true}).ReleaseConfirmed() {
		t.Fatal("device release alone confirmed release")
	}
	if !(EvictionEvidence{PodGone: true, DeviceReleased: true}).ReleaseConfirmed() {
		t.Fatal("both evidences did not confirm release")
	}
}

func TestEvictionLifecycleErrorInspection(t *testing.T) {
	clock := newFakeEvictionClock(100)
	lifecycle := newEvictionLifecycleFixture(t, clock)
	clock.advance(10)
	lifecycle, _ = observeEvictionLifecycle(t, lifecycle, EvictionObservationSubmissionAccepted, "transition-submit", clock)

	observation := evictionObservation(EvictionObservationPodTerminating, "regressed-terminating", 109)
	_, _, err := lifecycle.Observe(observation)
	if err == nil {
		t.Fatal("expected clock regression rejection")
	}
	if !errors.Is(err, ErrEvictionLifecycleRejected) {
		t.Fatalf("error = %v, want ErrEvictionLifecycleRejected", err)
	}
	var lifecycleError *EvictionLifecycleError
	if !errors.As(err, &lifecycleError) {
		t.Fatalf("error type = %T, want *EvictionLifecycleError", err)
	}
	if lifecycleError.Reason != EvictionReasonClockRegression ||
		lifecycleError.State != EvictionStateSubmitted ||
		lifecycleError.Kind != EvictionObservationPodTerminating ||
		lifecycleError.RequestID != "regressed-terminating" ||
		lifecycleError.AttemptID != testEvictionAttemptID ||
		lifecycleError.Detail == "" {
		t.Fatalf("lifecycle error = %+v", lifecycleError)
	}
	if !strings.Contains(err.Error(), EvictionReasonClockRegression) {
		t.Fatalf("error text = %q, want reason code", err.Error())
	}
	var nilError *EvictionLifecycleError
	if nilError.Error() == "" || nilError.Unwrap() != nil {
		t.Fatalf("nil error methods = %q / %v", nilError.Error(), nilError.Unwrap())
	}
}
