package metrics

import (
	"strings"
	"sync"
	"testing"
)

func TestWritePrometheus(t *testing.T) {
	r := New()
	r.Add("requests_total", Labels{"method": "filter"}, 2)
	r.Set("gap_mib", Labels{"node": "node-0", "card": "card-0"}, 1088)
	r.Observe("duration_seconds", nil, 0.02)

	var b strings.Builder
	if err := r.WritePrometheus(&b); err != nil {
		t.Fatal(err)
	}
	out := b.String()

	want := []string{
		"# TYPE gap_mib gauge",
		`gap_mib{card="card-0",node="node-0"} 1088`,
		"# TYPE requests_total counter",
		`requests_total{method="filter"} 2`,
		"# TYPE duration_seconds histogram",
		`duration_seconds_bucket{le="0.001"} 0`,
		`duration_seconds_bucket{le="0.025"} 1`,
		`duration_seconds_bucket{le="+Inf"} 1`,
		"duration_seconds_sum 0.02",
		"duration_seconds_count 1",
	}
	for _, line := range want {
		if !strings.Contains(out, line) {
			t.Fatalf("output is missing %q:\n%s", line, out)
		}
	}
}

func TestLabelEscaping(t *testing.T) {
	r := New()
	r.Add("events_total", Labels{"detail": `a"b\c`}, 1)
	var b strings.Builder
	if err := r.WritePrometheus(&b); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), `events_total{detail="a\"b\\c"} 1`) {
		t.Fatalf("unexpected output:\n%s", b.String())
	}
}

func TestConcurrentAdd(t *testing.T) {
	r := New()
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.Add("requests_total", nil, 1)
		}()
	}
	wg.Wait()

	var b strings.Builder
	if err := r.WritePrometheus(&b); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "requests_total 100") {
		t.Fatalf("unexpected output:\n%s", b.String())
	}
}

func TestDelete(t *testing.T) {
	r := New()
	r.Set("gap_mib", Labels{"card": "card-0"}, 4096)
	r.Delete("gap_mib")

	var b strings.Builder
	if err := r.WritePrometheus(&b); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(b.String(), "gap_mib") {
		t.Fatalf("deleted metric is still present:\n%s", b.String())
	}
}

func TestMetricTypeIsImmutable(t *testing.T) {
	r := New()
	r.Add("mixed_total", nil, 1)
	r.Set("mixed_total", nil, 42)
	r.Observe("mixed_total", nil, 0.5)

	var b strings.Builder
	if err := r.WritePrometheus(&b); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	if !strings.Contains(out, "# TYPE mixed_total counter") || !strings.Contains(out, "mixed_total 1") {
		t.Fatalf("metric type changed or value was overwritten:\n%s", out)
	}
	if strings.Contains(out, "mixed_total_sum") {
		t.Fatalf("histogram write was applied to a counter:\n%s", out)
	}
}

func TestReplaceGauge(t *testing.T) {
	r := New()
	r.Set("cards", Labels{"card": "old"}, 1)
	r.ReplaceGauge("cards", []Series{
		{Labels: Labels{"card": "a"}, Value: 2},
		{Labels: Labels{"card": "b"}, Value: 3},
	})
	var b strings.Builder
	if err := r.WritePrometheus(&b); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	if strings.Contains(out, `card="old"`) {
		t.Fatalf("old series survived replacement:\n%s", out)
	}
	if !strings.Contains(out, `cards{card="a"} 2`) || !strings.Contains(out, `cards{card="b"} 3`) {
		t.Fatalf("new series missing:\n%s", out)
	}
}
