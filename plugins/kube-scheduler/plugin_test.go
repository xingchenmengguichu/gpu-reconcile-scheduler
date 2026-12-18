//go:build k8s

package kubescheduler

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/kube-scheduler/framework"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

type fakeNodeInfo struct {
	framework.NodeInfo
	node *v1.Node
}

func (f fakeNodeInfo) Node() *v1.Node { return f.node }

func fakeNode(name string) fakeNodeInfo {
	node := &v1.Node{}
	node.Name = name
	return fakeNodeInfo{node: node}
}

type fakeCycleState struct {
	framework.CycleState
	data map[framework.StateKey]framework.StateData
}

func newFakeState() *fakeCycleState {
	return &fakeCycleState{data: map[framework.StateKey]framework.StateData{}}
}

func (f *fakeCycleState) Read(key framework.StateKey) (framework.StateData, error) {
	value, ok := f.data[key]
	if !ok {
		return nil, framework.ErrNotFound
	}
	return value, nil
}

func (f *fakeCycleState) Write(key framework.StateKey, value framework.StateData) {
	f.data[key] = value
}

func (f *fakeCycleState) Delete(key framework.StateKey) { delete(f.data, key) }

func (f *fakeCycleState) Clone() framework.CycleState {
	copied := make(map[framework.StateKey]framework.StateData, len(f.data))
	for key, value := range f.data {
		copied[key] = value
	}
	return &fakeCycleState{data: copied}
}

func gpuPod(name string, slices, memoryMiB int64) *v1.Pod {
	pod := &v1.Pod{}
	pod.Name = name
	pod.Namespace = "default"
	pod.Spec.Containers = []v1.Container{{
		Name: "main",
		Resources: v1.ResourceRequirements{Requests: v1.ResourceList{
			resourceGPU:          *resource.NewQuantity(slices, resource.DecimalSI),
			resourceGPUMemoryMiB: *resource.NewQuantity(memoryMiB, resource.DecimalSI),
		}},
	}}
	return pod
}

func fixedNow(millis int64) func() time.Time {
	return func() time.Time { return time.UnixMilli(millis) }
}

func freshCard() model.Card {
	return model.Card{
		ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096,
		DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096, MeasuredUsedMiB: 0,
		MeasuredAtMillis: 1000,
	}
}

func TestPluginImplementsFrameworkInterfaces(t *testing.T) {
	plugin := New(512)
	var _ framework.PreFilterPlugin = plugin
	var _ framework.FilterPlugin = plugin
	var _ framework.ScorePlugin = plugin
	var _ framework.ScoreExtensions = plugin
	var _ framework.ReservePlugin = plugin
	var _ framework.PreBindPlugin = plugin
	var _ framework.BindPlugin = plugin
	if plugin.Name() != PluginName {
		t.Fatalf("Name() = %q, want %q", plugin.Name(), PluginName)
	}
}

