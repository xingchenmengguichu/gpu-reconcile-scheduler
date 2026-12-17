//go:build k8s

package etcdadapter

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/kube-scheduler/framework"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/backends/etcd"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	kubescheduler "github.com/xingchenmengguichu/gpu-reconcile-scheduler/plugins/kube-scheduler"
	clientv3 "go.etcd.io/etcd/client/v3"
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
			v1.ResourceName("nvidia.com/gpu"):    *resource.NewQuantity(slices, resource.DecimalSI),
			v1.ResourceName("nvidia.com/gpumem"): *resource.NewQuantity(memoryMiB, resource.DecimalSI),
		}},
	}}
	return pod
}

func testEndpoints(t *testing.T) []string {
	t.Helper()
	raw := os.Getenv("ETCD_ENDPOINT")
	if raw == "" {
		t.Skip("ETCD_ENDPOINT is not set; skipping real etcd adapter integration test")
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

func TestDirectAdapterLifecycleFailoverAndAuthorityAgainstRealEtcd(t *testing.T) {
	endpoints := testEndpoints(t)
	prefix := fmt.Sprintf("adapter-integration-%d", time.Now().UnixNano())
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

	card := model.Card{
		ID: "node-a/card-0", Node: "node-a", SliceCount: 4, MemoryMiB: 4096,
		DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096, MeasuredAtMillis: 1000,
	}
	newBackend := func(holder string, timeout time.Duration, authority string) (*etcd.Backend, error) {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		return etcd.New(ctx, etcd.Config{
			Endpoints: endpoints, Prefix: prefix, Holder: holder, Authority: authority,
			TTL: 2 * time.Second, DialTimeout: 5 * time.Second, OperationTimeout: 5 * time.Second,
		})
	}
	newPlugin := func(backend *etcd.Backend, bound *model.Placement) (*kubescheduler.Plugin, error) {
		return kubescheduler.NewWithDirectConfig(kubescheduler.Config{
			MarginMiB:    0,
			MaxAgeMillis: 1000,
			Cards:        kubescheduler.StaticCardSource{"node-a": {card}},
			Now:          func() time.Time { return time.UnixMilli(1500) },
			BindFunc: func(_ model.Pod, placement model.Placement) error {
				*bound = placement
				return nil
			},
			Direct: &kubescheduler.DirectConfig{Backend: backend, Caller: "adapter"},
		})
	}

	first, err := newBackend("adapter-a", 20*time.Second, etcd.AuthorityAdapter)
	if err != nil {
		t.Fatalf("new adapter-a backend: %v", err)
	}
	var bound model.Placement
	firstPlugin, err := newPlugin(first, &bound)
	if err != nil {
		_ = first.Close()
		t.Fatalf("new direct plugin adapter-a: %v", err)
	}
	ctx := context.Background()
	state := newFakeState()
	pod := gpuPod("etcd-adapter-pod", 1, 1024)
	if _, status := firstPlugin.PreFilter(ctx, state, pod, nil); !status.IsSuccess() {
		t.Fatalf("prefilter = %v: %s", status.Code(), status.Message())
	}
	if status := firstPlugin.Filter(ctx, state, pod, fakeNode("node-a")); !status.IsSuccess() {
		t.Fatalf("filter = %v: %s", status.Code(), status.Message())
	}
	if status := firstPlugin.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("reserve = %v: %s", status.Code(), status.Message())
	}
	if status := firstPlugin.PreBind(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("prebind = %v: %s", status.Code(), status.Message())
	}
	if status := firstPlugin.Bind(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("bind = %v: %s", status.Code(), status.Message())
	}
	if bound.Node != "node-a" || bound.CardID != "node-a/card-0" {
		t.Fatalf("bound placement = %+v", bound)
	}

	// Closing the first leader must rapidly fence its direct plugin.
	if err := first.Close(); err != nil {
		t.Fatalf("close adapter-a backend: %v", err)
	}
	if _, err := firstPlugin.CompleteDirectLease("lease-1", "", 2000); !errors.Is(err, kubescheduler.ErrDirectAuthorityLost) {
		t.Fatalf("CompleteDirectLease after loss = %v, want ErrDirectAuthorityLost", err)
	}

	second, err := newBackend("adapter-b", 30*time.Second, etcd.AuthorityAdapter)
	if err != nil {
		t.Fatalf("new adapter-b backend: %v", err)
	}
	if got := second.Term(); got != 2 {
		_ = second.Close()
		t.Fatalf("adapter-b term = %d, want 2", got)
	}
	var bound2 model.Placement
	secondPlugin, err := newPlugin(second, &bound2)
	if err != nil {
		_ = second.Close()
		t.Fatalf("new direct plugin adapter-b: %v", err)
	}
	completed, err := secondPlugin.CompleteDirectLease("lease-1", "", 2000)
	if err != nil || completed.State != model.LeaseReleased {
		_ = second.Close()
		t.Fatalf("complete lease after failover = (%+v, %v)", completed, err)
	}

	// The prefix is bound to adapter authority; a serve-etcd backend must be
	// rejected even after the adapter leader closes.
	if err := second.Close(); err != nil {
		t.Fatalf("close adapter-b backend: %v", err)
	}
	mixed, err := newBackend("serve-c", 20*time.Second, etcd.AuthorityServe)
	if err == nil {
		_ = mixed.Close()
		t.Fatal("serve authority was accepted on an adapter-bound prefix")
	}
	if !errors.Is(err, lease.ErrFenced) || !strings.Contains(err.Error(), "bound to authority") {
		t.Fatalf("mixed authority error = %v, want ErrFenced bound-to-authority", err)
	}
}
