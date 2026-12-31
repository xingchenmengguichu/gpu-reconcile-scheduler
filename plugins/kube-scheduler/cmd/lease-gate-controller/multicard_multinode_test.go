package main

import (
	"context"
	"strings"
	"testing"

	admission "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	claimpkg "github.com/xingchenmengguichu/gpu-reconcile-scheduler/plugins/kube-scheduler/claim"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestMultiCardControllerMultiNodeAcceptsSelectedNodeAndForwardsZone(t *testing.T) {
	cards := []model.Card{
		{ID: "card-a", Node: "node-b", Form: model.FormTimeSlice, SliceCount: 4, MemoryMiB: 4096, DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096, MeasuredAtMillis: 1000},
	}
	devices := admission.StaticDeviceSource{{PoolID: "node-b", DeviceID: "gpu-0", CardID: "card-a"}}
	fixture := newMultiCardAdmissionFixtureWith(t, cards, devices, map[string]string{"node-b": "zone-b"})
	pod := multiCardEnrolledPod("gpu-pod-node-b", "pod-uid-node-b")
	pod.Spec.NodeSelector = map[string]string{zoneNodeSelectorKey: "zone-b"}
	kube, _ := newMultiCardFakeKube(t, pod)
	controller := newMultiCardControllerAtNode(t, kube, fixture, newTestClock(), "")
	if err := controller.ReconcileOnce(context.Background()); err != nil {
		t.Fatalf("ReconcileOnce: %v", err)
	}
	updated, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod-node-b", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if hasSchedulingGate(updated) {
		t.Fatal("scheduling gate was not removed for selected node-b")
	}
	if updated.Annotations[annotationLeaseNode] != "node-b" || updated.Annotations[annotationLeaseCardID] != "card-a" {
		t.Fatalf("pod annotations = %+v, want node-b/card-a", updated.Annotations)
	}
	claim, err := kube.ResourceV1().ResourceClaims("default").Get(context.Background(),
		claimpkg.DeterministicClaimName("default", "gpu-pod-node-b"), metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get claim: %v", err)
	}
	selector := claim.Spec.Devices.Requests[0].Exactly.Selectors[0].CEL.Expression
	if !strings.Contains(selector, `"node"] == "node-b"`) {
		t.Fatalf("claim selector = %q, want node-b", selector)
	}
	calls := fixture.selectionCalls()
	if len(calls) != 1 || calls[0].Zone != "zone-b" {
		t.Fatalf("selection calls = %+v, want zone-b", calls)
	}
	leases := fixtureLeaseRecords(fixture)
	if len(leases) != 1 || leases[0].Placement.Node != "node-b" || leases[0].Placement.CardID != "card-a" {
		t.Fatalf("leases = %+v, want node-b/card-a", leases)
	}
}

func TestMultiCardControllerConfiguredNodeRejectsOtherSelectedNode(t *testing.T) {
	cards := []model.Card{
		{ID: "card-a", Node: "node-b", Form: model.FormTimeSlice, SliceCount: 4, MemoryMiB: 4096, DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096, MeasuredAtMillis: 1000},
	}
	devices := admission.StaticDeviceSource{{PoolID: "node-b", DeviceID: "gpu-0", CardID: "card-a"}}
	fixture := newMultiCardAdmissionFixtureWith(t, cards, devices, nil)
	pod := multiCardEnrolledPod("gpu-pod-wrong-node", "pod-uid-wrong-node")
	kube, _ := newMultiCardFakeKube(t, pod)
	controller := newMultiCardController(t, kube, fixture, newTestClock())
	if err := controller.ReconcileOnce(context.Background()); err == nil || !strings.Contains(err.Error(), "not \"node-a\"") {
		t.Fatalf("ReconcileOnce error = %v, want node mismatch", err)
	}
	updated, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod-wrong-node", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !hasSchedulingGate(updated) {
		t.Fatal("scheduling gate was removed for wrong-node selection")
	}
}
