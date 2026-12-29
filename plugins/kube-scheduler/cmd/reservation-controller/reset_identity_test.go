package main

import (
	"context"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reservation"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/plugins/kube-scheduler/claim"
	corev1 "k8s.io/api/core/v1"
	resourceapi "k8s.io/api/resource/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func identityTestRuntime(pods map[string]*corev1.Pod) *ClaimRuntime {
	return &ClaimRuntime{
		Preallocator:     &claim.Preallocator{Pods: &runtimePods{pods: pods}},
		DefaultNamespace: "default",
	}
}

func TestClaimRuntimeStopPodRefusesSameNameDifferentUID(t *testing.T) {
	pods := map[string]*corev1.Pod{
		"pod-a": {
			ObjectMeta: metav1.ObjectMeta{
				Name: "pod-a", Namespace: "default", UID: types.UID("uid-new"),
				Annotations: map[string]string{
					claim.AnnotationAllocationID: "r1",
					claim.AnnotationLeaseID:      "lease-1",
				},
			},
		},
	}
	runtime := identityTestRuntime(pods)
	err := runtime.StopPod(context.Background(), reservation.Booking{
		RequestID: "r1", LeaseID: "lease-1", Namespace: "default",
		PodName: "pod-a", PodUID: "uid-old",
	})
	if err == nil || !strings.Contains(err.Error(), "UID") || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("StopPod err=%v, want pod UID mismatch", err)
	}
	if _, ok := pods["pod-a"]; !ok {
		t.Fatal("same-name pod with a different UID was deleted")
	}
}

func TestClaimRuntimeStopPodDeletesAnnotationMatchWithoutUID(t *testing.T) {
	pods := map[string]*corev1.Pod{
		"pod-a": {
			ObjectMeta: metav1.ObjectMeta{
				Name: "pod-a", Namespace: "default", UID: types.UID("uid-a"),
				Annotations: map[string]string{
					claim.AnnotationAllocationID: "r1",
					claim.AnnotationLeaseID:      "lease-1",
				},
			},
		},
	}
	runtime := identityTestRuntime(pods)
	err := runtime.StopPod(context.Background(), reservation.Booking{
		RequestID: "r1", LeaseID: "lease-1", Namespace: "default",
		PodName: "pod-a",
	})
	if err != nil {
		t.Fatalf("StopPod with matching annotations err=%v", err)
	}
	if _, ok := pods["pod-a"]; ok {
		t.Fatal("annotation-matched pod was not deleted")
	}
}

func TestClaimRuntimeStopPodFailsClosedWithoutIdentity(t *testing.T) {
	for _, tc := range []struct {
		name        string
		annotations map[string]string
		booking     reservation.Booking
		wantErr     string
	}{
		{
			name:    "no_annotations",
			booking: reservation.Booking{RequestID: "r1", LeaseID: "lease-1", PodName: "pod-a"},
			wantErr: "annotation",
		},
		{
			name: "wrong_allocation",
			annotations: map[string]string{
				claim.AnnotationAllocationID: "r-other",
				claim.AnnotationLeaseID:      "lease-1",
			},
			booking: reservation.Booking{RequestID: "r1", LeaseID: "lease-1", PodName: "pod-a"},
			wantErr: "allocation",
		},
		{
			name: "wrong_lease",
			annotations: map[string]string{
				claim.AnnotationAllocationID: "r1",
				claim.AnnotationLeaseID:      "lease-other",
			},
			booking: reservation.Booking{RequestID: "r1", LeaseID: "lease-1", PodName: "pod-a"},
			wantErr: "lease",
		},
		{
			name: "missing_booking_lease_identity",
			annotations: map[string]string{
				claim.AnnotationAllocationID: "r1",
				claim.AnnotationLeaseID:      "lease-1",
			},
			booking: reservation.Booking{RequestID: "r1", PodName: "pod-a"},
			wantErr: "no allocation/lease identity",
		},
		{
			name: "missing_lease_annotation",
			annotations: map[string]string{
				claim.AnnotationAllocationID: "r1",
			},
			booking: reservation.Booking{RequestID: "r1", LeaseID: "lease-1", PodName: "pod-a"},
			wantErr: "lease-id",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pods := map[string]*corev1.Pod{
				"pod-a": {
					ObjectMeta: metav1.ObjectMeta{
						Name: "pod-a", Namespace: "default", UID: types.UID("uid-a"),
						Annotations: tc.annotations,
					},
				},
			}
			runtime := identityTestRuntime(pods)
			tc.booking.PodName = "pod-a"
			err := runtime.StopPod(context.Background(), tc.booking)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("StopPod err=%v, want error containing %q", err, tc.wantErr)
			}
			if _, ok := pods["pod-a"]; !ok {
				t.Fatal("unidentified pod was deleted")
			}
		})
	}
}

