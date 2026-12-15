// Package contract holds boundary contracts that cross package seams without
// adding a Kubernetes or queue-controller dependency.
package contract

import (
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/directory"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/evaluate"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/execute"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/plugin"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

// QuotaDecision is the boundary a queue/quota layer exposes. It admits or
// denies a workload before the device gate; it does not inspect cards.
type QuotaDecision func(pod model.Pod) (admitted bool, reason string)

// DeviceDecision is the boundary a device layer exposes for an admitted pod.
type DeviceDecision func(pod model.Pod, card model.Card, nowMillis int64) (admitted bool, reason string)

// ScheduleBoundary runs the quota layer first and only calls the device layer
// for a quota-admitted workload. Keeping the order in one function makes the
// contract testable without a queue controller.
func ScheduleBoundary(quota QuotaDecision, device DeviceDecision, pod model.Pod, card model.Card, nowMillis int64) (bool, string) {
	if admitted, reason := quota(pod); !admitted {
		if reason == "" {
			reason = "quota_denied"
		}
		return false, reason
	}
	return device(pod, card, nowMillis)
}

func newDevicePlugin() *plugin.Plugin {
	card := model.Card{
		ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096,
		DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096, MeasuredAtMillis: 1000,
	}
	dir := directory.New([]model.Card{card})
	return &plugin.Plugin{
		Directory: dir,
		Executor: &execute.Executor{
			Directory: dir,
			Leases:    lease.New(),
			Recorder:  &evaluate.Recorder{},
		},
		Gate:    reconcile.Gate{MarginMiB: 128, MaxAgeMillis: 1000, NowMillis: 1000},
		Checker: feasibility.Checker{},
		Scorer:  scoring.Scorer{Weights: scoring.Weights{Interference: 1, Gap: 1, Packing: 0.5}},
	}
}

func TestQuotaDeniedDoesNotReachDeviceGate(t *testing.T) {
	deviceCalls := 0
	device := func(model.Pod, model.Card, int64) (bool, string) {
		deviceCalls++
		return true, ""
	}
	pod := model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024, Tenant: "team-a"}
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096, DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096}
	ok, reason := ScheduleBoundary(
		func(model.Pod) (bool, string) { return false, "quota_exceeded" },
		device, pod, card, 1000,
	)
	if ok || reason != "quota_exceeded" {
		t.Fatalf("quota denial = ok %v reason %q", ok, reason)
	}
	if deviceCalls != 0 {
		t.Fatalf("device gate called %d time(s) for a quota-denied pod", deviceCalls)
	}
}

func TestQuotaAdmittedReachesDeviceGate(t *testing.T) {
	core := newDevicePlugin()
	deviceCalls := 0
	device := func(pod model.Pod, card model.Card, nowMillis int64) (bool, string) {
		deviceCalls++
		ids, reason := core.Filter(pod, []model.Card{card}, nowMillis)
		return len(ids) > 0, reason
	}
	pod := model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024, Tenant: "team-a"}
	fresh := model.Card{
		ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096,
		DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096, MeasuredAtMillis: 1000,
	}
	ok, reason := ScheduleBoundary(func(model.Pod) (bool, string) { return true, "" }, device, pod, fresh, 1000)
	if !ok || reason != "" || deviceCalls != 1 {
		t.Fatalf("admitted path = ok %v reason %q calls %d", ok, reason, deviceCalls)
	}

	stale := fresh
	stale.Stale = true
	ok, reason = ScheduleBoundary(func(model.Pod) (bool, string) { return true, "" }, device, pod, stale, 1000)
	if ok || reason != reconcile.ReasonStale {
		t.Fatalf("stale device result = ok %v reason %q", ok, reason)
	}
	if deviceCalls != 2 {
		t.Fatalf("device calls = %d, want 2", deviceCalls)
	}
}
