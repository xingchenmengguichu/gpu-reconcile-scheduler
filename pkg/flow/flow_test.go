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
