//go:build k8s

package kubescheduler

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"k8s.io/kube-scheduler/framework"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/plugin"
)

// fakeDirectBackend is a linearizable in-memory SnapshotBackend used to test
// direct adapter mode without etcd or a cluster.
type fakeDirectBackend struct {
	mu           sync.Mutex
	data         []byte
	modRevision  int64
	term         uint64
	fenced       bool
	done         chan struct{}
	closeOnce    sync.Once
	uncertainCAS bool
	noCommitCAS  bool
	failCASNext  error
	casCalls     int
	loadCalls    int
}

func newFakeDirectBackend() *fakeDirectBackend {
	return &fakeDirectBackend{done: make(chan struct{}), term: 1}
}

func (b *fakeDirectBackend) Load() ([]byte, int64, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.loadCalls++
	if b.fenced {
		return nil, 0, false, lease.ErrFenced
	}
	if b.data == nil {
		return nil, 0, false, nil
	}
	return append([]byte(nil), b.data...), b.modRevision, true, nil
}

func (b *fakeDirectBackend) CompareAndSwap(expectedModRevision int64, data []byte) (int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.casCalls++
	if b.fenced {
		return 0, lease.ErrFenced
	}
	if expectedModRevision != b.modRevision {
		return 0, fmt.Errorf("%w: fake revision %d, expected %d", lease.ErrStaleRevision, b.modRevision, expectedModRevision)
	}
	if b.uncertainCAS {
		b.uncertainCAS = false
		b.data = append([]byte(nil), data...)
		b.modRevision++
		return 0, lease.ErrOutcomeUnknown
	}
	if b.noCommitCAS {
		b.noCommitCAS = false
		return 0, lease.ErrOutcomeUnknown
	}
	if b.failCASNext != nil {
		err := b.failCASNext
		b.failCASNext = nil
		return 0, err
	}
	b.data = append([]byte(nil), data...)
	b.modRevision++
	return b.modRevision, nil
}

func (b *fakeDirectBackend) CheckWritable() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.fenced {
		return lease.ErrFenced
	}
	return nil
}

func (b *fakeDirectBackend) Term() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.term
}

func (b *fakeDirectBackend) Done() <-chan struct{} { return b.done }

func (b *fakeDirectBackend) closeDone() {
	b.closeOnce.Do(func() { close(b.done) })
}

func (b *fakeDirectBackend) fence() {
	b.mu.Lock()
	b.fenced = true
	b.mu.Unlock()
}

func (b *fakeDirectBackend) armUncertainCommit() {
	b.mu.Lock()
	b.uncertainCAS = true
	b.mu.Unlock()
}

func (b *fakeDirectBackend) armUncertainNoCommit() {
	b.mu.Lock()
	b.noCommitCAS = true
	b.mu.Unlock()
}

func (b *fakeDirectBackend) failNextCAS(err error) {
	b.mu.Lock()
	b.failCASNext = err
	b.mu.Unlock()
}

func (b *fakeDirectBackend) casCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.casCalls
}

func newDirectTestPlugin(t *testing.T, backend LeadershipBackend, bind plugin.BindFunc) *Plugin {
	t.Helper()
	p, err := NewWithDirectConfig(Config{
		MarginMiB:    0,
		MaxAgeMillis: 1000,
		Cards:        StaticCardSource{"node-a": {freshCard()}},
		Now:          fixedNow(1500),
		BindFunc:     bind,
		Direct:       &DirectConfig{Backend: backend, Caller: "adapter-a"},
	})
	if err != nil {
		t.Fatalf("NewWithDirectConfig: %v", err)
	}
	return p
}

func directSnapshot(t *testing.T, p *Plugin) []model.Lease {
	t.Helper()
	snap, err := p.direct.store.Snapshot()
	if err != nil {
		t.Fatalf("direct store snapshot: %v", err)
	}
	return snap.Leases
}

