package etcd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	clientv3 "go.etcd.io/etcd/client/v3"
)

func testEndpoints(t *testing.T) []string {
	t.Helper()
	raw := os.Getenv("ETCD_ENDPOINT")
	if raw == "" {
		t.Skip("ETCD_ENDPOINT is not set; skipping real etcd test")
	}
	var endpoints []string
	for _, endpoint := range strings.Split(raw, ",") {
		if trimmed := strings.TrimSpace(endpoint); trimmed != "" {
			endpoints = append(endpoints, trimmed)
		}
	}
	if len(endpoints) == 0 {
		t.Skip("ETCD_ENDPOINT has no endpoints")
	}
	return endpoints
}

func TestBackendFencingAndTakeoverAgainstRealEtcd(t *testing.T) {
	endpoints := testEndpoints(t)
	prefix := fmt.Sprintf("lease-test-%d", time.Now().UnixNano())
	adminClient, err := clientv3.New(clientv3.Config{Endpoints: endpoints, DialTimeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("admin etcd client: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, _ = adminClient.Delete(ctx, prefix+"/", clientv3.WithPrefix())
		cancel()
		_ = adminClient.Close()
	}()

	card := model.Card{ID: "gpu-0", Node: "node-a", SliceCount: 2, MemoryMiB: 2048, MeasuredFreeMiB: 2048, DeclaredFreeMiB: 2048}
	placement := model.Placement{CardID: "gpu-0", Node: "node-a"}

	ctxA, cancelA := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancelA()
	a, err := New(ctxA, Config{Endpoints: endpoints, Prefix: prefix, Holder: "replica-a", Authority: AuthorityServe, TTL: 2 * time.Second, OperationTimeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("New replica-a: %v", err)
	}
	defer func() { _ = a.Close() }()
	storeA, err := lease.OpenStoreWithBackend(a)
	if err != nil {
		t.Fatalf("OpenStoreWithBackend replica-a: %v", err)
	}
	if got := a.Term(); got != 1 {
		t.Fatalf("replica-a term = %d, want 1", got)
	}
	pod1 := model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 512, Tenant: "t"}
	firstLease, _, err := storeA.AdmitWithOptions(pod1, placement, card, 1000, lease.CreateOptions{RequestID: "req-1"})
	if err != nil {
		t.Fatalf("admit pod-1: %v", err)
	}

	// A second replica must not become leader while replica-a owns the election.
	ctxWait, cancelWait := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	_, err = New(ctxWait, Config{Endpoints: endpoints, Prefix: prefix, Holder: "replica-b", Authority: AuthorityServe, TTL: 2 * time.Second, OperationTimeout: 5 * time.Second})
	cancelWait()
	if err == nil {
		t.Fatal("replica-b became leader while replica-a was active")
	}

	// Expire replica-a's election lease from the server side without telling it;
	// this models a paused or partitioned old leader rather than an orderly close.
	revokeCtx, revokeCancel := context.WithTimeout(context.Background(), 5*time.Second)
	_, err = adminClient.Revoke(revokeCtx, a.session.Lease())
	revokeCancel()
	if err != nil {
		t.Fatalf("revoke replica-a session: %v", err)
	}
	select {
	case <-a.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("replica-a session did not observe revocation")
	}
	if _, _, err := storeA.AdmitWithOptions(model.Pod{ID: "pod-stale", Slices: 1, MemoryMiB: 256}, placement, card, 2000, lease.CreateOptions{}); !errors.Is(err, lease.ErrFenced) {
		t.Fatalf("stale replica-a admit error = %v, want ErrFenced", err)
	}

	ctxB, cancelB := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancelB()
	b, err := New(ctxB, Config{Endpoints: endpoints, Prefix: prefix, Holder: "replica-b", Authority: AuthorityServe, TTL: 2 * time.Second, OperationTimeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("New replica-b: %v", err)
	}
	defer func() { _ = b.Close() }()
	if got := b.Term(); got != 2 {
		t.Fatalf("replica-b term = %d, want 2", got)
	}
	storeB, err := lease.OpenStoreWithBackend(b)
	if err != nil {
		t.Fatalf("OpenStoreWithBackend replica-b: %v", err)
	}
	snap, err := storeB.Snapshot()
	if err != nil {
		t.Fatalf("snapshot replica-b: %v", err)
	}
	if len(snap.Leases) != 1 || snap.Leases[0].PodID != "pod-1" {
		t.Fatalf("replica-b snapshot = %+v, want pod-1", snap.Leases)
	}

	// A stale writer is fenced on the complete mutation matrix, not only birth.
	staleCalls := []struct {
		name string
		call func() error
	}{
		{"snapshot", func() error { _, err := storeA.Snapshot(); return err }},
		{"lookup-create", func() error {
			_, _, err := storeA.LookupCreate(pod1, placement, false, lease.CreateOptions{RequestID: "req-1"})
			return err
		}},
		{"admit", func() error {
			_, _, err := storeA.AdmitWithOptions(pod1, placement, card, 2000, lease.CreateOptions{})
			return err
		}},
		{"reserve", func() error {
			_, _, err := storeA.ReserveWithOptions(pod1, placement, card, 2000, lease.CreateOptions{})
			return err
		}},
		{"activate", func() error {
			_, _, err := storeA.ActivateWithOptions(firstLease.ID, 2000, lease.TransitionOptions{})
			return err
		}},
		{"unreserve", func() error {
			_, _, err := storeA.UnreserveWithOptions(firstLease.ID, 2000, lease.TransitionOptions{})
			return err
		}},
		{"heartbeat", func() error {
			_, _, err := storeA.MarkActiveWithOptions(firstLease.ID, 2000, lease.TransitionOptions{})
			return err
		}},
		{"complete", func() error {
			_, _, err := storeA.CompleteWithOptions(firstLease.ID, 2000, lease.TransitionOptions{})
			return err
		}},
		{"abort", func() error {
			_, _, err := storeA.AbortWithOptions(firstLease.ID, 2000, lease.TransitionOptions{})
			return err
		}},
		{"reclaim", func() error { _, err := storeA.Reclaim(3000, 1000); return err }},
		{"compact", func() error { _, err := storeA.CompactWithOptions(10000, lease.CompactOptions{}); return err }},
	}
	for _, tc := range staleCalls {
		if err := tc.call(); !errors.Is(err, lease.ErrFenced) {
			t.Fatalf("stale replica-a %s error = %v, want ErrFenced", tc.name, err)
		}
	}

	// Idempotent replay survives takeover without creating a second lease.
	replayedLease, replayed, err := storeB.AdmitWithOptions(pod1, placement, card, 1500, lease.CreateOptions{RequestID: "req-1"})
	if err != nil {
		t.Fatalf("replay req-1 on replica-b: %v", err)
	}
	if !replayed || replayedLease.ID != firstLease.ID {
		t.Fatalf("replay = (%+v, %v), want lease %s replayed", replayedLease, replayed, firstLease.ID)
	}

	// The new leader sees previous capacity and admits only up to the card size.
	pod2 := model.Pod{ID: "pod-2", Slices: 1, MemoryMiB: 512, Tenant: "t"}
	if _, _, err := storeB.AdmitWithOptions(pod2, placement, card, 3000, lease.CreateOptions{RequestID: "req-2"}); err != nil {
		t.Fatalf("admit pod-2 on replica-b: %v", err)
	}
	pod3 := model.Pod{ID: "pod-3", Slices: 1, MemoryMiB: 512, Tenant: "t"}
	if _, _, err := storeB.AdmitWithOptions(pod3, placement, card, 4000, lease.CreateOptions{RequestID: "req-3"}); !errors.Is(err, lease.ErrConflict) && !errors.Is(err, lease.ErrCapacity) {
		t.Fatalf("admit pod-3 over capacity error = %v, want conflict/capacity", err)
	}
	if _, _, err := storeB.AdmitWithOptions(model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 512}, placement, card, 5000, lease.CreateOptions{}); !errors.Is(err, lease.ErrConflict) {
		t.Fatalf("duplicate pod-1 error = %v, want ErrConflict", err)
	}

	// Direct CAS with an old ModRevision must be rejected.
	if _, err := b.CompareAndSwap(0, []byte(`{"version":1,"leases":[]}`)); !errors.Is(err, lease.ErrStaleRevision) {
		t.Fatalf("stale CompareAndSwap error = %v, want ErrStaleRevision", err)
	}

	// Losing ownership stops replica-b; replica-c takes over with term 3 and
	// observes both committed leases.
	revokeCtx2, revokeCancel2 := context.WithTimeout(context.Background(), 5*time.Second)
	_, err = adminClient.Revoke(revokeCtx2, b.session.Lease())
	revokeCancel2()
	if err != nil {
		t.Fatalf("revoke replica-b session: %v", err)
	}
	select {
	case <-b.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("replica-b session did not observe revocation")
	}
	if _, err := storeB.Snapshot(); !errors.Is(err, lease.ErrFenced) {
		t.Fatalf("replica-b Snapshot after ownership loss = %v, want ErrFenced", err)
	}
	ctxC, cancelC := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancelC()
	c, err := New(ctxC, Config{Endpoints: endpoints, Prefix: prefix, Holder: "replica-c", Authority: AuthorityServe, TTL: 2 * time.Second, OperationTimeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("New replica-c: %v", err)
	}
	defer func() { _ = c.Close() }()
	if got := c.Term(); got != 3 {
		t.Fatalf("replica-c term = %d, want 3", got)
	}
	storeC, err := lease.OpenStoreWithBackend(c)
	if err != nil {
		t.Fatalf("OpenStoreWithBackend replica-c: %v", err)
	}
	snapC, err := storeC.Snapshot()
	if err != nil {
		t.Fatalf("snapshot replica-c: %v", err)
	}
	if len(snapC.Leases) != 2 {
		t.Fatalf("replica-c leases = %d, want 2", len(snapC.Leases))
	}
}

func TestBackendConfigRequiresKnownAuthority(t *testing.T) {
	for _, authority := range []string{"", " ", "other"} {
		_, err := New(context.Background(), Config{
			Endpoints: []string{"127.0.0.1:1"}, Prefix: "test-prefix", Holder: "holder", Authority: authority,
		})
		if err == nil || !strings.Contains(err.Error(), "authority must be") {
			t.Fatalf("authority %q accepted: %v", authority, err)
		}
	}
}

func TestBackendRejectsMixedAuthorityAgainstRealEtcd(t *testing.T) {
	endpoints := testEndpoints(t)
	prefix := fmt.Sprintf("lease-authority-test-%d", time.Now().UnixNano())
	adminClient, err := clientv3.New(clientv3.Config{Endpoints: endpoints, DialTimeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("admin etcd client: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, _ = adminClient.Delete(ctx, prefix+"/", clientv3.WithPrefix())
		cancel()
		_ = adminClient.Close()
	}()

	serveCtx, serveCancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer serveCancel()
	first, err := New(serveCtx, Config{
		Endpoints: endpoints, Prefix: prefix, Holder: "serve-a", Authority: AuthorityServe,
		TTL: 2 * time.Second, OperationTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("New serve authority: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("Close first serve backend: %v", err)
	}

	adapterCtx, adapterCancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer adapterCancel()
	mixed, err := New(adapterCtx, Config{
		Endpoints: endpoints, Prefix: prefix, Holder: "adapter-b", Authority: AuthorityAdapter,
		TTL: 2 * time.Second, OperationTimeout: 5 * time.Second,
	})
	if err == nil {
		_ = mixed.Close()
		t.Fatal("adapter authority was accepted on a serve-bound prefix")
	}
	if !errors.Is(err, lease.ErrFenced) || !strings.Contains(err.Error(), "bound to authority") {
		t.Fatalf("mixed authority error = %v, want ErrFenced bound-to-authority", err)
	}

	serveAgainCtx, serveAgainCancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer serveAgainCancel()
	again, err := New(serveAgainCtx, Config{
		Endpoints: endpoints, Prefix: prefix, Holder: "serve-c", Authority: AuthorityServe,
		TTL: 2 * time.Second, OperationTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("New serve authority after rejected adapter: %v", err)
	}
	defer func() { _ = again.Close() }()
	if got := again.Term(); got != 2 {
		t.Fatalf("serve authority term after rejected mixed attempt = %d, want 2", got)
	}
}
