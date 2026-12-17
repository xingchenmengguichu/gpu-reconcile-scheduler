package ledger

import (
	"math"
	"reflect"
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