func TestPreFilterValidatesAndCachesPod(t *testing.T) {
	plugin := NewWithConfig(Config{
		MarginMiB:    0,
		MaxAgeMillis: 1000,
		Cards:        StaticCardSource{"node-a": {freshCard()}},
		Now:          fixedNow(1000),
	})
	node := fakeNode("node-a")
	state := newFakeState()
	pod := gpuPod("prefiltered", 1, 1024)
	result, status := plugin.PreFilter(context.Background(), state, pod, []framework.NodeInfo{node})
	if !status.IsSuccess() || result != nil {
		t.Fatalf("prefilter = result %v, status %v: %s", result, status.Code(), status.Message())
	}
	if plugin.PreFilterExtensions() != nil {
		t.Fatal("PreFilterExtensions should be nil without incremental state")
	}
	data, err := state.Read(podStateKey)
	if err != nil {
		t.Fatalf("read cached pod: %v", err)
	}
	cached, ok := data.(*podState)
	if !ok || cached.pod.ID != "default/prefiltered" || cached.pod.Slices != 1 || cached.pod.MemoryMiB != 1024 {
		t.Fatalf("cached pod = %#v", data)
	}
	if status := plugin.Filter(context.Background(), state, pod, node); !status.IsSuccess() {
		t.Fatalf("filter after prefilter = %v: %s", status.Code(), status.Message())
	}

	cpu := &v1.Pod{}
	cpu.Name = "web"
	cpu.Namespace = "default"
	cpuState := newFakeState()
	if _, status := plugin.PreFilter(context.Background(), cpuState, cpu, nil); !status.IsSuccess() {
		t.Fatalf("cpu prefilter = %v: %s", status.Code(), status.Message())
	}
	cpuData, err := cpuState.Read(podStateKey)
	if err != nil {
		t.Fatalf("read cached cpu pod: %v", err)
	}
	if cached, ok := cpuData.(*podState); !ok || cached.pod.Slices != 0 || cached.pod.MemoryMiB != 0 {
		t.Fatalf("cached cpu pod = %#v", cpuData)
	}

	dra := gpuPod("dra", 1, 1024)
	dra.Spec.ResourceClaims = []v1.PodResourceClaim{{Name: "gpu"}}
	draState := newFakeState()
	if _, status := plugin.PreFilter(context.Background(), draState, dra, []framework.NodeInfo{node}); !status.IsSuccess() {
		t.Fatalf("dra prefilter = %v: %s", status.Code(), status.Message())
	}
	draData, err := draState.Read(podStateKey)
	if err != nil {
		t.Fatalf("read cached DRA pod: %v", err)
	}
	if cached, ok := draData.(*podState); !ok || !cached.unmanaged || cached.pod.ID != "" {
		t.Fatalf("cached DRA pod = %#v, want unmanaged marker", draData)
	}
	fractional := gpuPod("fractional", 1, 1024)
	fractional.Spec.Containers[0].Resources.Requests[resourceGPU] = resource.MustParse("500m")
	if _, status := plugin.PreFilter(context.Background(), newFakeState(), fractional, []framework.NodeInfo{node}); status.Code() != framework.UnschedulableAndUnresolvable {
		t.Fatalf("fractional prefilter = %v: %s", status.Code(), status.Message())
	}
}

func TestFromKubePodConversion(t *testing.T) {
	priority := int32(7)
	pod := gpuPod("train", 1, 1024)
	pod.Spec.Priority = &priority
	pod.Annotations = map[string]string{
		"gpu-reconcile/slices":     "2",
		"gpu-reconcile/memory-mib": "2048",
		"gpu-reconcile/sensitive":  "true",
		"gpu-reconcile/tenant":     "team-a",
	}
	got, err := fromKubePod(pod)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != "default/train" || got.Slices != 2 || got.MemoryMiB != 2048 ||
		!got.Sensitive || got.Tenant != "team-a" || got.Priority != 7 {
		t.Fatalf("converted pod = %+v", got)
	}

	pod.Spec.InitContainers = []v1.Container{{
		Name: "init",
		Resources: v1.ResourceRequirements{Requests: v1.ResourceList{
			resourceGPU:          *resource.NewQuantity(3, resource.DecimalSI),
			resourceGPUMemoryMiB: *resource.NewQuantity(4096, resource.DecimalSI),
		}},
	}}
	delete(pod.Annotations, "gpu-reconcile/slices")
	delete(pod.Annotations, "gpu-reconcile/memory-mib")
	got, err = fromKubePod(pod)
	if err != nil {
		t.Fatal(err)
	}
	if got.Slices != 3 || got.MemoryMiB != 4096 {
		t.Fatalf("init maximum not applied: %+v", got)
	}

	fractional := gpuPod("fractional", 1, 1024)
	fractional.Spec.Containers[0].Resources.Requests[resourceGPU] = resource.MustParse("500m")
	if _, err := fromKubePod(fractional); err == nil {
		t.Fatal("fractional GPU request should be rejected")
	}

	dra := gpuPod("dra", 1, 1024)
	dra.Spec.ResourceClaims = []v1.PodResourceClaim{{Name: "gpu"}}
	if _, err := fromKubePod(dra); err == nil || !strings.Contains(err.Error(), "resource claims") {
		t.Fatalf("DRA error = %v", err)
	}
}

