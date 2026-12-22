package flow

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestRunDeterministicClosure(t *testing.T) {
	first, err := Run(context.Background())
	if err != nil {
		t.Fatalf("first run: %v", err)
	}
	second, err := Run(context.Background())
	if err != nil {
		t.Fatalf("second run: %v", err)
	}
	if strings.Join(first.Lines, "\n") != strings.Join(second.Lines, "\n") {
		t.Fatalf("flow is not deterministic:\nfirst=%v\nsecond=%v", first.Lines, second.Lines)
	}
	text := strings.Join(first.Lines, "\n")
	for _, want := range []string{
		"flow step=placement baseline_card=card-a card=card-c device=gpu-2 pool=node-b link_score=1000",
		"flow step=reservation request=future card=card-c device=gpu-2 start=11000",
		"flow step=reminder request=future lead_ms=1000",
		"flow step=hold request=future",
		"flow step=lifecycle action=complete lease=lease-1",
		"flow step=panel leases=2 active=1 reservations=2 notifications=5",
		"flow step=backfill baseline_wait_ms=20000 baseline_idle_gap_ms=0 backfill_wait_ms=0 backfill_idle_gap_ms=900",
		"flow step=stale_replan stale_card=card-c rejected=gate:stale_telemetry selected_card=card-a",
		"flow step=holdfail request=stale failed=true replanned_card=card-a",
		"flow step=final leases=2 state=ok notifications=5 transport=smtp-loopback",
		"flow ok",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("flow transcript misses %q:\n%s", want, text)
		}
	}
	var buf bytes.Buffer
	if _, err := first.WriteTo(&buf); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(buf.String(), "flow ok\n") {
		t.Fatalf("WriteTo output = %q", buf.String())
	}
}

func TestRunWithOptionsTwoPhaseEvictionOptIn(t *testing.T) {
	ctx := context.Background()
	baseline, err := Run(ctx)
	if err != nil {
		t.Fatalf("baseline run: %v", err)
	}
	zeros, err := RunWithOptions(ctx, Options{})
	if err != nil {
		t.Fatalf("zero options run: %v", err)
	}
	if strings.Join(baseline.Lines, "\n") != strings.Join(zeros.Lines, "\n") {
		t.Fatalf("zero-value Options changed default output:\nbaseline=%v\nzeros=%v", baseline.Lines, zeros.Lines)
	}
	if strings.Contains(strings.Join(baseline.Lines, "\n"), "flow step=eviction") {
		t.Fatalf("default flow ran two-phase eviction without opt-in:\n%s", strings.Join(baseline.Lines, "\n"))
	}

	first, err := RunWithOptions(ctx, Options{TwoPhaseEviction: true})
	if err != nil {
		t.Fatalf("two-phase opt-in run: %v", err)
	}
	second, err := RunWithOptions(ctx, Options{TwoPhaseEviction: true})
	if err != nil {
		t.Fatalf("two-phase repeat run: %v", err)
	}
	if strings.Join(first.Lines, "\n") != strings.Join(second.Lines, "\n") {
		t.Fatalf("two-phase opt-in flow is not deterministic:\nfirst=%v\nsecond=%v", first.Lines, second.Lines)
	}
	text := strings.Join(first.Lines, "\n")
	for _, want := range []string{
		"flow step=eviction start attempt=flow-two-phase-1 status=draining victims=2 submissions=2 card_used_slices=2 declared_free_mib=0",
		"flow step=eviction early_rebind=rejected status=draining",
		"flow step=eviction observation lease=lease-1 kind=pod_gone victim_phase=draining status=draining card_used_slices=2",
		"flow step=eviction snapshot saved=true loaded=true restored=true status=draining card_used_slices=2 declared_free_mib=0",
		"flow step=eviction release lease=lease-1 state=failed evidence=complete capacity_returned=1 status=draining card_used_slices=1 declared_free_mib=2048",
		"flow step=eviction replay kind=pod_gone lease=lease-1 capacity_unchanged=true card_used_slices=1",
		"flow step=eviction observation lease=lease-2 kind=device_released victim_phase=draining partial_rebind=rejected card_used_slices=1",
		"flow step=eviction release lease=lease-2 state=failed evidence=complete capacity_returned=1 status=released card_used_slices=0 declared_free_mib=4096",
		"flow step=eviction rebind incoming_lease=lease-3 status=rebound evicted=2 card_used_slices=1 declared_free_mib=0",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("two-phase opt-in transcript misses %q:\n%s", want, text)
		}
	}
	// Removing only the opt-in eviction lines must recover the default
	// transcript byte-for-byte, including the final summary lines.
	filtered := make([]string, 0, len(first.Lines))
	for _, line := range first.Lines {
		if strings.HasPrefix(line, "flow step=eviction ") {
			continue
		}
		filtered = append(filtered, line)
	}
	if strings.Join(filtered, "\n") != strings.Join(baseline.Lines, "\n") {
		t.Fatalf("opt-in flow changed default lines:\nfiltered=%v\nbaseline=%v", filtered, baseline.Lines)
	}
	if !strings.HasSuffix(text, "flow ok") {
		t.Fatalf("two-phase opt-in transcript does not end with flow ok:\n%s", text)
	}
}
