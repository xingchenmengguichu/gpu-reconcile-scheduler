package reconcile

import (
	"math"
	"sync"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// ReasonGapHard reports a single sample whose declared-minus-measured gap
// exceeds the hard threshold. ReasonCUSUM reports a persistent gap confirmed by
// the sequential statistic.
const (
	ReasonGapHard = "gap_hard"
	ReasonCUSUM   = "cusum_gap"
)

// Sequential gate modes. The zero value is treated as ModeHysteresis.
const (
	ModeHysteresis = "hysteresis"
	ModeBaseline   = "baseline"
)

// SequentialConfig configures an opt-in sequential gate layered on the fixed
// Gate. The fixed gate remains the default path; a caller uses Sequential only
// when it explicitly wants the archived sequential behavior.
//
// The statistic is the signed gap declaredFree - measuredFree, in MiB:
//
//	hysteresis: S = max(0, S + gap - ReferenceMiB), alarm when S >= ThresholdMiB
//	            after Warmup samples; gaps <= SoftMiB pass and gaps > HardMiB
//	            reject immediately.
//	baseline:   learn the per-card mean gap for BaselineWarmup samples, then run
//	            the same statistic on gap - baseline. A static offset is absorbed;
//	            only a gap that appears after the warmup alarms. A gap present at
//	            t=0 is absorbed by design, which is a safety boundary.
type SequentialConfig struct {
	Gate           Gate
	Mode           string
	SoftMiB        int64
	HardMiB        int64
	ReferenceMiB   float64
	ThresholdMiB   float64
	Warmup         int
	BaselineWarmup int
}

type sequentialState struct {
	score       float64
	samples     int
	baselineSum float64
	baselineN   int
	baseline    float64
}

// Sequential observes per-card gap samples and evaluates the fixed gate plus
// the sequential alarm. Observe advances the state; Check only reads it, so a
// read-only precheck cannot pollute the statistic. Callers must call Observe
// once per new telemetry sample and then Check.
type Sequential struct {
	mu    sync.Mutex
	cfg   SequentialConfig
	cards map[string]*sequentialState
}

// NewSequential creates a sequential gate. An empty Mode selects hysteresis.
func NewSequential(cfg SequentialConfig) *Sequential {
	if cfg.Mode == "" {
		cfg.Mode = ModeHysteresis
	}
	return &Sequential{cfg: cfg, cards: make(map[string]*sequentialState)}
}

// Observe advances the per-card statistic with one fresh telemetry sample. A
// stale card or a disabled gate leaves the state unchanged.
func (s *Sequential) Observe(card model.Card) {
	if s.cfg.Gate.Disabled || card.Stale || card.ID == "" {
		return
	}
	gap := float64(card.DeclaredFreeMiB - card.MeasuredFreeMiB)
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.cards[card.ID]
	if st == nil {
		st = &sequentialState{}
		s.cards[card.ID] = st
	}
	if s.cfg.Mode == ModeBaseline {
		warmup := s.cfg.BaselineWarmup
		if warmup < 0 {
			warmup = 0
		}
		if st.baselineN < warmup {
			st.baselineSum += gap
			st.baselineN++
			st.baseline = st.baselineSum / float64(st.baselineN)
			return
		}
		if warmup == 0 {
			st.baseline = 0
		}
		st.score = math.Max(0, st.score+(gap-st.baseline)-s.cfg.ReferenceMiB)
		st.score = capScore(st.score, s.cfg.ThresholdMiB)
		st.samples++
		return
	}
	st.score = math.Max(0, st.score+gap-s.cfg.ReferenceMiB)
	st.score = capScore(st.score, s.cfg.ThresholdMiB)
	st.samples++
}

// Check applies the fixed gate and the sequential alarm for one request. It
// does not mutate any state. A disabled gate or a stale/unsafe fixed decision
// is returned unchanged.
func (s *Sequential) Check(pod model.Pod, card model.Card) model.Decision {
	if s.cfg.Gate.Disabled {
		return model.Decision{Admit: true, Reason: ReasonOK}
	}
	fixed := s.cfg.Gate.Check(pod, card)
	if !fixed.Admit {
		return fixed
	}
	gap := card.DeclaredFreeMiB - card.MeasuredFreeMiB
	if s.cfg.HardMiB > 0 && gap > s.cfg.HardMiB {
		return model.Decision{Admit: false, Reason: ReasonGapHard}
	}
	s.mu.Lock()
	st := s.cards[card.ID]
	var score float64
	samples := 0
	if st != nil {
		score, samples = st.score, st.samples
	}
	baselineN := 0
	if st != nil {
		baselineN = st.baselineN
	}
	s.mu.Unlock()

	if s.cfg.Mode == ModeBaseline {
		if baselineN < s.cfg.BaselineWarmup {
			return fixed
		}
		if samples >= s.cfg.Warmup && score >= s.cfg.ThresholdMiB {
			return model.Decision{Admit: false, Reason: ReasonCUSUM}
		}
		return fixed
	}
	if gap <= s.cfg.SoftMiB {
		return fixed
	}
	if samples >= s.cfg.Warmup && score >= s.cfg.ThresholdMiB {
		return model.Decision{Admit: false, Reason: ReasonCUSUM}
	}
	return fixed
}

// Score returns the current sequential statistic for a card (for diagnostics).
func (s *Sequential) Score(cardID string) float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if st := s.cards[cardID]; st != nil {
		return st.score
	}
	return 0
}

// Samples returns the number of observations folded into the statistic.
func (s *Sequential) Samples(cardID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if st := s.cards[cardID]; st != nil {
		return st.samples
	}
	return 0
}

func capScore(score, threshold float64) float64 {
	limit := 2 * threshold
	if limit <= 0 {
		limit = 2
	}
	if score > limit {
		return limit
	}
	return score
}
