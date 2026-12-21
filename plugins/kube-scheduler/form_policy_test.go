//go:build k8s

package kubescheduler

import (
	"context"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func formPolicyCard(id string, form model.Form, slices int, memory int64) model.Card {
	return model.Card{
		ID: id, Node: "node-a", Form: form, SliceCount: slices, UsedSlices: 0,
		MemoryMiB: memory, DeclaredFreeMiB: memory, MeasuredFreeMiB: memory,
		MeasuredAtMillis: 1000,
	}
}

func TestAdapterConfigRejectsInvalidFormPolicy(t *testing.T) {
	p := NewWithConfig(Config{
		MarginMiB:    0,
		MaxAgeMillis: 1000,
		Cards:        StaticCardSource{"node-a": {formPolicyCard("card-a", model.FormWhole, 4, 4096)}},
		Now:          fixedNow(1000),
		FormPolicy:   feasibility.FormPolicy("bogus"),
	})
	if p.initErr == nil || !strings.Contains(p.initErr.Error(), "form policy") {
		t.Fatalf("initErr = %v, want form policy error", p.initErr)
	}
	pod := gpuPod("pod", 4, 4096)
	if status := p.Filter(context.Background(), newFakeState(), pod, fakeNode("node-a")); status.IsSuccess() {
		t.Fatal("invalid form policy filter succeeded")
	}

	backend := newFakeDirectBackend()
	if _, err := NewWithDirectConfig(Config{
		Cards:      StaticCardSource{"node-a": {formPolicyCard("card-a", model.FormWhole, 4, 4096)}},
		FormPolicy: feasibility.FormPolicy("bogus"),
		Direct:     &DirectConfig{Backend: backend, Caller: "adapter-a"},
	}); err == nil || !strings.Contains(err.Error(), "form policy") {
		t.Fatalf("direct config invalid form policy err = %v", err)
	}
}

func newStrictAdapterPlugin(cards ...model.Card) *Plugin {
	return NewWithConfig(Config{
		MarginMiB: 0, MaxAgeMillis: 1000,
		Cards: StaticCardSource{"node-a": cards}, Now: fixedNow(1000),
		FormPolicy: feasibility.FormPolicyStrict,
	})
}

func TestAdapterStrictFilterScoreReserve(t *testing.T) {
	whole := formPolicyCard("card-whole", model.FormWhole, 4, 4096)
	ctx := context.Background()
	node := fakeNode("node-a")
	partial := gpuPod("partial", 1, 1024)
	full := gpuPod("full", 4, 4096)

	plugin := newStrictAdapterPlugin(whole)
	status := plugin.Filter(ctx, newFakeState(), partial, node)
	if status.IsSuccess() || !strings.Contains(status.Message(), feasibility.ReasonFormPolicy) {
		t.Fatalf("strict partial filter = %v: %s, want form_policy", status.Code(), status.Message())
	}
	if _, status := plugin.Score(ctx, newFakeState(), partial, node); status.IsSuccess() ||
		!strings.Contains(status.Message(), feasibility.ReasonFormPolicy) {
		t.Fatalf("strict partial score = %v: %s, want form_policy", status.Code(), status.Message())
	}
	if status := plugin.Filter(ctx, newFakeState(), full, node); !status.IsSuccess() {
		t.Fatalf("strict full filter = %v: %s", status.Code(), status.Message())
	}
	score, status := plugin.Score(ctx, newFakeState(), full, node)
	if !status.IsSuccess() || score <= 0 {
		t.Fatalf("strict full score = %d/%v: %s", score, status.Code(), status.Message())
	}

	state := newFakeState()
	if status := plugin.Reserve(ctx, state, full, "node-a"); !status.IsSuccess() {
		t.Fatalf("strict full reserve = %v: %s", status.Code(), status.Message())
	}
	if data := readCycleData(state); data == nil || data.LeaseID == "" {
		t.Fatal("strict reserve returned no lease")
	}
	second := plugin.Reserve(ctx, newFakeState(), gpuPod("second", 4, 4096), "node-a")
	if second.IsSuccess() {
		t.Fatalf("second strict reserve succeeded: %v", second.Code())
	}

	// A non-empty whole card with remaining counters still fails form policy
	// when the request is partial, even though gate and aggregate capacity pass.
	used := whole
	used.ID = "card-used"
	used.UsedSlices = 1
	used.DeclaredFreeMiB = 4096
	used.MeasuredFreeMiB = 4096
	usedPlugin := newStrictAdapterPlugin(used)
	usedStatus := usedPlugin.Filter(ctx, newFakeState(), gpuPod("remaining", 3, 4096), node)
	if usedStatus.IsSuccess() || !strings.Contains(usedStatus.Message(), feasibility.ReasonFormPolicy) {
		t.Fatalf("non-empty whole filter = %v: %s, want form_policy", usedStatus.Code(), usedStatus.Message())
	}

	t.Run("unreserve restores availability", func(t *testing.T) {
		p := newStrictAdapterPlugin(whole)
		s := newFakeState()
		if status := p.Reserve(ctx, s, full, "node-a"); !status.IsSuccess() {
			t.Fatalf("reserve = %v: %s", status.Code(), status.Message())
		}
		p.Unreserve(ctx, s, full, "node-a")
		if status := p.Reserve(ctx, newFakeState(), gpuPod("after-unreserve", 4, 4096), "node-a"); !status.IsSuccess() {
			t.Fatalf("reserve after unreserve = %v: %s", status.Code(), status.Message())
		}
	})

	t.Run("completion restores availability", func(t *testing.T) {
		p := newStrictAdapterPlugin(whole)
		s := newFakeState()
		if status := p.Reserve(ctx, s, full, "node-a"); !status.IsSuccess() {
			t.Fatalf("reserve = %v: %s", status.Code(), status.Message())
		}
		leaseID := readCycleData(s).LeaseID
		if status := p.PreBind(ctx, s, full, "node-a"); !status.IsSuccess() {
			t.Fatalf("prebind = %v: %s", status.Code(), status.Message())
		}
		if err := p.CompleteLocalLease(leaseID, 1500); err != nil {
			t.Fatalf("complete local lease: %v", err)
		}
		if status := p.Reserve(ctx, newFakeState(), gpuPod("after-complete", 4, 4096), "node-a"); !status.IsSuccess() {
			t.Fatalf("reserve after completion = %v: %s", status.Code(), status.Message())
		}
	})

	t.Run("reclaim restores availability", func(t *testing.T) {
		p := newStrictAdapterPlugin(whole)
		if status := p.Reserve(ctx, newFakeState(), full, "node-a"); !status.IsSuccess() {
			t.Fatalf("reserve = %v: %s", status.Code(), status.Message())
		}
		if _, err := p.ReclaimLocalLeases(100_000, 1000); err != nil {
			t.Fatalf("reclaim local leases: %v", err)
		}
		if status := p.Reserve(ctx, newFakeState(), gpuPod("after-reclaim", 4, 4096), "node-a"); !status.IsSuccess() {
			t.Fatalf("reserve after reclaim = %v: %s", status.Code(), status.Message())
		}
	})

	t.Run("timeslice sharing unchanged", func(t *testing.T) {
		ts := formPolicyCard("card-ts", model.FormTimeSlice, 4, 8192)
		p := newStrictAdapterPlugin(ts)
		for i, name := range []string{"ts-1", "ts-2"} {
			if status := p.Reserve(ctx, newFakeState(), gpuPod(name, 1, 1024), "node-a"); !status.IsSuccess() {
				t.Fatalf("timeslice reserve %d = %v: %s", i, status.Code(), status.Message())
			}
		}
	})
}

func TestAdapterStrictEmptyFormRejected(t *testing.T) {
	card := formPolicyCard("card-empty", "", 4, 4096)
	plugin := NewWithConfig(Config{
		MarginMiB: 0, MaxAgeMillis: 1000,
		Cards: StaticCardSource{"node-a": {card}}, Now: fixedNow(1000),
		FormPolicy: feasibility.FormPolicyStrict,
	})
	status := plugin.Filter(context.Background(), newFakeState(), gpuPod("full", 4, 4096), fakeNode("node-a"))
	if status.IsSuccess() || !strings.Contains(status.Message(), feasibility.ReasonFormPolicy) {
		t.Fatalf("empty form filter = %v: %s, want form_policy", status.Code(), status.Message())
	}
}

func TestAdapterDirectReserveUsesFormPolicy(t *testing.T) {
	backend := newFakeDirectBackend()
	whole := formPolicyCard("card-a", model.FormWhole, 4, 4096)
	plugin, err := NewWithDirectConfig(Config{
		MarginMiB:    0,
		MaxAgeMillis: 1000,
		Cards:        StaticCardSource{"node-a": {whole}},
		Now:          fixedNow(1500),
		FormPolicy:   feasibility.FormPolicyStrict,
		Direct:       &DirectConfig{Backend: backend, Caller: "adapter-a"},
	})
	if err != nil {
		t.Fatalf("NewWithDirectConfig: %v", err)
	}
	partial := model.Pod{ID: "partial", Slices: 1, MemoryMiB: 1024}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	if _, _, err := plugin.directReserveForPlacement(partial, placement, "req-partial"); !errors.Is(err, errDirectInfeasible) || !strings.Contains(err.Error(), feasibility.ReasonFormPolicy) {
		t.Fatalf("direct partial reserve err = %v, want form_policy infeasible", err)
	}

	full := model.Pod{ID: "full", Slices: 4, MemoryMiB: 4096}
	created, replayed, err := plugin.directReserveForPlacement(full, placement, "req-full")
	if err != nil || replayed || created.ID == "" {
		t.Fatalf("direct full reserve = (%+v, %v, %v)", created, replayed, err)
	}
	if _, _, err := plugin.directReserveForPlacement(model.Pod{ID: "second", Slices: 4, MemoryMiB: 4096}, placement, "req-second"); !errors.Is(err, errDirectInfeasible) {
		t.Fatalf("direct second reserve err = %v, want infeasible", err)
	}
	if _, err := plugin.directActivate(created.ID, "activate-full"); err != nil {
		t.Fatalf("activate direct lease: %v", err)
	}
	if _, err := plugin.CompleteDirectLease(created.ID, "complete-full", 1600); err != nil {
		t.Fatalf("complete direct lease: %v", err)
	}
	if _, _, err := plugin.directReserveForPlacement(model.Pod{ID: "after-complete", Slices: 4, MemoryMiB: 4096}, placement, "req-after"); err != nil {
		t.Fatalf("direct reserve after release: %v", err)
	}
}

func TestAdapterRemoteReserveUsesFormPolicy(t *testing.T) {
	dir := t.TempDir()
	store, err := lease.OpenStore(filepath.Join(dir, "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	whole := formPolicyCard("card-a", model.FormWhole, 4, 4096)
	handler, err := admission.NewHandler(admission.Config{
		Store:   store,
		Gate:    reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		Checker: feasibility.Checker{FormPolicy: feasibility.FormPolicyStrict},
		Cards:   staticAdmissionCards{whole},
		Token:   "secret",
		Now:     func() int64 { return 1500 },
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler.Mux())
	t.Cleanup(server.Close)
	client, err := admissionclient.New(server.URL, "secret")
	if err != nil {
		t.Fatal(err)
	}
	plugin := NewWithConfig(Config{
		MarginMiB: 0, MaxAgeMillis: 1000,
		Cards: StaticCardSource{"node-a": {whole}}, Now: fixedNow(1500),
		Admission: client, FormPolicy: feasibility.FormPolicyStrict,
	})
	ctx := context.Background()
	node := fakeNode("node-a")
	full := gpuPod("full", 4, 4096)
	if status := plugin.Filter(ctx, newFakeState(), gpuPod("partial", 1, 1024), node); status.IsSuccess() ||
		!strings.Contains(status.Message(), feasibility.ReasonFormPolicy) {
		t.Fatalf("remote strict partial filter = %v: %s", status.Code(), status.Message())
	}
	// The admission service itself rejects a partial request under its policy.
	if _, err := client.ReservePod(ctx, model.Pod{ID: "server-partial", Slices: 1, MemoryMiB: 1024}, "node-a", "card-a", "server-req"); err == nil ||
		!strings.Contains(err.Error(), feasibility.ReasonFormPolicy) {
		t.Fatalf("server partial reserve err = %v, want form_policy", err)
	}
	if status := plugin.Reserve(ctx, newFakeState(), full, "node-a"); !status.IsSuccess() {
		t.Fatalf("remote strict full reserve = %v: %s", status.Code(), status.Message())
	}
	second := plugin.Reserve(ctx, newFakeState(), gpuPod("second", 4, 4096), "node-a")
	if second.IsSuccess() {
		t.Fatalf("remote second reserve succeeded: %v", second.Code())
	}
}
