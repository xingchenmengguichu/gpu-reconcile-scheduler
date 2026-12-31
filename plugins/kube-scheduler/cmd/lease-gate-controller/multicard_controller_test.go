package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	admission "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	claimpkg "github.com/xingchenmengguichu/gpu-reconcile-scheduler/plugins/kube-scheduler/claim"
	corev1 "k8s.io/api/core/v1"
	resourceapi "k8s.io/api/resource/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	k8stesting "k8s.io/client-go/testing"
)

func TestMultiCardControllerReservesCreatesExactClaimBindsActivatesAndRemovesGate(t *testing.T) {
	fixture := newMultiCardAdmissionFixture(t)
	pod := multiCardEnrolledPod("gpu-pod", "pod-uid-1")
	kube, recorder := newMultiCardFakeKube(t, pod)
	controller := newMultiCardController(t, kube, fixture, newTestClock())
	if err := controller.ReconcileOnce(context.Background()); err != nil {
		t.Fatalf("ReconcileOnce: %v", err)
	}
	updated, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if hasSchedulingGate(updated) {
		t.Fatal("scheduling gate was not removed after activation")
	}
	leaseID := updated.Annotations[annotationLeaseID]
	if leaseID == "" || updated.Annotations[annotationLeaseCardID] == "" || updated.Annotations[annotationLeaseNode] != testMultiCardNode {
		t.Fatalf("pod lease annotations = %+v", updated.Annotations)
	}
	claimName := claimpkg.DeterministicClaimName("default", "gpu-pod")
	claim, err := kube.ResourceV1().ResourceClaims("default").Get(context.Background(), claimName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get resource claim: %v", err)
	}
	if claim.Name != claimName || claim.Namespace != "default" || claim.UID == "" {
		t.Fatalf("claim = %+v", claim.ObjectMeta)
	}
	if claim.Status.Allocation != nil {
		t.Fatal("claim unexpectedly has an allocation while gated; controller must not wait for allocationResult")
	}
	if len(claim.Spec.Devices.Requests) != 1 || claim.Spec.Devices.Requests[0].Exactly == nil ||
		len(claim.Spec.Devices.Requests[0].Exactly.Selectors) != 1 {
		t.Fatalf("claim requests = %+v", claim.Spec.Devices.Requests)
	}
	selector := claim.Spec.Devices.Requests[0].Exactly.Selectors[0].CEL.Expression
	for _, want := range []string{
		`device.driver == "dra.gpu-reconcile.io"`,
		`device.attributes["gpu-reconcile.io"]["node"] == "node-a"`,
		`device.attributes["gpu-reconcile.io"]["card_id"]`,
		`device.attributes["gpu-reconcile.io"]["device_id"]`,
	} {
		mustContain(t, selector, want)
	}
	allocationID := multiCardAllocationID(pod)
	if claim.Annotations[claimpkg.AnnotationAllocationID] != allocationID ||
		claim.Annotations[claimpkg.AnnotationLeaseID] != leaseID ||
		claim.Annotations[claimAnnotationPodUID] != "pod-uid-1" ||
		claim.Annotations[claimAnnotationPodName] != "gpu-pod" ||
		claim.Annotations[claimAnnotationMode] != multiCardModeValue ||
		claim.Annotations[claimpkg.AnnotationRequestedSlices] != "1" ||
		claim.Annotations[claimpkg.AnnotationRequestedMemoryMiB] != "1024" {
		t.Fatalf("claim annotations = %+v", claim.Annotations)
	}
	leases := fixtureLeaseRecords(fixture)
	if len(leases) != 1 {
		t.Fatalf("leases = %+v, want 1", leases)
	}
	record := leases[0]
	if record.ID != leaseID || record.State != model.LeaseActive || record.PodUID != "pod-uid-1" ||
		record.PodID != "default/gpu-pod" || record.ClaimUID != string(claim.UID) ||
		record.ClaimID != "default/"+claimName || record.AllocationID != allocationID ||
		record.Source != multiCardSelectionSource || record.Placement.Node != testMultiCardNode ||
		record.Placement.CardID != updated.Annotations[annotationLeaseCardID] || record.DeviceID == "" {
		t.Fatalf("lease = %+v", record)
	}
	calls := fixture.selectionCalls()
	if len(calls) != 1 {
		t.Fatalf("selection calls = %+v, want 1", calls)
	}
	wantRequestID := multiCardSelectionRequestID(allocationID, "default/"+claimName)
	if calls[0].Pod.ID != "default/gpu-pod" || calls[0].Pod.Slices != 1 || calls[0].Pod.MemoryMiB != 1024 ||
		calls[0].ClaimID != "default/"+claimName || calls[0].AllocationID != allocationID ||
		calls[0].RequestID != wantRequestID || calls[0].Source != multiCardSelectionSource {
		t.Fatalf("selection request = %+v", calls[0])
	}
	if recorder.createCount() != 1 {
		t.Fatalf("claim create count = %d, want 1", recorder.createCount())
	}
	if len(recorder.deleteRecords()) != 0 {
		t.Fatalf("unexpected claim deletes: %+v", recorder.deleteRecords())
	}
}