func TestDirectConfigValidationFailsClosed(t *testing.T) {
	backend := newFakeDirectBackend()
	cards := StaticCardSource{"node-a": {freshCard()}}
	for _, tc := range []struct {
		name string
		cfg  Config
	}{
		{name: "missing direct", cfg: Config{Cards: cards}},
		{name: "missing backend", cfg: Config{Cards: cards, Direct: &DirectConfig{Caller: "adapter-a"}}},
		{name: "missing caller", cfg: Config{Cards: cards, Direct: &DirectConfig{Backend: backend, Caller: " "}}},
		{name: "missing cards", cfg: Config{Direct: &DirectConfig{Backend: backend, Caller: "adapter-a"}}},
		{name: "direct and admission", cfg: Config{
			Cards:     cards,
			Admission: &failingReserveClient{AdmissionClient: nil},
			Direct:    &DirectConfig{Backend: backend, Caller: "adapter-a"},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := NewWithDirectConfig(tc.cfg)
			if err == nil || !errors.Is(err, ErrDirectConfig) || p != nil {
				t.Fatalf("NewWithDirectConfig = (%v, %v), want (nil, ErrDirectConfig)", p, err)
			}
		})
	}

	// NewWithConfig must not silently fall back to local leases when Direct is
	// supplied; every hook fails closed until the constructor is corrected.
	p := NewWithConfig(Config{
		MarginMiB:    0,
		MaxAgeMillis: 1000,
		Cards:        cards,
		Now:          fixedNow(1500),
		Direct:       &DirectConfig{Backend: backend, Caller: "adapter-a"},
	})
	ctx := context.Background()
	state := newFakeState()
	pod := gpuPod("direct-config-error", 1, 1024)
	if _, status := p.PreFilter(ctx, state, pod, nil); status.IsSuccess() || status.Code() != framework.UnschedulableAndUnresolvable {
		t.Fatalf("PreFilter with invalid direct config = %v: %s", status.Code(), status.Message())
	}
	if status := p.Filter(ctx, state, pod, fakeNode("node-a")); status.IsSuccess() || status.Code() != framework.Error {
		t.Fatalf("Filter with invalid direct config = %v: %s", status.Code(), status.Message())
	}
	if _, status := p.Score(ctx, state, pod, fakeNode("node-a")); status.IsSuccess() || status.Code() != framework.Error {
		t.Fatalf("Score with invalid direct config = %v: %s", status.Code(), status.Message())
	}
	if status := p.Reserve(ctx, state, pod, "node-a"); status.IsSuccess() || status.Code() != framework.Error {
		t.Fatalf("Reserve with invalid direct config = %v: %s", status.Code(), status.Message())
	}
	if status := p.PreBind(ctx, state, pod, "node-a"); status.IsSuccess() || status.Code() != framework.Error {
		t.Fatalf("PreBind with invalid direct config = %v: %s", status.Code(), status.Message())
	}
	if status := p.Bind(ctx, state, pod, "node-a"); status.IsSuccess() || status.Code() != framework.Error {
		t.Fatalf("Bind with invalid direct config = %v: %s", status.Code(), status.Message())
	}
	if leases := p.LocalLeases(); leases != nil {
		t.Fatalf("LocalLeases with invalid direct config = %+v, want nil", leases)
	}
	if err := p.CompleteLocalLease("lease-1", 1500); !errors.Is(err, ErrDirectConfig) {
		t.Fatalf("CompleteLocalLease with invalid direct config = %v, want ErrDirectConfig", err)
	}
	if _, err := p.ReclaimLocalLeases(1500, 1000); !errors.Is(err, ErrDirectConfig) {
		t.Fatalf("ReclaimLocalLeases with invalid direct config = %v, want ErrDirectConfig", err)
	}
}