func TestFilterAndScoreLifecycle(t *testing.T) {
	plugin := NewWithConfig(Config{
		MarginMiB:    128,
		MaxAgeMillis: 1000,
		Cards:        StaticCardSource{"node-a": {freshCard()}},
		Now:          fixedNow(1000),
	})
	node := fakeNode("node-a")
	pod := gpuPod("train", 1, 1024)

	if status := plugin.Filter(context.Background(), newFakeState(), pod, node); !status.IsSuccess() {
		t.Fatalf("filter status = %v: %s", status.Code(), status.Message())
	}
	score, status := plugin.Score(context.Background(), newFakeState(), pod, node)
	if !status.IsSuccess() {
		t.Fatalf("score status = %v: %s", status.Code(), status.Message())
	}
	if score < 0 || score > framework.MaxNodeScore {
		t.Fatalf("score = %d outside 0..%d", score, framework.MaxNodeScore)
	}

	stale := freshCard()
	stale.Stale = true
	stalePlugin := NewWithConfig(Config{
		MarginMiB:    128,
		MaxAgeMillis: 1000,
		Cards:        StaticCardSource{"node-a": {stale}},
		Now:          fixedNow(1000),
	})
	status = stalePlugin.Filter(context.Background(), newFakeState(), pod, node)
	if status.IsSuccess() || status.Code() != framework.Unschedulable {
		t.Fatalf("stale filter status = %v: %s", status.Code(), status.Message())
	}
	if !strings.Contains(status.Message(), "stale_telemetry") {
		t.Fatalf("stale reason = %q", status.Message())
	}

	noSource := NewWithConfig(Config{MarginMiB: 128, MaxAgeMillis: 1000, Now: fixedNow(1000)})
	if status := noSource.Filter(context.Background(), newFakeState(), pod, node); status.IsSuccess() {
		t.Fatal("GPU pod without card source must fail closed")
	}

	cpu := &v1.Pod{}
	cpu.Name = "web"
	cpu.Namespace = "default"
	if status := noSource.Filter(context.Background(), newFakeState(), cpu, node); !status.IsSuccess() {
		t.Fatalf("CPU pod filter = %v: %s", status.Code(), status.Message())
	}
	if status := noSource.Reserve(context.Background(), newFakeState(), cpu, "node-a"); !status.IsSuccess() {
		t.Fatalf("CPU pod reserve = %v: %s", status.Code(), status.Message())
	}

	dra := gpuPod("dra", 1, 1024)
	dra.Spec.ResourceClaims = []v1.PodResourceClaim{{Name: "gpu"}}
	draState := newFakeState()
	if status := plugin.Filter(context.Background(), draState, dra, node); !status.IsSuccess() {
		t.Fatalf("DRA filter status = %v: %s", status.Code(), status.Message())
	}
	if score, status := plugin.Score(context.Background(), draState, dra, node); !status.IsSuccess() || score != 0 {
		t.Fatalf("DRA score = %d/%v: %s", score, status.Code(), status.Message())
	}
	if status := plugin.Reserve(context.Background(), draState, dra, "node-a"); !status.IsSuccess() {
		t.Fatalf("DRA reserve status = %v: %s", status.Code(), status.Message())
	}
	if data := readCycleData(draState); data != nil {
		t.Fatalf("DRA reserve wrote cycle lease data: %+v", data)
	}
	if leases := plugin.LocalLeases(); len(leases) != 0 {
		t.Fatalf("DRA pod created local leases: %+v", leases)
	}
}