func TestClaimRuntimeDeleteClaimValidatesAnnotationsWhenUIDMissing(t *testing.T) {
	t.Run("fail_closed_without_identity", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			annotations map[string]string
			booking     reservation.Booking
		}{
			{
				name:    "no_annotations",
				booking: reservation.Booking{ClaimName: "claim-a", RequestID: "r1", LeaseID: "lease-1"},
			},
			{
				name: "wrong_allocation",
				annotations: map[string]string{
					claim.AnnotationAllocationID: "r-other",
					claim.AnnotationLeaseID:      "lease-1",
				},
				booking: reservation.Booking{ClaimName: "claim-a", RequestID: "r1", LeaseID: "lease-1"},
			},
			{
				name: "wrong_lease",
				annotations: map[string]string{
					claim.AnnotationAllocationID: "r1",
					claim.AnnotationLeaseID:      "lease-other",
				},
				booking: reservation.Booking{ClaimName: "claim-a", RequestID: "r1", LeaseID: "lease-1"},
			},
			{
				name: "missing_booking_identity",
				annotations: map[string]string{
					claim.AnnotationAllocationID: "r1",
					claim.AnnotationLeaseID:      "lease-1",
				},
				booking: reservation.Booking{ClaimName: "claim-a"},
			},
		} {
			claims := &runtimeClaims{claims: map[string]*resourceapi.ResourceClaim{
				"claim-a": {ObjectMeta: metav1.ObjectMeta{
					Name: "claim-a", Namespace: "default", UID: types.UID("uid-a"),
					Annotations: tc.annotations,
				}},
			}}
			runtime := &ClaimRuntime{Preallocator: &claim.Preallocator{Claims: claims}, DefaultNamespace: "default"}
			if err := runtime.DeleteClaim(context.Background(), tc.booking); err == nil {
				t.Fatalf("%s: DeleteClaim accepted a claim without matching identity", tc.name)
			}
			if _, ok := claims.claims["claim-a"]; !ok {
				t.Fatalf("%s: unidentified claim was deleted", tc.name)
			}
		}
	})

	t.Run("deletes_matching_annotations", func(t *testing.T) {
		claims := &runtimeClaims{claims: map[string]*resourceapi.ResourceClaim{
			"claim-a": {ObjectMeta: metav1.ObjectMeta{
				Name: "claim-a", Namespace: "default", UID: types.UID("uid-a"),
				Annotations: map[string]string{
					claim.AnnotationAllocationID: "r1",
					claim.AnnotationLeaseID:      "lease-1",
				},
			}},
		}}
		runtime := &ClaimRuntime{Preallocator: &claim.Preallocator{Claims: claims}, DefaultNamespace: "default"}
		if err := runtime.DeleteClaim(context.Background(), reservation.Booking{
			ClaimName: "claim-a", RequestID: "r1", LeaseID: "lease-1",
		}); err != nil {
			t.Fatalf("DeleteClaim matching annotations err=%v", err)
		}
		if _, ok := claims.claims["claim-a"]; ok {
			t.Fatal("annotation-matched claim was not deleted")
		}
	})
}