func TestDirectAdapterLeaseLifecycle(t *testing.T) {
	backend := newFakeDirectBackend()
	var bound model.Placement
	bindCalls := 0
	p := newDirectTestPlugin(t, backend, func(_ model.Pod, placement model.Placement) error {
		bindCalls++
		bound = placement
		return nil
	})
	ctx := context.Background()
	state := newFakeState()
	pod := gpuPod("direct-pod", 1, 1024)
	if _, status := p.PreFilter(ctx, state, pod, nil); !status.IsSuccess() {
		t.Fatalf("prefilter = %v: %s", status.Code(), status.Message())
	}
	if status := p.Filter(ctx, state, pod, fakeNode("node-a")); !status.IsSuccess() {
		t.Fatalf("filter = %v: %s", status.Code(), status.Message())
	}
	if status := p.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("reserve = %v: %s", status.Code(), status.Message())
	}
	data := readCycleData(state)
	if data == nil || data.LeaseID == "" || data.Placement.Node != "node-a" ||
		data.Placement.CardID != "card-a" || data.RequestID == "" {
		t.Fatalf("cycle data after reserve = %+v", data)
	}
	leases := directSnapshot(t, p)
	if len(leases) != 1 || leases[0].ID != data.LeaseID || leases[0].State != model.LeasePending ||
		leases[0].Caller != "adapter-a" || leases[0].RequestID != data.RequestID ||
		leases[0].PodID != "default/direct-pod" {
		t.Fatalf("direct leases after reserve = %+v", leases)
	}
	if pending := p.remotePendingLeases(); len(pending) != 1 || pending[0].ID != data.LeaseID {
		t.Fatalf("pending overlay after reserve = %+v", pending)
	}
	if status := p.Filter(ctx, newFakeState(), gpuPod("direct-next", 4, 1024), fakeNode("node-a")); status.IsSuccess() {
		t.Fatal("Filter ignored direct pending lease overlay")
	}
	if status := p.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("reserve retry = %v: %s", status.Code(), status.Message())
	}
	if retry := readCycleData(state); retry == nil || retry.LeaseID != data.LeaseID {
		t.Fatalf("cycle data after reserve retry = %+v, want lease %q", retry, data.LeaseID)
	}
	if leases = directSnapshot(t, p); len(leases) != 1 {
		t.Fatalf("direct leases after retry = %+v, want one lease", leases)
	}

	if status := p.PreBind(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("prebind = %v: %s", status.Code(), status.Message())
	}
	data = readCycleData(state)
	if data == nil || data.ActivateRequestID == "" {
		t.Fatalf("cycle data after prebind = %+v", data)
	}
	activateKey := data.ActivateRequestID
	leases = directSnapshot(t, p)
	if len(leases) != 1 || leases[0].State != model.LeaseActive ||
		leases[0].LastTransition != "activate" || leases[0].LastTransitionRequestID != activateKey {
		t.Fatalf("direct leases after prebind = %+v", leases)
	}
	if status := p.PreBind(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("prebind retry = %v: %s", status.Code(), status.Message())
	}
	if retry := readCycleData(state); retry == nil || retry.ActivateRequestID != activateKey {
		t.Fatalf("cycle data after prebind retry = %+v, want activate key %q", retry, activateKey)
	}
	if leases = directSnapshot(t, p); len(leases) != 1 || leases[0].State != model.LeaseActive {
		t.Fatalf("direct leases after prebind retry = %+v", leases)
	}

	if status := p.Bind(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("bind = %v: %s", status.Code(), status.Message())
	}
	if bindCalls != 1 || bound != data.Placement {
		t.Fatalf("bind calls/placement = %d/%+v, want 1/%+v", bindCalls, bound, data.Placement)
	}
	completed, err := p.CompleteDirectLease(data.LeaseID, "", 2000)
	if err != nil || completed.State != model.LeaseReleased {
		t.Fatalf("complete direct lease = (%+v, %v)", completed, err)
	}
	completedAgain, err := p.CompleteDirectLease(data.LeaseID, "", 2000)
	if err != nil || completedAgain.State != model.LeaseReleased || completedAgain.ID != completed.ID {
		t.Fatalf("complete direct lease replay = (%+v, %v)", completedAgain, err)
	}
	if leases = directSnapshot(t, p); len(leases) != 1 || leases[0].State != model.LeaseReleased {
		t.Fatalf("direct leases after complete = %+v", leases)
	}
	if pending := p.remotePendingLeases(); len(pending) != 0 {
		t.Fatalf("pending overlay after complete = %+v, want empty", pending)
	}
}

func TestDirectAdapterCommitTimeCapacityCheckAcrossReplicas(t *testing.T) {
	backend := newFakeDirectBackend()
	p1 := newDirectTestPlugin(t, backend, nil)
	p2 := newDirectTestPlugin(t, backend, nil)
	ctx := context.Background()
	state1 := newFakeState()
	pod1 := gpuPod("direct-first", 3, 2048)
	if status := p1.Reserve(ctx, state1, pod1, "node-a"); !status.IsSuccess() {
		t.Fatalf("first reserve = %v: %s", status.Code(), status.Message())
	}

	// p2's Filter only sees its local pending overlay and the raw snapshot. It
	// may accept the node, but Reserve must recheck against authoritative store
	// leases inside the commit callback.
	state2 := newFakeState()
	pod2 := gpuPod("direct-second", 2, 2048)
	if status := p2.Filter(ctx, state2, pod2, fakeNode("node-a")); !status.IsSuccess() {
		t.Fatalf("p2 Filter before commit check = %v: %s", status.Code(), status.Message())
	}
	if status := p2.Reserve(ctx, state2, pod2, "node-a"); status.IsSuccess() || status.Code() != framework.Unschedulable {
		t.Fatalf("p2 Reserve overcommitting pod = %v: %s, want Unschedulable", status.Code(), status.Message())
	}
	if data := readCycleData(state2); data != nil && data.LeaseID != "" {
		t.Fatalf("p2 cycle data after rejected reserve = %+v", data)
	}

	// A duplicate pod ID with a fresh request key must also fail at commit time.
	state3 := newFakeState()
	duplicate := gpuPod("direct-first", 1, 1024)
	if status := p2.Reserve(ctx, state3, duplicate, "node-a"); status.IsSuccess() || status.Code() != framework.Unschedulable {
		t.Fatalf("p2 Reserve duplicate pod = %v: %s, want Unschedulable", status.Code(), status.Message())
	}
	leases := directSnapshot(t, p1)
	if len(leases) != 1 || leases[0].State != model.LeasePending || leases[0].PodID != "default/direct-first" {
		t.Fatalf("direct leases after rejected reservations = %+v", leases)
	}
}

