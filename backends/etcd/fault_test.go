package etcd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	clientv3 "go.etcd.io/etcd/client/v3"
)

// faultProxy is a TCP fault injector for local real-etcd tests. It forwards
// plaintext etcd traffic until Block closes active connections and blackholes
// newly accepted ones; Heal drops the blackholed connections so the client
// reconnects. It is test-only and never committed as a binary.
type faultProxy struct {
	t       *testing.T
	target  string
	ln      net.Listener
	mu      sync.Mutex
	blocked bool
	closed  bool
	held    []net.Conn
	active  map[net.Conn]struct{}
	wg      sync.WaitGroup
}

func newFaultProxy(t *testing.T, endpoint string) *faultProxy {
	t.Helper()
	target := endpoint
	if strings.HasPrefix(endpoint, "http://") {
		target = strings.TrimPrefix(endpoint, "http://")
	} else if strings.HasPrefix(endpoint, "https://") {
		t.Skipf("fault proxy requires a plaintext etcd endpoint, got %q", endpoint)
	}
	target = strings.TrimSuffix(target, "/")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fault proxy: %v", err)
	}
	p := &faultProxy{t: t, target: target, ln: ln, active: map[net.Conn]struct{}{}}
	go p.acceptLoop()
	t.Cleanup(p.Close)
	return p
}

func (p *faultProxy) Endpoint() string { return "http://" + p.ln.Addr().String() }

func (p *faultProxy) acceptLoop() {
	for {
		conn, err := p.ln.Accept()
		if err != nil {
			return
		}
		p.mu.Lock()
		if p.closed {
			p.mu.Unlock()
			_ = conn.Close()
			return
		}
		if p.blocked {
			p.held = append(p.held, conn)
			p.mu.Unlock()
			continue
		}
		p.mu.Unlock()
		p.wg.Add(1)
		go p.serve(conn)
	}
}

func (p *faultProxy) serve(client net.Conn) {
	defer p.wg.Done()
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		_ = client.Close()
		return
	}
	if p.blocked {
		p.held = append(p.held, client)
		p.mu.Unlock()
		return
	}
	p.mu.Unlock()

	target, err := net.DialTimeout("tcp", p.target, 2*time.Second)
	if err != nil {
		_ = client.Close()
		return
	}
	p.mu.Lock()
	if p.closed || p.blocked {
		p.mu.Unlock()
		_ = client.Close()
		_ = target.Close()
		return
	}
	p.active[client] = struct{}{}
	p.active[target] = struct{}{}
	p.mu.Unlock()

	var copies sync.WaitGroup
	copies.Add(2)
	closeBoth := func() {
		_ = client.Close()
		_ = target.Close()
	}
	go func() {
		defer copies.Done()
		_, _ = io.Copy(target, client)
		closeBoth()
	}()
	go func() {
		defer copies.Done()
		_, _ = io.Copy(client, target)
		closeBoth()
	}()
	copies.Wait()

	p.mu.Lock()
	delete(p.active, client)
	delete(p.active, target)
	p.mu.Unlock()
	closeBoth()
}

// Block cuts active connections and blackholes new ones until Heal or Close.
func (p *faultProxy) Block() {
	p.mu.Lock()
	p.blocked = true
	for conn := range p.active {
		_ = conn.Close()
	}
	held := p.held
	p.held = nil
	p.mu.Unlock()
	for _, conn := range held {
		_ = conn.Close()
	}
}

// Heal restores forwarding and drops connections held during the partition so
// the client reconnects with fresh TCP/gRPC sessions.
func (p *faultProxy) Heal() {
	p.mu.Lock()
	p.blocked = false
	held := p.held
	p.held = nil
	p.mu.Unlock()
	for _, conn := range held {
		_ = conn.Close()
	}
}

func (p *faultProxy) Close() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	_ = p.ln.Close()
	for conn := range p.active {
		_ = conn.Close()
	}
	held := p.held
	p.held = nil
	p.mu.Unlock()
	for _, conn := range held {
		_ = conn.Close()
	}
	p.wg.Wait()
}

func newAdminClient(t *testing.T, endpoints []string) *clientv3.Client {
	t.Helper()
	client, err := clientv3.New(clientv3.Config{Endpoints: endpoints, DialTimeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("admin etcd client: %v", err)
	}
	return client
}

func cleanupPrefix(t *testing.T, admin *clientv3.Client, prefix string) {
	t.Helper()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, _ = admin.Delete(ctx, prefix+"/", clientv3.WithPrefix())
		cancel()
		_ = admin.Close()
	})
}