func cancelHoldIdentityBooking() reservation.Booking {
	return reservation.Booking{
		RequestID: "r1", Namespace: "default", PodImage: "dra-workload:e2e",
		StartMillis: 1000, EndMillis: 2000,
		Placement: model.Placement{Node: "node-a", CardID: "card-a"},
		PoolID:    "node-a", DeviceID: "gpu-0",
		Pod:       model.Pod{Slices: 1, MemoryMiB: 2048},
		ClaimName: "claim-a", LeaseID: "lease-1",
	}
}

func TestClaimRuntimeCancelHoldValidatesAnnotationsWhenUIDMissing(t *testing.T) {
	t.Run("fail_closed_without_identity", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			annotations map[string]string
			mutate      func(*reservation.Booking)
			wantErr     string
		}{
			{
				name:    "no_annotations",
				wantErr: "annotation",
			},
			{
				name: "wrong_allocation",
				annotations: map[string]string{
					claim.AnnotationAllocationID: "r-other",
					claim.AnnotationLeaseID:      "lease-1",
				},
				wantErr: "allocation",
			},
			{
				name: "wrong_lease",
				annotations: map[string]string{
					claim.AnnotationAllocationID: "r1",
					claim.AnnotationLeaseID:      "lease-other",
				},
				wantErr: "lease",
			},
			{
				name: "missing_booking_identity",
				annotations: map[string]string{
					claim.AnnotationAllocationID: "r1",
					claim.AnnotationLeaseID:      "lease-1",
				},
				mutate:  func(b *reservation.Booking) { b.LeaseID = "" },
				wantErr: "no allocation/lease identity",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				claims := &runtimeClaims{claims: map[string]*resourceapi.ResourceClaim{
					"claim-a": {ObjectMeta: metav1.ObjectMeta{
						Name: "claim-a", Namespace: "default", UID: types.UID("uid-a"),
						Annotations: tc.annotations,
					}},
				}}
				runtime := &ClaimRuntime{
					Preallocator:     &claim.Preallocator{Claims: claims},
					DefaultNamespace: "default",
				}
				booking := cancelHoldIdentityBooking()
				if tc.mutate != nil {
					tc.mutate(&booking)
				}
				err := runtime.CancelHold(context.Background(), booking)
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("CancelHold err=%v, want error containing %q", err, tc.wantErr)
				}
				if _, ok := claims.claims["claim-a"]; !ok {
					t.Fatalf("unidentified claim was deleted")
				}
			})
		}
	})

	t.Run("deletes_matching_annotations", func(t *testing.T) {
		claims := &runtimeClaims{claims: map[string]*resourceapi.ResourceClaim{
			"claim-a": {ObjectMeta: metav1.ObjectMeta{
				Name: "claim-a", Namespace: "default", UID: types.UID("uid-a"),
				Annotations: map[string]string{
					claim.AnnotationAllocationID: "r1",
					claim.AnnotationLeaseID:      "lease-1",
				},
			}},
		}}
		runtime := &ClaimRuntime{
			Preallocator:     &claim.Preallocator{Claims: claims},
			DefaultNamespace: "default",
		}
		if err := runtime.CancelHold(context.Background(), cancelHoldIdentityBooking()); err != nil {
			t.Fatalf("CancelHold matching annotations err=%v", err)
		}
		if _, ok := claims.claims["claim-a"]; ok {
			t.Fatal("annotation-matched unallocated claim was not deleted")
		}
	})

	t.Run("refuses_allocated_matching_annotations", func(t *testing.T) {
		claims := &runtimeClaims{claims: map[string]*resourceapi.ResourceClaim{
			"claim-a": {
				ObjectMeta: metav1.ObjectMeta{
					Name: "claim-a", Namespace: "default", UID: types.UID("uid-a"),
					Annotations: map[string]string{
						claim.AnnotationAllocationID: "r1",
						claim.AnnotationLeaseID:      "lease-1",
					},
				},
				Status: resourceapi.ResourceClaimStatus{Allocation: &resourceapi.AllocationResult{}},
			},
		}}
		runtime := &ClaimRuntime{
			Preallocator:     &claim.Preallocator{Claims: claims},
			DefaultNamespace: "default",
		}
		err := runtime.CancelHold(context.Background(), cancelHoldIdentityBooking())
		if err == nil || !strings.Contains(err.Error(), "allocated") {
			t.Fatalf("CancelHold err=%v, want allocated-claim refusal", err)
		}
		if _, ok := claims.claims["claim-a"]; !ok {
			t.Fatal("allocated claim was deleted")
		}
	})
}