func TestDirectUnreserveRecoversLostReserveResponseAndAborts(t *testing.T) {
	backend := newFakeDirectBackend()
	p := newDirectTestPlugin(t, backend, nil)
	pod := gpuPod("direct-lost-unreserve", 1, 1024)
	modelPod, err := fromKubePod(pod)
	if err != nil {
		t.Fatal(err)
	}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	requestID := "direct-lost-request-1"
	created, _, err := p.directReserveForPlacement(modelPod, placement, requestID)
	if err != nil {
		t.Fatalf("direct reserve: %v", err)
	}
	if created.ID == "" || created.State != model.LeasePending {
		t.Fatalf("created lease = %+v", created)
	}
	// Simulate a lost Reserve response: CycleState records only the create
	// attempt key, not the lease ID.
	state := newFakeState()
	state.Write(podStateKey, &podState{pod: modelPod})
	state.Write(stateKey, &cycleData{Placement: placement, RequestID: requestID})
	p.trackRemotePending(created)

	p.Unreserve(context.Background(), state, pod, "node-a")
	if data := readCycleData(state); data != nil {
		t.Fatalf("cycle data after unreserve = %+v, want deleted", data)
	}
	leases := directSnapshot(t, p)
	if len(leases) != 1 || leases[0].ID != created.ID || leases[0].State != model.LeaseFailed ||
		leases[0].RequestID != requestID || leases[0].LastTransition != "abort" ||
		leases[0].LastTransitionRequestID == "" {
		t.Fatalf("leases after unreserve replay = %+v", leases)
	}
	if pending := p.remotePendingLeases(); len(pending) != 0 {
		t.Fatalf("pending overlay after unreserve = %+v, want empty", pending)
	}
}

func TestDirectUnreserveDropsStateWhenLostReserveNeverCommitted(t *testing.T) {
	backend := newFakeDirectBackend()
	p := newDirectTestPlugin(t, backend, nil)
	pod := gpuPod("direct-never-committed", 1, 1024)
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	state := newFakeState()
	state.Write(stateKey, &cycleData{Placement: placement, RequestID: "direct-missing-request"})
	p.Unreserve(context.Background(), state, pod, "node-a")
	if data := readCycleData(state); data != nil {
		t.Fatalf("cycle data after missing-lease unreserve = %+v, want deleted", data)
	}
	if leases := directSnapshot(t, p); len(leases) != 0 {
		t.Fatalf("leases after missing-lease unreserve = %+v, want empty", leases)
	}
	if calls := backend.casCount(); calls != 0 {
		t.Fatalf("CAS calls after missing-lease unreserve = %d, want 0", calls)
	}
}

func TestDirectUnreserveRetriesSameAbortKeyAfterFailure(t *testing.T) {
	backend := newFakeDirectBackend()
	p := newDirectTestPlugin(t, backend, nil)
	ctx := context.Background()
	state := newFakeState()
	pod := gpuPod("direct-abort-retry", 1, 1024)
	if status := p.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("reserve = %v: %s", status.Code(), status.Message())
	}
	leaseID := readCycleData(state).LeaseID
	backend.failNextCAS(errors.New("backend unavailable"))
	p.Unreserve(ctx, state, pod, "node-a")
	data := readCycleData(state)
	if data == nil || data.LeaseID != leaseID || data.AbortRequestID == "" {
		t.Fatalf("cycle data after failed abort = %+v, want lease %q and abort key", data, leaseID)
	}
	abortKey := data.AbortRequestID
	if p.direct.lost.Load() {
		t.Fatal("non-fencing backend error latched authority lost")
	}
	if leases := directSnapshot(t, p); len(leases) != 1 || leases[0].State != model.LeasePending {
		t.Fatalf("leases after failed abort = %+v, want pending lease", leases)
	}
	p.Unreserve(ctx, state, pod, "node-a")
	if data := readCycleData(state); data != nil {
		t.Fatalf("cycle data after retry = %+v, want deleted", data)
	}
	leases := directSnapshot(t, p)
	if len(leases) != 1 || leases[0].State != model.LeaseFailed ||
		leases[0].LastTransitionRequestID != abortKey {
		t.Fatalf("leases after abort retry = %+v, want abort key %q", leases, abortKey)
	}
}

