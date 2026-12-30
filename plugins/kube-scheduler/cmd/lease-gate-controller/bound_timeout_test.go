package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	admission "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sfake "k8s.io/client-go/kubernetes/fake"
)

type staticStatusAdmissionClient struct {
	leases []model.Lease
}

func (c staticStatusAdmissionClient) Reserve(context.Context, admission.AdmitRequest) (admission.LeaseResponse, error) {
	return admission.LeaseResponse{}, errors.New("unexpected reserve")
}

func (c staticStatusAdmissionClient) BindWithRequestID(context.Context, admission.BindRequest) (admission.LeaseResponse, error) {
	return admission.LeaseResponse{}, errors.New("unexpected bind")
}

func (c staticStatusAdmissionClient) ActivateWithRequestID(context.Context, string, string) (admission.LeaseResponse, error) {
	return admission.LeaseResponse{}, errors.New("unexpected activate")
}

func (c staticStatusAdmissionClient) StatusLeases(context.Context) ([]model.Lease, error) {
	return append([]model.Lease(nil), c.leases...), nil
}

func TestUnscheduledTimeoutUsesPodBoundMillisWhenActivationIsAbsent(t *testing.T) {
	cases := []struct {
		name       string
		leaseState model.LeaseState
	}{
		{name: "bound pending lease", leaseState: model.LeasePending},
		{name: "active lease without activation", leaseState: model.LeaseActive},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			uid := "uid-bound-timeout-" + string(tc.leaseState)
			leaseID := "lease-bound-timeout-" + string(tc.leaseState)
			pod := annotatedGPUPod("gpu-pod", uid, leaseID, "card-a", "node-a", "1")
			pod.Spec.SchedulingGates = nil
			kube := k8sfake.NewSimpleClientset(pod)
			record := model.Lease{
				ID:               leaseID,
				PodID:            podIdentity(pod),
				PodUID:           uid,
				Placement:        model.Placement{Node: "node-a", CardID: "card-a"},
				State:            tc.leaseState,
				StartMillis:      1000,
				PodBoundMillis:   5000,
				ActivationMillis: 0,
				LastActiveMillis: 1000,
				Slices:           1,
				MemoryMiB:        1024,
			}
			nowMillis := int64(5500)
			controller := newFakeController(t, kube, staticStatusAdmissionClient{leases: []model.Lease{record}}, "node-a", "card-a", nil)
			controller.now = func() time.Time { return time.UnixMilli(nowMillis) }
			controller.unscheduledTimeout = time.Second

			if err := controller.ReconcileOnce(context.Background()); err != nil {
				t.Fatalf("ReconcileOnce before bind timeout: %v", err)
			}
			if _, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{}); err != nil {
				t.Fatalf("pod deleted before timeout measured from pod_bound_millis: %v", err)
			}

			nowMillis = 5999
			if err := controller.ReconcileOnce(context.Background()); err != nil {
				t.Fatalf("ReconcileOnce just before bind timeout: %v", err)
			}
			if _, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{}); err != nil {
				t.Fatalf("pod deleted before exact bind timeout: %v", err)
			}

			nowMillis = 6000
			if err := controller.ReconcileOnce(context.Background()); err != nil {
				t.Fatalf("ReconcileOnce at bind timeout: %v", err)
			}
			if _, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{}); err == nil {
				t.Fatal("unscheduled pod was not deleted at timeout measured from pod_bound_millis")
			}
			if text := gateMetricsText(t, controller.registry); !strings.Contains(text,
				`lease_gate_controller_unscheduled_timeout_total{lease_state="`+string(tc.leaseState)+`"} 1`) {
				t.Fatalf("metrics missing unscheduled timeout for state %q:\n%s", tc.leaseState, text)
			}
		})
	}
}
