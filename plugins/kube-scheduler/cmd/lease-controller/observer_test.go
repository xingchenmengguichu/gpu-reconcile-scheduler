package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/leaseagent"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/telemetry"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
)

type fakeLiveLeaseReader struct {
	mu     sync.Mutex
	leases []model.Lease
	err    error
	calls  int
}

func (f *fakeLiveLeaseReader) LiveLeases(context.Context, string) ([]model.Lease, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	return append([]model.Lease(nil), f.leases...), nil
}

func (f *fakeLiveLeaseReader) set(leases ...model.Lease) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.leases = append([]model.Lease(nil), leases...)
}

type fakeDeviceReleaseProbe struct {
	mu     sync.Mutex
	values map[string]deviceReleaseSample
	err    error
	loads  int
}

func newFakeDeviceReleaseProbe() *fakeDeviceReleaseProbe {
	return &fakeDeviceReleaseProbe{values: make(map[string]deviceReleaseSample)}
}

func (p *fakeDeviceReleaseProbe) set(cardID, node string, observedAtMillis int64, released bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.values[cardID] = deviceReleaseSample{
		CardID:           cardID,
		Node:             node,
		ObservedAtMillis: observedAtMillis,
		Released:         released,
	}
}

func (p *fakeDeviceReleaseProbe) Load(int64) (deviceReleaseSnapshot, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.loads++
	if p.err != nil {
		return deviceReleaseSnapshot{}, p.err
	}
	snapshot := newDeviceReleaseSnapshot()
	for _, sample := range p.values {
		snapshot.add(sample)
	}
	return snapshot, nil
}

func (p *fakeDeviceReleaseProbe) loadCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.loads
}

func observerPod(uid, leaseID, cardID, node string, phase leaseagent.PodPhase) leaseagent.PodObservation {
	return leaseagent.PodObservation{
		Namespace:   "default",
		Name:        "pod-" + uid,
		UID:         uid,
		NodeName:    node,
		Phase:       phase,
		LeaseID:     leaseID,
		LeaseCardID: cardID,
		LeaseNode:   node,
	}
}

func observerLiveLease(leaseID, uid string, state model.LeaseState) model.Lease {
	record := model.Lease{
		ID:               leaseID,
		PodID:            "default/pod-" + uid,
		PodUID:           uid,
		Placement:        model.Placement{Node: "node-a", CardID: "card-a"},
		State:            state,
		StartMillis:      100,
		LastActiveMillis: 100,
		PodBoundMillis:   100,
		Slices:           1,
		MemoryMiB:        1024,
	}
	if state == model.LeaseActive {
		record.ActivationMillis = 100
	}
	return record
}

func observerAgent(t *testing.T, policy leaseagent.Policy) *leaseagent.Agent {
	t.Helper()
	policy.RequireTerminalEvidence = true
	agent, err := leaseagent.New(policy)
	if err != nil {
		t.Fatal(err)
	}
	return agent
}

func TestObserverReconcileRequiresPodGoneAndIndependentRelease(t *testing.T) {
	live := &fakeLiveLeaseReader{}
	live.set(observerLiveLease("lease-1", "uid-1", model.LeaseActive))
	releases := newFakeDeviceReleaseProbe()
	agent := observerAgent(t, leaseagent.Policy{MissingGraceMillis: 500})
	client := &keyedLeaseClient{}
	registry := metrics.New()
	observer := newObserverReconciler(client, live, releases, agent, registry)
	pod := observerPod("uid-1", "lease-1", "card-a", "node-a", leaseagent.PodRunning)

	if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{pod}, 1_000); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 0 {
		t.Fatalf("running pod calls = %+v, want none", client.calls)
	}

	succeeded := pod
	succeeded.Phase = leaseagent.PodSucceeded
	if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{succeeded}, 1_100); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 0 {
		t.Fatalf("pod-gone without device release calls = %+v, want none", client.calls)
	}
	if text := leaseMetricsText(t, registry); !strings.Contains(text, `reason="device_release_unconfirmed"`) {
		t.Fatalf("metrics missing device release block:\n%s", text)
	}

	// A fresh release sample observed before Pod-gone is not ordered evidence.
	releases.set("card-a", "node-a", 1_050, true)
	if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{succeeded}, 1_200); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 0 {
		t.Fatalf("device release before pod-gone calls = %+v, want none", client.calls)
	}

	releases.set("card-a", "node-a", 1_150, true)
	if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{succeeded}, 1_300); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 1 || client.calls[0].Kind != leaseagent.ActionComplete {
		t.Fatalf("released complete calls = %+v, want one complete", client.calls)
	}
	ev := client.calls[0].Evidence
	if ev == nil || !ev.PodGone || !ev.DeviceReleased || ev.PodGoneAtMillis != 1_100 ||
		ev.DeviceReleasedAtMillis != 1_150 || ev.ObservedAtMillis != 1_150 ||
		ev.LeaseID != "lease-1" || ev.PodUID != "uid-1" || ev.CardID != "card-a" ||
		ev.Node != "node-a" || ev.Reason != "pod_succeeded" {
		t.Fatalf("observer evidence = %+v, want ordered complete identity", ev)
	}
	if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{succeeded}, 1_400); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 1 {
		t.Fatalf("repeated reconcile after completion calls = %+v, want no duplicate", client.calls)
	}
	if releases.loadCount() != 5 {
		t.Fatalf("device release loads = %d, want one per reconcile pass (5)", releases.loadCount())
	}
}

func TestObserverRunningDeletingPodDoesNotRelease(t *testing.T) {
	live := &fakeLiveLeaseReader{}
	live.set(observerLiveLease("lease-1", "uid-1", model.LeaseActive))
	releases := newFakeDeviceReleaseProbe()
	agent := observerAgent(t, leaseagent.Policy{MissingGraceMillis: 500, HeartbeatIntervalMillis: 1_000})
	client := &keyedLeaseClient{}
	registry := metrics.New()
	observer := newObserverReconciler(client, live, releases, agent, registry)
	pod := observerPod("uid-1", "lease-1", "card-a", "node-a", leaseagent.PodRunning)
	pod.Deleting = true

	// A finalizer-stuck terminating Pod remains present across passes even with
	// a fresh release baseline, so it must not release or abort the lease.
	for _, now := range []int64{1_000, 6_000, 12_000} {
		releases.set("card-a", "node-a", now, true)
		if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{pod}, now); err != nil {
			t.Fatal(err)
		}
		if len(client.calls) != 0 {
			t.Fatalf("terminating pod at %d produced calls = %+v, want none", now, client.calls)
		}
		if goneAt := observer.podGoneAt["lease-1"]; goneAt != 0 {
			t.Fatalf("terminating pod recorded pod-gone at %d, want none", goneAt)
		}
	}
	text := leaseMetricsText(t, registry)
	for _, unwanted := range []string{`action="complete"`, `action="abort"`} {
		if strings.Contains(text, unwanted) {
			t.Fatalf("terminating pod produced terminal action metric %q:\n%s", unwanted, text)
		}
	}
}