func TestDirectBindFailureAbortsLease(t *testing.T) {
	backend := newFakeDirectBackend()
	p := newDirectTestPlugin(t, backend, func(model.Pod, model.Placement) error {
		return errors.New("bind rejected")
	})
	ctx := context.Background()
	state := newFakeState()
	pod := gpuPod("direct-bind-fail", 1, 1024)
	if status := p.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("reserve = %v: %s", status.Code(), status.Message())
	}
	if status := p.PreBind(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("prebind = %v: %s", status.Code(), status.Message())
	}
	if status := p.Bind(ctx, state, pod, "node-a"); status.IsSuccess() || status.Code() != framework.Error {
		t.Fatalf("bind = %v: %s, want Error", status.Code(), status.Message())
	}
	if data := readCycleData(state); data != nil {
		t.Fatalf("cycle data after bind failure abort = %+v, want deleted", data)
	}
	leases := directSnapshot(t, p)
	if len(leases) != 1 || leases[0].State != model.LeaseFailed {
		t.Fatalf("leases after bind failure = %+v, want failed lease", leases)
	}
}

func TestDirectBindFailureRetainsStateUntilAbortSucceeds(t *testing.T) {
	backend := newFakeDirectBackend()
	p := newDirectTestPlugin(t, backend, func(model.Pod, model.Placement) error {
		return errors.New("bind rejected")
	})
	ctx := context.Background()
	state := newFakeState()
	pod := gpuPod("direct-bind-abort-retry", 1, 1024)
	if status := p.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("reserve = %v: %s", status.Code(), status.Message())
	}
	if status := p.PreBind(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("prebind = %v: %s", status.Code(), status.Message())
	}
	backend.failNextCAS(errors.New("backend unavailable"))
	if status := p.Bind(ctx, state, pod, "node-a"); status.IsSuccess() || status.Code() != framework.Error {
		t.Fatalf("bind = %v: %s, want Error", status.Code(), status.Message())
	}
	data := readCycleData(state)
	if data == nil || data.LeaseID == "" || data.AbortRequestID == "" {
		t.Fatalf("cycle data after failed bind+abort = %+v, want lease and abort key", data)
	}
	if leases := directSnapshot(t, p); len(leases) != 1 || leases[0].State != model.LeaseActive {
		t.Fatalf("leases after failed bind+abort = %+v, want active lease", leases)
	}
	p.Unreserve(ctx, state, pod, "node-a")
	if data := readCycleData(state); data != nil {
		t.Fatalf("cycle data after abort retry = %+v, want deleted", data)
	}
	leases := directSnapshot(t, p)
	if len(leases) != 1 || leases[0].State != model.LeaseFailed {
		t.Fatalf("leases after abort retry = %+v, want failed lease", leases)
	}
}

func TestDirectBindFailsClosedWhenFenced(t *testing.T) {
	backend := newFakeDirectBackend()
	bindCalls := 0
	p := newDirectTestPlugin(t, backend, func(model.Pod, model.Placement) error {
		bindCalls++
		return nil
	})
	ctx := context.Background()
	state := newFakeState()
	pod := gpuPod("direct-fenced", 1, 1024)
	if status := p.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("reserve = %v: %s", status.Code(), status.Message())
	}
	if status := p.PreBind(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("prebind = %v: %s", status.Code(), status.Message())
	}
	leaseID := readCycleData(state).LeaseID
	backend.fence()
	if status := p.Bind(ctx, state, pod, "node-a"); status.IsSuccess() || status.Code() != framework.Error {
		t.Fatalf("bind after fence = %v: %s, want Error", status.Code(), status.Message())
	}
	if bindCalls != 0 {
		t.Fatalf("BindFunc calls after fence = %d, want 0", bindCalls)
	}
	if !p.direct.lost.Load() {
		t.Fatal("ErrFenced did not latch authority lost")
	}
	if _, err := p.CompleteDirectLease(leaseID, "", 2000); !errors.Is(err, ErrDirectAuthorityLost) {
		t.Fatalf("CompleteDirectLease after fence = %v, want ErrDirectAuthorityLost", err)
	}
	if _, err := p.ReclaimDirectLeases(3000, 1000); !errors.Is(err, ErrDirectAuthorityLost) {
		t.Fatalf("ReclaimDirectLeases after fence = %v, want ErrDirectAuthorityLost", err)
	}
	if status := p.Reserve(ctx, newFakeState(), gpuPod("direct-after-fence", 1, 1024), "node-a"); status.IsSuccess() || status.Code() != framework.Error {
		t.Fatalf("Reserve after fence = %v: %s, want Error", status.Code(), status.Message())
	}
}