func TestReservePreBindBindUnreserve(t *testing.T) {
	var boundPod model.Pod
	var boundPlacement model.Placement
	plugin := NewWithConfig(Config{
		MarginMiB:    0,
		MaxAgeMillis: 1000,
		Cards:        StaticCardSource{"node-a": {freshCard()}},
		Now:          fixedNow(1000),
		BindFunc: func(pod model.Pod, placement model.Placement) error {
			boundPod, boundPlacement = pod, placement
			return nil
		},
	})
	node := fakeNode("node-a")
	pod := gpuPod("train", 1, 2048)
	state := newFakeState()

	if status := plugin.Reserve(context.Background(), state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("reserve status = %v: %s", status.Code(), status.Message())
	}
	leases := plugin.leases.List()
	if len(leases) != 1 || leases[0].State != model.LeasePending {
		t.Fatalf("leases after reserve = %+v", leases)
	}
	if status := plugin.PreBindPreFlight(context.Background(), state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("prebind preflight = %v: %s", status.Code(), status.Message())
	}
	if status := plugin.PreBind(context.Background(), state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("prebind = %v: %s", status.Code(), status.Message())
	}
	if l, _ := plugin.leases.Get(leases[0].ID); l.State != model.LeaseActive {
		t.Fatalf("lease after prebind = %+v", l)
	}
	if status := plugin.Bind(context.Background(), state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("bind = %v: %s", status.Code(), status.Message())
	}
	if boundPod.ID != "default/train" || boundPlacement.CardID != "card-a" || boundPlacement.Node != "node-a" {
		t.Fatalf("bind callback = pod %+v placement %+v", boundPod, boundPlacement)
	}
	plugin.Unreserve(context.Background(), state, pod, "node-a")
	if l, _ := plugin.leases.Get(leases[0].ID); l.State != model.LeaseFailed {
		t.Fatalf("lease after unreserve abort = %+v", l)
	}
	plugin.Unreserve(context.Background(), state, pod, "node-a")

	// A second reserve sees the first pending reservation in the overlay.
	first := newFakeState()
	second := newFakeState()
	if status := plugin.Reserve(context.Background(), first, gpuPod("first", 1, 2048), "node-a"); !status.IsSuccess() {
		t.Fatalf("first reserve = %v: %s", status.Code(), status.Message())
	}
	if status := plugin.Reserve(context.Background(), second, gpuPod("second", 1, 2048), "node-a"); !status.IsSuccess() {
		t.Fatalf("second reserve should fit after overlay = %v: %s", status.Code(), status.Message())
	}
	if status := plugin.Reserve(context.Background(), newFakeState(), gpuPod("third", 1, 1024), "node-a"); status.Code() != framework.Unschedulable {
		t.Fatalf("third reserve status = %v, want unschedulable: %s", status.Code(), status.Message())
	}

	// Unreserve returns pending capacity for a later larger request.
	rollbackPlugin := NewWithConfig(Config{
		MarginMiB:    0,
		MaxAgeMillis: 1000,
		Cards:        StaticCardSource{"node-a": {freshCard()}},
		Now:          fixedNow(1000),
	})
	rollback := newFakeState()
	pendingPod := gpuPod("pending", 1, 2048)
	if status := rollbackPlugin.Reserve(context.Background(), rollback, pendingPod, "node-a"); !status.IsSuccess() {
		t.Fatalf("rollback reserve = %v: %s", status.Code(), status.Message())
	}
	rollbackPlugin.Unreserve(context.Background(), rollback, pendingPod, "node-a")
	if status := rollbackPlugin.Reserve(context.Background(), newFakeState(), gpuPod("replacement", 1, 3072), "node-a"); !status.IsSuccess() {
		t.Fatalf("reserve after unreserve = %v: %s", status.Code(), status.Message())
	}
	_ = node

	// Bind failure is reported, no bind success is claimed, and the active lease
	// is released immediately instead of waiting for idle reclaim.
	failing := NewWithConfig(Config{
		MarginMiB:    0,
		MaxAgeMillis: 1000,
		Cards:        StaticCardSource{"node-a": {freshCard()}},
		Now:          fixedNow(1000),
		BindFunc:     func(model.Pod, model.Placement) error { return errors.New("api bind failed") },
	})
	bindState := newFakeState()
	bindPod := gpuPod("failing", 1, 1024)
	if status := failing.Reserve(context.Background(), bindState, bindPod, "node-a"); !status.IsSuccess() {
		t.Fatalf("failing reserve = %v: %s", status.Code(), status.Message())
	}
	if status := failing.PreBind(context.Background(), bindState, bindPod, "node-a"); !status.IsSuccess() {
		t.Fatalf("failing prebind = %v: %s", status.Code(), status.Message())
	}
	if status := failing.Bind(context.Background(), bindState, bindPod, "node-a"); status.IsSuccess() {
		t.Fatal("bind failure should be reported as Error")
	}
	failingLeases := failing.leases.List()
	if len(failingLeases) != 1 || failingLeases[0].State != model.LeaseFailed {
		t.Fatalf("lease after failed bind = %+v, want failed", failingLeases)
	}
	failing.Unreserve(context.Background(), bindState, bindPod, "node-a")
}

type toggleCardSource struct {
	cards map[string][]model.Card
	fail  bool
}

func (s *toggleCardSource) NodeCards(nodeName string) ([]model.Card, error) {
	if s.fail {
		return nil, errors.New("telemetry unavailable")
	}
	cards, ok := s.cards[nodeName]
	if !ok {
		return nil, errors.New("no cards")
	}
	return append([]model.Card(nil), cards...), nil
}