func TestObserverTerminalPodWithDeletionTimestampReleases(t *testing.T) {
	for _, testCase := range []struct {
		name   string
		phase  leaseagent.PodPhase
		kind   leaseagent.ActionKind
		reason string
	}{
		{"succeeded", leaseagent.PodSucceeded, leaseagent.ActionComplete, "pod_succeeded"},
		{"failed", leaseagent.PodFailed, leaseagent.ActionAbort, "pod_failed"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			live := &fakeLiveLeaseReader{}
			live.set(observerLiveLease("lease-1", "uid-1", model.LeaseActive))
			releases := newFakeDeviceReleaseProbe()
			releases.set("card-a", "node-a", 1_050, true)
			agent := observerAgent(t, leaseagent.Policy{MissingGraceMillis: 500})
			client := &keyedLeaseClient{}
			observer := newObserverReconciler(client, live, releases, agent, metrics.New())
			pod := observerPod("uid-1", "lease-1", "card-a", "node-a", testCase.phase)
			pod.Deleting = true

			if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{pod}, 1_000); err != nil {
				t.Fatal(err)
			}
			if len(client.calls) != 0 {
				t.Fatalf("release sample after current clock calls = %+v, want none", client.calls)
			}
			if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{pod}, 1_100); err != nil {
				t.Fatal(err)
			}
			if len(client.calls) != 1 || client.calls[0].Kind != testCase.kind {
				t.Fatalf("terminal deleting pod calls = %+v, want one %s", client.calls, testCase.kind)
			}
			evidence := client.calls[0].Evidence
			if evidence == nil || !evidence.PodGone || !evidence.DeviceReleased || evidence.PodGoneAtMillis != 1_000 ||
				evidence.DeviceReleasedAtMillis != 1_050 || evidence.ObservedAtMillis != 1_050 ||
				evidence.LeaseID != "lease-1" || evidence.PodUID != "uid-1" || evidence.Reason != testCase.reason {
				t.Fatalf("terminal deleting pod evidence = %+v", evidence)
			}
		})
	}
}

type fakePodGetter struct {
	mu    sync.Mutex
	pods  map[string]*corev1.Pod
	err   error
	calls []string
}

func newFakePodGetter() *fakePodGetter {
	return &fakePodGetter{pods: make(map[string]*corev1.Pod)}
}

func podGetterKey(namespace, name string) string {
	return namespace + "/" + name
}

func (g *fakePodGetter) set(pod *corev1.Pod) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.pods[podGetterKey(pod.Namespace, pod.Name)] = pod.DeepCopy()
}

func (g *fakePodGetter) remove(namespace, name string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.pods, podGetterKey(namespace, name))
}

func (g *fakePodGetter) setError(err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.err = err
}

func (g *fakePodGetter) callCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.calls)
}

func (g *fakePodGetter) GetPod(_ context.Context, namespace, name string) (*corev1.Pod, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = append(g.calls, podGetterKey(namespace, name))
	if g.err != nil {
		return nil, g.err
	}
	pod, ok := g.pods[podGetterKey(namespace, name)]
	if !ok {
		return nil, apierrors.NewNotFound(schema.GroupResource{Resource: "pods"}, name)
	}
	return pod.DeepCopy(), nil
}

func kubePodForObserver(namespace, name, uid string, phase corev1.PodPhase, leaseID string) *corev1.Pod {
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace,
			Name:      name,
			UID:       types.UID(uid),
		},
		Status: corev1.PodStatus{Phase: phase},
	}
	if leaseID != "" {
		pod.Annotations = map[string]string{
			leaseagent.AnnotationLeaseID:     leaseID,
			leaseagent.AnnotationLeaseCardID: "card-a",
			leaseagent.AnnotationLeaseNode:   "node-a",
		}
	}
	return pod
}