func TestDirectDoneClosureIsSticky(t *testing.T) {
	backend := newFakeDirectBackend()
	p := newDirectTestPlugin(t, backend, nil)
	backend.closeDone()
	ctx := context.Background()
	state := newFakeState()
	pod := gpuPod("direct-done", 1, 1024)
	status := p.Reserve(ctx, state, pod, "node-a")
	if status.IsSuccess() || status.Code() != framework.Error || !strings.Contains(status.Message(), ErrDirectAuthorityLost.Error()) {
		t.Fatalf("Reserve after Done closure = %v: %s, want ErrDirectAuthorityLost", status.Code(), status.Message())
	}
	if !p.direct.lost.Load() {
		t.Fatal("Done closure did not latch authority lost")
	}
	if leases := directSnapshot(t, p); len(leases) != 0 {
		t.Fatalf("leases after Done closure = %+v, want empty", leases)
	}
	if _, err := p.ReclaimDirectLeases(2000, 1000); !errors.Is(err, ErrDirectAuthorityLost) {
		t.Fatalf("ReclaimDirectLeases after Done closure = %v, want ErrDirectAuthorityLost", err)
	}
	if _, err := p.CompleteDirectLease("lease-1", "", 2000); !errors.Is(err, ErrDirectAuthorityLost) {
		t.Fatalf("CompleteDirectLease after Done closure = %v, want ErrDirectAuthorityLost", err)
	}
}

func TestDirectReserveReconcilesAmbiguousCommit(t *testing.T) {
	backend := newFakeDirectBackend()
	p := newDirectTestPlugin(t, backend, nil)
	ctx := context.Background()
	state := newFakeState()
	pod := gpuPod("direct-ambiguous-reserve", 1, 1024)
	backend.armUncertainCommit()
	if status := p.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("reserve with ambiguous commit = %v: %s", status.Code(), status.Message())
	}
	data := readCycleData(state)
	if data == nil || data.LeaseID == "" || data.RequestID == "" {
		t.Fatalf("cycle data after ambiguous commit = %+v", data)
	}
	if p.direct.lost.Load() {
		t.Fatal("reconciled ambiguous commit latched authority lost")
	}
	leases := directSnapshot(t, p)
	if len(leases) != 1 || leases[0].ID != data.LeaseID || leases[0].State != model.LeasePending {
		t.Fatalf("leases after ambiguous commit = %+v", leases)
	}
	if calls := backend.casCount(); calls != 1 {
		t.Fatalf("CAS calls after ambiguous commit = %d, want 1 committed attempt", calls)
	}
}

func TestDirectReserveLatchesOnUnreconciledAmbiguousCommit(t *testing.T) {
	backend := newFakeDirectBackend()
	p := newDirectTestPlugin(t, backend, nil)
	ctx := context.Background()
	state := newFakeState()
	pod := gpuPod("direct-ambiguous-missing", 1, 1024)
	backend.armUncertainNoCommit()
	status := p.Reserve(ctx, state, pod, "node-a")
	if status.IsSuccess() || status.Code() != framework.Error {
		t.Fatalf("reserve with unreconciled ambiguous commit = %v: %s, want Error", status.Code(), status.Message())
	}
	if !p.direct.lost.Load() {
		t.Fatal("unreconciled ambiguous commit did not latch authority lost")
	}
	if leases := directSnapshot(t, p); len(leases) != 0 {
		t.Fatalf("leases after uncommitted ambiguous create = %+v, want empty", leases)
	}
	if calls := backend.casCount(); calls != 1 {
		t.Fatalf("CAS calls = %d, want 1", calls)
	}
	if status := p.Reserve(ctx, newFakeState(), gpuPod("direct-after-ambiguous", 1, 1024), "node-a"); status.IsSuccess() || status.Code() != framework.Error {
		t.Fatalf("Reserve after latch = %v: %s, want Error", status.Code(), status.Message())
	}
	if calls := backend.casCount(); calls != 1 {
		t.Fatalf("CAS calls after latched reserve = %d, want no new attempt", calls)
	}
}

