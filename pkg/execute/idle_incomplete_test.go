package execute

import (
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/directory"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
)

func TestNewIdleCUSUMRejectsIncompleteExecutor(t *testing.T) {
	cases := []*Executor{
		nil,
		{},
		{Leases: lease.New()},
		{Directory: directory.New(nil)},
	}
	for i, exec := range cases {
		if _, err := NewIdleCUSUM(exec, IdleCUSUMConfig{}); err == nil {
			t.Fatalf("case %d: incomplete executor was accepted", i)
		}
	}
}

func TestIdleCUSUMIncompleteExecutorFailsClosed(t *testing.T) {
	for i, exec := range []*Executor{{}, {Leases: lease.New()}} {
		detector := &IdleCUSUM{exec: exec}
		if decision, err := detector.Observe("lease-1", 0.9, 100); err == nil || decision != IdleNone {
			t.Fatalf("case %d: Observe = (%q, %v), want error", i, decision, err)
		}
		if got := detector.Score("lease-1"); got != 0 {
			t.Fatalf("case %d: Score = %v, want 0", i, got)
		}
		if detector.Buffered("lease-1") {
			t.Fatalf("case %d: Buffered = true, want false", i)
		}
	}
}