func TestObserverDirectLookupConfirmsPodGone(t *testing.T) {
	t.Run("cache miss keeps pod present until API deletion", func(t *testing.T) {
		live := &fakeLiveLeaseReader{}
		live.set(observerLiveLease("lease-1", "uid-1", model.LeaseActive))
		releases := newFakeDeviceReleaseProbe()
		releases.set("card-a", "node-a", 8_500, true)
		agent := observerAgent(t, leaseagent.Policy{MissingGraceMillis: 500})
		client := &keyedLeaseClient{}
		getter := newFakePodGetter()
		getter.set(kubePodForObserver("default", "pod-uid-1", "uid-1", corev1.PodRunning, ""))
		observer := newObserverReconciler(client, live, releases, agent, metrics.New())
		observer.podLookup = getter

		if err := observer.Reconcile(context.Background(), nil, 1_000); err != nil {
			t.Fatal(err)
		}
		if err := observer.Reconcile(context.Background(), nil, 7_000); err != nil {
			t.Fatal(err)
		}
		if len(client.calls) != 0 {
			t.Fatalf("cache miss produced action = %+v, want none", client.calls)
		}
		if getter.callCount() != 2 {
			t.Fatalf("pod lookup calls = %d, want one per pass", getter.callCount())
		}

		getter.remove("default", "pod-uid-1")
		if err := observer.Reconcile(context.Background(), nil, 8_000); err != nil {
			t.Fatal(err)
		}
		if len(client.calls) != 0 {
			t.Fatalf("deleted pod before grace produced action = %+v, want none", client.calls)
		}
		if err := observer.Reconcile(context.Background(), nil, 9_000); err != nil {
			t.Fatal(err)
		}
		if len(client.calls) != 1 || client.calls[0].Kind != leaseagent.ActionAbort ||
			client.calls[0].Evidence == nil {
			t.Fatalf("deleted pod after grace calls = %+v, want one abort with evidence", client.calls)
		}
		ev := client.calls[0].Evidence
		if ev.PodUID != "uid-1" || ev.LeaseID != "lease-1" || ev.PodGoneAtMillis != 8_000 ||
			ev.DeviceReleasedAtMillis != 8_500 || ev.ObservedAtMillis != 8_500 {
			t.Fatalf("direct lookup evidence = %+v, want pod-gone 8000 and release 8500", ev)
		}
	})

	t.Run("pod with deletion timestamp remains present until removed", func(t *testing.T) {
		live := &fakeLiveLeaseReader{}
		live.set(observerLiveLease("lease-deleting", "uid-deleting", model.LeaseActive))
		releases := newFakeDeviceReleaseProbe()
		releases.set("card-a", "node-a", 1_000, true)
		agent := observerAgent(t, leaseagent.Policy{MissingGraceMillis: 500})
		client := &keyedLeaseClient{}
		getter := newFakePodGetter()
		deletionTime := metav1.NewTime(time.UnixMilli(1_000))
		pod := kubePodForObserver("default", "pod-uid-deleting", "uid-deleting", corev1.PodRunning, "")
		pod.DeletionTimestamp = &deletionTime
		getter.set(pod)
		observer := newObserverReconciler(client, live, releases, agent, metrics.New())
		observer.podLookup = getter

		for _, now := range []int64{1_000, 7_000} {
			releases.set("card-a", "node-a", now, true)
			if err := observer.Reconcile(context.Background(), nil, now); err != nil {
				t.Fatal(err)
			}
			if len(client.calls) != 0 {
				t.Fatalf("deleting pod at %d produced calls = %+v, want none", now, client.calls)
			}
			if goneAt := observer.podGoneAt["lease-deleting"]; goneAt != 0 {
				t.Fatalf("deleting api pod recorded pod-gone at %d, want none", goneAt)
			}
		}
		if getter.callCount() != 2 {
			t.Fatalf("pod lookup calls = %d, want one per pass", getter.callCount())
		}

		getter.remove("default", "pod-uid-deleting")
		if err := observer.Reconcile(context.Background(), nil, 8_000); err != nil {
			t.Fatal(err)
		}
		if len(client.calls) != 0 {
			t.Fatalf("removed pod before grace calls = %+v, want none", client.calls)
		}
		releases.set("card-a", "node-a", 8_500, true)
		if err := observer.Reconcile(context.Background(), nil, 9_000); err != nil {
			t.Fatal(err)
		}
		if len(client.calls) != 1 || client.calls[0].Kind != leaseagent.ActionAbort ||
			client.calls[0].Evidence == nil {
			t.Fatalf("removed pod after grace calls = %+v, want one abort with evidence", client.calls)
		}
		evidence := client.calls[0].Evidence
		if evidence.PodUID != "uid-deleting" || evidence.LeaseID != "lease-deleting" ||
			evidence.PodGoneAtMillis != 8_000 || evidence.DeviceReleasedAtMillis != 8_500 {
			t.Fatalf("removed pod evidence = %+v, want pod-gone 8000 and release 8500", evidence)
		}
	})

	t.Run("recreated same name different uid confirms old uid gone", func(t *testing.T) {
		live := &fakeLiveLeaseReader{}
		live.set(observerLiveLease("lease-recreated", "uid-old", model.LeaseActive))
		releases := newFakeDeviceReleaseProbe()
		releases.set("card-a", "node-a", 1_050, true)
		agent := observerAgent(t, leaseagent.Policy{MissingGraceMillis: 500})
		client := &keyedLeaseClient{}
		getter := newFakePodGetter()
		getter.set(kubePodForObserver("default", "pod-uid-old", "uid-new", corev1.PodRunning, ""))
		observer := newObserverReconciler(client, live, releases, agent, nil)
		observer.podLookup = getter

		if err := observer.Reconcile(context.Background(), nil, 1_000); err != nil {
			t.Fatal(err)
		}
		if len(client.calls) != 0 {
			t.Fatalf("recreated pod before grace calls = %+v, want none", client.calls)
		}
		if err := observer.Reconcile(context.Background(), nil, 1_600); err != nil {
			t.Fatal(err)
		}
		if len(client.calls) != 1 || client.calls[0].Kind != leaseagent.ActionAbort ||
			client.calls[0].Evidence == nil {
			t.Fatalf("recreated pod after grace calls = %+v, want abort with evidence", client.calls)
		}
		ev := client.calls[0].Evidence
		if ev.PodUID != "uid-old" || ev.LeaseID != "lease-recreated" ||
			ev.PodGoneAtMillis != 1_000 || ev.DeviceReleasedAtMillis != 1_050 {
			t.Fatalf("recreated pod evidence = %+v, want old UID gone at 1000", ev)
		}
	})

	t.Run("scheduled replacement on lease node blocks old lease release", func(t *testing.T) {
		live := &fakeLiveLeaseReader{}
		live.set(observerLiveLease("lease-replacement", "uid-original", model.LeaseActive))
		releases := newFakeDeviceReleaseProbe()
		releases.set("card-a", "node-a", 1_500, true)
		agent := observerAgent(t, leaseagent.Policy{MissingGraceMillis: 100})
		client := &keyedLeaseClient{}
		registry := metrics.New()
		getter := newFakePodGetter()
		replacement := kubePodForObserver("default", "pod-uid-original", "uid-replacement", corev1.PodRunning, "")
		replacement.Spec.NodeName = "node-a"
		getter.set(replacement)
		observer := newObserverReconciler(client, live, releases, agent, registry)
		observer.podLookup = getter

		if err := observer.Reconcile(context.Background(), nil, 1_000); err != nil {
			t.Fatal(err)
		}
		if err := observer.Reconcile(context.Background(), nil, 2_000); err != nil {
			t.Fatal(err)
		}
		if len(client.calls) != 0 {
			t.Fatalf("replacement on lease node calls = %+v, want none", client.calls)
		}
		if text := leaseMetricsText(t, registry); !strings.Contains(text, `reason="pod_replaced"`) {
			t.Fatalf("metrics missing pod_replaced reason:\n%s", text)
		}
	})

	t.Run("selection finds replacement pod claiming this lease is blocked", func(t *testing.T) {
		live := &fakeLiveLeaseReader{}
		live.set(observerLiveLease("lease-claim", "uid-original", model.LeaseActive))
		releases := newFakeDeviceReleaseProbe()
		releases.set("card-a", "node-a", 1_050, true)
		agent := observerAgent(t, leaseagent.Policy{MissingGraceMillis: 100})
		client := &keyedLeaseClient{}
		registry := metrics.New()
		getter := newFakePodGetter()
		getter.set(kubePodForObserver("default", "pod-uid-original", "uid-replacement", corev1.PodRunning, "lease-claim"))
		observer := newObserverReconciler(client, live, releases, agent, registry)
		observer.podLookup = getter

		if err := observer.Reconcile(context.Background(), nil, 1_000); err != nil {
			t.Fatal(err)
		}
		if err := observer.Reconcile(context.Background(), nil, 2_000); err != nil {
			t.Fatal(err)
		}
		if len(client.calls) != 0 {
			t.Fatalf("replacement lease claimant calls = %+v, want none", client.calls)
		}
		if text := leaseMetricsText(t, registry); !strings.Contains(text, `reason="annotation_conflict"`) {
			t.Fatalf("metrics missing annotation conflict:\n%s", text)
		}
	})

	t.Run("lookup failure fails closed", func(t *testing.T) {
		live := &fakeLiveLeaseReader{}
		live.set(observerLiveLease("lease-error", "uid-error", model.LeaseActive))
		releases := newFakeDeviceReleaseProbe()
		releases.set("card-a", "node-a", 1_050, true)
		agent := observerAgent(t, leaseagent.Policy{MissingGraceMillis: 100})
		client := &keyedLeaseClient{}
		registry := metrics.New()
		getter := newFakePodGetter()
		getter.setError(errors.New("api unavailable"))
		observer := newObserverReconciler(client, live, releases, agent, registry)
		observer.podLookup = getter

		if err := observer.Reconcile(context.Background(), nil, 1_000); err != nil {
			t.Fatal(err)
		}
		if err := observer.Reconcile(context.Background(), nil, 2_000); err != nil {
			t.Fatal(err)
		}
		if len(client.calls) != 0 {
			t.Fatalf("lookup failure calls = %+v, want none", client.calls)
		}
		text := leaseMetricsText(t, registry)
		for _, want := range []string{`operation="pod_lookup"`, `reason="pod_lookup_error"`} {
			if !strings.Contains(text, want) {
				t.Fatalf("metrics missing %q:\n%s", want, text)
			}
		}
	})
}

