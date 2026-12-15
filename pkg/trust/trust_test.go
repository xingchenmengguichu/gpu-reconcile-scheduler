package trust

import (
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func validSample() Sample {
	return Sample{
		Card: model.Card{
			ID: "card-1", Node: "node-a", MemoryMiB: 4096,
			DeclaredFreeMiB: 3072, MeasuredFreeMiB: 2560,
			MeasuredUsedMiB: 1536, SensitiveUsedMiB: 512,
			MeasuredAtMillis: 900,
		},
		Leases: []model.Lease{{
			ID: "lease-1", PodID: "pod-1", MemoryMiB: 1024,
			Placement: model.Placement{Node: "node-a", CardID: "card-1"},
			State:     model.LeaseActive,
		}},
		ReportedUsedMiB: 1536,
		SourceCardID:    "card-1",
		SampleAtMillis:  900,
	}
}

var cfg = Config{ToleranceMiB: 0, MaxAgeMillis: 1000, NowMillis: 1000}

func TestConsistentSamplePasses(t *testing.T) {
	if verdict := cfg.Check(validSample()); !verdict.OK {
		t.Fatalf("valid sample rejected: %+v", verdict)
	}
}

func TestForgedHighReportRejected(t *testing.T) {
	sample := validSample()
	sample.ReportedUsedMiB = 2048
	verdict := cfg.Check(sample)
	if verdict.OK || !contains(verdict.Reasons, ReasonSelfReportExceeds) {
		t.Fatalf("forged report verdict = %+v", verdict)
	}
}

func TestLowReportIsGapNotForgery(t *testing.T) {
	sample := validSample()
	sample.ReportedUsedMiB = 1024 // below measured used; can be the declared/measured gap
	if verdict := cfg.Check(sample); !verdict.OK {
		t.Fatalf("low report rejected: %+v", verdict)
	}
}

func TestSourceAndTimestampMismatch(t *testing.T) {
	sample := validSample()
	sample.SourceCardID = "card-2"
	verdict := cfg.Check(sample)
	if verdict.OK || !contains(verdict.Reasons, ReasonSourceMismatch) {
		t.Fatalf("source mismatch verdict = %+v", verdict)
	}
	sample = validSample()
	sample.SampleAtMillis = 901
	verdict = cfg.Check(sample)
	if verdict.OK || !contains(verdict.Reasons, ReasonTimestampMismatch) {
		t.Fatalf("timestamp mismatch verdict = %+v", verdict)
	}
}

func TestStaleAndFutureSamples(t *testing.T) {
	sample := validSample()
	sample.Card.MeasuredAtMillis = 0
	if verdict := cfg.Check(sample); verdict.OK || !contains(verdict.Reasons, ReasonStaleSample) {
		t.Fatalf("missing timestamp verdict = %+v", verdict)
	}
	sample = validSample()
	sample.Card.MeasuredAtMillis = 999
	sample.SampleAtMillis = 999
	oldCfg := cfg
	oldCfg.NowMillis = 2000
	if verdict := oldCfg.Check(sample); verdict.OK || !contains(verdict.Reasons, ReasonStaleSample) {
		t.Fatalf("old sample verdict = %+v", verdict)
	}
	sample = validSample()
	sample.Card.MeasuredAtMillis = 1001
	sample.SampleAtMillis = 1001
	if verdict := cfg.Check(sample); verdict.OK || !contains(verdict.Reasons, ReasonFutureSample) {
		t.Fatalf("future sample verdict = %+v", verdict)
	}
}

func TestStructuralInconsistencies(t *testing.T) {
	sample := validSample()
	sample.Card.MeasuredFreeMiB = 2500 // free+used != capacity
	if verdict := cfg.Check(sample); verdict.OK || !contains(verdict.Reasons, ReasonMemorySumMismatch) {
		t.Fatalf("memory sum verdict = %+v", verdict)
	}
	sample = validSample()
	sample.Card.SensitiveUsedMiB = 1800 // > measured used
	if verdict := cfg.Check(sample); verdict.OK || !contains(verdict.Reasons, ReasonSensitiveExceedsUsed) {
		t.Fatalf("sensitive verdict = %+v", verdict)
	}
	sample = validSample()
	sample.Leases[0].MemoryMiB = 512 // declared used is 1024
	if verdict := cfg.Check(sample); verdict.OK || !contains(verdict.Reasons, ReasonDeclaredLeaseMismatch) {
		t.Fatalf("declared lease verdict = %+v", verdict)
	}
}

func TestToleranceAllowsSmallRounding(t *testing.T) {
	sample := validSample()
	sample.Card.MeasuredUsedMiB = 1540 // +4 MiB; free still sums to 4100
	sample.Card.MeasuredFreeMiB = 2556
	c := cfg
	c.ToleranceMiB = 8
	if verdict := c.Check(sample); !verdict.OK {
		t.Fatalf("tolerance rejected rounding: %+v", verdict)
	}
}

func TestColludingForgeryPasses(t *testing.T) {
	// The card and the self-report agree with each other and with the lease
	// total; only an independent source could detect this. Pin the boundary.
	sample := validSample()
	sample.Card.MeasuredFreeMiB = 0
	sample.Card.MeasuredUsedMiB = 4096
	sample.Card.SensitiveUsedMiB = 0
	sample.ReportedUsedMiB = 4096
	if verdict := cfg.Check(sample); !verdict.OK {
		t.Fatalf("consistent collusion was flagged: %+v", verdict)
	}
}

func contains(reasons []string, prefix string) bool {
	for _, reason := range reasons {
		if len(reason) >= len(prefix) && reason[:len(prefix)] == prefix {
			return true
		}
	}
	return false
}
