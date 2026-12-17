package ledger

import "testing"

func BenchmarkAllocate(b *testing.B) {
	const tenants = 100
	targets := make([]float64, tenants)
	demand := make([]int, tenants)
	for i := range targets {
		targets[i] = 100.0 / tenants
		demand[i] = 10
	}
	l := New(targets, true)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		l.Allocate(demand, 100)
	}
}

func BenchmarkAllocateStale(b *testing.B) {
	const tenants = 100
	targets := make([]float64, tenants)
	demand := make([]int, tenants)
	for i := range targets {
		targets[i] = 100.0 / tenants
		demand[i] = 10
	}
	l := New(targets, false)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		l.Allocate(demand, 100)
	}
}

func BenchmarkAllocateCumulativeLarge(b *testing.B) {
	const (
		tenants = 512
		slots   = 512
	)
	targets := make([]float64, tenants)
	demand := make([]int, tenants)
	for i := range targets {
		targets[i] = float64((i%7)+1) * 100 / (float64(tenants) * 4)
		demand[i] = 4
	}
	l := New(targets, true)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		l.Allocate(demand, slots)
	}
}