func TestObserverDirectLookupRejectsIdentityMismatch(t *testing.T) {
	t.Run("observed name conflicts with live lease pod id", func(t *testing.T) {
		live := &fakeLiveLeaseReader{}
		live.set(observerLiveLease("lease-name", "uid-name", model.LeaseActive))
		releases := newFakeDeviceReleaseProbe()
		releases.set("card-a", "node-a", 1_050, true)
		agent := observerAgent(t, leaseagent.Policy{MissingGraceMillis: 100})
		client := &keyedLeaseClient{}
		registry := metrics.New()
		getter := newFakePodGetter()
		observer := newObserverReconciler(client, live, releases, agent, registry)
		observer.podLookup = getter
		mismatch := observerPod("uid-name", "lease-name", "card-a", "node-a", leaseagent.PodSucceeded)
		mismatch.Name = "pod-renamed"
		if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{mismatch}, 1_000); err != nil {
			t.Fatal(err)
		}
		if len(client.calls) != 0 {
			t.Fatalf("identity mismatch calls = %+v, want none", client.calls)
		}
		if getter.callCount() != 0 {
			t.Fatalf("identity mismatch used pod lookup %d times, want 0", getter.callCount())
		}
		if text := leaseMetricsText(t, registry); !strings.Contains(text, `reason="identity_mismatch"`) {
			t.Fatalf("metrics missing identity mismatch:\n%s", text)
		}
	})

	t.Run("lookup result with same uid but wrong name is blocked", func(t *testing.T) {
		live := &fakeLiveLeaseReader{}
		live.set(observerLiveLease("lease-wrong-name", "uid-wrong-name", model.LeaseActive))
		releases := newFakeDeviceReleaseProbe()
		agent := observerAgent(t, leaseagent.Policy{MissingGraceMillis: 100})
		client := &keyedLeaseClient{}
		registry := metrics.New()
		getter := newFakePodGetter()
		getter.set(kubePodForObserver("default", "pod-uid-wrong-name", "uid-wrong-name", corev1.PodRunning, ""))
		observer := newObserverReconciler(client, live, releases, agent, registry)
		observer.podLookup = getter
		// Make the returned object carry a different name than the lookup key.
		getter.mu.Lock()
		getter.pods[podGetterKey("default", "pod-uid-wrong-name")].Name = "pod-other"
		getter.mu.Unlock()
		if err := observer.Reconcile(context.Background(), nil, 1_000); err != nil {
			t.Fatal(err)
		}
		if err := observer.Reconcile(context.Background(), nil, 2_000); err != nil {
			t.Fatal(err)
		}
		if len(client.calls) != 0 {
			t.Fatalf("wrong-name lookup calls = %+v, want none", client.calls)
		}
		if text := leaseMetricsText(t, registry); !strings.Contains(text, `reason="identity_mismatch"`) {
			t.Fatalf("metrics missing identity mismatch:\n%s", text)
		}
	})

	t.Run("annotation claimant with different uid is blocked", func(t *testing.T) {
		live := &fakeLiveLeaseReader{}
		live.set(observerLiveLease("lease-annotation", "uid-owner", model.LeaseActive))
		releases := newFakeDeviceReleaseProbe()
		releases.set("card-a", "node-a", 1_050, true)
		agent := observerAgent(t, leaseagent.Policy{MissingGraceMillis: 100})
		client := &keyedLeaseClient{}
		registry := metrics.New()
		getter := newFakePodGetter()
		getter.set(kubePodForObserver("default", "pod-uid-owner", "uid-owner", corev1.PodRunning, "other-lease"))
		observer := newObserverReconciler(client, live, releases, agent, registry)
		observer.podLookup = getter
		stale := observerPod("uid-other", "lease-annotation", "card-a", "node-a", leaseagent.PodRunning)
		if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{stale}, 1_000); err != nil {
			t.Fatal(err)
		}
		if len(client.calls) != 0 {
			t.Fatalf("annotation claimant calls = %+v, want none", client.calls)
		}
		if text := leaseMetricsText(t, registry); !strings.Contains(text, `reason="annotation_conflict"`) {
			t.Fatalf("metrics missing annotation conflict:\n%s", text)
		}
	})
}

func TestObserverLoadsDeviceReleaseSnapshotOncePerPass(t *testing.T) {
	live := &fakeLiveLeaseReader{}
	second := observerLiveLease("lease-2", "uid-2", model.LeaseActive)
	second.Placement.CardID = "card-b"
	live.set(
		observerLiveLease("lease-1", "uid-1", model.LeaseActive),
		second,
	)
	releases := newFakeDeviceReleaseProbe()
	releases.set("card-a", "node-a", 1_000, true)
	releases.set("card-b", "node-a", 1_000, true)
	agent := observerAgent(t, leaseagent.Policy{MissingGraceMillis: 500})
	client := &keyedLeaseClient{}
	observer := newObserverReconciler(client, live, releases, agent, metrics.New())
	pods := []leaseagent.PodObservation{
		observerPod("uid-1", "lease-1", "card-a", "node-a", leaseagent.PodSucceeded),
		observerPod("uid-2", "lease-2", "card-b", "node-a", leaseagent.PodSucceeded),
	}
	if err := observer.Reconcile(context.Background(), pods, 1_000); err != nil {
		t.Fatal(err)
	}
	if releases.loadCount() != 1 {
		t.Fatalf("device release loads = %d, want 1 per reconcile pass", releases.loadCount())
	}
	if len(client.calls) != 2 {
		t.Fatalf("released calls = %+v, want two completes", client.calls)
	}
}

