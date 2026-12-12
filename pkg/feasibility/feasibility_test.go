package feasibility

import (
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestFits(t *testing.T) {
	checker := Checker{}
	card := model.Card{ID: "card-0", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 4096}
	cases := []struct {
		name string
		pod  model.Pod
		want bool
	}{
		{"fits", model.Pod{Slices: 1, MemoryMiB: 2048}, true},
		{"too many slices", model.Pod{Slices: 5, MemoryMiB: 1024}, false},
		{"too much memory", model.Pod{Slices: 1, MemoryMiB: 4097}, false},
	}
	for _, tc := range cases {
		if got := checker.Fits(tc.pod, card); got != tc.want {
			t.Fatalf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestFitsRejectsNegativeRequest(t *testing.T) {
	checker := Checker{}
	card := model.Card{ID: "card-0", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192}
	if decision := checker.Check(model.Pod{Slices: -1, MemoryMiB: 1024}, card); decision.Admit || decision.Reason != ReasonInvalidRequest {
		t.Fatalf("negative slices: %+v", decision)
	}
	if decision := checker.Check(model.Pod{Slices: 1, MemoryMiB: -1}, card); decision.Admit || decision.Reason != ReasonInvalidRequest {
		t.Fatalf("negative memory: %+v", decision)
	}
}

func TestFitsRejectsStale(t *testing.T) {
	checker := Checker{}
	card := model.Card{ID: "card-0", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, Stale: true}
	if checker.Fits(model.Pod{Slices: 1, MemoryMiB: 1024}, card) {
		t.Fatal("stale card must not be feasible")
	}
}