func requireDeleteUIDPrecondition(t *testing.T, opts []metav1.DeleteOptions, want types.UID) {
	t.Helper()
	if want == "" {
		t.Fatal("test bug: want UID precondition is empty")
	}
	if len(opts) != 1 {
		t.Fatalf("delete calls=%d, want 1", len(opts))
	}
	if opts[0].Preconditions == nil || opts[0].Preconditions.UID == nil {
		t.Fatalf("delete options=%+v, want UID precondition %q", opts[0], want)
	}
	if got := *opts[0].Preconditions.UID; got != want {
		t.Fatalf("delete UID precondition=%q, want %q", got, want)
	}
}

func TestClaimRuntimeStopPodDeleteUsesUIDPrecondition(t *testing.T) {
	for _, tc := range []struct {
		name       string
		bookingUID string
	}{
		{name: "booking_uid_present", bookingUID: "uid-old"},
		{name: "annotations_match_without_booking_uid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pods := map[string]*corev1.Pod{
				"pod-a": {ObjectMeta: metav1.ObjectMeta{
					Name: "pod-a", Namespace: "default", UID: types.UID("uid-old"),
					Annotations: map[string]string{
						claim.AnnotationAllocationID: "r1",
						claim.AnnotationLeaseID:      "lease-1",
					},
				}},
			}
			client := &runtimePods{pods: pods}
			client.onGet = func(name string) {
				// Replace the same-name object between Get and Delete.
				replacement := pods[name].DeepCopy()
				replacement.UID = types.UID("uid-new")
				pods[name] = replacement
			}
			runtime := &ClaimRuntime{Preallocator: &claim.Preallocator{Pods: client}, DefaultNamespace: "default"}
			err := runtime.StopPod(context.Background(), reservation.Booking{
				RequestID: "r1", LeaseID: "lease-1", Namespace: "default",
				PodName: "pod-a", PodUID: tc.bookingUID,
			})
			if err == nil {
				t.Fatal("StopPod succeeded against a same-name replacement pod")
			}
			if got, ok := pods["pod-a"]; !ok || got.UID != types.UID("uid-new") {
				t.Fatalf("replacement pod was deleted: ok=%v pod=%+v", ok, got)
			}
			requireDeleteUIDPrecondition(t, client.deleteOpts, "uid-old")
		})
	}
}

func TestClaimRuntimeStopPodRefusesEmptyExistingUID(t *testing.T) {
	pods := map[string]*corev1.Pod{
		"pod-a": {ObjectMeta: metav1.ObjectMeta{
			Name: "pod-a", Namespace: "default",
			Annotations: map[string]string{
				claim.AnnotationAllocationID: "r1",
				claim.AnnotationLeaseID:      "lease-1",
			},
		}},
	}
	client := &runtimePods{pods: pods}
	runtime := &ClaimRuntime{Preallocator: &claim.Preallocator{Pods: client}, DefaultNamespace: "default"}
	err := runtime.StopPod(context.Background(), reservation.Booking{
		RequestID: "r1", LeaseID: "lease-1", Namespace: "default", PodName: "pod-a",
	})
	if err == nil || !strings.Contains(err.Error(), "UID") {
		t.Fatalf("StopPod err=%v, want fail-closed missing UID error", err)
	}
	if _, ok := pods["pod-a"]; !ok {
		t.Fatal("pod without UID was deleted")
	}
	if len(client.deleteOpts) != 0 {
		t.Fatalf("delete called without a UID precondition: %+v", client.deleteOpts)
	}
}