func TestObserverReconcileMissingPodGraceAndDelayedRelease(t *testing.T) {
	live := &fakeLiveLeaseReader{}
	live.set(observerLiveLease("lease-missing", "uid-missing", model.LeaseActive))
	releases := newFakeDeviceReleaseProbe()
	agent := observerAgent(t, leaseagent.Policy{MissingGraceMillis: 500})
	client := &keyedLeaseClient{}
	observer := newObserverReconciler(client, live, releases, agent, nil)
	pod := observerPod("uid-missing", "lease-missing", "card-a", "node-a", leaseagent.PodRunning)
	if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{pod}, 1_000); err != nil {
		t.Fatal(err)
	}
	if err := observer.Reconcile(context.Background(), nil, 1_100); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 0 {
		t.Fatalf("missing pod during grace calls = %+v, want none", client.calls)
	}
	releases.set("card-a", "node-a", 1_100, true)
	if err := observer.Reconcile(context.Background(), nil, 1_599); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 0 {
		t.Fatalf("missing pod before grace deadline calls = %+v, want none", client.calls)
	}
	if err := observer.Reconcile(context.Background(), nil, 1_600); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 1 || client.calls[0].Kind != leaseagent.ActionAbort ||
		client.calls[0].Evidence == nil || client.calls[0].Evidence.Reason != "pod_missing" {
		t.Fatalf("missing pod after grace calls = %+v, want abort with evidence", client.calls)
	}
	ev := client.calls[0].Evidence
	if ev.PodUID != "uid-missing" || ev.LeaseID != "lease-missing" ||
		ev.PodGoneAtMillis != 1_100 || ev.DeviceReleasedAtMillis != 1_100 || ev.ObservedAtMillis != 1_100 {
		t.Fatalf("missing pod evidence = %+v", ev)
	}
}

func TestObserverReconcileRejectsIncompleteOrMismatchedIdentity(t *testing.T) {
	live := &fakeLiveLeaseReader{}
	nodeMismatchLease := observerLiveLease("lease-node", "uid-node", model.LeaseActive)
	missingPodLease := observerLiveLease("lease-nopod", "uid-nopod", model.LeaseActive)
	missingPodLease.PodUID = ""
	live.set(nodeMismatchLease, missingPodLease)
	releases := newFakeDeviceReleaseProbe()
	releases.set("card-a", "node-a", 1_000, true)
	agent := observerAgent(t, leaseagent.Policy{MissingGraceMillis: 100})
	client := &keyedLeaseClient{}
	registry := metrics.New()
	observer := newObserverReconciler(client, live, releases, agent, registry)

	nodeMismatch := observerPod("uid-node", "lease-node", "card-a", "node-b", leaseagent.PodSucceeded)
	missingPod := observerPod("uid-nopod", "lease-nopod", "card-a", "node-a", leaseagent.PodSucceeded)
	if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{nodeMismatch, missingPod}, 1_000); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 0 {
		t.Fatalf("identity mismatch calls = %+v, want none", client.calls)
	}
	if text := leaseMetricsText(t, registry); !strings.Contains(text, `reason="identity_mismatch"`) {
		t.Fatalf("metrics missing identity mismatch:\n%s", text)
	}
}

func TestObserverAnnotationsAreConsistencyAssertions(t *testing.T) {
	t.Run("lost annotations survive", func(t *testing.T) {
		live := &fakeLiveLeaseReader{}
		live.set(observerLiveLease("lease-lost", "uid-lost", model.LeaseActive))
		releases := newFakeDeviceReleaseProbe()
		releases.set("card-a", "node-a", 1_000, true)
		agent := observerAgent(t, leaseagent.Policy{MissingGraceMillis: 100})
		client := &keyedLeaseClient{}
		observer := newObserverReconciler(client, live, releases, agent, nil)
		pod := observerPod("uid-lost", "", "", "", leaseagent.PodSucceeded)
		pod.NodeName = "node-a"
		if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{pod}, 1_000); err != nil {
			t.Fatal(err)
		}
		if len(client.calls) != 1 || client.calls[0].Kind != leaseagent.ActionComplete ||
			client.calls[0].Evidence == nil || client.calls[0].Evidence.LeaseID != "lease-lost" {
			t.Fatalf("lost annotation calls = %+v, want complete with live lease identity", client.calls)
		}
	})

	t.Run("conflicting annotations block", func(t *testing.T) {
		live := &fakeLiveLeaseReader{}
		live.set(observerLiveLease("lease-conflict", "uid-conflict", model.LeaseActive))
		releases := newFakeDeviceReleaseProbe()
		releases.set("card-a", "node-a", 1_000, true)
		agent := observerAgent(t, leaseagent.Policy{MissingGraceMillis: 100})
		client := &keyedLeaseClient{}
		registry := metrics.New()
		observer := newObserverReconciler(client, live, releases, agent, registry)
		pod := observerPod("uid-conflict", "lease-conflict", "card-b", "node-a", leaseagent.PodSucceeded)
		if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{pod}, 1_000); err != nil {
			t.Fatal(err)
		}
		if len(client.calls) != 0 {
			t.Fatalf("conflicting annotation calls = %+v, want none", client.calls)
		}
		if text := leaseMetricsText(t, registry); !strings.Contains(text, `reason="annotation_conflict"`) {
			t.Fatalf("metrics missing annotation conflict:\n%s", text)
		}
		// Removing the annotations clears the conflict without hiding the lease.
		cleared := observerPod("uid-conflict", "", "", "", leaseagent.PodSucceeded)
		cleared.NodeName = "node-a"
		if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{cleared}, 1_100); err != nil {
			t.Fatal(err)
		}
		if len(client.calls) != 1 || client.calls[0].Kind != leaseagent.ActionComplete {
			t.Fatalf("cleared annotation calls = %+v, want complete", client.calls)
		}
	})

	t.Run("stale annotation on another pod blocks", func(t *testing.T) {
		live := &fakeLiveLeaseReader{}
		live.set(observerLiveLease("lease-claimed", "uid-claimed", model.LeaseActive))
		releases := newFakeDeviceReleaseProbe()
		releases.set("card-a", "node-a", 1_000, true)
		agent := observerAgent(t, leaseagent.Policy{MissingGraceMillis: 100})
		client := &keyedLeaseClient{}
		registry := metrics.New()
		observer := newObserverReconciler(client, live, releases, agent, registry)
		primary := observerPod("uid-claimed", "lease-claimed", "card-a", "node-a", leaseagent.PodSucceeded)
		stale := observerPod("uid-other", "lease-claimed", "card-a", "node-a", leaseagent.PodRunning)
		if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{primary, stale}, 1_000); err != nil {
			t.Fatal(err)
		}
		if len(client.calls) != 0 {
			t.Fatalf("stale claimant calls = %+v, want none", client.calls)
		}
		if text := leaseMetricsText(t, registry); !strings.Contains(text, `reason="annotation_conflict"`) {
			t.Fatalf("metrics missing annotation conflict:\n%s", text)
		}
	})
}