func TestUnreserveReleasesLeaseWhenCardSourceFails(t *testing.T) {
	source := &toggleCardSource{cards: map[string][]model.Card{"node-a": {freshCard()}}}
	plugin := NewWithConfig(Config{
		MarginMiB:    0,
		MaxAgeMillis: 1000,
		Cards:        source,
		Now:          fixedNow(1000),
	})
	state := newFakeState()
	pod := gpuPod("reserved", 1, 2048)
	if status := plugin.Reserve(context.Background(), state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("reserve = %v: %s", status.Code(), status.Message())
	}
	leases := plugin.leases.List()
	if len(leases) != 1 || leases[0].State != model.LeasePending {
		t.Fatalf("leases after reserve = %+v", leases)
	}
	source.fail = true
	plugin.Unreserve(context.Background(), state, pod, "node-a")
	if lease, ok := plugin.leases.Get(leases[0].ID); !ok || lease.State != model.LeaseFailed {
		t.Fatalf("lease after unreserve with failing card source = %+v, want failed", lease)
	}
}

func TestPreFilterDoesNotPruneOrRequireCardSource(t *testing.T) {
	plugin := NewWithConfig(Config{MarginMiB: 1, MaxAgeMillis: 1000, Now: fixedNow(1000)})
	state := newFakeState()
	pod := gpuPod("no-prune", 1, 1024)
	result, status := plugin.PreFilter(context.Background(), state, pod, []framework.NodeInfo{fakeNode("node-a"), fakeNode("node-b")})
	if !status.IsSuccess() || result != nil {
		t.Fatalf("prefilter = result %v, status %v: %s", result, status.Code(), status.Message())
	}
	if plugin.PreFilterExtensions() != nil {
		t.Fatal("PreFilterExtensions should remain nil until node pruning and incremental state are designed")
	}
	// Without a CardSource, Filter reports a node-level Unschedulable outcome, not
	// an UnschedulableAndUnresolvable node pruned away at PreFilter time.
	if status := plugin.Filter(context.Background(), state, pod, fakeNode("node-a")); status.Code() != framework.Unschedulable {
		t.Fatalf("filter without card source = %v: %s", status.Code(), status.Message())
	}
}

func TestPreBindWithoutStateAndNormalize(t *testing.T) {
	plugin := New(0)
	state := newFakeState()
	pod := gpuPod("pod", 1, 1024)
	if status := plugin.PreBindPreFlight(context.Background(), state, pod, "node-a"); status.Code() != framework.Skip {
		t.Fatalf("preflight without lease = %v", status.Code())
	}
	if status := plugin.PreBind(context.Background(), state, pod, "node-a"); status.Code() != framework.Skip {
		t.Fatalf("prebind without lease = %v", status.Code())
	}
	if status := plugin.Bind(context.Background(), state, pod, "node-a"); status.Code() != framework.Skip {
		t.Fatalf("bind without BindFunc = %v", status.Code())
	}
	plugin.Unreserve(context.Background(), state, pod, "node-a")

	scores := framework.NodeScoreList{{Name: "a", Score: -5}, {Name: "b", Score: 150}, {Name: "c", Score: 42}}
	if status := plugin.NormalizeScore(context.Background(), state, pod, scores); !status.IsSuccess() {
		t.Fatalf("normalize status = %v", status.Code())
	}
	if scores[0].Score != 0 || scores[1].Score != framework.MaxNodeScore || scores[2].Score != 42 {
		t.Fatalf("normalized scores = %+v", scores)
	}
}