func TestDirectActivateReconcilesAmbiguousOutcome(t *testing.T) {
	for _, tc := range []struct {
		name        string
		commitFirst bool
	}{
		{name: "committed", commitFirst: true},
		{name: "not committed retries same key", commitFirst: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			backend := newFakeDirectBackend()
			p := newDirectTestPlugin(t, backend, nil)
			ctx := context.Background()
			state := newFakeState()
			pod := gpuPod("direct-ambiguous-activate", 1, 1024)
			if status := p.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
				t.Fatalf("reserve = %v: %s", status.Code(), status.Message())
			}
			if tc.commitFirst {
				backend.armUncertainCommit()
			} else {
				backend.armUncertainNoCommit()
			}
			status := p.PreBind(ctx, state, pod, "node-a")
			data := readCycleData(state)
			if data == nil || data.ActivateRequestID == "" {
				t.Fatalf("cycle data after prebind = %+v, want activate key", data)
			}
			activateKey := data.ActivateRequestID
			if tc.commitFirst {
				if !status.IsSuccess() {
					t.Fatalf("prebind with committed ambiguous outcome = %v: %s", status.Code(), status.Message())
				}
				if p.direct.lost.Load() {
					t.Fatal("reconciled activation latched authority lost")
				}
				leases := directSnapshot(t, p)
				if len(leases) != 1 || leases[0].State != model.LeaseActive ||
					leases[0].LastTransitionRequestID != activateKey {
					t.Fatalf("leases after ambiguous activation = %+v", leases)
				}
				return
			}
			if status.IsSuccess() || status.Code() != framework.Error {
				t.Fatalf("prebind with uncommitted ambiguous outcome = %v: %s, want Error", status.Code(), status.Message())
			}
			if p.direct.lost.Load() {
				t.Fatal("confirmed unapplied activation latched authority lost")
			}
			if leases := directSnapshot(t, p); len(leases) != 1 || leases[0].State != model.LeasePending {
				t.Fatalf("leases after uncommitted activation = %+v, want pending lease", leases)
			}
			if status := p.PreBind(ctx, state, pod, "node-a"); !status.IsSuccess() {
				t.Fatalf("prebind retry = %v: %s", status.Code(), status.Message())
			}
			retry := readCycleData(state)
			if retry == nil || retry.ActivateRequestID != activateKey {
				t.Fatalf("cycle data after prebind retry = %+v, want same activate key %q", retry, activateKey)
			}
			leases := directSnapshot(t, p)
			if len(leases) != 1 || leases[0].State != model.LeaseActive ||
				leases[0].LastTransitionRequestID != activateKey {
				t.Fatalf("leases after activation retry = %+v", leases)
			}
		})
	}
}

func TestDirectAbortReconcilesAmbiguousOutcome(t *testing.T) {
	for _, tc := range []struct {
		name        string
		commitFirst bool
	}{
		{name: "committed", commitFirst: true},
		{name: "not committed retries same key", commitFirst: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			backend := newFakeDirectBackend()
			p := newDirectTestPlugin(t, backend, nil)
			ctx := context.Background()
			state := newFakeState()
			pod := gpuPod("direct-ambiguous-abort", 1, 1024)
			if status := p.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
				t.Fatalf("reserve = %v: %s", status.Code(), status.Message())
			}
			if status := p.PreBind(ctx, state, pod, "node-a"); !status.IsSuccess() {
				t.Fatalf("prebind = %v: %s", status.Code(), status.Message())
			}
			leaseID := readCycleData(state).LeaseID
			if tc.commitFirst {
				backend.armUncertainCommit()
			} else {
				backend.armUncertainNoCommit()
			}
			p.Unreserve(ctx, state, pod, "node-a")
			abortKey := transitionRequestIDFor("abort", leaseID)
			if tc.commitFirst {
				if data := readCycleData(state); data != nil {
					t.Fatalf("cycle data after reconciled abort = %+v, want deleted", data)
				}
				if p.direct.lost.Load() {
					t.Fatal("reconciled abort latched authority lost")
				}
				leases := directSnapshot(t, p)
				if len(leases) != 1 || leases[0].State != model.LeaseFailed ||
					leases[0].LastTransitionRequestID != abortKey {
					t.Fatalf("leases after ambiguous abort = %+v", leases)
				}
				return
			}
			data := readCycleData(state)
			if data == nil || data.LeaseID != leaseID || data.AbortRequestID != abortKey {
				t.Fatalf("cycle data after uncommitted abort = %+v, want abort key %q", data, abortKey)
			}
			if p.direct.lost.Load() {
				t.Fatal("confirmed unapplied abort latched authority lost")
			}
			if leases := directSnapshot(t, p); len(leases) != 1 || leases[0].State != model.LeaseActive {
				t.Fatalf("leases after uncommitted abort = %+v, want active lease", leases)
			}
			p.Unreserve(ctx, state, pod, "node-a")
			if data := readCycleData(state); data != nil {
				t.Fatalf("cycle data after abort retry = %+v, want deleted", data)
			}
			leases := directSnapshot(t, p)
			if len(leases) != 1 || leases[0].State != model.LeaseFailed ||
				leases[0].LastTransitionRequestID != abortKey {
				t.Fatalf("leases after abort retry = %+v", leases)
			}
		})
	}
}