func waitEventually(t *testing.T, what string, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out after %s waiting for %s", timeout, what)
}

func stateModRevision(t *testing.T, admin *clientv3.Client, prefix string) int64 {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp, err := admin.Get(ctx, prefix+"/state")
	if err != nil {
		t.Fatalf("read state key: %v", err)
	}
	if len(resp.Kvs) != 1 {
		t.Fatalf("state key count = %d, want 1", len(resp.Kvs))
	}
	return resp.Kvs[0].ModRevision
}

func assertStaleWriterFenced(t *testing.T, store *lease.Store, pod model.Pod, placement model.Placement, card model.Card, leaseID string) {
	t.Helper()
	calls := []struct {
		name string
		call func() error
	}{
		{"snapshot", func() error { _, err := store.Snapshot(); return err }},
		{"lookup-create", func() error {
			_, _, err := store.LookupCreate(pod, placement, false, lease.CreateOptions{RequestID: "fault-1"})
			return err
		}},
		{"admit", func() error {
			_, _, err := store.AdmitWithOptions(pod, placement, card, 2000, lease.CreateOptions{})
			return err
		}},
		{"reserve", func() error {
			_, _, err := store.ReserveWithOptions(pod, placement, card, 2000, lease.CreateOptions{})
			return err
		}},
		{"activate", func() error {
			_, _, err := store.ActivateWithOptions(leaseID, 2000, lease.TransitionOptions{})
			return err
		}},
		{"unreserve", func() error {
			_, _, err := store.UnreserveWithOptions(leaseID, 2000, lease.TransitionOptions{})
			return err
		}},
		{"heartbeat", func() error {
			_, _, err := store.MarkActiveWithOptions(leaseID, 2000, lease.TransitionOptions{})
			return err
		}},
		{"complete", func() error {
			_, _, err := store.CompleteWithOptions(leaseID, 2000, lease.TransitionOptions{})
			return err
		}},
		{"abort", func() error {
			_, _, err := store.AbortWithOptions(leaseID, 2000, lease.TransitionOptions{})
			return err
		}},
		{"reclaim", func() error { _, err := store.Reclaim(3000, 1000); return err }},
		{"compact", func() error { _, err := store.CompactWithOptions(10000, lease.CompactOptions{}); return err }},
	}
	for _, tc := range calls {
		if err := tc.call(); !errors.Is(err, lease.ErrFenced) {
			t.Fatalf("stale writer %s error = %v, want ErrFenced", tc.name, err)
		}
	}
}