func TestFromKubePodSidecarOverheadAndAnnotationBounds(t *testing.T) {
	always := v1.ContainerRestartPolicyAlways
	pod := gpuPod("sidecar", 1, 1024)
	pod.Spec.InitContainers = []v1.Container{
		{
			Name:          "sidecar",
			RestartPolicy: &always,
			Resources: v1.ResourceRequirements{Requests: v1.ResourceList{
				resourceGPU:          *resource.NewQuantity(1, resource.DecimalSI),
				resourceGPUMemoryMiB: *resource.NewQuantity(1024, resource.DecimalSI),
			}},
		},
		{
			Name: "init",
			Resources: v1.ResourceRequirements{Requests: v1.ResourceList{
				resourceGPU:          *resource.NewQuantity(3, resource.DecimalSI),
				resourceGPUMemoryMiB: *resource.NewQuantity(4096, resource.DecimalSI),
			}},
		},
	}
	pod.Spec.Overhead = v1.ResourceList{
		resourceGPU:          *resource.NewQuantity(1, resource.DecimalSI),
		resourceGPUMemoryMiB: *resource.NewQuantity(512, resource.DecimalSI),
	}
	got, err := fromKubePod(pod)
	if err != nil {
		t.Fatal(err)
	}
	if got.Slices != 5 || got.MemoryMiB != 5632 {
		t.Fatalf("sidecar/overhead conversion = %+v, want slices 5 and memory 5632", got)
	}

	pod.Spec.InitContainers = pod.Spec.InitContainers[:1]
	pod.Spec.Overhead = nil
	got, err = fromKubePod(pod)
	if err != nil {
		t.Fatal(err)
	}
	if got.Slices != 2 || got.MemoryMiB != 2048 {
		t.Fatalf("sidecar conversion = %+v, want slices 2 and memory 2048", got)
	}

	for _, tc := range []struct {
		name       string
		annotation map[string]string
		wantErr    bool
	}{
		{"zero slices", map[string]string{"gpu-reconcile/slices": "0"}, true},
		{"lower slices", map[string]string{"gpu-reconcile/slices": "1"}, true},
		{"zero memory", map[string]string{"gpu-reconcile/memory-mib": "0"}, true},
		{"lower memory", map[string]string{"gpu-reconcile/memory-mib": "1024"}, true},
		{"raising", map[string]string{"gpu-reconcile/slices": "3", "gpu-reconcile/memory-mib": "4096"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			check := gpuPod("annotations", 2, 2048)
			check.Annotations = tc.annotation
			_, err := fromKubePod(check)
			if (err != nil) != tc.wantErr {
				t.Fatalf("fromKubePod error = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

func TestFromKubePodQuantityForms(t *testing.T) {
	for _, tc := range []struct {
		gpu, memory string
		wantSlices  int64
		wantMemory  int64
	}{
		{"1", "1", 1, 1},
		{"1000m", "1.0", 1, 1},
		{"1k", "2k", 1000, 2000},
		{"1Ki", "1Mi", 1024, 1048576},
	} {
		pod := &v1.Pod{}
		pod.Name = "quantity"
		pod.Namespace = "default"
		pod.Spec.Containers = []v1.Container{{
			Name: "main",
			Resources: v1.ResourceRequirements{Requests: v1.ResourceList{
				resourceGPU:          resource.MustParse(tc.gpu),
				resourceGPUMemoryMiB: resource.MustParse(tc.memory),
			}},
		}}
		got, err := fromKubePod(pod)
		if err != nil {
			t.Fatalf("%s/%s: %v", tc.gpu, tc.memory, err)
		}
		if int64(got.Slices) != tc.wantSlices || got.MemoryMiB != tc.wantMemory {
			t.Fatalf("%s/%s = %+v, want %d/%d", tc.gpu, tc.memory, got, tc.wantSlices, tc.wantMemory)
		}
	}
}

func TestFromKubePodQuantityOverflowAndFractionRejected(t *testing.T) {
	for _, raw := range []string{"500m", "-1", "9223372036854775808"} {
		pod := gpuPod("bad-quantity", 1, 1024)
		pod.Spec.Containers[0].Resources.Requests[resourceGPU] = resource.MustParse(raw)
		if _, err := fromKubePod(pod); err == nil {
			t.Errorf("fromKubePod accepted invalid GPU quantity %q", raw)
		}
	}
}

func TestRequestIDForIsBoundedPrintableAndAttemptSpecific(t *testing.T) {
	longCard := strings.Repeat("卡", 200)
	id := requestIDFor("ns/pod", "node-a", longCard, 1234)
	if id == "" || len(id) > 128 {
		t.Fatalf("request id length = %d, want 1..128", len(id))
	}
	for i := 0; i < len(id); i++ {
		if id[i] < 0x21 || id[i] > 0x7e {
			t.Fatalf("request id contains non-printable/non-ASCII byte %q", id[i])
		}
	}
	if id != requestIDFor("ns/pod", "node-a", longCard, 1234) {
		t.Fatal("request id is not deterministic for the same attempt")
	}
	if id == requestIDFor("ns/pod", "node-a", longCard, 1235) {
		t.Fatal("request id reused for a later scheduling timestamp")
	}
}

func TestTransitionRequestIDForIsBoundedPrintableAndKindSpecific(t *testing.T) {
	activate := transitionRequestIDFor("activate", "lease-abc")
	abort := transitionRequestIDFor("abort", "lease-abc")
	for _, id := range []string{activate, abort} {
		if id == "" || len(id) > 128 {
			t.Fatalf("transition request id length = %d, want 1..128", len(id))
		}
		for i := 0; i < len(id); i++ {
			if id[i] < 0x21 || id[i] > 0x7e {
				t.Fatalf("transition request id contains non-printable/non-ASCII byte %q", id[i])
			}
		}
	}
	if activate != transitionRequestIDFor("activate", "lease-abc") || abort != transitionRequestIDFor("abort", "lease-abc") {
		t.Fatal("transition request id is not deterministic for the same lease and kind")
	}
	if activate == abort {
		t.Fatal("activate and abort request ids collide for the same lease")
	}
	if activate == transitionRequestIDFor("activate", "lease-other") {
		t.Fatal("transition request id reused for a different lease")
	}
}

func TestLocalUnreserveRetainsStateWhenLeaseCannotBeAborted(t *testing.T) {
	plugin := NewWithConfig(Config{
		MarginMiB: 0, MaxAgeMillis: 1000,
		Cards: StaticCardSource{"node-a": {freshCard()}},
		Now:   fixedNow(1000),
	})
	state := newFakeState()
	pod := gpuPod("local-abort-fail", 1, 1024)
	if status := plugin.Reserve(context.Background(), state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("reserve = %v: %s", status.Code(), status.Message())
	}
	data := readCycleData(state)
	if status := plugin.PreBind(context.Background(), state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("prebind = %v: %s", status.Code(), status.Message())
	}
	if err := plugin.CompleteLocalLease(data.LeaseID, 1500); err != nil {
		t.Fatalf("CompleteLocalLease: %v", err)
	}
	plugin.Unreserve(context.Background(), state, pod, "node-a")
	retained := readCycleData(state)
	if retained == nil || retained.LeaseID != data.LeaseID {
		t.Fatalf("state after failed local abort = %+v, want lease %s retained", retained, data.LeaseID)
	}
}

func TestLocalReserveIsIdempotentWithinCycle(t *testing.T) {
	plugin := NewWithConfig(Config{
		MarginMiB:    0,
		MaxAgeMillis: 1000,
		Cards:        StaticCardSource{"node-a": {freshCard()}},
		Now:          fixedNow(1000),
	})
	state := newFakeState()
	pod := gpuPod("local-retry", 1, 1024)
	if status := plugin.Reserve(context.Background(), state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("first reserve = %v: %s", status.Code(), status.Message())
	}
	first := readCycleData(state)
	if status := plugin.Reserve(context.Background(), state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("second reserve = %v: %s", status.Code(), status.Message())
	}
	second := readCycleData(state)
	if first == nil || second == nil || first.LeaseID != second.LeaseID {
		t.Fatalf("retry lease ids = %+v / %+v, want the same lease", first, second)
	}
	leases := plugin.LocalLeases()
	if len(leases) != 1 || leases[0].ID != first.LeaseID || leases[0].State != model.LeasePending {
		t.Fatalf("local leases after retry = %+v, want one pending lease", leases)
	}
}

type barrierCardSource struct {
	cards   []model.Card
	want    int
	mu      sync.Mutex
	arrived int
	release chan struct{}
}

func (s *barrierCardSource) NodeCards(string) ([]model.Card, error) {
	s.mu.Lock()
	s.arrived++
	if s.arrived == s.want {
		close(s.release)
	}
	s.mu.Unlock()
	<-s.release
	return append([]model.Card(nil), s.cards...), nil
}

func TestLocalConcurrentReserveSerializesCapacity(t *testing.T) {
	const workers = 8
	cards := []model.Card{{
		ID: "card-a", Node: "node-a", SliceCount: 1, MemoryMiB: 4096,
		DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096, MeasuredUsedMiB: 0,
		MeasuredAtMillis: 1000,
	}}
	source := &barrierCardSource{cards: cards, want: workers, release: make(chan struct{})}
	plugin := NewWithConfig(Config{
		MarginMiB:    0,
		MaxAgeMillis: 1000,
		Cards:        source,
		Now:          fixedNow(1000),
	})
	states := make([]*fakeCycleState, workers)
	pods := make([]*v1.Pod, workers)
	for i := range states {
		states[i] = newFakeState()
		pods[i] = gpuPod(fmt.Sprintf("race-%d", i), 1, 1024)
	}
	statuses := make(chan *framework.Status, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			statuses <- plugin.Reserve(context.Background(), states[i], pods[i], "node-a")
		}(i)
	}
	wg.Wait()
	close(statuses)

	succeeded, unschedulable := 0, 0
	for status := range statuses {
		switch {
		case status.IsSuccess():
			succeeded++
		case status.Code() == framework.Unschedulable:
			unschedulable++
		default:
			t.Fatalf("unexpected reserve status = %v: %s", status.Code(), status.Message())
		}
	}
	if succeeded != 1 || unschedulable != workers-1 {
		t.Fatalf("reserve outcomes = %d success, %d unschedulable; want 1 and %d", succeeded, unschedulable, workers-1)
	}

	leases := plugin.LocalLeases()
	if len(leases) != 1 || leases[0].State != model.LeasePending {
		t.Fatalf("local leases after concurrent reserve = %+v, want exactly one pending lease", leases)
	}
	recorded := 0
	for _, state := range states {
		if data := readCycleData(state); data != nil && data.LeaseID == leases[0].ID {
			recorded++
		}
	}
	if recorded != 1 {
		t.Fatalf("cycle states recording lease %q = %d, want 1", leases[0].ID, recorded)
	}
}

func TestLocalLeaseCompletionAndReclaim(t *testing.T) {
	plugin := NewWithConfig(Config{
		MarginMiB:    0,
		MaxAgeMillis: 1000,
		Cards:        StaticCardSource{"node-a": {freshCard()}},
		Now:          fixedNow(1000),
		BindFunc:     func(model.Pod, model.Placement) error { return nil },
	})
	ctx := context.Background()
	state := newFakeState()
	pod := gpuPod("local-complete", 1, 1024)
	for _, step := range []func() *framework.Status{
		func() *framework.Status { return plugin.Reserve(ctx, state, pod, "node-a") },
		func() *framework.Status { return plugin.PreBind(ctx, state, pod, "node-a") },
		func() *framework.Status { return plugin.Bind(ctx, state, pod, "node-a") },
	} {
		if status := step(); !status.IsSuccess() {
			t.Fatalf("lifecycle step = %v: %s", status.Code(), status.Message())
		}
	}
	data := readCycleData(state)
	if data == nil || data.LeaseID == "" {
		t.Fatal("cycle data missing local lease")
	}
	leases := plugin.LocalLeases()
	if len(leases) != 1 || leases[0].State != model.LeaseActive {
		t.Fatalf("leases after bind = %+v, want one active lease", leases)
	}
	if err := plugin.CompleteLocalLease(data.LeaseID, 1500); err != nil {
		t.Fatalf("CompleteLocalLease: %v", err)
	}
	if l, ok := plugin.leases.Get(data.LeaseID); !ok || l.State != model.LeaseReleased || l.EndMillis != 1500 {
		t.Fatalf("lease after complete = %+v, ok=%v", l, ok)
	}
	if err := plugin.CompleteLocalLease(data.LeaseID, 1600); err != nil {
		t.Fatalf("idempotent CompleteLocalLease: %v", err)
	}
	if err := plugin.CompleteLocalLease("lease-missing", 1600); err == nil {
		t.Fatal("CompleteLocalLease accepted an unknown lease")
	}

	reclaimState := newFakeState()
	reclaimPod := gpuPod("local-reclaim", 1, 1024)
	if status := plugin.Reserve(ctx, reclaimState, reclaimPod, "node-a"); !status.IsSuccess() {
		t.Fatalf("reclaim reserve = %v: %s", status.Code(), status.Message())
	}
	if status := plugin.PreBind(ctx, reclaimState, reclaimPod, "node-a"); !status.IsSuccess() {
		t.Fatalf("reclaim prebind = %v: %s", status.Code(), status.Message())
	}
	expired, err := plugin.ReclaimLocalLeases(5000, 1000)
	if err != nil {
		t.Fatalf("ReclaimLocalLeases: %v", err)
	}
	if len(expired) != 1 || expired[0].State != model.LeaseExpired {
		t.Fatalf("expired leases = %+v, want one expired active lease", expired)
	}
	if _, err := plugin.ReclaimLocalLeases(-1, 0); err == nil {
		t.Fatal("ReclaimLocalLeases accepted a negative timestamp")
	}
	if _, err := plugin.ReclaimLocalLeases(1, -1); err == nil {
		t.Fatal("ReclaimLocalLeases accepted a negative idle duration")
	}
}
