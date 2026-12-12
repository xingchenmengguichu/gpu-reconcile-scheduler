package telemetry

import (
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

// degradedSample models a collector tick. The sampler keeps a fixed delay; a
// missing publish is represented by not appending a sample.
type degradedSample struct {
	tick    int64
	freeMiB int64
}

type degradedSampler struct {
	delay   int
	samples []degradedSample
}

func (s *degradedSampler) push(sample degradedSample) {
	s.samples = append(s.samples, sample)
}

func (s *degradedSampler) visible() (degradedSample, bool) {
	if len(s.samples) <= s.delay {
		return degradedSample{}, false
	}
	return s.samples[len(s.samples)-1-s.delay], true
}

func quantizeMiB(value, granularity int64) int64 {
	if granularity <= 0 {
		return value
	}
	return ((value + granularity/2) / granularity) * granularity
}

func TestDegradedSamplerDelayAgesTheVisibleSample(t *testing.T) {
	sampler := &degradedSampler{delay: 2}
	sampler.push(degradedSample{tick: 10, freeMiB: 8192})
	sampler.push(degradedSample{tick: 11, freeMiB: 8192})
	sampler.push(degradedSample{tick: 12, freeMiB: 8192})
	visible, ok := sampler.visible()
	if !ok || visible.tick != 10 {
		t.Fatalf("visible sample = %+v, want tick 10", visible)
	}
	card := model.Card{
		ID: "card-0", Node: "node-0", SliceCount: 4, MemoryMiB: 8192,
		DeclaredFreeMiB: 8192, MeasuredFreeMiB: visible.freeMiB,
		MeasuredAtMillis: visible.tick * 1000,
	}
	gate := reconcile.Gate{MaxAgeMillis: 1500, NowMillis: 12000}
	if decision := gate.Check(model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024}, card); decision.Admit {
		t.Fatalf("delayed sample should be stale: %+v", decision)
	}
	gate.MaxAgeMillis = 2500
	if decision := gate.Check(model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024}, card); !decision.Admit {
		t.Fatalf("a fresh-enough delayed sample should admit: %+v", decision)
	}
}

func TestDegradedSamplerMissingWindowRecovers(t *testing.T) {
	card := model.Card{
		ID: "card-0", Node: "node-0", SliceCount: 4, MemoryMiB: 8192,
		DeclaredFreeMiB: 8192, MeasuredFreeMiB: 4096, MeasuredAtMillis: 1000,
	}
	gate := reconcile.Gate{MaxAgeMillis: 1500, NowMillis: 3000}
	if decision := gate.Check(model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024}, card); decision.Admit {
		t.Fatalf("a missing publish should age the card into stale: %+v", decision)
	}
	card.MeasuredAtMillis = 3000
	if decision := gate.Check(model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024}, card); !decision.Admit {
		t.Fatalf("the next publish should recover the card: %+v", decision)
	}
}

func TestQuantizationCanHideAnUnalignedGap(t *testing.T) {
	const (
		trueFree = int64(4075)
		request  = int64(4080)
	)
	if got := quantizeMiB(trueFree, 0); got != trueFree {
		t.Fatalf("no granularity = %d, want %d", got, trueFree)
	}
	if got := quantizeMiB(trueFree, 16); got != 4080 {
		t.Fatalf("16 MiB quantization = %d, want 4080", got)
	}
	if got := quantizeMiB(trueFree, 64); got != 4096 {
		t.Fatalf("64 MiB quantization = %d, want 4096", got)
	}
	exact := model.Card{MeasuredFreeMiB: trueFree, DeclaredFreeMiB: 8192}
	if decision := (reconcile.Gate{}).Check(model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: request}, exact); decision.Admit {
		t.Fatalf("exact sample should reject the request: %+v", decision)
	}
	rounded := model.Card{MeasuredFreeMiB: quantizeMiB(trueFree, 16), DeclaredFreeMiB: 8192}
	if decision := (reconcile.Gate{}).Check(model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: request}, rounded); !decision.Admit {
		t.Fatalf("quantized sample should admit, demonstrating the blind spot: %+v", decision)
	}
}
