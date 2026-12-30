package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	admission "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

type fixedPodSource struct {
	pods []*corev1.Pod
}

func (s fixedPodSource) ListPods(context.Context) ([]*corev1.Pod, error) {
	return s.pods, nil
}

func gateMetricsText(t *testing.T, registry *metrics.Registry) string {
	t.Helper()
	var out strings.Builder
	if err := registry.WritePrometheus(&out); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func annotatedGPUPod(name, uid, leaseID, card, node, resourceVersion string) *corev1.Pod {
	pod := gatedGPUPod(name, uid)
	pod.ResourceVersion = resourceVersion
	pod.Annotations[annotationLeaseID] = leaseID
	pod.Annotations[annotationLeaseCardID] = card
	pod.Annotations[annotationLeaseNode] = node
	return pod
}

func createActiveLease(t *testing.T, fixture *admissionFixture, podID, podUID string, slices int, memoryMiB int64) string {
	t.Helper()
	ctx := context.Background()
	reserved, err := fixture.client.Reserve(ctx, admission.AdmitRequest{
		Pod:       protocol.Pod{ID: podID, PodUID: podUID, Slices: slices, MemoryMiB: memoryMiB},
		Node:      "node-a",
		CardID:    "card-a",
		RequestID: "reserve-" + podUID,
	})
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	leaseID := reserved.Lease.ID
	bound, err := fixture.client.BindWithRequestID(ctx, admission.BindRequest{
		LeaseID:   leaseID,
		PodUID:    podUID,
		RequestID: "bind-" + podUID,
	})
	if err != nil {
		t.Fatalf("Bind: %v", err)
	}
	if bound.Lease.PodUID != podUID {
		t.Fatalf("bound lease = %+v, want pod UID %q", bound.Lease, podUID)
	}
	activated, err := fixture.client.ActivateWithRequestID(ctx, leaseID, "activate-"+podUID)
	if err != nil {
		t.Fatalf("Activate: %v", err)
	}
	if activated.Lease.State != string(model.LeaseActive) {
		t.Fatalf("activated lease = %+v, want active", activated.Lease)
	}
	return leaseID
}

type rewritingAdmissionClient struct {
	inner           admissionClient
	mu              sync.Mutex
	bindCalls       int
	activateCalls   int
	rewriteReserve  func(*admission.LeaseResponse)
	rewriteBind     func(*admission.LeaseResponse)
	rewriteActivate func(*admission.LeaseResponse)
}

func (c *rewritingAdmissionClient) Reserve(ctx context.Context, request admission.AdmitRequest) (admission.LeaseResponse, error) {
	response, err := c.inner.Reserve(ctx, request)
	if err == nil && c.rewriteReserve != nil {
		c.rewriteReserve(&response)
	}
	return response, err
}

func (c *rewritingAdmissionClient) BindWithRequestID(ctx context.Context, request admission.BindRequest) (admission.LeaseResponse, error) {
	c.mu.Lock()
	c.bindCalls++
	c.mu.Unlock()
	response, err := c.inner.BindWithRequestID(ctx, request)
	if err == nil && c.rewriteBind != nil {
		c.rewriteBind(&response)
	}
	return response, err
}

func (c *rewritingAdmissionClient) ActivateWithRequestID(ctx context.Context, leaseID, requestID string) (admission.LeaseResponse, error) {
	c.mu.Lock()
	c.activateCalls++
	c.mu.Unlock()
	response, err := c.inner.ActivateWithRequestID(ctx, leaseID, requestID)
	if err == nil && c.rewriteActivate != nil {
		c.rewriteActivate(&response)
	}
	return response, err
}

func (c *rewritingAdmissionClient) StatusLeases(ctx context.Context) ([]model.Lease, error) {
	return c.inner.StatusLeases(ctx)
}

func (c *rewritingAdmissionClient) counts() (int, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.bindCalls, c.activateCalls
}

func TestGateControllerJSONPatchPreconditions(t *testing.T) {
	fixture := newAdmissionFixture(t)
	pod := gatedGPUPod("gpu-pod", "uid-patch")
	kube := k8sfake.NewSimpleClientset(pod)
	var (
		mu      sync.Mutex
		patches []k8stesting.PatchAction
	)
	kube.PrependReactor("patch", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		patch := action.(k8stesting.PatchAction)
		mu.Lock()
		patches = append(patches, patch)
		mu.Unlock()
		return false, nil, nil
	})
	controller := newFakeController(t, kube, fixture.client, "node-a", "card-a", newTestClock())
	if err := controller.ReconcileOnce(context.Background()); err != nil {
		t.Fatalf("ReconcileOnce: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(patches) != 2 {
		t.Fatalf("pod patch calls = %d, want annotation and gate-removal patches", len(patches))
	}
	for index, patch := range patches {
		if patch.GetPatchType() != types.JSONPatchType {
			t.Fatalf("patch %d type = %q, want JSONPatch", index, patch.GetPatchType())
		}
		var operations []jsonPatchOperation
		if err := json.Unmarshal(patch.GetPatch(), &operations); err != nil {
			t.Fatalf("decode patch %d: %v", index, err)
		}
		if len(operations) < 3 {
			t.Fatalf("patch %d operations = %+v, want test preconditions plus mutation", index, operations)
		}
		if operations[0].Operation != "test" || operations[0].Path != "/metadata/uid" || operations[0].Value != "uid-patch" {
			t.Fatalf("patch %d first precondition = %+v, want uid test", index, operations[0])
		}
		if operations[1].Operation != "test" || operations[1].Path != "/metadata/resourceVersion" || operations[1].Value != "1" {
			t.Fatalf("patch %d second precondition = %+v, want resourceVersion test", index, operations[1])
		}
	}
}

func TestAnnotationPatchPreconditionFailureKeepsGate(t *testing.T) {
	cases := []struct {
		name   string
		stored *corev1.Pod
		stale  *corev1.Pod
	}{
		{
			name: "resourceVersion changed",
			stored: func() *corev1.Pod {
				pod := gatedGPUPod("gpu-pod", "uid-annotate")
				pod.ResourceVersion = "2"
				return pod
			}(),
			stale: func() *corev1.Pod {
				pod := gatedGPUPod("gpu-pod", "uid-annotate")
				pod.ResourceVersion = "1"
				return pod
			}(),
		},
		{
			name:   "UID changed",
			stored: gatedGPUPod("gpu-pod", "uid-store"),
			stale:  gatedGPUPod("gpu-pod", "uid-stale"),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newAdmissionFixture(t)
			kube := k8sfake.NewSimpleClientset(tc.stored)
			controller := newController(kube, fixedPodSource{pods: []*corev1.Pod{tc.stale}}, fixture.client, "node-a", "card-a", 100*time.Millisecond, 400*time.Millisecond)
			controller.namespace = "default"
			controller.now = newTestClock().Now
			if err := controller.ReconcileOnce(context.Background()); err == nil || !strings.Contains(err.Error(), "annotate pod") {
				t.Fatalf("ReconcileOnce error = %v, want annotation precondition failure", err)
			}
			updated, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if !hasSchedulingGate(updated) {
				t.Fatal("annotation precondition failure removed the scheduling gate")
			}
			if updated.Annotations[annotationLeaseID] != "" ||
				updated.Annotations[annotationLeaseCardID] != "" ||
				updated.Annotations[annotationLeaseNode] != "" {
				t.Fatalf("annotation precondition failure partially applied annotations: %v", updated.Annotations)
			}
		})
	}
}