func TestDirectCompleteReconcilesAmbiguousCommit(t *testing.T) {
	backend := newFakeDirectBackend()
	p := newDirectTestPlugin(t, backend, nil)
	ctx := context.Background()
	state := newFakeState()
	pod := gpuPod("direct-ambiguous-complete", 1, 1024)
	if status := p.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("reserve = %v: %s", status.Code(), status.Message())
	}
	if status := p.PreBind(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("prebind = %v: %s", status.Code(), status.Message())
	}
	leaseID := readCycleData(state).LeaseID
	backend.armUncertainCommit()
	completed, err := p.CompleteDirectLease(leaseID, "", 2000)
	if err != nil || completed.State != model.LeaseReleased {
		t.Fatalf("complete with ambiguous commit = (%+v, %v)", completed, err)
	}
	if p.direct.lost.Load() {
		t.Fatal("reconciled completion latched authority lost")
	}
	leases := directSnapshot(t, p)
	if len(leases) != 1 || leases[0].State != model.LeaseReleased ||
		leases[0].LastTransitionRequestID != transitionRequestIDFor("complete", leaseID) {
		t.Fatalf("leases after ambiguous complete = %+v", leases)
	}
}

func TestDirectReclaimExpiresIdleLeases(t *testing.T) {
	backend := newFakeDirectBackend()
	p := newDirectTestPlugin(t, backend, nil)
	ctx := context.Background()
	state := newFakeState()
	pod := gpuPod("direct-reclaim", 1, 1024)
	if status := p.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("reserve = %v: %s", status.Code(), status.Message())
	}
	leaseID := readCycleData(state).LeaseID
	expired, err := p.ReclaimDirectLeases(2600, 1000)
	if err != nil || len(expired) != 1 || expired[0].ID != leaseID || expired[0].State != model.LeaseExpired {
		t.Fatalf("first reclaim = (%+v, %v)", expired, err)
	}
	if pending := p.remotePendingLeases(); len(pending) != 0 {
		t.Fatalf("pending overlay after reclaim = %+v, want empty", pending)
	}
	expired, err = p.ReclaimDirectLeases(2700, 1000)
	if err != nil || len(expired) != 0 {
		t.Fatalf("second reclaim = (%+v, %v), want none", expired, err)
	}
	if leases := directSnapshot(t, p); len(leases) != 1 || leases[0].State != model.LeaseExpired {
		t.Fatalf("leases after reclaim = %+v", leases)
	}
}

func TestLocalLeaseHelpersRejectDirectMode(t *testing.T) {
	backend := newFakeDirectBackend()
	p := newDirectTestPlugin(t, backend, nil)
	if leases := p.LocalLeases(); leases != nil {
		t.Fatalf("LocalLeases in direct mode = %+v, want nil", leases)
	}
	if err := p.CompleteLocalLease("lease-1", 1500); !errors.Is(err, ErrRemoteAdmissionLeases) {
		t.Fatalf("CompleteLocalLease in direct mode = %v, want ErrRemoteAdmissionLeases", err)
	}
	if _, err := p.ReclaimLocalLeases(1500, 1000); !errors.Is(err, ErrRemoteAdmissionLeases) {
		t.Fatalf("ReclaimLocalLeases in direct mode = %v, want ErrRemoteAdmissionLeases", err)
	}
}