func TestMultiCardControllerSecondPodUsesOtherCardAndThirdStaysGated(t *testing.T) {
	fixture := newMultiCardAdmissionFixture(t)
	kube, recorder := newMultiCardFakeKube(t, multiCardEnrolledPod("pod-1", "uid-1"), multiCardEnrolledPod("pod-2", "uid-2"))
	controller := newMultiCardController(t, kube, fixture, newTestClock())
	if err := controller.ReconcileOnce(context.Background()); err != nil {
		t.Fatalf("first ReconcileOnce: %v", err)
	}
	leases := fixtureLeaseRecords(fixture)
	if len(leases) != 2 {
		t.Fatalf("leases = %+v, want 2", leases)
	}
	if leases[0].Placement.CardID == leases[1].Placement.CardID || leases[0].DeviceID == leases[1].DeviceID {
		t.Fatalf("two pods selected the same card/device: %+v", leases)
	}
	if leases[0].State != model.LeaseActive || leases[1].State != model.LeaseActive {
		t.Fatalf("leases = %+v, want both active", leases)
	}
	third := multiCardEnrolledPod("pod-3", "uid-3")
	if _, err := kube.CoreV1().Pods("default").Create(context.Background(), third, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := controller.ReconcileOnce(context.Background()); err == nil {
		t.Fatal("third pod reconcile unexpectedly succeeded with both cards occupied")
	}
	updated, err := kube.CoreV1().Pods("default").Get(context.Background(), "pod-3", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !hasSchedulingGate(updated) {
		t.Fatal("third pod gate was removed without a card")
	}
	claimName := claimpkg.DeterministicClaimName("default", "pod-3")
	if _, err := kube.ResourceV1().ResourceClaims("default").Get(context.Background(), claimName, metav1.GetOptions{}); err == nil {
		t.Fatal("third pod claim exists without a selected card")
	}
	if len(fixtureLeaseRecords(fixture)) != 2 {
		t.Fatalf("leases after third pod = %+v, want 2", fixtureLeaseRecords(fixture))
	}
	if recorder.createCount() != 2 {
		t.Fatalf("claim create count = %d, want 2", recorder.createCount())
	}
}

func TestMultiCardControllerRepeatedReconcileDoesNotDuplicateLeaseOrClaim(t *testing.T) {
	t.Run("annotated pod", func(t *testing.T) {
		fixture := newMultiCardAdmissionFixture(t)
		pod := multiCardEnrolledPod("gpu-pod", "uid-repeat")
		kube, recorder := newMultiCardFakeKube(t, pod)
		clock := newTestClock()
		controller := newMultiCardController(t, kube, fixture, clock)
		if err := controller.ReconcileOnce(context.Background()); err != nil {
			t.Fatalf("first ReconcileOnce: %v", err)
		}
		updated, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		updated.Spec.SchedulingGates = []corev1.PodSchedulingGate{{Name: schedulingGateName}}
		if _, err := kube.CoreV1().Pods("default").Update(context.Background(), updated, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
		if err := controller.ReconcileOnce(context.Background()); err != nil {
			t.Fatalf("second ReconcileOnce: %v", err)
		}
		updated, err = kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if hasSchedulingGate(updated) {
			t.Fatal("gate was not removed on the annotated retry")
		}
		if len(fixture.selectionCalls()) != 1 {
			t.Fatalf("selection calls = %d, want 1", len(fixture.selectionCalls()))
		}
		if len(fixtureLeaseRecords(fixture)) != 1 || recorder.createCount() != 1 {
			t.Fatalf("leases=%d creates=%d, want 1/1", len(fixtureLeaseRecords(fixture)), recorder.createCount())
		}
	})

	t.Run("lost lease annotations after activation", func(t *testing.T) {
		fixture := newMultiCardAdmissionFixture(t)
		pod := multiCardEnrolledPod("gpu-pod", "uid-lost-annotations")
		kube, _ := newMultiCardFakeKube(t, pod)
		clock := newTestClock()
		controller := newMultiCardController(t, kube, fixture, clock)
		if err := controller.ReconcileOnce(context.Background()); err != nil {
			t.Fatalf("first ReconcileOnce: %v", err)
		}
		updated, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		delete(updated.Annotations, annotationLeaseID)
		delete(updated.Annotations, annotationLeaseCardID)
		delete(updated.Annotations, annotationLeaseNode)
		updated.Spec.SchedulingGates = []corev1.PodSchedulingGate{{Name: schedulingGateName}}
		if _, err := kube.CoreV1().Pods("default").Update(context.Background(), updated, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
		if err := controller.ReconcileOnce(context.Background()); err != nil {
			t.Fatalf("second ReconcileOnce: %v", err)
		}
		updated, err = kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if hasSchedulingGate(updated) {
			t.Fatal("gate was not removed after adopting the existing lease")
		}
		claims, err := kube.ResourceV1().ResourceClaims("default").List(context.Background(), metav1.ListOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if len(claims.Items) != 1 || len(fixtureLeaseRecords(fixture)) != 1 {
			t.Fatalf("claims=%d leases=%d, want 1/1", len(claims.Items), len(fixtureLeaseRecords(fixture)))
		}
		if len(fixture.selectionCalls()) != 2 {
			t.Fatalf("selection calls = %d, want 2 idempotent calls", len(fixture.selectionCalls()))
		}
		if fixture.selectionCalls()[0].RequestID != fixture.selectionCalls()[1].RequestID {
			t.Fatalf("selection request IDs differed: %+v", fixture.selectionCalls())
		}
	})
}

func TestMultiCardControllerClaimCreateFailureAbortsUnboundLeaseAndRetries(t *testing.T) {
	fixture := newMultiCardAdmissionFixture(t)
	pod := multiCardEnrolledPod("gpu-pod", "uid-create-fail")
	kube, _ := newMultiCardFakeKube(t, pod)
	failed := false
	kube.PrependReactor("create", "resourceclaims", func(k8stesting.Action) (bool, runtime.Object, error) {
		if failed {
			return false, nil, nil
		}
		failed = true
		return true, nil, apierrors.NewInternalError(errors.New("injected claim create failure"))
	})
	clock := newTestClock()
	controller := newMultiCardController(t, kube, fixture, clock)
	if err := controller.ReconcileOnce(context.Background()); err == nil {
		t.Fatal("reconcile unexpectedly succeeded after claim create failure")
	}
	updated, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !hasSchedulingGate(updated) {
		t.Fatal("gate was removed after claim create failure")
	}
	claimName := claimpkg.DeterministicClaimName("default", "gpu-pod")
	if _, err := kube.ResourceV1().ResourceClaims("default").Get(context.Background(), claimName, metav1.GetOptions{}); err == nil {
		t.Fatal("claim exists after failed create")
	}
	leases := fixtureLeaseRecords(fixture)
	if len(leases) != 1 || leases[0].State != model.LeaseFailed {
		// A pending selection lease with no bound ClaimUID or PodUID is only a
		// reservation, so the owner may abort it before creating a claim.
		t.Fatalf("leases after create failure = %+v, want one failed lease", leases)
	}
	failedLeaseID := leases[0].ID
	clock.Advance(time.Second)
	if err := controller.ReconcileOnce(context.Background()); err != nil {
		t.Fatalf("retry ReconcileOnce: %v", err)
	}
	updated, err = kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if hasSchedulingGate(updated) {
		t.Fatal("gate was not removed after retry")
	}
	leases = fixtureLeaseRecords(fixture)
	var activeLeaseID string
	for _, lease := range leases {
		if lease.State == model.LeaseActive {
			activeLeaseID = lease.ID
		}
	}
	if activeLeaseID == "" || activeLeaseID == failedLeaseID || len(leases) != 2 {
		t.Fatalf("leases after retry = %+v, want one failed and one new active lease", leases)
	}
	if _, err := kube.ResourceV1().ResourceClaims("default").Get(context.Background(), claimName, metav1.GetOptions{}); err != nil {
		t.Fatalf("claim missing after retry: %v", err)
	}
}

func TestMultiCardControllerExistingClaimMismatchFailsClosed(t *testing.T) {
	fixture := newMultiCardAdmissionFixture(t)
	pod := multiCardEnrolledPod("gpu-pod", "uid-mismatch")
	claimName := claimpkg.DeterministicClaimName("default", "gpu-pod")
	other, err := claimpkg.BuildResourceClaim(claimpkg.Target{
		DriverName: "dra.gpu-reconcile.io", DeviceClassName: "gpu-reconcile",
		Namespace: "default", ClaimName: claimName, PodName: "gpu-pod",
		Node: testMultiCardNode, PoolID: testMultiCardNode, CardID: "card-a", DeviceID: "gpu-0",
		AllocationID: "other-allocation", LeaseID: "other-lease", RequestedSlices: 1, RequestedMemoryMiB: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	other.Annotations[claimAnnotationPodUID] = "other-pod-uid"
	other.Annotations[claimAnnotationPodName] = "gpu-pod"
	other.Annotations[claimAnnotationMode] = multiCardModeValue
	other.UID = types.UID("existing-claim-uid")
	kube, recorder := newMultiCardFakeKube(t, pod, other)
	controller := newMultiCardController(t, kube, fixture, newTestClock())
	if err := controller.ReconcileOnce(context.Background()); err == nil {
		t.Fatal("reconcile unexpectedly adopted a mismatched existing claim")
	}
	updated, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !hasSchedulingGate(updated) {
		t.Fatal("gate was removed despite claim mismatch")
	}
	existing, err := kube.ResourceV1().ResourceClaims("default").Get(context.Background(), claimName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("existing mismatched claim was deleted: %v", err)
	}
	if existing.UID != "existing-claim-uid" {
		t.Fatalf("existing claim UID = %q, want unchanged", existing.UID)
	}
	if len(recorder.deleteRecords()) != 0 {
		t.Fatalf("unexpected claim deletes: %+v", recorder.deleteRecords())
	}
	leases := fixtureLeaseRecords(fixture)
	if len(leases) != 1 || leases[0].State != model.LeaseFailed {
		t.Fatalf("leases = %+v, want one failed unbound lease after claim mismatch", leases)
	}
}

func TestMultiCardControllerWrongSelectionResponseKeepsGate(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*admission.LeaseResponse)
		want   string
	}{
		{name: "wrong node", mutate: func(response *admission.LeaseResponse) {
			response.Lease.Node = "node-b"
		}, want: "not \"node-a\""},
		{name: "missing device", mutate: func(response *admission.LeaseResponse) {
			response.Lease.DeviceID = ""
		}, want: "device_id"},
		{name: "wrong pod", mutate: func(response *admission.LeaseResponse) {
			response.Lease.PodID = "default/other"
		}, want: "belongs to pod"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newMultiCardAdmissionFixture(t)
			pod := multiCardEnrolledPod("gpu-pod", "uid-wrong-response")
			kube, _ := newMultiCardFakeKube(t, pod)
			fixture.setSelectionHook(func(request selectionRequest) (int, []byte, bool) {
				response := validSelectionResponse(request)
				tc.mutate(&response)
				body, err := json.Marshal(response)
				if err != nil {
					t.Fatal(err)
				}
				return http.StatusOK, body, true
			})
			controller := newMultiCardController(t, kube, fixture, newTestClock())
			err := controller.ReconcileOnce(context.Background())
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("ReconcileOnce error = %v, want substring %q", err, tc.want)
			}
			updated, getErr := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
			if getErr != nil {
				t.Fatal(getErr)
			}
			if !hasSchedulingGate(updated) {
				t.Fatal("gate was removed after a wrong selection response")
			}
			claimName := claimpkg.DeterministicClaimName("default", "gpu-pod")
			if _, getErr := kube.ResourceV1().ResourceClaims("default").Get(context.Background(), claimName, metav1.GetOptions{}); getErr == nil {
				t.Fatal("claim was created after a wrong selection response")
			}
			if len(fixtureLeaseRecords(fixture)) != 0 {
				t.Fatalf("leases = %+v, want none", fixtureLeaseRecords(fixture))
			}
		})
	}
}

func TestMultiCardControllerActivationFailureKeepsGateAndRetriesSameLease(t *testing.T) {
	fixture := newMultiCardAdmissionFixture(t)
	pod := multiCardEnrolledPod("gpu-pod", "uid-activation-fail")
	kube, _ := newMultiCardFakeKube(t, pod)
	clock := newTestClock()
	controller := newMultiCardController(t, kube, fixture, clock)
	fixture.failNextActivation()
	if err := controller.ReconcileOnce(context.Background()); err == nil {
		t.Fatal("reconcile unexpectedly succeeded after activation failure")
	}
	updated, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !hasSchedulingGate(updated) {
		t.Fatal("gate was removed after activation failure")
	}
	leases := fixtureLeaseRecords(fixture)
	if len(leases) != 1 || leases[0].State != model.LeasePending || leases[0].ClaimUID == "" || leases[0].PodUID != "uid-activation-fail" {
		t.Fatalf("leases after activation failure = %+v, want one bound pending lease", leases)
	}
	leaseID := leases[0].ID
	claimName := claimpkg.DeterministicClaimName("default", "gpu-pod")
	claim, err := kube.ResourceV1().ResourceClaims("default").Get(context.Background(), claimName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("claim missing after activation failure: %v", err)
	}
	clock.Advance(time.Second)
	if err := controller.ReconcileOnce(context.Background()); err != nil {
		t.Fatalf("retry ReconcileOnce: %v", err)
	}
	updated, err = kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if hasSchedulingGate(updated) {
		t.Fatal("gate was not removed after activation retry")
	}
	leases = fixtureLeaseRecords(fixture)
	if len(leases) != 1 || leases[0].ID != leaseID || leases[0].State != model.LeaseActive {
		t.Fatalf("leases after activation retry = %+v, want the same active lease", leases)
	}
	if leases[0].ClaimUID != string(claim.UID) || leases[0].PodUID != "uid-activation-fail" {
		t.Fatalf("lease identity changed: %+v", leases[0])
	}
	calls := fixture.selectionCalls()
	if len(calls) != 2 || calls[0].RequestID != calls[1].RequestID {
		t.Fatalf("selection calls = %+v, want two idempotent calls", calls)
	}
}

func TestMultiCardControllerAnnotatedPodMissingClaimKeepsGate(t *testing.T) {
	fixture := newMultiCardAdmissionFixture(t)
	pod := multiCardEnrolledPod("gpu-pod", "uid-missing-claim")
	kube, _ := newMultiCardFakeKube(t, pod)
	controller := newMultiCardController(t, kube, fixture, newTestClock())
	if err := controller.ReconcileOnce(context.Background()); err != nil {
		t.Fatalf("first ReconcileOnce: %v", err)
	}
	claimName := claimpkg.DeterministicClaimName("default", "gpu-pod")
	if err := kube.ResourceV1().ResourceClaims("default").Delete(context.Background(), claimName, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	updated, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	updated.Spec.SchedulingGates = []corev1.PodSchedulingGate{{Name: schedulingGateName}}
	if _, err := kube.CoreV1().Pods("default").Update(context.Background(), updated, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := controller.ReconcileOnce(context.Background()); err == nil || !strings.Contains(err.Error(), "resource claim") {
		t.Fatalf("ReconcileOnce error = %v, want missing claim error", err)
	}
	updated, err = kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !hasSchedulingGate(updated) {
		t.Fatal("gate was removed while the annotated lease claim was missing")
	}
}

func TestMultiCardControllerCleansOrphanUnallocatedClaimWithUIDPrecondition(t *testing.T) {
	fixture := newMultiCardAdmissionFixture(t)
	pod := multiCardEnrolledPod("gone-pod", "gone-uid")
	request, err := multiCardPodRequest(pod, claimpkg.DefaultClaimNamePrefix)
	if err != nil {
		t.Fatal(err)
	}
	reserved, err := fixture.client.Reserve(context.Background(), admission.AdmitRequest{
		Pod:  protocol.Pod{ID: request.id, Slices: request.slices, MemoryMiB: request.memoryMiB},
		Node: testMultiCardNode, CardID: "card-a", DeviceID: testMultiCardNode + "/gpu-0",
		ClaimID: multiCardClaimIDForPod(pod, claimpkg.DefaultClaimNamePrefix), AllocationID: multiCardAllocationID(pod),
		Source: multiCardSelectionSource, RequestID: "orphan-lease-request-1",
	})
	if err != nil {
		t.Fatalf("reserve orphan lease: %v", err)
	}
	options := &multiCardOptions{DriverName: "dra.gpu-reconcile.io", DeviceClassName: "gpu-reconcile", AttributeDomain: "gpu-reconcile.io"}
	target, err := multiCardTarget(pod, request, reserved.Lease, options)
	if err != nil {
		t.Fatal(err)
	}
	want, err := multiCardClaimForTarget(target, pod)
	if err != nil {
		t.Fatal(err)
	}
	kube, recorder := newMultiCardFakeKube(t)
	created, err := kube.ResourceV1().ResourceClaims("default").Create(context.Background(), want, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if created.UID == "" {
		t.Fatal("test claim has no UID")
	}
	controller := newMultiCardController(t, kube, fixture, newTestClock())
	if err := controller.ReconcileOnce(context.Background()); err != nil {
		t.Fatalf("ReconcileOnce: %v", err)
	}
	if _, err := kube.ResourceV1().ResourceClaims("default").Get(context.Background(), want.Name, metav1.GetOptions{}); err == nil {
		t.Fatal("orphan unallocated claim was not deleted")
	}
	deletes := recorder.deleteRecords()
	if len(deletes) != 1 || deletes[0].name != want.Name || deletes[0].options.Preconditions == nil ||
		deletes[0].options.Preconditions.UID == nil || *deletes[0].options.Preconditions.UID != created.UID {
		t.Fatalf("claim deletes = %+v, want one delete with observed UID %q", deletes, created.UID)
	}
	record := statusLeaseByID(t, fixture, reserved.Lease.ID)
	if record.State != model.LeaseFailed {
		t.Fatalf("orphan lease state = %q, want failed after unbound cleanup", record.State)
	}
}

func TestMultiCardControllerLeavesAllocatedOrphanClaimForEvidencePath(t *testing.T) {
	fixture := newMultiCardAdmissionFixture(t)
	pod := multiCardEnrolledPod("gone-pod", "gone-allocated-uid")
	request, err := multiCardPodRequest(pod, claimpkg.DefaultClaimNamePrefix)
	if err != nil {
		t.Fatal(err)
	}
	reserved, err := fixture.client.Reserve(context.Background(), admission.AdmitRequest{
		Pod:  protocol.Pod{ID: request.id, Slices: request.slices, MemoryMiB: request.memoryMiB},
		Node: testMultiCardNode, CardID: "card-a", DeviceID: testMultiCardNode + "/gpu-0",
		ClaimID: multiCardClaimIDForPod(pod, claimpkg.DefaultClaimNamePrefix), AllocationID: multiCardAllocationID(pod),
		Source: multiCardSelectionSource, RequestID: "orphan-allocated-request-1",
	})
	if err != nil {
		t.Fatalf("reserve orphan lease: %v", err)
	}
	options := &multiCardOptions{DriverName: "dra.gpu-reconcile.io", DeviceClassName: "gpu-reconcile", AttributeDomain: "gpu-reconcile.io"}
	target, err := multiCardTarget(pod, request, reserved.Lease, options)
	if err != nil {
		t.Fatal(err)
	}
	want, err := multiCardClaimForTarget(target, pod)
	if err != nil {
		t.Fatal(err)
	}
	want.Status.Allocation = &resourceapi.AllocationResult{}
	kube, recorder := newMultiCardFakeKube(t)
	if _, err := kube.ResourceV1().ResourceClaims("default").Create(context.Background(), want, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	controller := newMultiCardController(t, kube, fixture, newTestClock())
	err = controller.ReconcileOnce(context.Background())
	if err == nil || !strings.Contains(err.Error(), "allocated") {
		t.Fatalf("ReconcileOnce error = %v, want allocated orphan warning", err)
	}
	if _, err := kube.ResourceV1().ResourceClaims("default").Get(context.Background(), want.Name, metav1.GetOptions{}); err != nil {
		t.Fatalf("allocated orphan claim was deleted: %v", err)
	}
	if len(recorder.deleteRecords()) != 0 {
		t.Fatalf("unexpected claim deletes: %+v", recorder.deleteRecords())
	}
	if record := statusLeaseByID(t, fixture, reserved.Lease.ID); record.State != model.LeasePending {
		t.Fatalf("orphan lease state = %q, want pending", record.State)
	}
}

func TestMultiCardControllerShapeValidationRejectsUnsupportedPod(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*corev1.Pod)
		want   string
	}{
		{name: "wrong claim name", mutate: func(pod *corev1.Pod) {
			other := "wrong-claim"
			pod.Spec.ResourceClaims[0].ResourceClaimName = &other
		}, want: "deterministic claim"},
		{name: "two claim references", mutate: func(pod *corev1.Pod) {
			pod.Spec.ResourceClaims = append(pod.Spec.ResourceClaims, pod.Spec.ResourceClaims[0])
		}, want: "resource claims"},
		{name: "container has no claim reference", mutate: func(pod *corev1.Pod) {
			pod.Spec.Containers[0].Resources.Claims = nil
		}, want: "no container referencing"},
		{name: "competing extended gpu request", mutate: func(pod *corev1.Pod) {
			pod.Spec.Containers[0].Resources.Requests = corev1.ResourceList{
				resourceGPU: resourceQuantity("1"),
			}
		}, want: "competing extended-resource"},
		{name: "missing slices annotation", mutate: func(pod *corev1.Pod) {
			delete(pod.Annotations, "gpu-reconcile/slices")
		}, want: "missing"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newMultiCardAdmissionFixture(t)
			pod := multiCardEnrolledPod("bad-pod", "bad-uid")
			tc.mutate(pod)
			kube, _ := newMultiCardFakeKube(t, pod)
			controller := newMultiCardController(t, kube, fixture, newTestClock())
			err := controller.ReconcileOnce(context.Background())
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("ReconcileOnce error = %v, want substring %q", err, tc.want)
			}
			updated, getErr := kube.CoreV1().Pods("default").Get(context.Background(), "bad-pod", metav1.GetOptions{})
			if getErr != nil {
				t.Fatal(getErr)
			}
			if !hasSchedulingGate(updated) {
				t.Fatal("gate was removed for an unsupported pod shape")
			}
			if len(fixtureLeaseRecords(fixture)) != 0 || len(fixture.selectionCalls()) != 0 {
				t.Fatalf("unsupported shape created a lease or selection call")
			}
		})
	}
}

func resourceQuantity(value string) resource.Quantity {
	return resource.MustParse(value)
}

func TestMultiCardControllerCardOccupiedSelectionErrorKeepsGate(t *testing.T) {
	fixture := newMultiCardAdmissionFixture(t)
	pod := multiCardEnrolledPod("gpu-pod", "uid-occupied")
	kube, _ := newMultiCardFakeKube(t, pod)
	fixture.setSelectionHook(func(request selectionRequest) (int, []byte, bool) {
		return http.StatusConflict, []byte(`{"error":"card_occupied: full","code":"card_occupied"}`), true
	})
	controller := newMultiCardController(t, kube, fixture, newTestClock())
	err := controller.ReconcileOnce(context.Background())
	if err == nil || !strings.Contains(err.Error(), "card_occupied") {
		t.Fatalf("ReconcileOnce error = %v, want card_occupied", err)
	}
	updated, getErr := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if getErr != nil {
		t.Fatal(getErr)
	}
	if !hasSchedulingGate(updated) {
		t.Fatal("gate was removed after card_occupied rejection")
	}
	claimName := claimpkg.DeterministicClaimName("default", "gpu-pod")
	if _, getErr := kube.ResourceV1().ResourceClaims("default").Get(context.Background(), claimName, metav1.GetOptions{}); getErr == nil {
		t.Fatal("claim was created after card_occupied rejection")
	}
	if len(fixtureLeaseRecords(fixture)) != 0 {
		t.Fatalf("leases = %+v, want none", fixtureLeaseRecords(fixture))
	}
}

func TestMultiCardControllerBindFailureCleansOwnClaimAndRetries(t *testing.T) {
	fixture := newMultiCardAdmissionFixture(t)
	pod := multiCardEnrolledPod("gpu-pod", "uid-bind-fail")
	kube, recorder := newMultiCardFakeKube(t, pod)
	clock := newTestClock()
	controller := newMultiCardController(t, kube, fixture, clock)
	fixture.failNextBind()
	if err := controller.ReconcileOnce(context.Background()); err == nil {
		t.Fatal("reconcile unexpectedly succeeded after bind failure")
	}
	updated, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !hasSchedulingGate(updated) {
		t.Fatal("gate was removed after bind failure")
	}
	claimName := claimpkg.DeterministicClaimName("default", "gpu-pod")
	if _, err := kube.ResourceV1().ResourceClaims("default").Get(context.Background(), claimName, metav1.GetOptions{}); err == nil {
		t.Fatal("own unallocated claim was not cleaned after bind failure")
	}
	deletes := recorder.deleteRecords()
	if len(deletes) != 1 || deletes[0].options.Preconditions == nil || deletes[0].options.Preconditions.UID == nil {
		t.Fatalf("claim deletes = %+v, want one UID-preconditioned delete", deletes)
	}
	leases := fixtureLeaseRecords(fixture)
	if len(leases) != 1 || leases[0].State != model.LeaseFailed {
		t.Fatalf("leases after bind failure = %+v, want one failed unbound lease", leases)
	}
	failedLeaseID := leases[0].ID
	clock.Advance(time.Second)
	if err := controller.ReconcileOnce(context.Background()); err != nil {
		t.Fatalf("retry ReconcileOnce: %v", err)
	}
	updated, err = kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if hasSchedulingGate(updated) {
		t.Fatal("gate was not removed after bind retry")
	}
	leases = fixtureLeaseRecords(fixture)
	var activeLeaseID string
	for _, lease := range leases {
		if lease.State == model.LeaseActive {
			activeLeaseID = lease.ID
		}
	}
	if activeLeaseID == "" || activeLeaseID == failedLeaseID || len(leases) != 2 {
		t.Fatalf("leases after retry = %+v, want one failed and one new active lease", leases)
	}
	if _, err := kube.ResourceV1().ResourceClaims("default").Get(context.Background(), claimName, metav1.GetOptions{}); err != nil {
		t.Fatalf("claim missing after bind retry: %v", err)
	}
}