func TestGateRemovalPatchPreconditionFailureKeepsGate(t *testing.T) {
	fixture := newAdmissionFixture(t)
	leaseID := createActiveLease(t, fixture, "default/gpu-pod", "uid-gate-remove", 1, 1024)
	stored := annotatedGPUPod("gpu-pod", "uid-gate-remove", leaseID, "card-a", "node-a", "2")
	kube := k8sfake.NewSimpleClientset(stored)
	stale := stored.DeepCopy()
	stale.ResourceVersion = "1"
	controller := newFakeController(t, kube, fixture.client, "node-a", "card-a", newTestClock())
	request, err := convertPod(stale)
	if err != nil {
		t.Fatal(err)
	}
	if err := controller.removeSchedulingGate(context.Background(), stale, request, leaseID, "node-a", "card-a"); err == nil || !strings.Contains(err.Error(), "remove scheduling gate") {
		t.Fatalf("removeSchedulingGate error = %v, want precondition failure", err)
	}
	updated, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !hasSchedulingGate(updated) {
		t.Fatal("gate removal precondition failure removed the scheduling gate")
	}
}

func TestGateControllerRejectsConflictingLeaseResponseAndLiveState(t *testing.T) {
	t.Run("reserve response conflict stops before bind", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(*admission.LeaseResponse)
			want   string
		}{
			{name: "slices", mutate: func(resp *admission.LeaseResponse) { resp.Lease.Slices = 2 }, want: "slices"},
			{name: "memory", mutate: func(resp *admission.LeaseResponse) { resp.Lease.MemoryMiB = 2048 }, want: "MiB"},
			{name: "pod UID", mutate: func(resp *admission.LeaseResponse) { resp.Lease.PodUID = "uid-other" }, want: "pod UID"},
			{name: "state", mutate: func(resp *admission.LeaseResponse) { resp.Lease.State = string(model.LeaseReleased) }, want: "state"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				fixture := newAdmissionFixture(t)
				pod := gatedGPUPod("gpu-pod", "uid-conflict")
				kube := k8sfake.NewSimpleClientset(pod)
				wrapped := &rewritingAdmissionClient{inner: fixture.client, rewriteReserve: tc.mutate}
				controller := newFakeController(t, kube, wrapped, "node-a", "card-a", newTestClock())
				err := controller.ReconcileOnce(context.Background())
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("ReconcileOnce error = %v, want %q", err, tc.want)
				}
				bindCalls, activateCalls := wrapped.counts()
				if bindCalls != 0 || activateCalls != 0 {
					t.Fatalf("bind calls = %d activate calls = %d, want both 0", bindCalls, activateCalls)
				}
				updated, getErr := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
				if getErr != nil {
					t.Fatal(getErr)
				}
				if !hasSchedulingGate(updated) || updated.Annotations[annotationLeaseID] != "" {
					t.Fatal("conflicting reserve response mutated pod")
				}
			})
		}
	})

	t.Run("bind response conflict stops before activate", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(*admission.LeaseResponse)
			want   string
		}{
			{name: "slices", mutate: func(resp *admission.LeaseResponse) { resp.Lease.Slices = 2 }, want: "slices"},
			{name: "memory", mutate: func(resp *admission.LeaseResponse) { resp.Lease.MemoryMiB = 2048 }, want: "MiB"},
			{name: "pod UID", mutate: func(resp *admission.LeaseResponse) { resp.Lease.PodUID = "uid-other" }, want: "pod UID"},
			{name: "state", mutate: func(resp *admission.LeaseResponse) { resp.Lease.State = string(model.LeaseFailed) }, want: "state"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				fixture := newAdmissionFixture(t)
				pod := gatedGPUPod("gpu-pod", "uid-bind-conflict")
				kube := k8sfake.NewSimpleClientset(pod)
				wrapped := &rewritingAdmissionClient{inner: fixture.client, rewriteBind: tc.mutate}
				controller := newFakeController(t, kube, wrapped, "node-a", "card-a", newTestClock())
				err := controller.ReconcileOnce(context.Background())
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("ReconcileOnce error = %v, want %q", err, tc.want)
				}
				_, activateCalls := wrapped.counts()
				if activateCalls != 0 {
					t.Fatalf("activate calls = %d, want 0", activateCalls)
				}
				updated, getErr := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
				if getErr != nil {
					t.Fatal(getErr)
				}
				if !hasSchedulingGate(updated) || updated.Annotations[annotationLeaseID] != "" {
					t.Fatal("conflicting bind response mutated pod")
				}
			})
		}
	})

	t.Run("activate response conflict blocks annotation and gate removal", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(*admission.LeaseResponse)
			want   string
		}{
			{name: "slices", mutate: func(resp *admission.LeaseResponse) { resp.Lease.Slices = 2 }, want: "slices"},
			{name: "pod UID", mutate: func(resp *admission.LeaseResponse) { resp.Lease.PodUID = "uid-other" }, want: "pod UID"},
			{name: "state", mutate: func(resp *admission.LeaseResponse) { resp.Lease.State = string(model.LeasePending) }, want: "state"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				fixture := newAdmissionFixture(t)
				pod := gatedGPUPod("gpu-pod", "uid-activate-conflict")
				kube := k8sfake.NewSimpleClientset(pod)
				wrapped := &rewritingAdmissionClient{inner: fixture.client, rewriteActivate: tc.mutate}
				controller := newFakeController(t, kube, wrapped, "node-a", "card-a", newTestClock())
				err := controller.ReconcileOnce(context.Background())
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("ReconcileOnce error = %v, want %q", err, tc.want)
				}
				updated, getErr := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
				if getErr != nil {
					t.Fatal(getErr)
				}
				if !hasSchedulingGate(updated) || updated.Annotations[annotationLeaseID] != "" {
					t.Fatal("conflicting activate response annotated pod or removed gate")
				}
			})
		}
	})

	t.Run("annotated live lease conflict blocks gate removal", func(t *testing.T) {
		cases := []struct {
			name        string
			slices      int
			memoryMiB   int64
			leasePodUID string
			want        string
		}{
			{name: "slices", slices: 2, memoryMiB: 1024, leasePodUID: "uid-live", want: "slices"},
			{name: "memory", slices: 1, memoryMiB: 2048, leasePodUID: "uid-live", want: "MiB"},
			{name: "pod UID reuse", slices: 1, memoryMiB: 1024, leasePodUID: "uid-old", want: "pod UID"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				fixture := newAdmissionFixture(t)
				leaseID := createActiveLease(t, fixture, "default/gpu-pod", tc.leasePodUID, tc.slices, tc.memoryMiB)
				pod := annotatedGPUPod("gpu-pod", "uid-live", leaseID, "card-a", "node-a", "1")
				kube := k8sfake.NewSimpleClientset(pod)
				controller := newFakeController(t, kube, fixture.client, "node-a", "card-a", newTestClock())
				err := controller.ReconcileOnce(context.Background())
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("ReconcileOnce error = %v, want %q", err, tc.want)
				}
				updated, getErr := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
				if getErr != nil {
					t.Fatal(getErr)
				}
				if !hasSchedulingGate(updated) {
					t.Fatal("conflicting live lease removed the scheduling gate")
				}
				leases := fixtureLeases(fixture)
				if len(leases) != 1 || leases[0].ID != leaseID || leases[0].PodUID != tc.leasePodUID {
					t.Fatalf("leases after conflict = %+v, want unchanged %q", leases, tc.leasePodUID)
				}
			})
		}
	})

	t.Run("stale annotation to terminal lease fails closed", func(t *testing.T) {
		fixture := newAdmissionFixture(t)
		reserved, err := fixture.client.Reserve(context.Background(), admission.AdmitRequest{
			Pod:       protocol.Pod{ID: "default/gpu-pod", Slices: 1, MemoryMiB: 1024},
			Node:      "node-a",
			CardID:    "card-a",
			RequestID: "reserve-terminated",
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fixture.client.UnreserveWithRequestID(context.Background(), reserved.Lease.ID, "unreserve-terminated"); err != nil {
			t.Fatal(err)
		}
		pod := annotatedGPUPod("gpu-pod", "uid-stale", reserved.Lease.ID, "card-a", "node-a", "1")
		kube := k8sfake.NewSimpleClientset(pod)
		controller := newFakeController(t, kube, fixture.client, "node-a", "card-a", newTestClock())
		if err := controller.ReconcileOnce(context.Background()); err == nil {
			t.Fatal("ReconcileOnce accepted a stale terminal lease annotation")
		}
		updated, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if !hasSchedulingGate(updated) {
			t.Fatal("stale terminal lease annotation removed the scheduling gate")
		}
	})
}

func TestUnscheduledTimeoutDeletesOnlyActiveLeasePodWithPreconditions(t *testing.T) {
	fixture := newAdmissionFixture(t)
	pod := gatedGPUPod("gpu-pod", "uid-timeout")
	kube := k8sfake.NewSimpleClientset(pod)
	var (
		mu          sync.Mutex
		deleteCalls []metav1.DeleteOptions
	)
	kube.PrependReactor("delete", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		deleteCalls = append(deleteCalls, action.(k8stesting.DeleteAction).GetDeleteOptions())
		return false, nil, nil
	})
	controller := newFakeController(t, kube, fixture.client, "node-a", "card-a", nil)
	controller.now = func() time.Time { return time.UnixMilli(*fixture.clock) }
	controller.unscheduledTimeout = time.Second
	if err := controller.ReconcileOnce(context.Background()); err != nil {
		t.Fatalf("enroll ReconcileOnce: %v", err)
	}
	leases := fixtureLeases(fixture)
	if len(leases) != 1 || leases[0].State != model.LeaseActive || leases[0].ActivationMillis != 1500 {
		t.Fatalf("enrolled lease = %+v, want active at 1500", leases)
	}
	updated, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if hasSchedulingGate(updated) || updated.Spec.NodeName != "" {
		t.Fatalf("enrolled pod gates=%v node=%q, want gate removed and unscheduled", updated.Spec.SchedulingGates, updated.Spec.NodeName)
	}

	*fixture.clock = 2499
	if err := controller.ReconcileOnce(context.Background()); err != nil {
		t.Fatalf("ReconcileOnce before timeout: %v", err)
	}
	if _, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{}); err != nil {
		t.Fatalf("pod deleted before unscheduled timeout: %v", err)
	}

	*fixture.clock = 2500
	if err := controller.ReconcileOnce(context.Background()); err != nil {
		t.Fatalf("ReconcileOnce at timeout: %v", err)
	}
	if _, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{}); err == nil {
		t.Fatal("unscheduled Pod with an active lease was not deleted at timeout")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(deleteCalls) != 1 {
		t.Fatalf("delete calls = %d, want 1", len(deleteCalls))
	}
	preconditions := deleteCalls[0].Preconditions
	if preconditions == nil || preconditions.UID == nil || *preconditions.UID != types.UID("uid-timeout") ||
		preconditions.ResourceVersion == nil || *preconditions.ResourceVersion != "1" {
		t.Fatalf("delete preconditions = %+v, want UID and resourceVersion", preconditions)
	}
	leases = fixtureLeases(fixture)
	if len(leases) != 1 || leases[0].State != model.LeaseActive {
		t.Fatalf("lease after timeout delete = %+v, want unchanged active for observer release", leases)
	}
	if text := gateMetricsText(t, controller.registry); !strings.Contains(text, `lease_gate_controller_unscheduled_timeout_total{lease_state="active"} 1`) {
		t.Fatalf("metrics missing active unscheduled timeout:\n%s", text)
	}
}