func TestBackendProxyPartitionFencesStaleLeaderAgainstRealEtcd(t *testing.T) {
	endpoints := testEndpoints(t)
	prefix := fmt.Sprintf("lease-fault-partition-%d", time.Now().UnixNano())
	admin := newAdminClient(t, endpoints)
	cleanupPrefix(t, admin, prefix)

	proxy := newFaultProxy(t, endpoints[0])
	cfg := func(holder string, eps []string) Config {
		return Config{
			Endpoints: eps, Prefix: prefix, Holder: holder, Authority: AuthorityServe,
			TTL: time.Second, DialTimeout: 2 * time.Second, OperationTimeout: time.Second,
		}
	}
	card := model.Card{ID: "gpu-fault", Node: "node-a", SliceCount: 2, MemoryMiB: 2048, MeasuredFreeMiB: 2048, DeclaredFreeMiB: 2048}
	placement := model.Placement{CardID: "gpu-fault", Node: "node-a"}
	pod1 := model.Pod{ID: "pod-partition-1", Slices: 1, MemoryMiB: 512, Tenant: "t"}

	ctxA, cancelA := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancelA()
	a, err := New(ctxA, cfg("partition-a", []string{proxy.Endpoint()}))
	if err != nil {
		t.Fatalf("New partition-a through proxy: %v", err)
	}
	defer func() { _ = a.Close() }()
	if a.Term() != 1 {
		t.Fatalf("partition-a term = %d, want 1", a.Term())
	}
	storeA, err := lease.OpenStoreWithBackend(a)
	if err != nil {
		t.Fatalf("OpenStoreWithBackend partition-a: %v", err)
	}
	lease1, _, err := storeA.AdmitWithOptions(pod1, placement, card, 1000, lease.CreateOptions{RequestID: "fault-1"})
	if err != nil {
		t.Fatalf("admit pod-partition-1: %v", err)
	}
	revBefore := stateModRevision(t, admin, prefix)

	// Temporary partition: existing connections are cut and new connections are
	// blackholed. The stale leader must fail closed without changing etcd state.
	proxy.Block()
	if _, err := storeA.Snapshot(); err == nil {
		t.Fatal("stale leader Snapshot succeeded during partition")
	}
	if _, _, err := storeA.AdmitWithOptions(model.Pod{ID: "pod-partition-lost", Slices: 1, MemoryMiB: 256}, placement, card, 2000, lease.CreateOptions{}); err == nil {
		t.Fatal("stale leader Admit succeeded during partition")
	}
	if got := stateModRevision(t, admin, prefix); got != revBefore {
		t.Fatalf("state revision changed during partition: %d -> %d", revBefore, got)
	}
	select {
	case <-a.Done():
	case <-time.After(8 * time.Second):
		t.Fatal("stale leader did not observe session expiry during partition")
	}
	waitEventually(t, "election key expiry after partition", 10*time.Second, func() bool {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		resp, err := admin.Get(ctx, prefix+"/election", clientv3.WithPrefix())
		return err == nil && len(resp.Kvs) == 0
	})
	proxy.Heal()
	if _, err := storeA.Snapshot(); !errors.Is(err, lease.ErrFenced) {
		t.Fatalf("partitioned stale leader Snapshot after heal = %v, want ErrFenced", err)
	}

	// New leader after takeover: term 2, sees committed lease, admits the
	// remaining slice, and stale writes stay fenced.
	ctxB, cancelB := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancelB()
	b, err := New(ctxB, cfg("partition-b", endpoints))
	if err != nil {
		t.Fatalf("New partition-b: %v", err)
	}
	defer func() { _ = b.Close() }()
	if b.Term() != 2 {
		t.Fatalf("partition-b term = %d, want 2", b.Term())
	}
	storeB, err := lease.OpenStoreWithBackend(b)
	if err != nil {
		t.Fatalf("OpenStoreWithBackend partition-b: %v", err)
	}
	snap, err := storeB.Snapshot()
	if err != nil {
		t.Fatalf("snapshot partition-b: %v", err)
	}
	if len(snap.Leases) != 1 || snap.Leases[0].ID != lease1.ID {
		t.Fatalf("partition-b leases = %+v, want only %s", snap.Leases, lease1.ID)
	}
	if _, _, err := storeB.AdmitWithOptions(model.Pod{ID: "pod-partition-2", Slices: 1, MemoryMiB: 512}, placement, card, 2000, lease.CreateOptions{RequestID: "fault-2"}); err != nil {
		t.Fatalf("admit pod-partition-2 on new leader: %v", err)
	}
	revAfterTakeover := stateModRevision(t, admin, prefix)
	assertStaleWriterFenced(t, storeA, pod1, placement, card, lease1.ID)
	if got := stateModRevision(t, admin, prefix); got != revAfterTakeover {
		t.Fatalf("state revision changed by stale writes: %d -> %d", revAfterTakeover, got)
	}
	snapB, err := storeB.Snapshot()
	if err != nil {
		t.Fatalf("final snapshot: %v", err)
	}
	if len(snapB.Leases) != 2 {
		t.Fatalf("final leases = %d, want 2", len(snapB.Leases))
	}
}

