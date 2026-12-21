//go:build k8s

package kubescheduler

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"k8s.io/kube-scheduler/framework"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/telemetry"
)

func TestAdapterFreshnessConfigValidation(t *testing.T) {
	if p := NewWithConfig(Config{
		MarginMiB: 0, MaxAgeMillis: 1000, DeclaredMaxAgeMillis: -1,
		Cards: StaticCardSource{"node-a": {freshCard()}}, Now: fixedNow(1000),
	}); p.initErr == nil || !strings.Contains(p.initErr.Error(), "DeclaredMaxAgeMillis") {
		t.Fatalf("negative declared max age initErr = %v", p.initErr)
	}

	allowed := NewWithConfig(Config{
		MarginMiB: 0, MaxAgeMillis: 0, AllowNoMaxAge: true,
		Cards: StaticCardSource{"node-a": {freshCard()}}, Now: fixedNow(1000),
	})
	if allowed.initErr != nil {
		t.Fatalf("AllowNoMaxAge config error: %v", allowed.initErr)
	}
	if status := allowed.Filter(context.Background(), newFakeState(), gpuPod("pod", 1, 1024), fakeNode("node-a")); !status.IsSuccess() {
		t.Fatalf("AllowNoMaxAge filter = %v: %s", status.Code(), status.Message())
	}
}

func TestAdapterStrictFreshnessRejectsZeroDecisionClock(t *testing.T) {
	ctx := context.Background()
	p := NewWithConfig(Config{
		MarginMiB: 0, MaxAgeMillis: 1000, RequireFreshness: true,
		Cards: StaticCardSource{"node-a": {freshCard()}}, Now: fixedNow(0),
	})
	if p.initErr != nil {
		t.Fatalf("strict freshness config error: %v", p.initErr)
	}
	if status := p.Filter(ctx, newFakeState(), gpuPod("pod", 1, 1024), fakeNode("node-a")); status.Code() != framework.Error || !strings.Contains(status.Message(), "positive decision clock") {
		t.Fatalf("strict zero clock filter = %v: %s, want Error", status.Code(), status.Message())
	}
	if _, status := p.Score(ctx, newFakeState(), gpuPod("pod", 1, 1024), fakeNode("node-a")); status.Code() != framework.Error {
		t.Fatalf("strict zero clock score = %v: %s, want Error", status.Code(), status.Message())
	}
	if status := p.Reserve(ctx, newFakeState(), gpuPod("pod", 1, 1024), "node-a"); status.Code() != framework.Error {
		t.Fatalf("strict zero clock reserve = %v: %s, want Error", status.Code(), status.Message())
	}
}

func TestAdapterDeclaredFreshnessOptIn(t *testing.T) {
	ctx := context.Background()
	node := fakeNode("node-a")
	pod := gpuPod("pod", 1, 1024)
	card := freshCard()
	card.MeasuredAtMillis = 1400
	card.DeclaredSampledAtMillis = 1400

	strict := NewWithConfig(Config{
		MarginMiB: 0, MaxAgeMillis: 1000, DeclaredMaxAgeMillis: 1000,
		Cards: StaticCardSource{"node-a": {card}}, Now: fixedNow(1500),
	})
	if strict.initErr != nil {
		t.Fatalf("declared freshness config error: %v", strict.initErr)
	}
	if status := strict.Filter(ctx, newFakeState(), pod, node); !status.IsSuccess() {
		t.Fatalf("fresh declared filter = %v: %s", status.Code(), status.Message())
	}

	missing := card
	missing.DeclaredSampledAtMillis = 0
	strictMissing := NewWithConfig(Config{
		MarginMiB: 0, MaxAgeMillis: 1000, DeclaredMaxAgeMillis: 1000,
		Cards: StaticCardSource{"node-a": {missing}}, Now: fixedNow(1500),
	})
	if status := strictMissing.Filter(ctx, newFakeState(), pod, node); status.IsSuccess() || !strings.Contains(status.Message(), "declared_stale") {
		t.Fatalf("missing declared filter = %v: %s, want declared_stale", status.Code(), status.Message())
	}

	// Default DeclaredMaxAgeMillis=0 keeps legacy cards without a declared
	// timestamp admissible.
	legacy := NewWithConfig(Config{
		MarginMiB: 0, MaxAgeMillis: 1000,
		Cards: StaticCardSource{"node-a": {missing}}, Now: fixedNow(1500),
	})
	if status := legacy.Filter(ctx, newFakeState(), pod, node); !status.IsSuccess() {
		t.Fatalf("legacy missing declared filter = %v: %s", status.Code(), status.Message())
	}
}

func TestSnapshotCardSourcePropagatesDeclaredSampledAtMillis(t *testing.T) {
	path := filepath.Join(t.TempDir(), "node-a.json")
	declaredFree := int64(2048)
	writeTelemetrySnapshot(t, path, telemetry.Snapshot{
		SampledAtMillis: 9000,
		Cards: []telemetry.Card{{
			ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096,
			FreeMiB: 4096, UsedMiB: 0,
			DeclaredFreeMiB: &declaredFree, DeclaredSampledAtMillis: 8500,
		}},
	})
	source := SnapshotCardSource{Path: path, MaxAgeMillis: 5000, Now: fixedNow(10000)}
	cards, err := source.NodeCards("node-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(cards) != 1 || cards[0].DeclaredSampledAtMillis != 8500 || cards[0].DeclaredFreeMiB != 2048 {
		t.Fatalf("declared cards = %+v, want declared timestamp 8500", cards)
	}

	legacyPath := filepath.Join(t.TempDir(), "legacy.json")
	writeTelemetrySnapshot(t, legacyPath, telemetry.Snapshot{
		SampledAtMillis: 9000,
		Cards: []telemetry.Card{{
			ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096,
			FreeMiB: 4096, UsedMiB: 0,
		}},
	})
	legacyCards, err := (SnapshotCardSource{Path: legacyPath, MaxAgeMillis: 5000, Now: fixedNow(10000)}).NodeCards("node-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(legacyCards) != 1 || legacyCards[0].DeclaredSampledAtMillis != 0 {
		t.Fatalf("legacy declared cards = %+v, want zero declared timestamp", legacyCards)
	}
}
