package reconcile

import (
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestGate(t *testing.T) {
	gate := Gate{MarginMiB: 512}
	card := model.Card{ID: "card-0", MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 4096}

	cases := []struct {
		name string
		pod  model.Pod
		want bool
	}{
		{"exact request with margin", model.Pod{MemoryMiB: 4096}, false},
		{"request below measured minus margin", model.Pod{MemoryMiB: 3072}, true},
		{"request above measured", model.Pod{MemoryMiB: 5000}, false},
	}
	for _, tc := range cases {
		if got := gate.Check(tc.pod, card).Admit; got != tc.want {
			t.Fatalf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestGateRejectsStale(t *testing.T) {
	gate := Gate{MarginMiB: 512}
	card := model.Card{ID: "card-0", MemoryMiB: 8192, MeasuredFreeMiB: 8192, Stale: true}
	if gate.Check(model.Pod{MemoryMiB: 1024}, card).Admit {
		t.Fatal("stale telemetry must be rejected")
	}
}
