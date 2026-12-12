// Package exporter runs a deterministic reference scenario and publishes the
// core metrics that the extender does not own: binds, completions, leases, and
// fairness. It is a reference adapter, not a production controller.
package exporter

import (
	"fmt"
	"math"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/config"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/directory"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/evaluate"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/execute"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/ledger"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

// Exporter runs the reference core scenario against a metric registry.
type Exporter struct {
	registry *metrics.Registry
}

// New creates an exporter.
func New(registry *metrics.Registry) *Exporter {
	return &Exporter{registry: registry}
}

// RunOnce runs one deterministic scenario at the given clock. Counters
// accumulate across calls; gauges are replaced.
func (e *Exporter) RunOnce(nowMillis int64) {
	e.registry.Delete("lease_active_total")
	e.registry.Delete("governance_share_deviation_pp")
	e.registry.Delete("governance_tenant_share_deviation_pp")

	cfg := config.Default()
	gate := reconcile.Gate{
		MarginMiB:    cfg.Reconcile.MarginMiB,
		MaxAgeMillis: cfg.Telemetry.MaxAge.Milliseconds(),
		NowMillis:    nowMillis,
	}

	cards := make([]model.Card, 4)
	for i := range cards {
		cards[i] = model.Card{
			ID: fmt.Sprintf("card-%d", i), Node: "node-0",
			Form: model.FormTimeSlice, SliceCount: 4, MemoryMiB: 8192,
			DeclaredFreeMiB: 8192, MeasuredFreeMiB: 4096, MeasuredUsedMiB: 4096,
			MeasuredAtMillis: nowMillis - 1000,
		}
	}
	dir := directory.New(cards)
	leases := lease.New()
	recorder := &evaluate.Recorder{}
	exec := &execute.Executor{Directory: dir, Leases: leases, Recorder: recorder}

	pods := make([]model.Pod, 8)
	for i := range pods {
		tenant := "a"
		if i%2 == 1 {
			tenant = "b"
		}
		pods[i] = model.Pod{ID: fmt.Sprintf("pod-%d", i), Slices: 1, MemoryMiB: 3700, Tenant: tenant}
	}

	// First pass: the gate rejects every card while the measured view is low.
	failed := 0
	for _, pod := range pods {
		if !e.tryBind(dir, exec, gate, pod, nowMillis) {
			failed++
		}
	}
	if failed > 0 {
		e.registry.Add("execute_bind_failures_total", metrics.Labels{"reason": reconcile.ReasonMeasuredShortfall}, float64(failed))
	}

	// Release the undeclared holder and admit every pod.
	dir.SetTime(nowMillis)
	for _, card := range cards {
		dir.SetMeasured(card.ID, 8192, 0)
	}
	for _, pod := range pods {
		e.tryBind(dir, exec, gate, pod, nowMillis)
	}

	// Complete every active lease and count it per tenant.
	completed := map[string]int{}
	released := 0
	for _, l := range leases.List() {
		if l.State != model.LeaseActive {
			continue
		}
		if exec.Complete(l.ID, nowMillis) {
			completed[l.Tenant]++
			released++
		}
	}
	for tenant, count := range completed {
		e.registry.Add("evaluate_completed_total", metrics.Labels{"tenant": tenant}, float64(count))
		e.registry.Set("lease_active_total", metrics.Labels{"tenant": tenant}, 0)
	}
	e.registry.Add("lease_terminal_total", metrics.Labels{"state": "released"}, float64(released))
	// The controlled scenario has no runtime startup failures; expose the
	// counter so the core metric contract is complete.
	e.registry.Add("evaluate_startup_failures_total", nil, 0)

	// Reclaim one idle lease.
	reclaimPod := model.Pod{ID: "pod-idle", Slices: 1, MemoryMiB: 2048, Tenant: "c"}
	if lease := exec.Bind(reclaimPod, model.Placement{Node: "node-0", CardID: "card-0"}, nowMillis); lease.ID != "" {
		e.registry.Set("lease_active_total", metrics.Labels{"tenant": "c"}, 1)
		if reclaimed := exec.Reclaim(nowMillis+10_000, 5_000); len(reclaimed) > 0 {
			e.registry.Add("lease_reclaimed_total", metrics.Labels{"reason": "idle"}, float64(len(reclaimed)))
			e.registry.Add("lease_terminal_total", metrics.Labels{"state": "expired"}, float64(len(reclaimed)))
		}
		e.registry.Set("lease_active_total", metrics.Labels{"tenant": "c"}, 0)
	}

	// Fairness replay: the same fixed trace as the reference ledger demo.
	targets := []float64{50, 30, 20}
	demands := [][3]int{
		{10, 6, 4}, {10, 6, 4}, {0, 8, 2}, {0, 8, 2},
		{10, 0, 0}, {10, 0, 0}, {0, 6, 4}, {0, 6, 4},
		{10, 6, 4}, {0, 0, 10}, {10, 6, 4}, {10, 6, 4},
	}
	cumulative := ledger.New(targets, true)
	for _, demand := range demands {
		cumulative.Allocate(demand[:], 10)
	}
	e.registry.Set("governance_share_deviation_pp", nil, cumulative.Deviation())
	shares := cumulative.Shares()
	totals := cumulative.Totals()
	for i, tenant := range []string{"a", "b", "c"} {
		e.registry.Set("governance_tenant_share_deviation_pp", metrics.Labels{"tenant": tenant}, math.Abs(shares[i]-targets[i]))
		e.registry.Add("governance_ledger_entries_total", metrics.Labels{"tenant": tenant}, float64(totals[i]))
	}
}

func (e *Exporter) tryBind(dir *directory.Directory, exec *execute.Executor, gate reconcile.Gate, pod model.Pod, nowMillis int64) bool {
	snap := dir.Snapshot()
	for _, card := range snap.Cards {
		if card.DeclaredFreeMiB < pod.MemoryMiB || card.FreeSlices() < pod.Slices {
			continue
		}
		if !gate.Check(pod, card).Admit {
			continue
		}
		if lease := exec.Bind(pod, model.Placement{Node: card.Node, CardID: card.ID}, nowMillis); lease.ID != "" {
			e.registry.Add("execute_bind_total", metrics.Labels{"node": card.Node, "card": card.ID}, 1)
			return true
		}
	}
	return false
}
