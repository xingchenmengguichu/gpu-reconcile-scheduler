//go:build k8s

package kubescheduler

import (
	"context"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/leaseagent"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"k8s.io/apimachinery/pkg/types"
)

func TestAdapterLeasesCloseThroughLeaseAgent(t *testing.T) {
	ctx := context.Background()
	p, c, _ := newRemoteScheduler(t, func(model.Pod, model.Placement) error { return nil })
	pod := gpuPod("agent-pod", 1, 1024)
	pod.UID = types.UID("uid-agent")
	state := newFakeState()
	if _, status := p.PreFilter(ctx, state, pod, nil); !status.IsSuccess() {
		t.Fatalf("prefilter = %v: %s", status.Code(), status.Message())
	}
	if status := p.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("reserve = %v: %s", status.Code(), status.Message())
	}
	if status := p.PreBind(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("prebind = %v: %s", status.Code(), status.Message())
	}
	if status := p.Bind(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("bind = %v: %s", status.Code(), status.Message())
	}
	data := readCycleData(state)
	if data == nil || data.LeaseID == "" {
		t.Fatalf("cycle data = %+v", data)
	}
	agent, err := leaseagent.New(leaseagent.Policy{HeartbeatIntervalMillis: 1_000, MissingGraceMillis: 10_000})
	if err != nil {
		t.Fatal(err)
	}
	run := func(at int64, phase leaseagent.PodPhase) {
		leases, err := c.StatusLeases(ctx)
		if err != nil {
			t.Fatalf("status leases: %v", err)
		}
		actions := agent.Plan(at, leases, []leaseagent.PodObservation{{UID: "uid-agent", Phase: phase}})
		if len(actions) != 1 {
			t.Fatalf("actions at %d (%s) = %+v, want one", at, phase, actions)
		}
		action := actions[0]
		var actionErr error
		switch action.Kind {
		case leaseagent.ActionHeartbeat:
			_, actionErr = c.HeartbeatLeaseWithRequestID(ctx, action.LeaseID, action.RequestID)
		case leaseagent.ActionComplete:
			_, actionErr = c.CompleteLeaseWithRequestID(ctx, action.LeaseID, action.RequestID)
		case leaseagent.ActionAbort:
			_, actionErr = c.AbortLeaseWithRequestID(ctx, action.LeaseID, action.RequestID)
		}
		agent.Resolve(at, action, actionErr)
		if actionErr != nil {
			t.Fatalf("action %s at %d: %v", action.Kind, at, actionErr)
		}
	}
	run(3_000, leaseagent.PodRunning)
	run(4_000, leaseagent.PodSucceeded)
	leases, err := c.StatusLeases(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(leases) != 1 || leases[0].State != model.LeaseReleased || leases[0].PodUID != "uid-agent" {
		t.Fatalf("leases after lifecycle = %+v", leases)
	}
}