func TestUnscheduledTimeoutDisabledAndSafeCases(t *testing.T) {
	t.Run("default disabled", func(t *testing.T) {
		fixture := newAdmissionFixture(t)
		pod := gatedGPUPod("gpu-pod", "uid-timeout-off")
		kube := k8sfake.NewSimpleClientset(pod)
		controller := newFakeController(t, kube, fixture.client, "node-a", "card-a", nil)
		controller.now = func() time.Time { return time.UnixMilli(*fixture.clock) }
		if err := controller.ReconcileOnce(context.Background()); err != nil {
			t.Fatal(err)
		}
		*fixture.clock = 100_000
		if err := controller.ReconcileOnce(context.Background()); err != nil {
			t.Fatal(err)
		}
		if _, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{}); err != nil {
			t.Fatalf("default-disabled timeout deleted pod: %v", err)
		}
	})

	t.Run("scheduled pod is not deleted", func(t *testing.T) {
		fixture := newAdmissionFixture(t)
		pod := gatedGPUPod("gpu-pod", "uid-timeout-scheduled")
		kube := k8sfake.NewSimpleClientset(pod)
		controller := newFakeController(t, kube, fixture.client, "node-a", "card-a", nil)
		controller.now = func() time.Time { return time.UnixMilli(*fixture.clock) }
		controller.unscheduledTimeout = time.Second
		if err := controller.ReconcileOnce(context.Background()); err != nil {
			t.Fatal(err)
		}
		updated, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		updated.Spec.NodeName = "node-a"
		if _, err := kube.CoreV1().Pods("default").Update(context.Background(), updated, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
		*fixture.clock = 10_000
		if err := controller.ReconcileOnce(context.Background()); err != nil {
			t.Fatal(err)
		}
		if _, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{}); err != nil {
			t.Fatalf("scheduled pod deleted by unscheduled timeout: %v", err)
		}
	})

	t.Run("gate still present is deleted after timeout", func(t *testing.T) {
		fixture := newAdmissionFixture(t)
		leaseID := createActiveLease(t, fixture, "default/gpu-pod", "uid-timeout-gated", 1, 1024)
		pod := annotatedGPUPod("gpu-pod", "uid-timeout-gated", leaseID, "card-a", "node-a", "1")
		kube := k8sfake.NewSimpleClientset(pod)
		controller := newFakeController(t, kube, fixture.client, "node-a", "card-a", nil)
		controller.now = func() time.Time { return time.UnixMilli(*fixture.clock) }
		controller.unscheduledTimeout = time.Second
		*fixture.clock = 3_000
		if err := controller.ReconcileOnce(context.Background()); err != nil {
			t.Fatalf("ReconcileOnce: %v", err)
		}
		if _, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{}); err == nil {
			t.Fatal("gated unscheduled Pod with an old active lease was not deleted at timeout")
		}
	})

	t.Run("bound pending lease pod is deleted after timeout", func(t *testing.T) {
		fixture := newAdmissionFixture(t)
		reserved, err := fixture.client.Reserve(context.Background(), admission.AdmitRequest{
			Pod:       protocol.Pod{ID: "default/gpu-pod", PodUID: "uid-timeout-pending", Slices: 1, MemoryMiB: 1024},
			Node:      "node-a",
			CardID:    "card-a",
			RequestID: "reserve-pending-timeout",
		})
		if err != nil {
			t.Fatal(err)
		}
		if reserved.Lease.State != string(model.LeasePending) || reserved.Lease.PodUID != "uid-timeout-pending" {
			t.Fatalf("reserved lease = %+v, want bound pending", reserved.Lease)
		}
		pod := annotatedGPUPod("gpu-pod", "uid-timeout-pending", reserved.Lease.ID, "card-a", "node-a", "1")
		pod.Spec.SchedulingGates = nil
		kube := k8sfake.NewSimpleClientset(pod)
		controller := newFakeController(t, kube, fixture.client, "node-a", "card-a", nil)
		controller.now = func() time.Time { return time.UnixMilli(*fixture.clock) }
		controller.unscheduledTimeout = time.Second
		*fixture.clock = 10_000
		if err := controller.ReconcileOnce(context.Background()); err != nil {
			t.Fatalf("ReconcileOnce: %v", err)
		}
		if _, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{}); err == nil {
			t.Fatal("bound pending lease pod was not deleted after unscheduled timeout")
		}
		leases := fixtureLeases(fixture)
		if len(leases) != 1 || leases[0].State != model.LeasePending {
			t.Fatalf("lease after pending timeout delete = %+v, want unchanged pending for observer", leases)
		}
		if text := gateMetricsText(t, controller.registry); !strings.Contains(text, `lease_gate_controller_unscheduled_timeout_total{lease_state="pending"} 1`) {
			t.Fatalf("metrics missing pending unscheduled timeout:\n%s", text)
		}
	})

	t.Run("unbound pending lease pod is refused", func(t *testing.T) {
		fixture := newAdmissionFixture(t)
		reserved, err := fixture.client.Reserve(context.Background(), admission.AdmitRequest{
			Pod:       protocol.Pod{ID: "default/gpu-pod", Slices: 1, MemoryMiB: 1024},
			Node:      "node-a",
			CardID:    "card-a",
			RequestID: "reserve-unbound-pending-timeout",
		})
		if err != nil {
			t.Fatal(err)
		}
		pod := annotatedGPUPod("gpu-pod", "uid-timeout-unbound", reserved.Lease.ID, "card-a", "node-a", "1")
		pod.Spec.SchedulingGates = nil
		kube := k8sfake.NewSimpleClientset(pod)
		controller := newFakeController(t, kube, fixture.client, "node-a", "card-a", nil)
		controller.now = func() time.Time { return time.UnixMilli(*fixture.clock) }
		controller.unscheduledTimeout = time.Second
		*fixture.clock = 10_000
		err = controller.ReconcileOnce(context.Background())
		if err == nil || !strings.Contains(err.Error(), "unscheduled timeout refused") {
			t.Fatalf("ReconcileOnce error = %v, want unbound pending refusal", err)
		}
		if _, getErr := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{}); getErr != nil {
			t.Fatalf("unbound pending lease pod was deleted: %v", getErr)
		}
	})

	t.Run("conflicting active lease is not deleted", func(t *testing.T) {
		fixture := newAdmissionFixture(t)
		leaseID := createActiveLease(t, fixture, "default/gpu-pod", "uid-timeout-conflict", 2, 1024)
		pod := annotatedGPUPod("gpu-pod", "uid-timeout-conflict", leaseID, "card-a", "node-a", "1")
		pod.Spec.SchedulingGates = nil
		kube := k8sfake.NewSimpleClientset(pod)
		controller := newFakeController(t, kube, fixture.client, "node-a", "card-a", nil)
		controller.now = func() time.Time { return time.UnixMilli(*fixture.clock) }
		controller.unscheduledTimeout = time.Second
		*fixture.clock = 10_000
		err := controller.ReconcileOnce(context.Background())
		if err == nil || !strings.Contains(err.Error(), "unscheduled timeout refused") {
			t.Fatalf("ReconcileOnce error = %v, want timeout verification refusal", err)
		}
		if _, getErr := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{}); getErr != nil {
			t.Fatalf("conflicting active lease pod was deleted: %v", getErr)
		}
	})
}

