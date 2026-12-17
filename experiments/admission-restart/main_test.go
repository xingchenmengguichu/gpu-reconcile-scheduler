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

func TestAdmissionRestartInvariants(t *testing.T) {
	opts := defaultOptions()
	opts.Run = 1
	opts.Workers = 4
	opts.Pods = 12
	opts.Cards = 2
	opts.PreRestartPods = 2
	opts.AuditMaxBytes = 512
	opts.AuditBackups = 4
	s, err := runLoad(context.Background(), opts)
	if err != nil {
		t.Fatalf("runLoad: %v", err)
	}
	if s.Run != 1 || s.Workers != 4 || s.Pods != 12 || s.Cards != 2 || s.PreRestartPods != 2 {
		t.Fatalf("summary options = %+v", s)
	}
	if s.Restarts != 2 || s.DowntimeProbes != 2 {
		t.Fatalf("restarts/downtime = %d/%d, want 2/2", s.Restarts, s.DowntimeProbes)
	}
	if s.Errors != 0 {
		t.Fatalf("errors = %d, want 0", s.Errors)
	}
	if s.StatusRequests != 4 {
		t.Fatalf("status requests = %d, want 4", s.StatusRequests)
	}
	if s.Requests != s.StatusRequests+5*opts.Pods+s.AdmitConflicts {
		t.Fatalf("requests = %d, want status %d + workload %d + conflicts %d",
			s.Requests, s.StatusRequests, 5*opts.Pods, s.AdmitConflicts)
	}
	if s.Replays < 2*opts.Pods {
		t.Fatalf("replays = %d, want >= %d", s.Replays, 2*opts.Pods)
	}
	if s.JournalLeases != opts.Pods || s.JournalLive != 0 || s.JournalTerminal != opts.Pods {
		t.Fatalf("journal counts = %d/%d/%d, want %d/0/%d",
			s.JournalLeases, s.JournalLive, s.JournalTerminal, opts.Pods, opts.Pods)
	}
	if s.AuditLastSequence < uint64(5*opts.Pods) {
		t.Fatalf("audit last sequence = %d, want >= %d", s.AuditLastSequence, 5*opts.Pods)
	}
	if s.AuditSegments < 1 {
		t.Fatalf("audit segments = %d, want at least one", s.AuditSegments)
	}
	if s.ElapsedMillis <= 0 || s.ThroughputRPS <= 0 {
		t.Fatalf("elapsed/throughput = %f/%f, want > 0", s.ElapsedMillis, s.ThroughputRPS)
	}
	if s.P50Millis > s.P95Millis || s.P95Millis > s.P99Millis {
		t.Fatalf("percentiles not ordered: %f/%f/%f", s.P50Millis, s.P95Millis, s.P99Millis)
	}
	if s.GoVersion == "" || s.GOOS == "" || s.GOARCH == "" {
		t.Fatalf("platform fields missing: %+v", s)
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
		{"cards too large", func(o *options) { o.Workers = 1; o.Pods = 2; o.Cards = 5; o.PreRestartPods = 1 }},
		{"zero pre-restart", func(o *options) { o.PreRestartPods = 0 }},
		{"pre-restart equals pods", func(o *options) { o.PreRestartPods = o.Pods }},
		{"pre-restart above cards", func(o *options) { o.PreRestartPods = o.Cards + 1 }},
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
	if !strings.Contains(base.Token, "restart") {
		t.Fatalf("default token missing marker: %q", base.Token)
	}
}