func TestClaimRuntimeDeleteClaimDeleteUsesUIDPrecondition(t *testing.T) {
	for _, tc := range []struct {
		name       string
		bookingUID string
	}{
		{name: "booking_uid_present", bookingUID: "uid-old"},
		{name: "annotations_match_without_booking_uid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			claims := map[string]*resourceapi.ResourceClaim{
				"claim-a": {ObjectMeta: metav1.ObjectMeta{
					Name: "claim-a", Namespace: "default", UID: types.UID("uid-old"),
					Annotations: map[string]string{
						claim.AnnotationAllocationID: "r1",
						claim.AnnotationLeaseID:      "lease-1",
					},
				}},
			}
			client := &runtimeClaims{claims: claims}
			client.onGet = func(name string) {
				// Replace the same-name object between Get and Delete.
				replacement := claims[name].DeepCopy()
				replacement.UID = types.UID("uid-new")
				claims[name] = replacement
			}
			runtime := &ClaimRuntime{Preallocator: &claim.Preallocator{Claims: client}, DefaultNamespace: "default"}
			err := runtime.DeleteClaim(context.Background(), reservation.Booking{
				ClaimName: "claim-a", RequestID: "r1", LeaseID: "lease-1", ClaimUID: tc.bookingUID,
			})
			if err == nil {
				t.Fatal("DeleteClaim succeeded against a same-name replacement claim")
			}
			if got, ok := claims["claim-a"]; !ok || got.UID != types.UID("uid-new") {
				t.Fatalf("replacement claim was deleted: ok=%v claim=%+v", ok, got)
			}
			requireDeleteUIDPrecondition(t, client.deleteOpts, "uid-old")
		})
	}
}

func TestClaimRuntimeDeleteClaimRefusesEmptyExistingUID(t *testing.T) {
	claims := &runtimeClaims{claims: map[string]*resourceapi.ResourceClaim{
		"claim-a": {ObjectMeta: metav1.ObjectMeta{
			Name: "claim-a", Namespace: "default",
			Annotations: map[string]string{
				claim.AnnotationAllocationID: "r1",
				claim.AnnotationLeaseID:      "lease-1",
			},
		}},
	}}
	runtime := &ClaimRuntime{Preallocator: &claim.Preallocator{Claims: claims}, DefaultNamespace: "default"}
	err := runtime.DeleteClaim(context.Background(), reservation.Booking{
		ClaimName: "claim-a", RequestID: "r1", LeaseID: "lease-1",
	})
	if err == nil || !strings.Contains(err.Error(), "UID") {
		t.Fatalf("DeleteClaim err=%v, want fail-closed missing UID error", err)
	}
	if _, ok := claims.claims["claim-a"]; !ok {
		t.Fatal("claim without UID was deleted")
	}
	if len(claims.deleteOpts) != 0 {
		t.Fatalf("delete called without a UID precondition: %+v", claims.deleteOpts)
	}
}

func TestClaimRuntimeCancelHoldDeleteUsesUIDPrecondition(t *testing.T) {
	for _, tc := range []struct {
		name       string
		bookingUID string
	}{
		{name: "booking_uid_present", bookingUID: "uid-old"},
		{name: "annotations_match_without_booking_uid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			claims := map[string]*resourceapi.ResourceClaim{
				"claim-a": {ObjectMeta: metav1.ObjectMeta{
					Name: "claim-a", Namespace: "default", UID: types.UID("uid-old"),
					Annotations: map[string]string{
						claim.AnnotationAllocationID: "r1",
						claim.AnnotationLeaseID:      "lease-1",
					},
				}},
			}
			client := &runtimeClaims{claims: claims}
			client.onGet = func(name string) {
				// Replace the same-name object between Get and Delete.
				replacement := claims[name].DeepCopy()
				replacement.UID = types.UID("uid-new")
				claims[name] = replacement
			}
			runtime := &ClaimRuntime{
				Preallocator:     &claim.Preallocator{Claims: client},
				DefaultNamespace: "default",
			}
			booking := cancelHoldIdentityBooking()
			booking.ClaimUID = tc.bookingUID
			err := runtime.CancelHold(context.Background(), booking)
			if err == nil {
				t.Fatal("CancelHold succeeded against a same-name replacement claim")
			}
			if got, ok := claims["claim-a"]; !ok || got.UID != types.UID("uid-new") {
				t.Fatalf("replacement claim was deleted: ok=%v claim=%+v", ok, got)
			}
			requireDeleteUIDPrecondition(t, client.deleteOpts, "uid-old")
		})
	}
}

