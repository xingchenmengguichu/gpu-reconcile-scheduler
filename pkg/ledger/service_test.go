package ledger

import (
	"math"
	"reflect"
	"sync"
	"testing"
)

func TestServiceLedgerHalfLifeDecay(t *testing.T) {
	l := NewService(nil, 1)
	l.Observe("a", 8)
	if got := l.Usage("a"); got != 8 {
		t.Fatalf("usage = %f, want 8", got)
	}
	l.Decay()
	if got := l.Usage("a"); math.Abs(got-4) > 1e-9 {
		t.Fatalf("usage after one half-life = %f, want 4", got)
	}
	l.Decay()
	if got := l.Usage("a"); math.Abs(got-2) > 1e-9 {
		t.Fatalf("usage after two half-lives = %f, want 2", got)
	}
}

func TestServiceLedgerLeastServedFirst(t *testing.T) {
	l := NewService(nil, 10)
	l.Observe("a", 10)
	got := l.Order([]string{"a", "b"})
	if want := []string{"b", "a"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
}

func TestServiceLedgerWeights(t *testing.T) {
	l := NewService(map[string]float64{"a": 5, "b": 3, "c": 2}, 10)
	l.Observe("a", 10)
	l.Observe("b", 6)
	l.Observe("c", 4)
	got := l.Order([]string{"a", "b", "c"})
	if want := []string{"a", "b", "c"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("equal weighted shares should tie-break by name: %v", got)
	}
	l.Observe("a", 10)
	got = l.Order([]string{"a", "b", "c"})
	if want := []string{"b", "c", "a"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
}

func TestServiceLedgerDisabled(t *testing.T) {
	l := NewService(map[string]float64{"a": 1}, 0)
	l.Observe("a", 10)
	l.Decay()
	if l.Enabled() || l.Share("a") != 0 || l.Usage("a") != 0 {
		t.Fatalf("disabled ledger changed: enabled=%v share=%f usage=%f", l.Enabled(), l.Share("a"), l.Usage("a"))
	}
	if got := l.Order([]string{"b", "a"}); !reflect.DeepEqual(got, []string{"b", "a"}) {
		t.Fatalf("disabled ledger must preserve input order: %v", got)
	}
}

func TestServiceLedgerMissingWeightAndTenant(t *testing.T) {
	l := NewService(map[string]float64{"a": 0}, 10)
	l.Observe("a", 10)
	l.Observe("b", 5)
	if got := l.Share("a"); math.Abs(got-10) > 1e-9 {
		t.Fatalf("zero weight should fall back to 1: %f", got)
	}
	if got := l.Order([]string{"a", "b", "c"}); !reflect.DeepEqual(got, []string{"c", "b", "a"}) {
		t.Fatalf("order = %v, want c b a", got)
	}
}

func TestServiceLedgerDeterministic(t *testing.T) {
	l := NewService(map[string]float64{"a": 1, "b": 1}, 4)
	l.Observe("a", 3)
	l.Observe("b", 3)
	first := l.Order([]string{"b", "a"})
	second := l.Order([]string{"b", "a"})
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("order changed: %v versus %v", first, second)
	}
}

func TestValidateServiceConfig(t *testing.T) {
	if err := ValidateServiceConfig(map[string]float64{"a": 1, "b": 0, "c": -2}, 0); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	cases := []struct {
		name     string
		weights  map[string]float64
		halfLife float64
	}{
		{"nan weight", map[string]float64{"a": math.NaN()}, 1},
		{"pos inf weight", map[string]float64{"a": math.Inf(1)}, 1},
		{"neg inf weight", map[string]float64{"a": math.Inf(-1)}, 1},
		{"nan half-life", nil, math.NaN()},
		{"pos inf half-life", nil, math.Inf(1)},
		{"neg inf half-life", nil, math.Inf(-1)},
		{"negative half-life", nil, -1},
	}
	for _, tc := range cases {
		if err := ValidateServiceConfig(tc.weights, tc.halfLife); err == nil {
			t.Errorf("%s: ValidateServiceConfig accepted invalid config", tc.name)
		}
	}
}

func TestServiceLedgerNonFiniteWeightsFallBackDeterministically(t *testing.T) {
	l := NewService(map[string]float64{
		"a": math.NaN(),
		"b": math.Inf(1),
		"c": math.Inf(-1),
		"d": 2,
	}, 10)
	for _, tenant := range []string{"a", "b", "c", "d"} {
		l.Observe(tenant, 10)
	}
	if got := l.Share("a"); got != 10 {
		t.Fatalf("NaN weight share = %v, want 10", got)
	}
	if got := l.Share("b"); got != 10 {
		t.Fatalf("+Inf weight share = %v, want 10", got)
	}
	if got := l.Share("c"); got != 10 {
		t.Fatalf("-Inf weight share = %v, want 10", got)
	}
	if got := l.Share("d"); got != 5 {
		t.Fatalf("finite weight share = %v, want 5", got)
	}
	want := []string{"d", "a", "b", "c"}
	if got := l.Order([]string{"d", "c", "b", "a"}); !reflect.DeepEqual(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
	if got := l.Order([]string{"c", "a", "d", "b"}); !reflect.DeepEqual(got, want) {
		t.Fatalf("order is not deterministic: %v, want %v", got, want)
	}
}

func TestServiceLedgerNonFiniteHalfLifeDisables(t *testing.T) {
	for name, halfLife := range map[string]float64{
		"nan": math.NaN(),
		"pos": math.Inf(1),
		"neg": math.Inf(-1),
	} {
		l := NewService(map[string]float64{"a": 1}, halfLife)
		l.Observe("a", 10)
		l.Decay()
		if l.Enabled() || l.Usage("a") != 0 || l.Share("a") != 0 {
			t.Fatalf("%s half-life: enabled=%v usage=%v share=%v", name, l.Enabled(), l.Usage("a"), l.Share("a"))
		}
		if got := l.Order([]string{"b", "a"}); !reflect.DeepEqual(got, []string{"b", "a"}) {
			t.Fatalf("%s half-life order = %v, want input order", name, got)
		}
	}
}

func TestServiceLedgerConcurrentAccess(t *testing.T) {
	l := NewService(map[string]float64{"a": 1, "b": 2}, 4)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				l.Observe("a", 1)
				l.Observe("b", 1)
				l.Decay()
				_ = l.Share("a")
				_ = l.Order([]string{"a", "b"})
			}
		}()
	}
	wg.Wait()
	if l.Usage("a") <= 0 || l.Usage("b") <= 0 {
		t.Fatalf("concurrent observations were lost: a=%v b=%v", l.Usage("a"), l.Usage("b"))
	}
}

func TestServiceLedgerDecayPrunesNearZeroAndReset(t *testing.T) {
	l := NewService(nil, 1)
	l.Observe("stale", 8)
	l.Observe("active", 8)
	for i := 0; i < 60; i++ {
		l.Decay()
		l.Observe("active", 8)
	}
	if _, exists := l.usage["stale"]; exists {
		t.Fatalf("stale tenant remained after decay: %v", l.usage["stale"])
	}
	if got := l.Usage("stale"); got != 0 {
		t.Fatalf("stale usage = %v, want 0", got)
	}
	if len(l.usage) != 1 || l.Usage("active") <= 0 {
		t.Fatalf("active tenant lost during prune: %v", l.usage)
	}
	l.Reset()
	if len(l.usage) != 0 || l.Usage("active") != 0 || l.Share("active") != 0 {
		t.Fatalf("Reset did not clear usage: %v", l.usage)
	}
	l.Observe("active", 4)
	if got := l.Usage("active"); got != 4 {
		t.Fatalf("usage after Reset = %v, want 4", got)
	}
	var nilLedger *ServiceLedger
	nilLedger.Reset()
}
