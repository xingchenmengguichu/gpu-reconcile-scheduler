package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestPercentilesUseNearestRank(t *testing.T) {
	latencies := []time.Duration{
		1 * time.Millisecond, 2 * time.Millisecond, 3 * time.Millisecond, 4 * time.Millisecond,
	}
	p50, p95, p99 := percentilesMs(latencies)
	if p50 != 2 || p95 != 4 || p99 != 4 {
		t.Fatalf("nearest-rank percentiles = %v/%v/%v, want 2/4/4 ms", p50, p95, p99)
	}
	if a, b, c := percentilesMs(nil); a != 0 || b != 0 || c != 0 {
		t.Fatalf("empty percentiles = %v/%v/%v, want 0", a, b, c)
	}
}

func TestAdmissionLoadInvariants(t *testing.T) {
	opts := defaultOptions()
	opts.Run = 1
	opts.Workers = 4
	opts.Pods = 12
	opts.Cards = 2
	opts.StatusEvery = 2 * time.Millisecond
	opts.AuditMaxBytes = 512
	opts.AuditBackups = 4
	summary, err := runLoad(context.Background(), opts)
	if err != nil {
		t.Fatalf("runLoad: %v", err)
	}
	if summary.Run != 1 || summary.Workers != 4 || summary.Pods != 12 || summary.Cards != 2 {
		t.Fatalf("summary options = %+v", summary)
	}
	if summary.Errors != 0 {
		t.Fatalf("summary errors = %d, want 0", summary.Errors)
	}
	if summary.Replays != 2*opts.Pods {
		t.Fatalf("replays = %d, want %d", summary.Replays, 2*opts.Pods)
	}
	if summary.JournalLeases != opts.Pods || summary.JournalLive != 0 || summary.JournalTerminal != opts.Pods {
		t.Fatalf("journal counts = leases %d live %d terminal %d, want %d/0/%d",
			summary.JournalLeases, summary.JournalLive, summary.JournalTerminal, opts.Pods, opts.Pods)
	}
	if summary.AuditLastSequence < uint64(5*opts.Pods) {
		t.Fatalf("audit last sequence = %d, want >= %d", summary.AuditLastSequence, 5*opts.Pods)
	}
	if summary.AuditSegments < 1 {
		t.Fatalf("audit segments = %d, want at least one rotated segment", summary.AuditSegments)
	}
	if summary.Requests != summary.StatusRequests+5*opts.Pods+summary.AdmitConflicts {
		t.Fatalf("requests = %d, want status %d + workload %d + conflicts %d",
			summary.Requests, summary.StatusRequests, 5*opts.Pods, summary.AdmitConflicts)
	}
	if summary.Requests < 5*opts.Pods {
		t.Fatalf("requests = %d, want >= %d", summary.Requests, 5*opts.Pods)
	}
	if summary.ElapsedMillis <= 0 || summary.ThroughputRPS <= 0 {
		t.Fatalf("elapsed/throughput = %f ms / %f rps, want > 0", summary.ElapsedMillis, summary.ThroughputRPS)
	}
	if summary.P50Millis < 0 || summary.P95Millis < summary.P50Millis || summary.P99Millis < summary.P95Millis {
		t.Fatalf("latency percentiles not ordered: %f/%f/%f", summary.P50Millis, summary.P95Millis, summary.P99Millis)
	}
	if summary.GoVersion == "" || summary.GOOS == "" || summary.GOARCH == "" {
		t.Fatalf("platform fields missing: %+v", summary)
	}
}

func TestCapacityConflictMessageRequiresMeasuredShortfall(t *testing.T) {
	if !capacityConflictMessage("gate: measured_shortfall") {
		t.Fatal("measured_shortfall conflict was not accepted")
	}
	for _, message := range []string{"", "gate: stale_telemetry", "feasibility: slices", "other conflict"} {
		if capacityConflictMessage(message) {
			t.Fatalf("unexpected conflict message %q was treated as capacity contention", message)
		}
	}
}

func TestRunLoadEnforcesRotationCriterion(t *testing.T) {
	opts := defaultOptions()
	opts.Run = 1
	opts.Workers = 4
	opts.Pods = 12
	opts.Cards = 2
	opts.StatusEvery = 2 * time.Millisecond
	opts.AuditMaxBytes = 1 << 20
	opts.AuditBackups = 4
	if _, err := runLoad(context.Background(), opts); err == nil || !strings.Contains(err.Error(), "audit segments") {
		t.Fatalf("runLoad without rotation err = %v, want audit segments failure", err)
	}
}

func TestOptionsValidate(t *testing.T) {
	base := defaultOptions()
	cases := []struct {
		name   string
		mutate func(*options)
	}{
		{"bad run", func(o *options) { o.Run = 3 }},
		{"zero workers", func(o *options) { o.Workers = 0 }},
		{"zero pods", func(o *options) { o.Pods = 0 }},
		{"zero cards", func(o *options) { o.Cards = 0 }},
		{"pods below workers", func(o *options) { o.Pods = 1; o.Workers = 2 }},
		{"cards too large", func(o *options) { o.Workers = 1; o.Pods = 2; o.Cards = 5 }},
		{"zero status interval", func(o *options) { o.StatusEvery = 0 }},
		{"negative audit bytes", func(o *options) { o.AuditMaxBytes = -1 }},
		{"negative audit backups", func(o *options) { o.AuditBackups = -1 }},
		{"rotation without backups", func(o *options) { o.AuditMaxBytes = 1024; o.AuditBackups = 0 }},
		{"empty token", func(o *options) { o.Token = " " }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts := base
			tc.mutate(&opts)
			if err := opts.validate(); err == nil {
				t.Fatalf("validate accepted %+v", opts)
			}
		})
	}
	if err := base.validate(); err != nil {
		t.Fatalf("default options rejected: %v", err)
	}
	if !strings.Contains(base.Token, "load") {
		t.Fatalf("default token missing marker: %q", base.Token)
	}
}