func TestObserverRestartAfterPodDeletionRecoversFromAdmission(t *testing.T) {
	live := &fakeLiveLeaseReader{}
	live.set(observerLiveLease("lease-restart", "uid-restart", model.LeaseActive))
	releases := newFakeDeviceReleaseProbe()
	agent := observerAgent(t, leaseagent.Policy{MissingGraceMillis: 100})
	client := &keyedLeaseClient{}
	observer := newObserverReconciler(client, live, releases, agent, nil)

	// A fresh observer process starts after the Pod is already gone.
	if err := observer.Reconcile(context.Background(), nil, 2_000); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 0 {
		t.Fatalf("restart first pass calls = %+v, want none during grace", client.calls)
	}
	releases.set("card-a", "node-a", 1_900, true)
	if err := observer.Reconcile(context.Background(), nil, 2_200); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 0 {
		t.Fatalf("restart with release sample before pod-gone calls = %+v, want none", client.calls)
	}
	releases.set("card-a", "node-a", 2_050, true)
	if err := observer.Reconcile(context.Background(), nil, 2_300); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 1 || client.calls[0].Kind != leaseagent.ActionAbort {
		t.Fatalf("restart recovery calls = %+v, want one abort", client.calls)
	}
	ev := client.calls[0].Evidence
	if ev == nil || ev.PodGoneAtMillis != 2_000 || ev.DeviceReleasedAtMillis != 2_050 ||
		ev.ObservedAtMillis != 2_050 || ev.LeaseID != "lease-restart" || ev.PodUID != "uid-restart" {
		t.Fatalf("restart evidence = %+v, want pod-gone 2000 and release 2050", ev)
	}
}

func TestObserverNamespaceScopeSkipsUnscopedLeases(t *testing.T) {
	foreign := observerLiveLease("lease-foreign", "uid-foreign", model.LeaseActive)
	foreign.PodID = "other/pod-uid-foreign"
	ambiguous := observerLiveLease("lease-ambiguous", "uid-ambiguous", model.LeaseActive)
	ambiguous.PodID = ""
	live := &fakeLiveLeaseReader{}
	live.set(foreign, ambiguous)
	releases := newFakeDeviceReleaseProbe()
	releases.set("card-a", "node-a", 1_000, true)
	agent := observerAgent(t, leaseagent.Policy{MissingGraceMillis: 100})
	client := &keyedLeaseClient{}
	observer := newObserverReconciler(client, live, releases, agent, nil)
	observer.namespace = "watched"
	for _, now := range []int64{1_000, 1_200, 2_000} {
		if err := observer.Reconcile(context.Background(), nil, now); err != nil {
			t.Fatal(err)
		}
	}
	if len(client.calls) != 0 {
		t.Fatalf("namespace-scoped missing pod calls = %+v, want none", client.calls)
	}
}

func TestObserverRejectsStaleSnapshotSamples(t *testing.T) {
	live := &fakeLiveLeaseReader{}
	live.set(observerLiveLease("lease-snapshot", "uid-snapshot", model.LeaseActive))
	agent := observerAgent(t, leaseagent.Policy{MissingGraceMillis: 100})
	client := &keyedLeaseClient{}
	path := writeObserverSnapshot(t, t.TempDir(), 0, 900)
	source := telemetrySnapshotDeviceReleaseSource{
		Path: path, DeclaredSource: model.DeclaredSourceStaticCapacity, MaxAgeMillis: 100,
	}
	observer := newObserverReconciler(client, live, source, agent, nil)
	pod := observerPod("uid-snapshot", "lease-snapshot", "card-a", "node-a", leaseagent.PodSucceeded)

	if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{pod}, 1_000); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 0 {
		t.Fatalf("release sample before pod-gone calls = %+v, want none", client.calls)
	}
	writeObserverSnapshotInto(t, path, 0, 950)
	if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{pod}, 1_100); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 0 {
		t.Fatalf("release sample before pod-gone calls = %+v, want none", client.calls)
	}
	writeObserverSnapshotInto(t, path, 0, 1_000)
	if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{pod}, 1_200); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 0 {
		t.Fatalf("stale release sample calls = %+v, want none", client.calls)
	}
	writeObserverSnapshotInto(t, path, 0, 1_150)
	if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{pod}, 1_200); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 1 || client.calls[0].Kind != leaseagent.ActionComplete {
		t.Fatalf("fresh ordered release calls = %+v, want one complete", client.calls)
	}
	if ev := client.calls[0].Evidence; ev == nil || ev.PodGoneAtMillis != 1_000 ||
		ev.DeviceReleasedAtMillis != 1_150 || ev.ObservedAtMillis != 1_150 {
		t.Fatalf("snapshot evidence = %+v", ev)
	}
}

func writeObserverSnapshot(t *testing.T, dir string, usedMiB int64, sampledAt int64) string {
	t.Helper()
	path := filepath.Join(dir, "telemetry.json")
	writeObserverSnapshotInto(t, path, usedMiB, sampledAt)
	return path
}

func writeObserverSnapshotInto(t *testing.T, path string, usedMiB int64, sampledAt int64) {
	t.Helper()
	declaredFree := int64(4096)
	snapshot := telemetry.Snapshot{
		SampledAtMillis: sampledAt,
		Cards: []telemetry.Card{{
			ID:                 "card-a",
			Node:               "node-a",
			Form:               string(model.FormTimeSlice),
			SliceCount:         4,
			UsedSlices:         0,
			MeasuredUsedSlices: 0,
			MeasuredSliceKnown: true,
			MemoryMiB:          4096,
			FreeMiB:            4096 - usedMiB,
			UsedMiB:            usedMiB,
			DeclaredFreeMiB:    &declaredFree,
			DeclaredSource:     model.DeclaredSourceStaticCapacity,
			SampledAtMillis:    sampledAt,
		}},
	}
	data, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestObserverRejectsMissingOrMismatchedDeviceReleaseSource(t *testing.T) {
	cases := []struct {
		name           string
		snapshotSource string
		expectedSource string
		want           string
	}{
		{
			name:           "missing snapshot declared source",
			snapshotSource: "",
			expectedSource: model.DeclaredSourceStaticCapacity,
			want:           "declared_source",
		},
		{
			name:           "mismatched snapshot declared source",
			snapshotSource: model.DeclaredSourceStaticCapacity,
			expectedSource: model.DeclaredSourceAllocator,
			want:           "does not match expected",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			live := &fakeLiveLeaseReader{}
			live.set(observerLiveLease("lease-source", "uid-source", model.LeaseActive))
			path := writeDeviceReleaseSnapshotWithSource(t, 0, 0, 1500, tc.snapshotSource)
			source := telemetrySnapshotDeviceReleaseSource{
				Path: path, DeclaredSource: tc.expectedSource, MaxAgeMillis: 1000,
			}
			agent := observerAgent(t, leaseagent.Policy{MissingGraceMillis: 100})
			client := &keyedLeaseClient{}
			registry := metrics.New()
			observer := newObserverReconciler(client, live, source, agent, registry)
			pod := observerPod("uid-source", "lease-source", "card-a", "node-a", leaseagent.PodSucceeded)
			err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{pod}, 2_000)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Reconcile error = %v, want substring %q", err, tc.want)
			}
			if len(client.calls) != 0 {
				t.Fatalf("provenance rejection calls = %+v, want none", client.calls)
			}
			if text := leaseMetricsText(t, registry); !strings.Contains(text, `operation="device_release_snapshot"`) {
				t.Fatalf("metrics missing snapshot load error:\n%s", text)
			}
		})
	}
}