func TestGateControllerReconcileMetricReportsOutcome(t *testing.T) {
	t.Run("ok", func(t *testing.T) {
		fixture := newAdmissionFixture(t)
		pod := gatedGPUPod("gpu-pod", "uid-metric-ok")
		kube := k8sfake.NewSimpleClientset(pod)
		controller := newFakeController(t, kube, fixture.client, "node-a", "card-a", newTestClock())
		if err := controller.ReconcileOnce(context.Background()); err != nil {
			t.Fatalf("ReconcileOnce: %v", err)
		}
		if text := gateMetricsText(t, controller.registry); !strings.Contains(text, `lease_gate_controller_reconcile_total{outcome="ok"} 1`) {
			t.Fatalf("metrics missing ok reconcile:\n%s", text)
		}
	})

	t.Run("error", func(t *testing.T) {
		pod := gatedGPUPod("gpu-pod", "uid-metric-error")
		kube := k8sfake.NewSimpleClientset(pod)
		controller := newFakeController(t, kube, rejectingAdmissionClient{status: http.StatusServiceUnavailable}, "node-a", "card-a", newTestClock())
		if err := controller.ReconcileOnce(context.Background()); err == nil {
			t.Fatal("ReconcileOnce succeeded with a rejecting admission client")
		}
		if text := gateMetricsText(t, controller.registry); !strings.Contains(text, `lease_gate_controller_reconcile_total{outcome="error"} 1`) {
			t.Fatalf("metrics missing error reconcile:\n%s", text)
		}
	})
}
