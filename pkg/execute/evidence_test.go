package execute

import (
	"errors"
	"fmt"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func strictTerminalEvidence() lease.TerminalEvidence {
	return lease.TerminalEvidence{
		PodGone: true, DeviceReleased: true,
		ObservedAtMillis: 900, PodGoneAtMillis: 800, DeviceReleasedAtMillis: 900,
	}
}

func TestExecutorStrictTerminalEvidenceRejectsWithoutMutation(t *testing.T) {
	exec, dir := newExecutor()
	exec.RequireTerminalEvidence = true
	placement := model.Placement{Node: "node-0", CardID: "card-0"}
	pod := model.Pod{ID: "pod-strict", Slices: 1, MemoryMiB: 1024}
	created := exec.Bind(pod, placement, 0)
	if created.ID == "" {
		t.Fatal("bind failed")
	}
	beforeCard, _ := dir.Card("card-0")
	beforeMetrics := exec.Recorder.Metrics()
	beforeEvents := len(exec.Recorder.Events())

	if exec.Complete(created.ID, 1000) {
		t.Fatal("strict Complete succeeded without evidence")
	}
	if exec.Abort(created.ID, "failed", 1000) {
		t.Fatal("strict Abort succeeded for active lease without evidence")
	}
	if exec.Evict(created.ID, "failed", 1000) {
		t.Fatal("strict Evict succeeded without evidence")
	}
	if reclaimed := exec.Reclaim(100_000, 1); len(reclaimed) != 0 {
		t.Fatalf("strict Reclaim expired active lease: %+v", reclaimed)
	}
	err := exec.WithTransaction(func(tx *Tx) error {
		if tx.Evict(created.ID, "failed", 1000) {
			return fmt.Errorf("strict Tx.Evict succeeded without evidence")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("transaction: %v", err)
	}
	afterLease, ok := exec.Leases.Get(created.ID)
	if !ok || afterLease.State != model.LeaseActive || afterLease.EndMillis != 0 {
		t.Fatalf("rejected operations mutated lease: %+v", afterLease)
	}
	afterCard, _ := dir.Card("card-0")
	if afterCard != beforeCard {
		t.Fatalf("rejected operations mutated directory: got %+v, want %+v", afterCard, beforeCard)
	}
	if got := exec.Recorder.Metrics(); got != beforeMetrics {
		t.Fatalf("rejected operations changed metrics: got %+v, want %+v", got, beforeMetrics)
	}
	if got := len(exec.Recorder.Events()); got != beforeEvents {
		t.Fatalf("rejected operations recorded %d events, want %d", got, beforeEvents)
	}
}

func TestExecutorEvidenceGatedTerminalOperations(t *testing.T) {
	placement := model.Placement{Node: "node-0", CardID: "card-0"}
	pod := model.Pod{ID: "pod-evidence", Slices: 1, MemoryMiB: 1024}
	evidence := strictTerminalEvidence()

	t.Run("complete", func(t *testing.T) {
		exec, dir := newExecutor()
		exec.RequireTerminalEvidence = true
		created := exec.Bind(pod, placement, 0)
		if ok, err := exec.CompleteWithEvidence(created.ID, 1000, evidence); err != nil || !ok {
			t.Fatalf("CompleteWithEvidence = %v, %v; want true, nil", ok, err)
		}
		updated, _ := exec.Leases.Get(created.ID)
		if updated.State != model.LeaseReleased || updated.EndMillis != 1000 {
			t.Fatalf("completed lease = %+v", updated)
		}
		card, _ := dir.Card("card-0")
		if card.UsedSlices != 0 || card.DeclaredFreeMiB != 8192 || card.MeasuredFreeMiB != 8192 {
			t.Fatalf("capacity not returned: %+v", card)
		}
		if stored, ok := exec.Leases.TerminalEvidenceFor(created.ID); !ok || stored != evidence {
			t.Fatalf("stored evidence = %+v ok=%v, want %+v", stored, ok, evidence)
		}
		if metrics := exec.Recorder.Metrics(); metrics.Completed != 1 || metrics.Reclaimed != 0 {
			t.Fatalf("metrics = %+v", metrics)
		}
	})

	t.Run("abort", func(t *testing.T) {
		exec, dir := newExecutor()
		exec.RequireTerminalEvidence = true
		created := exec.Bind(pod, placement, 0)
		if ok, err := exec.AbortWithEvidence(created.ID, "bind failed", 1000, evidence); err != nil || !ok {
			t.Fatalf("AbortWithEvidence = %v, %v; want true, nil", ok, err)
		}
		updated, _ := exec.Leases.Get(created.ID)
		if updated.State != model.LeaseFailed {
			t.Fatalf("aborted lease = %+v", updated)
		}
		card, _ := dir.Card("card-0")
		if card.UsedSlices != 0 || card.DeclaredFreeMiB != 8192 {
			t.Fatalf("capacity not returned: %+v", card)
		}
	})

	t.Run("evict", func(t *testing.T) {
		exec, dir := newExecutor()
		exec.RequireTerminalEvidence = true
		created := exec.Bind(pod, placement, 0)
		if ok, err := exec.EvictWithEvidence(created.ID, "preempt", 1000, evidence); err != nil || !ok {
			t.Fatalf("EvictWithEvidence = %v, %v; want true, nil", ok, err)
		}
		updated, _ := exec.Leases.Get(created.ID)
		if updated.State != model.LeaseFailed {
			t.Fatalf("evicted lease = %+v", updated)
		}
		card, _ := dir.Card("card-0")
		if card.UsedSlices != 0 || card.DeclaredFreeMiB != 8192 {
			t.Fatalf("capacity not returned: %+v", card)
		}
		if metrics := exec.Recorder.Metrics(); metrics.Reclaimed != 1 {
			t.Fatalf("metrics = %+v, want one reclaimed", metrics)
		}
	})
}

func TestExecutorBoundPendingRequiresTerminalEvidence(t *testing.T) {
	placement := model.Placement{Node: "node-0", CardID: "card-0"}
	exec, dir := newExecutor()
	exec.RequireTerminalEvidence = true
	bound := exec.Reserve(model.Pod{ID: "pod-bound", PodUID: "pod-uid-bound", Slices: 1, MemoryMiB: 1024}, placement, 0)
	if bound.ID == "" || bound.PodUID != "pod-uid-bound" {
		t.Fatalf("bound pending reserve = %+v", bound)
	}
	if exec.Abort(bound.ID, "pod failed", 1000) {
		t.Fatal("strict Abort succeeded for bound pending lease without evidence")
	}
	current, ok := exec.Leases.Get(bound.ID)
	if !ok || current.State != model.LeasePending || current.EndMillis != 0 {
		t.Fatalf("bound pending after rejected abort = %+v ok=%v", current, ok)
	}
	evidence := lease.TerminalEvidence{
		PodGone: true, DeviceReleased: true,
		ObservedAtMillis: 900, PodGoneAtMillis: 800, DeviceReleasedAtMillis: 900,
		LeaseID: bound.ID, PodUID: "pod-uid-bound", CardID: "card-0", Node: "node-0",
	}
	if ok, err := exec.AbortWithEvidence(bound.ID, "pod failed", 1000, evidence); err != nil || !ok {
		t.Fatalf("AbortWithEvidence bound pending = %v, %v; want true, nil", ok, err)
	}
	aborted, _ := exec.Leases.Get(bound.ID)
	if aborted.State != model.LeaseFailed {
		t.Fatalf("bound pending abort = %+v, want failed", aborted)
	}
	if stored, ok := exec.Leases.TerminalEvidenceFor(bound.ID); !ok || stored != evidence {
		t.Fatalf("bound pending evidence = %+v ok=%v, want %+v", stored, ok, evidence)
	}
	card, _ := dir.Card("card-0")
	if card.UsedSlices != 0 || card.DeclaredFreeMiB != 8192 {
		t.Fatalf("bound pending capacity not returned: %+v", card)
	}

	legacyExec, _ := newExecutor()
	legacyExec.RequireTerminalEvidence = true
	unbound := legacyExec.Reserve(model.Pod{ID: "pod-unbound", Slices: 1, MemoryMiB: 1024}, placement, 0)
	if unbound.ID == "" || unbound.PodUID != "" {
		t.Fatalf("unbound pending reserve = %+v", unbound)
	}
	if !legacyExec.Abort(unbound.ID, "legacy pending cleanup", 1000) {
		t.Fatal("strict Abort rejected unbound pending lease without evidence")
	}
	if _, ok := legacyExec.Leases.TerminalEvidenceFor(unbound.ID); ok {
		t.Fatal("unbound pending abort recorded terminal evidence")
	}
}

func TestExecutorRejectedEvidenceLeavesStateUnchanged(t *testing.T) {
	exec, dir := newExecutor()
	placement := model.Placement{Node: "node-0", CardID: "card-0"}
	pod := model.Pod{ID: "pod-reject", Slices: 1, MemoryMiB: 1024}
	created := exec.Bind(pod, placement, 0)
	if created.ID == "" {
		t.Fatal("bind failed")
	}
	beforeCard, _ := dir.Card("card-0")
	beforeMetrics := exec.Recorder.Metrics()
	beforeEvents := len(exec.Recorder.Events())

	if ok, err := exec.CompleteWithEvidence(created.ID, 1000, lease.TerminalEvidence{PodGone: true}); ok || !errors.Is(err, lease.ErrTerminalEvidenceRequired) {
		t.Fatalf("incomplete completion = %v, %v; want ErrTerminalEvidenceRequired", ok, err)
	}
	if ok, err := exec.AbortWithEvidence(created.ID, "failed", 1000, lease.TerminalEvidence{DeviceReleased: true}); ok || !errors.Is(err, lease.ErrTerminalEvidenceRequired) {
		t.Fatalf("incomplete abort = %v, %v; want ErrTerminalEvidenceRequired", ok, err)
	}
	if ok, err := exec.EvictWithEvidence(created.ID, "failed", 1000, lease.TerminalEvidence{
		PodGone: true, DeviceReleased: true, ObservedAtMillis: -1, PodGoneAtMillis: 800, DeviceReleasedAtMillis: 900,
	}); ok || !errors.Is(err, lease.ErrInvalidTerminalEvidence) {
		t.Fatalf("negative timestamp eviction = %v, %v; want ErrInvalidTerminalEvidence", ok, err)
	}
	if ok, err := exec.EvictWithEvidence(created.ID, "failed", 900, lease.TerminalEvidence{
		PodGone: true, DeviceReleased: true, ObservedAtMillis: 1000, PodGoneAtMillis: 800, DeviceReleasedAtMillis: 1000,
	}); ok || !errors.Is(err, lease.ErrInvalidTerminalEvidence) {
		t.Fatalf("future timestamp eviction = %v, %v; want ErrInvalidTerminalEvidence", ok, err)
	}
	err := exec.WithTransaction(func(tx *Tx) error {
		ok, err := tx.EvictWithEvidence(created.ID, "failed", 1000, lease.TerminalEvidence{})
		if ok || !errors.Is(err, lease.ErrTerminalEvidenceRequired) {
			return fmt.Errorf("transaction eviction = %v, %v; want ErrTerminalEvidenceRequired", ok, err)
		}
		return errors.New("abort transaction")
	})
	if err == nil {
		t.Fatal("expected transaction error")
	}
	afterLease, _ := exec.Leases.Get(created.ID)
	if afterLease.State != model.LeaseActive || afterLease.EndMillis != 0 {
		t.Fatalf("rejected evidence mutated lease: %+v", afterLease)
	}
	afterCard, _ := dir.Card("card-0")
	if afterCard != beforeCard {
		t.Fatalf("rejected evidence mutated directory: got %+v, want %+v", afterCard, beforeCard)
	}
	if got := exec.Recorder.Metrics(); got != beforeMetrics {
		t.Fatalf("rejected evidence changed metrics: got %+v, want %+v", got, beforeMetrics)
	}
	if got := len(exec.Recorder.Events()); got != beforeEvents {
		t.Fatalf("rejected evidence recorded %d events, want %d", got, beforeEvents)
	}
}

func TestExecutorStrictModePendingLeaseUnchanged(t *testing.T) {
	exec, dir := newExecutor()
	exec.RequireTerminalEvidence = true
	placement := model.Placement{Node: "node-0", CardID: "card-0"}
	first := exec.Reserve(model.Pod{ID: "pending-one", Slices: 1, MemoryMiB: 1024}, placement, 0)
	if first.ID == "" {
		t.Fatal("reserve failed")
	}
	if ok, err := exec.AbortWithEvidence(first.ID, "bind failed", 100, lease.TerminalEvidence{}); err != nil || !ok {
		t.Fatalf("pending AbortWithEvidence = %v, %v; want true, nil", ok, err)
	}
	updated, _ := exec.Leases.Get(first.ID)
	if updated.State != model.LeaseFailed {
		t.Fatalf("pending abort lease = %+v", updated)
	}
	card, _ := dir.Card("card-0")
	if card.UsedSlices != 0 || card.DeclaredFreeMiB != 8192 {
		t.Fatalf("pending abort did not return capacity: %+v", card)
	}

	second := exec.Reserve(model.Pod{ID: "pending-two", Slices: 1, MemoryMiB: 1024}, placement, 200)
	if second.ID == "" {
		t.Fatal("second reserve failed")
	}
	if !exec.Abort(second.ID, "bind failed", 300) {
		t.Fatal("strict legacy Abort rejected a pending lease")
	}
}

func TestExecutorStrictLeaseManagerFlagPropagates(t *testing.T) {
	exec, dir := newExecutor()
	exec.Leases.SetRequireTerminalEvidence(true)
	placement := model.Placement{Node: "node-0", CardID: "card-0"}
	created := exec.Bind(model.Pod{ID: "pod-manager-strict", Slices: 1, MemoryMiB: 1024}, placement, 0)
	if exec.Complete(created.ID, 1000) {
		t.Fatal("Complete succeeded with strict lease manager")
	}
	if ok, err := exec.CompleteWithEvidence(created.ID, 1000, strictTerminalEvidence()); err != nil || !ok {
		t.Fatalf("CompleteWithEvidence = %v, %v", ok, err)
	}
	card, _ := dir.Card("card-0")
	if card.UsedSlices != 0 || card.DeclaredFreeMiB != 8192 {
		t.Fatalf("capacity not returned: %+v", card)
	}
}