func TestObserverReconcileRetriesSameEvidenceAndDoesNotDoubleSend(t *testing.T) {
	live := &fakeLiveLeaseReader{}
	live.set(observerLiveLease("lease-retry", "uid-retry", model.LeaseActive))
	releases := newFakeDeviceReleaseProbe()
	releases.set("card-a", "node-a", 1_000, true)
	agent := observerAgent(t, leaseagent.Policy{
		MissingGraceMillis: 100, RetryBaseMillis: 100, RetryMaxMillis: 400,
	})
	failing := &retryEvidenceClient{failures: 1}
	observer := newObserverReconciler(failing, live, releases, agent, nil)
	pod := observerPod("uid-retry", "lease-retry", "card-a", "node-a", leaseagent.PodSucceeded)
	if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{pod}, 1_000); err != nil {
		t.Fatal(err)
	}
	if len(failing.calls) != 1 {
		t.Fatalf("first retry calls = %+v, want one", failing.calls)
	}
	first := failing.calls[0]
	if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{pod}, 1_050); err != nil {
		t.Fatal(err)
	}
	if len(failing.calls) != 1 {
		t.Fatalf("retry during backoff calls = %+v, want no new call", failing.calls)
	}
	if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{pod}, 1_100); err != nil {
		t.Fatal(err)
	}
	if len(failing.calls) != 2 {
		t.Fatalf("retry after backoff calls = %+v, want retry", failing.calls)
	}
	second := failing.calls[1]
	if second.Kind != first.Kind || second.LeaseID != first.LeaseID || second.RequestID != first.RequestID ||
		first.Evidence == nil || second.Evidence == nil || *first.Evidence != *second.Evidence {
		t.Fatalf("retry changed action: got %+v, want %+v", second, first)
	}
	if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{pod}, 1_200); err != nil {
		t.Fatal(err)
	}
	if len(failing.calls) != 2 {
		t.Fatalf("reconcile after success calls = %+v, want no duplicate", failing.calls)
	}
}

func TestObserverDeviceReleaseLoadErrorFailsClosed(t *testing.T) {
	live := &fakeLiveLeaseReader{}
	live.set(observerLiveLease("lease-error", "uid-error", model.LeaseActive))
	releases := newFakeDeviceReleaseProbe()
	releases.err = errors.New("snapshot unavailable")
	agent := observerAgent(t, leaseagent.Policy{MissingGraceMillis: 100})
	client := &keyedLeaseClient{}
	registry := metrics.New()
	observer := newObserverReconciler(client, live, releases, agent, registry)
	pod := observerPod("uid-error", "lease-error", "card-a", "node-a", leaseagent.PodSucceeded)
	if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{pod}, 1_000); err == nil ||
		!strings.Contains(err.Error(), "snapshot unavailable") {
		t.Fatalf("load error = %v, want snapshot unavailable", err)
	}
	if len(client.calls) != 0 {
		t.Fatalf("load error calls = %+v, want none", client.calls)
	}
	if text := leaseMetricsText(t, registry); !strings.Contains(text, `operation="device_release_snapshot"`) {
		t.Fatalf("metrics missing snapshot load error:\n%s", text)
	}
}

type retryEvidenceClient struct {
	mu       sync.Mutex
	failures int
	calls    []leaseagent.Action
}

func (c *retryEvidenceClient) record(action leaseagent.Action) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, action)
	if c.failures > 0 {
		c.failures--
		return errors.New("transient admission failure")
	}
	return nil
}

func (c *retryEvidenceClient) CompleteLeaseWithEvidence(_ context.Context, leaseID, requestID string, evidence lease.TerminalEvidence) (model.Lease, error) {
	return model.Lease{}, c.record(leaseagent.Action{
		Kind: leaseagent.ActionComplete, LeaseID: leaseID, RequestID: requestID, Evidence: &evidence,
	})
}

func (c *retryEvidenceClient) AbortLeaseWithEvidence(_ context.Context, leaseID, requestID string, evidence lease.TerminalEvidence) (model.Lease, error) {
	return model.Lease{}, c.record(leaseagent.Action{
		Kind: leaseagent.ActionAbort, LeaseID: leaseID, RequestID: requestID, Evidence: &evidence,
	})
}

func TestObserverBlocksOverlappingLeasesOnCard(t *testing.T) {
	live := &fakeLiveLeaseReader{}
	first := observerLiveLease("lease-a", "uid-a", model.LeaseActive)
	second := observerLiveLease("lease-b", "uid-b", model.LeaseActive)
	live.set(first, second)
	releases := newFakeDeviceReleaseProbe()
	releases.set("card-a", "node-a", 1_000, true)
	agent := observerAgent(t, leaseagent.Policy{MissingGraceMillis: 100})
	client := &keyedLeaseClient{}
	registry := metrics.New()
	observer := newObserverReconciler(client, live, releases, agent, registry)
	pods := []leaseagent.PodObservation{
		observerPod("uid-a", "lease-a", "card-a", "node-a", leaseagent.PodSucceeded),
		observerPod("uid-b", "lease-b", "card-a", "node-a", leaseagent.PodSucceeded),
	}
	if err := observer.Reconcile(context.Background(), pods, 1_000); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 0 {
		t.Fatalf("overlapping lease calls = %+v, want none", client.calls)
	}
	text := leaseMetricsText(t, registry)
	for _, want := range []string{`reason="competing_live_lease"`, `reason="device_release_unconfirmed"`} {
		if !strings.Contains(text, want) {
			t.Fatalf("metrics missing %q:\n%s", want, text)
		}
	}

	// Once only one live lease remains on the card, ordered release evidence is
	// sufficient for that lease.
	live.set(first)
	releases.set("card-a", "node-a", 1_100, true)
	if err := observer.Reconcile(context.Background(), pods[:1], 1_100); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 1 || client.calls[0].Kind != leaseagent.ActionComplete ||
		client.calls[0].LeaseID != "lease-a" {
		t.Fatalf("single remaining lease calls = %+v, want complete for lease-a", client.calls)
	}
}