func TestBackendConcurrentWriterTakeoverConflictAgainstRealEtcd(t *testing.T) {
	endpoints := testEndpoints(t)
	prefix := fmt.Sprintf("lease-fault-concurrent-%d", time.Now().UnixNano())
	admin := newAdminClient(t, endpoints)
	cleanupPrefix(t, admin, prefix)

	cfg := func(holder string) Config {
		return Config{
			Endpoints: endpoints, Prefix: prefix, Holder: holder, Authority: AuthorityServe,
			TTL: time.Second, DialTimeout: 2 * time.Second, OperationTimeout: 2 * time.Second,
		}
	}
	card := model.Card{ID: "gpu-race", Node: "node-a", SliceCount: 2, MemoryMiB: 2048, MeasuredFreeMiB: 2048, DeclaredFreeMiB: 2048}
	placement := model.Placement{CardID: "gpu-race", Node: "node-a"}
	pod1 := model.Pod{ID: "pod-race-1", Slices: 1, MemoryMiB: 512, Tenant: "t"}

	ctxA, cancelA := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancelA()
	a, err := New(ctxA, cfg("race-a"))
	if err != nil {
		t.Fatalf("New race-a: %v", err)
	}
	defer func() { _ = a.Close() }()
	storeA, err := lease.OpenStoreWithBackend(a)
	if err != nil {
		t.Fatalf("OpenStoreWithBackend race-a: %v", err)
	}
	lease1, _, err := storeA.AdmitWithOptions(pod1, placement, card, 1000, lease.CreateOptions{RequestID: "race-1"})
	if err != nil {
		t.Fatalf("admit pod-race-1: %v", err)
	}

	type campaignResult struct {
		backend *Backend
		store   *lease.Store
		err     error
	}
	bCh := make(chan campaignResult, 1)
	ctxB, cancelB := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancelB()
	go func() {
		b, err := New(ctxB, cfg("race-b"))
		if err != nil {
			bCh <- campaignResult{err: err}
			return
		}
		store, err := lease.OpenStoreWithBackend(b)
		bCh <- campaignResult{backend: b, store: store, err: err}
	}()

	// Let replica-b block in Campaign, then revoke replica-a's session. Stale
	// writers race the takeover and the new leader's admissions.
	time.Sleep(200 * time.Millisecond)
	revokeCtx, revokeCancel := context.WithTimeout(context.Background(), 5*time.Second)
	if _, err := admin.Revoke(revokeCtx, a.session.Lease()); err != nil {
		revokeCancel()
		t.Fatalf("revoke race-a session: %v", err)
	}
	revokeCancel()

	var staleWg sync.WaitGroup
	staleErrs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		staleWg.Add(1)
		go func(i int) {
			defer staleWg.Done()
			_, _, err := storeA.AdmitWithOptions(model.Pod{ID: fmt.Sprintf("pod-stale-%d", i), Slices: 1, MemoryMiB: 256}, placement, card, 2000, lease.CreateOptions{})
			staleErrs <- err
		}(i)
	}

	var res campaignResult
	select {
	case res = <-bCh:
	case <-time.After(15 * time.Second):
		t.Fatal("replica-b did not finish takeover after revocation")
	}
	if res.err != nil {
		t.Fatalf("race-b takeover: %v", res.err)
	}
	defer func() { _ = res.backend.Close() }()
	if res.backend.Term() != 2 {
		t.Fatalf("race-b term = %d, want 2", res.backend.Term())
	}
	snapB, err := res.store.Snapshot()
	if err != nil {
		t.Fatalf("race-b snapshot: %v", err)
	}
	if len(snapB.Leases) != 1 || snapB.Leases[0].ID != lease1.ID {
		t.Fatalf("race-b leases = %+v, want only %s", snapB.Leases, lease1.ID)
	}

	var newWg sync.WaitGroup
	newErrs := make(chan error, 4)
	for i := 0; i < 4; i++ {
		newWg.Add(1)
		go func(i int) {
			defer newWg.Done()
			_, _, err := res.store.AdmitWithOptions(model.Pod{ID: fmt.Sprintf("pod-new-%d", i), Slices: 1, MemoryMiB: 512}, placement, card, 3000, lease.CreateOptions{RequestID: fmt.Sprintf("race-new-%d", i)})
			newErrs <- err
		}(i)
	}
	staleWg.Wait()
	close(staleErrs)
	newWg.Wait()
	close(newErrs)

	for err := range staleErrs {
		if !errors.Is(err, lease.ErrFenced) {
			t.Fatalf("stale concurrent writer error = %v, want ErrFenced", err)
		}
	}
	succeeded := 0
	for err := range newErrs {
		if err == nil {
			succeeded++
			continue
		}
		if !errors.Is(err, lease.ErrConflict) && !errors.Is(err, lease.ErrCapacity) {
			t.Fatalf("new leader concurrent admit error = %v, want conflict/capacity", err)
		}
	}
	if succeeded != 1 {
		t.Fatalf("new leader successful admissions = %d, want 1", succeeded)
	}
	finalSnap, err := res.store.Snapshot()
	if err != nil {
		t.Fatalf("final snapshot: %v", err)
	}
	if len(finalSnap.Leases) != 2 {
		t.Fatalf("final leases = %d, want 2 (one pre-existing + one new)", len(finalSnap.Leases))
	}
	for _, l := range finalSnap.Leases {
		if strings.HasPrefix(l.PodID, "pod-stale-") {
			t.Fatalf("stale writer committed %s", l.PodID)
		}
	}
}
