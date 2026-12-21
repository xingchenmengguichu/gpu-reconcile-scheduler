package reconcile

import (
	"fmt"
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
//	            after Warmup samples; gaps <= SoftMiB pass and reset S, and gaps
//	            > HardMiB reject immediately.
//	baseline:   learn the per-card mean gap for BaselineWarmup samples, then run
//	            the same statistic on gap - baseline. A static offset is absorbed;
//	            only a gap that appears after the warmup alarms. A gap present at
//	            t=0 is absorbed by design, which is a safety boundary. After
//	            warmup the SoftMiB/HardMiB pass/reject rules apply to the raw gap
//	            and sub-soft samples reset S.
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

// Validate checks the sequential gate configuration and fails closed on an
// unknown mode, non-finite or negative thresholds/reference, negative soft,
// hard, or warmup bounds, and negative gate margin/age/clock values. An empty
// mode is accepted and treated as hysteresis. Zero values are accepted.
func (cfg SequentialConfig) Validate() error {
	mode := cfg.Mode
	if mode == "" {
		mode = ModeHysteresis
	}
	switch mode {
	case ModeHysteresis, ModeBaseline:
	default:
		return fmt.Errorf("reconcile: unknown sequential mode %q", cfg.Mode)
	}
	if !finiteNonNegative(cfg.ReferenceMiB) {
		return fmt.Errorf("reconcile: sequential reference must be finite and >= 0")
	}
	if !finiteNonNegative(cfg.ThresholdMiB) {
		return fmt.Errorf("reconcile: sequential threshold must be finite and >= 0")
	}
	if cfg.SoftMiB < 0 {
		return fmt.Errorf("reconcile: sequential soft threshold must be >= 0")
	}
	if cfg.HardMiB < 0 {
		return fmt.Errorf("reconcile: sequential hard threshold must be >= 0")
	}
	if cfg.Warmup < 0 {
		return fmt.Errorf("reconcile: sequential warmup must be >= 0")
	}
	if cfg.BaselineWarmup < 0 {
		return fmt.Errorf("reconcile: sequential baseline warmup must be >= 0")
	}
	if cfg.Gate.MarginMiB < 0 || cfg.Gate.MaxAgeMillis < 0 || cfg.Gate.DeclaredMaxAgeMillis < 0 || cfg.Gate.NowMillis < 0 {
		return fmt.Errorf("reconcile: sequential gate margin, max age, declared max age, and clock must be >= 0")
	}
	return nil
}

func finiteNonNegative(value float64) bool {
	return value >= 0 && !math.IsNaN(value) && !math.IsInf(value, 0)
}

// NewSequential validates cfg and creates a sequential gate. An empty Mode
// selects hysteresis. Invalid configuration fails closed with an error.
func NewSequential(cfg SequentialConfig) (*Sequential, error) {
	if cfg.Mode == "" {
		cfg.Mode = ModeHysteresis
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &Sequential{cfg: cfg, cards: make(map[string]*sequentialState)}, nil
}

// gapMiB converts the signed declared-minus-measured gap without int64
// overflow. float64 subtraction keeps extreme int64 card fields finite.
func gapMiB(card model.Card) float64 {
	return float64(card.DeclaredFreeMiB) - float64(card.MeasuredFreeMiB)
}

// Observe advances the per-card statistic with one fresh telemetry sample. A
// stale card or a disabled gate leaves the state unchanged.
func (s *Sequential) Observe(card model.Card) {
	if s.cfg.Gate.Disabled || card.Stale || card.ID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.cards[card.ID]
	if st == nil {
		st = &sequentialState{}
		s.cards[card.ID] = st
	}
	gap := gapMiB(card)
	if s.cfg.Mode == ModeBaseline {
		warmup := s.cfg.BaselineWarmup
		if st.baselineN < warmup {
			st.baselineSum += gap
			st.baselineN++
			st.baseline = st.baselineSum / float64(st.baselineN)
			return
		}
		if warmup == 0 {
			st.baseline = 0
		}
		st.samples++
		if gap <= float64(s.cfg.SoftMiB) {
			// Sub-soft gaps pass and reset the statistic so repeated small
			// gaps cannot accumulate into a later alarm.
			st.score = 0
			return
		}
		st.score = math.Max(0, st.score+(gap-st.baseline)-s.cfg.ReferenceMiB)
		st.score = capScore(st.score, s.cfg.ThresholdMiB)
		return
	}
	st.samples++
	if gap <= float64(s.cfg.SoftMiB) {
		st.score = 0
		return
	}
	st.score = math.Max(0, st.score+gap-s.cfg.ReferenceMiB)
	st.score = capScore(st.score, s.cfg.ThresholdMiB)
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
	gap := gapMiB(card)
	if s.cfg.HardMiB > 0 && gap > float64(s.cfg.HardMiB) {
		return model.Decision{Admit: false, Reason: ReasonGapHard}
	}
	if gap <= float64(s.cfg.SoftMiB) {
		return fixed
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