func TestClaimRuntimeCancelHoldRefusesEmptyExistingUID(t *testing.T) {
	claims := &runtimeClaims{claims: map[string]*resourceapi.ResourceClaim{
		"claim-a": {ObjectMeta: metav1.ObjectMeta{
			Name: "claim-a", Namespace: "default",
			Annotations: map[string]string{
				claim.AnnotationAllocationID: "r1",
				claim.AnnotationLeaseID:      "lease-1",
			},
		}},
	}}
	runtime := &ClaimRuntime{
		Preallocator:     &claim.Preallocator{Claims: claims},
		DefaultNamespace: "default",
	}
	err := runtime.CancelHold(context.Background(), cancelHoldIdentityBooking())
	if err == nil || !strings.Contains(err.Error(), "UID") {
		t.Fatalf("CancelHold err=%v, want fail-closed missing UID error", err)
	}
	if _, ok := claims.claims["claim-a"]; !ok {
		t.Fatal("claim without UID was deleted")
	}
	if len(claims.deleteOpts) != 0 {
		t.Fatalf("delete called without a UID precondition: %+v", claims.deleteOpts)
	}
}

func TestResetPreActivationHoldRecoversCrashBeforePodUIDPersisted(t *testing.T) {
	env := newRuntimeTestEnv(t, runtimeTestRequest())
	env.ctrl.StrictHardEnd = true
	for _, now := range []int64{1000, 1500} {
		reconcileRuntimeEnv(t, env.ctrl, env, now)
	}
	booking := qOrFatal(t, env.queuePath).Bookings()[0]
	if booking.State != "held" || booking.PodName == "" || booking.PodUID != "" ||
		booking.LeaseID == "" || booking.ClaimUID == "" {
		t.Fatalf("precondition held booking=%+v", booking)
	}
	ctx := context.Background()
	// Simulate a crash after EnsurePod created and bound the Pod but before
	// UpdatePodBinding persisted the Pod UID into the reservation queue.
	podUID, err := env.ctrl.Runtime.EnsurePod(ctx, booking, 1900)
	if err != nil {
		t.Fatalf("EnsurePod: %v", err)
	}
	pod, ok := env.pods.pods[booking.PodName]
	if !ok || string(pod.UID) != podUID {
		t.Fatalf("pod after EnsurePod present=%v pod=%+v", ok, pod)
	}
	reloaded := qOrFatal(t, env.queuePath).Bookings()[0]
	if reloaded.PodUID != "" || reloaded.PodName != booking.PodName {
		t.Fatalf("crash window booking mutated: %+v", reloaded)
	}

	// The pre-activation reset now sees a Pod name without a persisted UID. It
	// must verify the Pod annotations, delete the Pod, wait for it to vanish,
	// then clean up the claim and pending lease instead of waiting forever.
	summary := reconcileRuntimeEnv(t, env.ctrl, env, booking.EndMillis)
	if summary.Events == 0 {
		t.Fatalf("reset produced no events: %+v", summary)
	}
	final := qOrFatal(t, env.queuePath)
	if len(final.Requests()) != 1 || len(final.Bookings()) != 1 {
		t.Fatalf("requests=%+v bookings=%+v", final.Requests(), final.Bookings())
	}
	got := final.Bookings()[0]
	if got.State != "planned" || got.LeaseID != "" || got.ClaimName != "" ||
		got.ClaimUID != "" || got.PodName != "" || got.PodUID != "" {
		t.Fatalf("recovered booking=%+v", got)
	}
	if len(env.pods.pods) != 0 || len(env.claims.claims) != 0 {
		t.Fatalf("recovery leaked pods=%+v claims=%+v", env.pods.pods, env.claims.claims)
	}
	assertLeaseState(t, env, booking.LeaseID, model.LeaseFailed)
	assertRejectedEventQueued(t, env, "hard_end_before_activation")
}