func TestObserverBlocksBackgroundOccupancyOnCard(t *testing.T) {
	live := &fakeLiveLeaseReader{}
	target := observerLiveLease("lease-target", "uid-target", model.LeaseActive)
	background := observerLiveLease("lease-background", "uid-background", model.LeaseActive)
	live.set(target, background)
	releases := newFakeDeviceReleaseProbe()
	releases.set("card-a", "node-a", 1_000, true)
	agent := observerAgent(t, leaseagent.Policy{MissingGraceMillis: 100})
	client := &keyedLeaseClient{}
	registry := metrics.New()
	observer := newObserverReconciler(client, live, releases, agent, registry)
	pods := []leaseagent.PodObservation{
		observerPod("uid-target", "lease-target", "card-a", "node-a", leaseagent.PodSucceeded),
		observerPod("uid-background", "lease-background", "card-a", "node-a", leaseagent.PodRunning),
	}
	if err := observer.Reconcile(context.Background(), pods, 1_000); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 0 {
		t.Fatalf("background occupancy calls = %+v, want none", client.calls)
	}
	if text := leaseMetricsText(t, registry); !strings.Contains(text, `reason="competing_live_lease"`) {
		t.Fatalf("metrics missing competing live lease reason:\n%s", text)
	}
}

func TestObserverBlocksReallocationBeforeSample(t *testing.T) {
	live := &fakeLiveLeaseReader{}
	first := observerLiveLease("lease-first", "uid-first", model.LeaseActive)
	live.set(first)
	releases := newFakeDeviceReleaseProbe()
	releases.set("card-a", "node-a", 900, true)
	agent := observerAgent(t, leaseagent.Policy{MissingGraceMillis: 100})
	client := &keyedLeaseClient{}
	observer := newObserverReconciler(client, live, releases, agent, nil)
	firstPod := observerPod("uid-first", "lease-first", "card-a", "node-a", leaseagent.PodSucceeded)
	if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{firstPod}, 1_000); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 0 {
		t.Fatalf("pre-reallocation calls = %+v, want none", client.calls)
	}

	// A new live lease occupies the card before the next release sample. The
	// old card-wide baseline sample must not release the first lease.
	second := observerLiveLease("lease-second", "uid-second", model.LeaseActive)
	live.set(first, second)
	releases.set("card-a", "node-a", 1_150, true)
	secondPod := observerPod("uid-second", "lease-second", "card-a", "node-a", leaseagent.PodRunning)
	if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{firstPod, secondPod}, 1_200); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 0 {
		t.Fatalf("reallocated card calls = %+v, want none", client.calls)
	}

	// After the reallocated lease is gone, a sample observed before the
	// single-lease clearance was confirmed is still rejected.
	live.set(first)
	releases.set("card-a", "node-a", 1_250, true)
	if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{firstPod}, 1_300); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 0 {
		t.Fatalf("ample before single-lease clearance calls = %+v, want none", client.calls)
	}

	// A fresh sample after the clearance confirmation releases the first lease
	// using the original Pod-gone time.
	releases.set("card-a", "node-a", 1_300, true)
	if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{firstPod}, 1_300); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 1 || client.calls[0].Kind != leaseagent.ActionComplete {
		t.Fatalf("post-reallocation calls = %+v, want one complete", client.calls)
	}
	evidence := client.calls[0].Evidence
	if evidence == nil || evidence.PodGoneAtMillis != 1_000 || evidence.DeviceReleasedAtMillis != 1_300 ||
		evidence.ObservedAtMillis != 1_300 || evidence.LeaseID != "lease-first" {
		t.Fatalf("post-reallocation evidence = %+v", evidence)
	}
}

func TestObserverBlocksPodNameReuseUntilReplacementGone(t *testing.T) {
	live := &fakeLiveLeaseReader{}
	record := observerLiveLease("lease-reuse", "uid-old", model.LeaseActive)
	live.set(record)
	releases := newFakeDeviceReleaseProbe()
	releases.set("card-a", "node-a", 1_200, true)
	agent := observerAgent(t, leaseagent.Policy{MissingGraceMillis: 100})
	client := &keyedLeaseClient{}
	registry := metrics.New()
	observer := newObserverReconciler(client, live, releases, agent, registry)
	replacement := observerPod("uid-new", "", "", "", leaseagent.PodRunning)
	replacement.Namespace = "default"
	replacement.Name = "pod-uid-old"
	replacement.NodeName = "node-a"
	if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{replacement}, 1_200); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 0 {
		t.Fatalf("replacement pod calls = %+v, want none", client.calls)
	}
	if text := leaseMetricsText(t, registry); !strings.Contains(text, `reason="pod_replaced"`) {
		t.Fatalf("metrics missing pod_replaced reason:\n%s", text)
	}

	// A same-name replacement that is still terminating occupies the card and
	// must keep blocking release.
	replacement.Deleting = true
	releases.set("card-a", "node-a", 1_250, true)
	if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{replacement}, 1_300); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 0 {
		t.Fatalf("terminating replacement pod calls = %+v, want none", client.calls)
	}

	releases.set("card-a", "node-a", 1_350, true)
	if err := observer.Reconcile(context.Background(), nil, 1_400); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 1 || client.calls[0].Kind != leaseagent.ActionAbort {
		t.Fatalf("missing original pod calls = %+v, want one abort", client.calls)
	}
	evidence := client.calls[0].Evidence
	if evidence == nil || evidence.PodGoneAtMillis != 1_200 || evidence.DeviceReleasedAtMillis != 1_350 {
		t.Fatalf("missing original pod evidence = %+v", evidence)
	}
}

func TestObserverIgnoresUnscheduledPodNameReuse(t *testing.T) {
	live := &fakeLiveLeaseReader{}
	record := observerLiveLease("lease-reuse-pending", "uid-old", model.LeaseActive)
	live.set(record)
	releases := newFakeDeviceReleaseProbe()
	releases.set("card-a", "node-a", 1_200, true)
	agent := observerAgent(t, leaseagent.Policy{MissingGraceMillis: 100})
	client := &keyedLeaseClient{}
	registry := metrics.New()
	observer := newObserverReconciler(client, live, releases, agent, registry)
	replacement := observerPod("uid-new", "", "", "", leaseagent.PodPending)
	replacement.Namespace = "default"
	replacement.Name = "pod-uid-old"

	if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{replacement}, 1_200); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 0 {
		t.Fatalf("unscheduled replacement before grace calls = %+v, want none", client.calls)
	}
	if text := leaseMetricsText(t, registry); strings.Contains(text, `reason="pod_replaced"`) {
		t.Fatalf("unscheduled replacement was treated as card occupancy:\n%s", text)
	}

	releases.set("card-a", "node-a", 1_400, true)
	if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{replacement}, 1_400); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 1 || client.calls[0].Kind != leaseagent.ActionAbort {
		t.Fatalf("unscheduled replacement calls = %+v, want one abort", client.calls)
	}
	evidence := client.calls[0].Evidence
	if evidence == nil || evidence.PodGoneAtMillis != 1_200 || evidence.DeviceReleasedAtMillis != 1_400 {
		t.Fatalf("unscheduled replacement evidence = %+v", evidence)
	}
}
