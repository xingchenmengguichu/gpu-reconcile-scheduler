package trust

import (
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func validSample() Sample {
	return Sample{
		Card: model.Card{
			ID: "card-1", Node: "node-a", SliceCount: 4, UsedSlices: 1, MemoryMiB: 4096,
			DeclaredFreeMiB: 3072, MeasuredFreeMiB: 2560,
			MeasuredUsedMiB: 1536, SensitiveUsedMiB: 512,
			MeasuredAtMillis: 900,
		},
		Leases: []model.Lease{{
			ID: "lease-1", PodID: "pod-1", MemoryMiB: 1024, Slices: 1,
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

func TestNegativeAndDuplicateLeasesRejected(t *testing.T) {
	sample := validSample()
	sample.Card.DeclaredFreeMiB = 4096
	sample.Card.MeasuredFreeMiB = 4096
	sample.Card.MeasuredUsedMiB = 0
	sample.Card.SensitiveUsedMiB = 0
	sample.ReportedUsedMiB = 0
	sample.Leases = []model.Lease{
		{ID: "lease-a", MemoryMiB: 1024, Placement: model.Placement{CardID: "card-1"}, State: model.LeaseActive},
		{ID: "lease-b", MemoryMiB: -1024, Placement: model.Placement{CardID: "card-1"}, State: model.LeaseActive},
	}
	if verdict := cfg.Check(sample); verdict.OK || !contains(verdict.Reasons, ReasonInvalidLease) {
		t.Fatalf("negative lease verdict = %+v", verdict)
	}
	sample.Leases = []model.Lease{
		{ID: "lease-a", MemoryMiB: 1024, Placement: model.Placement{CardID: "card-1"}, State: model.LeaseActive},
		{ID: "lease-a", MemoryMiB: 1024, Placement: model.Placement{CardID: "card-1"}, State: model.LeaseActive},
	}
	if verdict := cfg.Check(sample); verdict.OK || !contains(verdict.Reasons, ReasonInvalidLease) {
		t.Fatalf("duplicate lease verdict = %+v", verdict)
	}
	sample.Leases = []model.Lease{
		{ID: "lease-min", MemoryMiB: -1 << 63, Placement: model.Placement{CardID: "card-1"}, State: model.LeaseActive},
	}
	if verdict := cfg.Check(sample); verdict.OK || !contains(verdict.Reasons, ReasonInvalidLease) {
		t.Fatalf("min-int lease verdict = %+v", verdict)
	}
}

func TestCardAndLeaseArithmeticDoNotOverflow(t *testing.T) {
	extreme := Sample{Card: model.Card{
		ID: "card-extreme", MemoryMiB: maxInt64, DeclaredFreeMiB: maxInt64,
		MeasuredFreeMiB: maxInt64, MeasuredUsedMiB: maxInt64,
		MeasuredAtMillis: 900,
	}}
	if verdict := cfg.Check(extreme); verdict.OK || !contains(verdict.Reasons, ReasonMemorySumMismatch) {
		t.Fatalf("overflowing card sum verdict = %+v", verdict)
	}

	sample := validSample()
	sample.Card.DeclaredFreeMiB = 0
	sample.Leases = []model.Lease{
		{ID: "lease-a", MemoryMiB: maxInt64, Placement: model.Placement{CardID: "card-1"}, State: model.LeaseActive},
		{ID: "lease-b", MemoryMiB: maxInt64, Placement: model.Placement{CardID: "card-1"}, State: model.LeaseActive},
	}
	if verdict := cfg.Check(sample); verdict.OK || !contains(verdict.Reasons, ReasonInvalidLease) {
		t.Fatalf("overflowing lease sum verdict = %+v", verdict)
	}

	tolerantCard := Sample{
		Card: model.Card{
			ID: "card-max", MemoryMiB: maxInt64, DeclaredFreeMiB: maxInt64,
			MeasuredFreeMiB: 0, MeasuredUsedMiB: maxInt64,
			MeasuredAtMillis: 900,
		},
		ReportedUsedMiB: maxInt64,
	}
	highTolerance := cfg
	highTolerance.ToleranceMiB = maxInt64
	if verdict := highTolerance.Check(tolerantCard); !verdict.OK {
		t.Fatalf("high tolerance arithmetic flagged a valid sample: %+v", verdict)
	}
}

func TestCardSliceFieldsValidated(t *testing.T) {
	cases := map[string]func(*model.Card){
		"negative slice count": func(c *model.Card) { c.SliceCount = -1 },
		"negative used slices": func(c *model.Card) { c.UsedSlices = -1 },
		"used above capacity":  func(c *model.Card) { c.UsedSlices = c.SliceCount + 1 },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			sample := validSample()
			mutate(&sample.Card)
			if verdict := cfg.Check(sample); verdict.OK || !contains(verdict.Reasons, ReasonInvalidSample) {
				t.Fatalf("invalid slice card verdict = %+v", verdict)
			}
		})
	}
}

func TestLeaseSliceSumMismatch(t *testing.T) {
	sample := validSample()
	sample.Leases[0].Slices = 0 // card declares one used slice
	if verdict := cfg.Check(sample); verdict.OK || !contains(verdict.Reasons, ReasonSliceSumMismatch) {
		t.Fatalf("slice sum verdict = %+v", verdict)
	}

	sample = validSample()
	sample.Card.UsedSlices = 2 // one more used slice than the live lease
	if verdict := cfg.Check(sample); verdict.OK || !contains(verdict.Reasons, ReasonSliceSumMismatch) {
		t.Fatalf("extra used slice verdict = %+v", verdict)
	}

	sample = validSample()
	sample.Card.UsedSlices = 2
	tolerant := cfg
	tolerant.ToleranceSlices = 1
	if verdict := tolerant.Check(sample); !verdict.OK {
		t.Fatalf("slice tolerance rejected rounding: %+v", verdict)
	}
}

func TestLeaseSliceExceedsCardRejected(t *testing.T) {
	sample := validSample()
	sample.Leases[0].Slices = sample.Card.SliceCount + 1
	if verdict := cfg.Check(sample); verdict.OK || !contains(verdict.Reasons, ReasonInvalidLease) {
		t.Fatalf("oversized lease slice verdict = %+v", verdict)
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

func TestNegativeConfigFailsClosed(t *testing.T) {
	cases := map[string]func(*Config){
		"negative now":              func(c *Config) { c.NowMillis = -1 },
		"negative max age":          func(c *Config) { c.MaxAgeMillis = -1 },
		"negative memory tolerance": func(c *Config) { c.ToleranceMiB = -1 },
		"negative slice tolerance":  func(c *Config) { c.ToleranceSlices = -1 },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			c := cfg
			mutate(&c)
			verdict := c.Check(validSample())
			if verdict.OK || !contains(verdict.Reasons, ReasonInvalidConfig) {
				t.Fatalf("negative config verdict = %+v, want invalid_config", verdict)
			}
		})
	}
	// A negative clock must not turn an old sample into a pass.
	old := validSample()
	old.Card.MeasuredAtMillis = 1
	old.SampleAtMillis = 1
	c := cfg
	c.NowMillis = -1
	if verdict := c.Check(old); verdict.OK {
		t.Fatalf("negative clock admitted old sample: %+v", verdict)
	}
}
