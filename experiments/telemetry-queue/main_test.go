package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/experiments/internal/artifactmeta"
)

const (
	frozenCSVPath       = "data/telemetry-queue.csv"
	frozenRepeatCSVPath = "data/telemetry-queue-repeat.csv"
	frozenCSVSHA256     = "d58990deca35f2b88eeb8c3562d2806ab8caa23de1071c91620ff494f973049e"
)

type expectedLoad struct {
	name  string
	cards int
	pods  int
}

type expectedConfig struct {
	arm          string
	profile      string
	refreshTicks int
	maxAgeMillis int64
	marginMiB    int64
}

type hypothesisVerdict struct {
	Name      string
	Supported bool
}

type evaluation struct {
	verdicts []hypothesisVerdict

	h1a, h1b      bool
	h2a, h2b, h2c bool
	h3a, h3b      bool
	h4a, h4b, h4c bool

	h1Covered          int
	h3aPairs           int
	h3aAdaptiveUnsafe  int
	h3aGateUnsafe      int
	h3bPairs           int
	h3bWaitWaiting     int64
	h3bGateWaiting     int64
	h3bWaitCompleted   int
	h3bGateCompleted   int
	h3bWaitMisses      int
	h3bGateMisses      int
	h4Axes             int
	h4StartViolations  int
	h4UnsafeViolations int
	h4StrictStartLoss  int
	h4StrictUnsafeLoss int
}

var expectedLoads = []expectedLoad{
	{name: "light", cards: 10, pods: 120},
	{name: "medium", cards: 7, pods: 160},
	{name: "tight", cards: 5, pods: 200},
}

var expectedConfigs = []expectedConfig{
	{arm: armDeclaredOnly, profile: profileSlow2000, refreshTicks: 4, maxAgeMillis: 0, marginMiB: 0},
	{arm: armGate, profile: profileSlow2000, refreshTicks: 4, maxAgeMillis: 2_000, marginMiB: 0},
	{arm: armGate, profile: profileSlow2000, refreshTicks: 4, maxAgeMillis: 2_000, marginMiB: 64},
	{arm: armGate, profile: profileSlow2000, refreshTicks: 4, maxAgeMillis: 2_000, marginMiB: 128},
	{arm: armGate, profile: profileSlow2000, refreshTicks: 4, maxAgeMillis: 2_000, marginMiB: 256},
	{arm: armAdaptiveMargin, profile: profileSlow2000, refreshTicks: 4, maxAgeMillis: 2_000, marginMiB: 0},
	{arm: armWaitFresh, profile: profileSlow2000, refreshTicks: 4, maxAgeMillis: 1_000, marginMiB: 256},
	{arm: armGate, profile: profileFast2000, refreshTicks: 2, maxAgeMillis: 2_000, marginMiB: 128},
	{arm: armAdaptiveMargin, profile: profileFast2000, refreshTicks: 2, maxAgeMillis: 2_000, marginMiB: 0},
	{arm: armGate, profile: profileSlow1000, refreshTicks: 4, maxAgeMillis: 1_000, marginMiB: 128},
	{arm: armAdaptiveMargin, profile: profileSlow1000, refreshTicks: 4, maxAgeMillis: 1_000, marginMiB: 0},
	{arm: armGateOffAge, profile: profileSlowOff, refreshTicks: 4, maxAgeMillis: 0, marginMiB: 128},
}

// TestFrozenCriteria pins the deterministic CSV to the pre-registered grid,
// validity checks, hypotheses, exact cells, and aggregate verdicts in README.md.
func TestFrozenCriteria(t *testing.T) {
	data, err := os.ReadFile(frozenCSVPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := sha256Hex(data); got != frozenCSVSHA256 {
		t.Fatalf("%s SHA-256 = %s; rerun the experiment before editing the test", frozenCSVPath, got)
	}
	records := readCSV(t, frozenCSVPath)
	if len(records) != 1_441 {
		t.Fatalf("records = %d, want 1441 including header", len(records))
	}
	if !reflect.DeepEqual(records[0], csvHeader) {
		t.Fatalf("header = %v, want %v", records[0], csvHeader)
	}
	rows := make([]rawRow, 0, len(records)-1)
	for _, record := range records[1:] {
		rows = append(rows, parseRow(t, record))
	}
	if len(rows) != 1_440 {
		t.Fatalf("data rows = %d, want 1440", len(rows))
	}

	validateGrid(t, rows)
	byKey := make(map[string]rawRow, len(rows))
	for _, row := range rows {
		key := rowKey(row)
		if _, exists := byKey[key]; exists {
			t.Fatalf("duplicate row key %s", key)
		}
		byKey[key] = row
	}

	pins := []rawRow{
		{
			Load: "light", Seed: 1, Arm: armDeclaredOnly, Profile: profileSlow2000,
			NoiseSigmaMiB: 0, NoiseBiasMiB: 0, RefreshTicks: 4, MaxAgeMillis: 0, MarginMiB: 0,
			Cards: 10, Pods: 120, Ticks: 60, Attempts: 120, Started: 120, Completed: 120,
			DeadlineMisses: 0, DeadlineRejections: 0, UnsafeAdmits: 17, StaleAccepts: 43,
			FutureAccepts: 15, ExpiredAccepts: 22, FlaggedAccepts: 9, MissingAccepts: 12,
			MarginBandAccepts: 0, MarginBandRejects: 0, TrueShortfallRejects: 0,
			FalseRejects: 0, SliceRejects: 0, WaitP50Ticks: 0.000, WaitP95Ticks: 0.000,
			WaitingPodTicks: 0, UtilizationPercent: 15.969, EffectiveMarginMinMiB: 0, EffectiveMarginMaxMiB: 0,
		},
		{
			Load: "light", Seed: 1, Arm: armGate, Profile: profileSlow2000,
			NoiseSigmaMiB: 0, NoiseBiasMiB: 0, RefreshTicks: 4, MaxAgeMillis: 2_000, MarginMiB: 0,
			Cards: 10, Pods: 120, Ticks: 60, Attempts: 150, Started: 120, Completed: 120,
			DeadlineMisses: 0, DeadlineRejections: 0, UnsafeAdmits: 3, StaleAccepts: 0,
			FutureAccepts: 0, ExpiredAccepts: 0, FlaggedAccepts: 0, MissingAccepts: 0,
			MarginBandAccepts: 0, MarginBandRejects: 0, TrueShortfallRejects: 0,
			FalseRejects: 30, SliceRejects: 0, WaitP50Ticks: 0.000, WaitP95Ticks: 1.000,
			WaitingPodTicks: 30, UtilizationPercent: 15.969, EffectiveMarginMinMiB: 0, EffectiveMarginMaxMiB: 0,
		},
		{
			Load: "light", Seed: 1, Arm: armGate, Profile: profileSlow2000,
			NoiseSigmaMiB: 0, NoiseBiasMiB: 0, RefreshTicks: 4, MaxAgeMillis: 2_000, MarginMiB: 128,
			Cards: 10, Pods: 120, Ticks: 60, Attempts: 150, Started: 120, Completed: 120,
			DeadlineMisses: 0, DeadlineRejections: 0, UnsafeAdmits: 0, StaleAccepts: 0,
			FutureAccepts: 0, ExpiredAccepts: 0, FlaggedAccepts: 0, MissingAccepts: 0,
			MarginBandAccepts: 0, MarginBandRejects: 0, TrueShortfallRejects: 0,
			FalseRejects: 30, SliceRejects: 0, WaitP50Ticks: 0.000, WaitP95Ticks: 1.000,
			WaitingPodTicks: 30, UtilizationPercent: 15.969, EffectiveMarginMinMiB: 128, EffectiveMarginMaxMiB: 128,
		},
		{
			Load: "tight", Seed: 1, Arm: armGate, Profile: profileSlow2000,
			NoiseSigmaMiB: 64, NoiseBiasMiB: 32, RefreshTicks: 4, MaxAgeMillis: 2_000, MarginMiB: 0,
			Cards: 5, Pods: 200, Ticks: 60, Attempts: 1_579, Started: 200, Completed: 200,
			DeadlineMisses: 0, DeadlineRejections: 0, UnsafeAdmits: 28, StaleAccepts: 0,
			FutureAccepts: 0, ExpiredAccepts: 0, FlaggedAccepts: 0, MissingAccepts: 0,
			MarginBandAccepts: 0, MarginBandRejects: 0, TrueShortfallRejects: 593,
			FalseRejects: 786, SliceRejects: 0, WaitP50Ticks: 7.000, WaitP95Ticks: 14.000,
			WaitingPodTicks: 1_379, UtilizationPercent: 50.458, EffectiveMarginMinMiB: 0, EffectiveMarginMaxMiB: 0,
		},
		{
			Load: "tight", Seed: 1, Arm: armGate, Profile: profileSlow2000,
			NoiseSigmaMiB: 64, NoiseBiasMiB: 32, RefreshTicks: 4, MaxAgeMillis: 2_000, MarginMiB: 128,
			Cards: 5, Pods: 200, Ticks: 60, Attempts: 1_707, Started: 200, Completed: 200,
			DeadlineMisses: 0, DeadlineRejections: 0, UnsafeAdmits: 3, StaleAccepts: 0,
			FutureAccepts: 0, ExpiredAccepts: 0, FlaggedAccepts: 0, MissingAccepts: 0,
			MarginBandAccepts: 0, MarginBandRejects: 231, TrueShortfallRejects: 535,
			FalseRejects: 741, SliceRejects: 0, WaitP50Ticks: 8.000, WaitP95Ticks: 17.000,
			WaitingPodTicks: 1_507, UtilizationPercent: 50.458, EffectiveMarginMinMiB: 128, EffectiveMarginMaxMiB: 128,
		},
		{
			Load: "tight", Seed: 1, Arm: armGate, Profile: profileSlow2000,
			NoiseSigmaMiB: 64, NoiseBiasMiB: 32, RefreshTicks: 4, MaxAgeMillis: 2_000, MarginMiB: 256,
			Cards: 5, Pods: 200, Ticks: 60, Attempts: 1_845, Started: 200, Completed: 200,
			DeadlineMisses: 0, DeadlineRejections: 0, UnsafeAdmits: 0, StaleAccepts: 0,
			FutureAccepts: 0, ExpiredAccepts: 0, FlaggedAccepts: 0, MissingAccepts: 0,
			MarginBandAccepts: 19, MarginBandRejects: 338, TrueShortfallRejects: 353,
			FalseRejects: 954, SliceRejects: 0, WaitP50Ticks: 9.000, WaitP95Ticks: 18.000,
			WaitingPodTicks: 1_645, UtilizationPercent: 50.458, EffectiveMarginMinMiB: 256, EffectiveMarginMaxMiB: 256,
		},
		{
			Load: "tight", Seed: 20, Arm: armGateOffAge, Profile: profileSlowOff,
			NoiseSigmaMiB: 64, NoiseBiasMiB: 32, RefreshTicks: 4, MaxAgeMillis: 0, MarginMiB: 128,
			Cards: 5, Pods: 200, Ticks: 60, Attempts: 1_339, Started: 200, Completed: 200,
			DeadlineMisses: 0, DeadlineRejections: 0, UnsafeAdmits: 2, StaleAccepts: 43,
			FutureAccepts: 0, ExpiredAccepts: 32, FlaggedAccepts: 0, MissingAccepts: 11,
			MarginBandAccepts: 3, MarginBandRejects: 271, TrueShortfallRejects: 548,
			FalseRejects: 320, SliceRejects: 0, WaitP50Ticks: 6.000, WaitP95Ticks: 11.000,
			WaitingPodTicks: 1_139, UtilizationPercent: 48.917, EffectiveMarginMinMiB: 128, EffectiveMarginMaxMiB: 128,
		},
		{
			Load: "tight", Seed: 20, Arm: armWaitFresh, Profile: profileSlow2000,
			NoiseSigmaMiB: 64, NoiseBiasMiB: 32, RefreshTicks: 4, MaxAgeMillis: 1_000, MarginMiB: 256,
			Cards: 5, Pods: 200, Ticks: 60, Attempts: 2_226, Started: 200, Completed: 200,
			DeadlineMisses: 0, DeadlineRejections: 0, UnsafeAdmits: 0, StaleAccepts: 0,
			FutureAccepts: 0, ExpiredAccepts: 0, FlaggedAccepts: 0, MissingAccepts: 0,
			MarginBandAccepts: 17, MarginBandRejects: 219, TrueShortfallRejects: 375,
			FalseRejects: 1_432, SliceRejects: 0, WaitP50Ticks: 11.000, WaitP95Ticks: 20.000,
			WaitingPodTicks: 2_026, UtilizationPercent: 48.917, EffectiveMarginMinMiB: 256, EffectiveMarginMaxMiB: 256,
		},
		{
			Load: "medium", Seed: 7, Arm: armAdaptiveMargin, Profile: profileFast2000,
			NoiseSigmaMiB: 64, NoiseBiasMiB: 32, RefreshTicks: 2, MaxAgeMillis: 2_000, MarginMiB: 0,
			Cards: 7, Pods: 160, Ticks: 60, Attempts: 224, Started: 160, Completed: 160,
			DeadlineMisses: 0, DeadlineRejections: 0, UnsafeAdmits: 0, StaleAccepts: 0,
			FutureAccepts: 0, ExpiredAccepts: 0, FlaggedAccepts: 0, MissingAccepts: 0,
			MarginBandAccepts: 5, MarginBandRejects: 10, TrueShortfallRejects: 6,
			FalseRejects: 48, SliceRejects: 0, WaitP50Ticks: 0.000, WaitP95Ticks: 2.000,
			WaitingPodTicks: 64, UtilizationPercent: 26.577, EffectiveMarginMinMiB: 256, EffectiveMarginMaxMiB: 512,
		},
		{
			Load: "medium", Seed: 7, Arm: armGate, Profile: profileFast2000,
			NoiseSigmaMiB: 64, NoiseBiasMiB: 32, RefreshTicks: 2, MaxAgeMillis: 2_000, MarginMiB: 128,
			Cards: 7, Pods: 160, Ticks: 60, Attempts: 190, Started: 160, Completed: 160,
			DeadlineMisses: 0, DeadlineRejections: 0, UnsafeAdmits: 0, StaleAccepts: 0,
			FutureAccepts: 0, ExpiredAccepts: 0, FlaggedAccepts: 0, MissingAccepts: 0,
			MarginBandAccepts: 1, MarginBandRejects: 2, TrueShortfallRejects: 9,
			FalseRejects: 19, SliceRejects: 0, WaitP50Ticks: 0.000, WaitP95Ticks: 1.000,
			WaitingPodTicks: 30, UtilizationPercent: 26.577, EffectiveMarginMinMiB: 128, EffectiveMarginMaxMiB: 128,
		},
		{
			Load: "tight", Seed: 13, Arm: armAdaptiveMargin, Profile: profileSlow1000,
			NoiseSigmaMiB: 64, NoiseBiasMiB: 32, RefreshTicks: 4, MaxAgeMillis: 1_000, MarginMiB: 0,
			Cards: 5, Pods: 200, Ticks: 60, Attempts: 2_432, Started: 200, Completed: 200,
			DeadlineMisses: 0, DeadlineRejections: 0, UnsafeAdmits: 0, StaleAccepts: 0,
			FutureAccepts: 0, ExpiredAccepts: 0, FlaggedAccepts: 0, MissingAccepts: 0,
			MarginBandAccepts: 12, MarginBandRejects: 283, TrueShortfallRejects: 291,
			FalseRejects: 1_658, SliceRejects: 0, WaitP50Ticks: 12.000, WaitP95Ticks: 21.000,
			WaitingPodTicks: 2_232, UtilizationPercent: 49.667, EffectiveMarginMinMiB: 256, EffectiveMarginMaxMiB: 512,
		},
		{
			Load: "medium", Seed: 10, Arm: armGate, Profile: profileSlow1000,
			NoiseSigmaMiB: 0, NoiseBiasMiB: 0, RefreshTicks: 4, MaxAgeMillis: 1_000, MarginMiB: 128,
			Cards: 7, Pods: 160, Ticks: 60, Attempts: 494, Started: 160, Completed: 160,
			DeadlineMisses: 0, DeadlineRejections: 0, UnsafeAdmits: 0, StaleAccepts: 0,
			FutureAccepts: 0, ExpiredAccepts: 0, FlaggedAccepts: 0, MissingAccepts: 0,
			MarginBandAccepts: 0, MarginBandRejects: 13, TrueShortfallRejects: 15,
			FalseRejects: 306, SliceRejects: 0, WaitP50Ticks: 2.000, WaitP95Ticks: 5.000,
			WaitingPodTicks: 334, UtilizationPercent: 26.399, EffectiveMarginMinMiB: 128, EffectiveMarginMaxMiB: 128,
		},
	}
	for _, pin := range pins {
		key := rowKey(pin)
		got, ok := byKey[key]
		if !ok {
			t.Fatalf("missing pinned cell %s", key)
		}
		if got != pin {
			t.Fatalf("cell %s = %+v, want %+v", key, got, pin)
		}
	}

	repeat, err := os.ReadFile(frozenRepeatCSVPath)
	if err != nil {
		t.Fatal(err)
	}
	repeatMatches := bytes.Equal(data, repeat) && sha256Hex(repeat) == frozenCSVSHA256
	if !repeatMatches {
		t.Fatal("H5 failed: frozen CSV and repeat CSV differ or repeat hash differs")
	}
	got := evaluateHypotheses(t, rows, repeatMatches)
	want := evaluation{
		verdicts: []hypothesisVerdict{
			{Name: "H1", Supported: true},
			{Name: "H2", Supported: true},
			{Name: "H3", Supported: true},
			{Name: "H4", Supported: false},
			{Name: "H5", Supported: true},
		},
		h1a: true, h1b: true, h2a: true, h2b: true, h2c: true,
		h3a: true, h3b: true, h4a: true, h4b: true, h4c: false,
		h1Covered: 840, h3aPairs: 180, h3aAdaptiveUnsafe: 0, h3aGateUnsafe: 100,
		h3bPairs: 120, h3bWaitWaiting: 94_886, h3bGateWaiting: 68_356,
		h3bWaitCompleted: 19_200, h3bGateCompleted: 19_200, h3bWaitMisses: 11, h3bGateMisses: 0,
		h4Axes: 120, h4StartViolations: 0, h4UnsafeViolations: 0,
		h4StrictStartLoss: 0, h4StrictUnsafeLoss: 120,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("evaluation = %+v, want %+v", got, want)
	}

	checkPinnedTotals(t, rows)
}

func TestRepeatArtifactMatchesFrozen(t *testing.T) {
	base, err := os.ReadFile(frozenCSVPath)
	if err != nil {
		t.Fatal(err)
	}
	repeat, err := os.ReadFile(frozenRepeatCSVPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range []struct {
		path string
		data []byte
	}{
		{frozenCSVPath, base},
		{frozenRepeatCSVPath, repeat},
	} {
		if got := sha256Hex(file.data); got != frozenCSVSHA256 {
			t.Fatalf("%s SHA-256 = %s; want %s", file.path, got, frozenCSVSHA256)
		}
	}
	if !bytes.Equal(base, repeat) {
		t.Fatal("H5 failed: frozen CSV and repeat CSV differ")
	}
}

func TestArtifactSidecarMatchesArtifact(t *testing.T) {
	sidecarPath := filepath.Join("data", "telemetry-queue.csv.meta.json")
	root := filepath.Join("..", "..")
	if err := artifactmeta.Verify(sidecarPath, root); err != nil {
		t.Fatal(err)
	}
}

func validateGrid(t *testing.T, rows []rawRow) {
	t.Helper()
	index := 0
	for _, load := range expectedLoads {
		for seed := int64(1); seed <= 20; seed++ {
			for _, sigma := range []int{0, 64} {
				for _, config := range expectedConfigs {
					row := rows[index]
					index++
					if row.Load != load.name || row.Cards != load.cards || row.Pods != load.pods ||
						row.Seed != seed || row.Ticks != 60 {
						t.Fatalf("row %d load/seed/cards/pods/ticks = %s/%d/%d/%d/%d", index-1, row.Load, row.Seed, row.Cards, row.Pods, row.Ticks)
					}
					if row.NoiseSigmaMiB != sigma || row.NoiseBiasMiB != int64(sigma/2) {
						t.Fatalf("row %d noise = %d/%d, want %d/%d", index-1, row.NoiseSigmaMiB, row.NoiseBiasMiB, sigma, sigma/2)
					}
					if row.Arm != config.arm || row.Profile != config.profile ||
						row.RefreshTicks != config.refreshTicks || row.MaxAgeMillis != config.maxAgeMillis ||
						row.MarginMiB != config.marginMiB {
						t.Fatalf("row %d config = %+v, want %+v", index-1, row, config)
					}
					validateRow(t, row)
				}
			}
		}
	}
	if index != len(rows) {
		t.Fatalf("grid consumed %d rows, want %d", index, len(rows))
	}
}

func validateRow(t *testing.T, row rawRow) {
	t.Helper()
	key := rowKey(row)
	if row.Started > row.Pods || row.Completed > row.Started || row.DeadlineMisses > row.Pods {
		t.Fatalf("%s bounds: started=%d completed=%d pods=%d misses=%d", key, row.Started, row.Completed, row.Pods, row.DeadlineMisses)
	}
	if row.Attempts < row.Started {
		t.Fatalf("%s attempts %d < started %d", key, row.Attempts, row.Started)
	}
	if row.Started+row.DeadlineRejections != row.Pods {
		t.Fatalf("%s started+deadline_rejections = %d+%d, want %d", key, row.Started, row.DeadlineRejections, row.Pods)
	}
	rejects := row.MarginBandRejects + row.TrueShortfallRejects + row.FalseRejects + row.SliceRejects
	if row.Attempts-row.Started != rejects {
		t.Fatalf("%s reject partition: attempts-started=%d rejects=%d", key, row.Attempts-row.Started, rejects)
	}
	if row.StaleAccepts != row.ExpiredAccepts+row.FlaggedAccepts+row.MissingAccepts {
		t.Fatalf("%s stale partition: stale=%d expired=%d flagged=%d missing=%d", key, row.StaleAccepts, row.ExpiredAccepts, row.FlaggedAccepts, row.MissingAccepts)
	}
	if row.FutureAccepts+row.StaleAccepts > row.Started {
		t.Fatalf("%s stale+future accepts %d > started %d", key, row.StaleAccepts+row.FutureAccepts, row.Started)
	}
	if row.EffectiveMarginMinMiB > row.EffectiveMarginMaxMiB {
		t.Fatalf("%s effective margins %d > %d", key, row.EffectiveMarginMinMiB, row.EffectiveMarginMaxMiB)
	}
	switch row.Arm {
	case armDeclaredOnly:
		if row.EffectiveMarginMinMiB != 0 || row.EffectiveMarginMaxMiB != 0 {
			t.Fatalf("%s declared margins = %d/%d, want 0/0", key, row.EffectiveMarginMinMiB, row.EffectiveMarginMaxMiB)
		}
	case armAdaptiveMargin:
		bound := int64(3*row.NoiseSigmaMiB+row.NoiseSigmaMiB/2) + ambientStepMiB
		if row.EffectiveMarginMinMiB < bound {
			t.Fatalf("%s adaptive margin min %d < bound %d", key, row.EffectiveMarginMinMiB, bound)
		}
		if row.EffectiveMarginMaxMiB > adaptiveMarginCapMiB {
			t.Fatalf("%s adaptive margin max %d > cap %d", key, row.EffectiveMarginMaxMiB, adaptiveMarginCapMiB)
		}
	default:
		if row.EffectiveMarginMinMiB != row.MarginMiB || row.EffectiveMarginMaxMiB != row.MarginMiB {
			t.Fatalf("%s static margins = %d/%d, want %d/%d", key, row.EffectiveMarginMinMiB, row.EffectiveMarginMaxMiB, row.MarginMiB, row.MarginMiB)
		}
	}
	if row.NoiseBiasMiB != int64(row.NoiseSigmaMiB/2) {
		t.Fatalf("%s bias = %d, want %d", key, row.NoiseBiasMiB, row.NoiseSigmaMiB/2)
	}
	if row.UtilizationPercent < 0 || row.UtilizationPercent > 100 {
		t.Fatalf("%s utilization = %f", key, row.UtilizationPercent)
	}
	if row.Started == 0 {
		if !math.IsNaN(row.WaitP50Ticks) || !math.IsNaN(row.WaitP95Ticks) {
			t.Fatalf("%s wait percentiles should be blank when started=0", key)
		}
	} else if math.IsNaN(row.WaitP50Ticks) || math.IsNaN(row.WaitP95Ticks) ||
		row.WaitP50Ticks > row.WaitP95Ticks {
		t.Fatalf("%s wait percentiles = %f/%f", key, row.WaitP50Ticks, row.WaitP95Ticks)
	}
}

func evaluateHypotheses(t *testing.T, rows []rawRow, repeatMatches bool) evaluation {
	t.Helper()
	var result evaluation

	h1a, h1b := true, true
	h1Covered := 0
	h2a := true
	offByLoad := map[string]int{}
	offStale, offFuture, offFlagged := 0, 0, 0
	declStale, declFuture := 0, 0
	for _, row := range rows {
		ageOn := row.Arm == armGate || row.Arm == armAdaptiveMargin || row.Arm == armWaitFresh
		if ageOn {
			if row.StaleAccepts != 0 || row.FutureAccepts != 0 {
				h1a = false
			}
			if row.ExpiredAccepts != 0 {
				h2a = false
			}
			bound := int64(3*row.NoiseSigmaMiB+row.NoiseSigmaMiB/2) + ambientStepMiB
			if row.EffectiveMarginMinMiB >= bound {
				h1Covered++
				if row.UnsafeAdmits != 0 {
					h1b = false
				}
			}
		}
		switch row.Arm {
		case armGateOffAge:
			offByLoad[row.Load] += row.ExpiredAccepts
			offStale += row.StaleAccepts
			offFuture += row.FutureAccepts
			offFlagged += row.FlaggedAccepts
		case armDeclaredOnly:
			declStale += row.StaleAccepts
			declFuture += row.FutureAccepts
		}
	}
	result.h1a, result.h1b, result.h1Covered = h1a, h1b, h1Covered
	result.h2a = h2a
	result.h2b = offByLoad["light"] > 0 && offByLoad["medium"] > 0 && offByLoad["tight"] > 0 &&
		offStale > 0 && offFuture == 0 && offFlagged == 0
	result.h2c = declStale > 0 && declFuture > 0

	byKey := make(map[string]rawRow, len(rows))
	for _, row := range rows {
		byKey[rowKey(row)] = row
	}

	for _, row := range rows {
		switch row.Arm {
		case armAdaptiveMargin:
			if row.NoiseSigmaMiB != 64 {
				continue
			}
			gateKey := cellKey(row.Load, row.Seed, row.NoiseSigmaMiB, row.Profile, armGate, 128)
			gateRow, ok := byKey[gateKey]
			if !ok {
				t.Fatalf("missing paired gate row %s", gateKey)
			}
			result.h3aPairs++
			result.h3aAdaptiveUnsafe += row.UnsafeAdmits
			result.h3aGateUnsafe += gateRow.UnsafeAdmits
		case armWaitFresh:
			gateKey := cellKey(row.Load, row.Seed, row.NoiseSigmaMiB, row.Profile, armGate, 256)
			gateRow, ok := byKey[gateKey]
			if !ok {
				t.Fatalf("missing paired gate row %s", gateKey)
			}
			result.h3bPairs++
			result.h3bWaitWaiting += row.WaitingPodTicks
			result.h3bGateWaiting += gateRow.WaitingPodTicks
			result.h3bWaitCompleted += row.Completed
			result.h3bGateCompleted += gateRow.Completed
			result.h3bWaitMisses += row.DeadlineMisses
			result.h3bGateMisses += gateRow.DeadlineMisses
		}
	}
	result.h3a = result.h3aPairs == 180 && result.h3aAdaptiveUnsafe == 0 && result.h3aGateUnsafe > 0
	result.h3b = result.h3bPairs == 120 &&
		result.h3bWaitWaiting > result.h3bGateWaiting &&
		result.h3bWaitCompleted <= result.h3bGateCompleted &&
		result.h3bWaitMisses >= result.h3bGateMisses

	gateSlow := make(map[string]map[int64]rawRow)
	for _, row := range rows {
		if row.Arm != armGate || row.Profile != profileSlow2000 {
			continue
		}
		axis := fmt.Sprintf("%s/%d/%d", row.Load, row.Seed, row.NoiseSigmaMiB)
		if gateSlow[axis] == nil {
			gateSlow[axis] = make(map[int64]rawRow)
		}
		gateSlow[axis][row.MarginMiB] = row
	}
	margins := []int64{0, 64, 128, 256}
	for _, load := range expectedLoads {
		for seed := int64(1); seed <= 20; seed++ {
			for _, sigma := range []int{0, 64} {
				axis := fmt.Sprintf("%s/%d/%d", load.name, seed, sigma)
				result.h4Axes++
				starts := make([]int, len(margins))
				unsafe := make([]int, len(margins))
				for i, margin := range margins {
					row, ok := gateSlow[axis][margin]
					if !ok {
						t.Fatalf("missing H4 axis row %s margin %d", axis, margin)
					}
					starts[i] = row.Started
					unsafe[i] = row.UnsafeAdmits
					if i > 0 && starts[i] > starts[i-1] {
						result.h4StartViolations++
					}
					if i > 0 && unsafe[i] > unsafe[i-1] {
						result.h4UnsafeViolations++
					}
				}
				if starts[len(starts)-1] < starts[0] {
					result.h4StrictStartLoss++
				}
				if unsafe[len(unsafe)-1] < unsafe[0] {
					result.h4StrictUnsafeLoss++
				}
			}
		}
	}
	result.h4a = result.h4StartViolations == 0
	result.h4b = result.h4UnsafeViolations == 0
	result.h4c = result.h4StrictStartLoss > 0
	result.verdicts = []hypothesisVerdict{
		{Name: "H1", Supported: result.h1a && result.h1b},
		{Name: "H2", Supported: result.h2a && result.h2b && result.h2c},
		{Name: "H3", Supported: result.h3a && result.h3b},
		{Name: "H4", Supported: result.h4a && result.h4b && result.h4c},
		{Name: "H5", Supported: repeatMatches},
	}
	return result
}

func checkPinnedTotals(t *testing.T, rows []rawRow) {
	t.Helper()
	sump := func(match func(rawRow) bool, value func(rawRow) int64) int64 {
		total := int64(0)
		for _, row := range rows {
			if match(row) {
				total += value(row)
			}
		}
		return total
	}
	arm := func(name string) func(rawRow) bool {
		return func(row rawRow) bool { return row.Arm == name }
	}
	if got := sump(arm(armDeclaredOnly), func(r rawRow) int64 { return int64(r.UnsafeAdmits) }); got != 3_016 {
		t.Fatalf("declared_only unsafe total = %d, want 3016", got)
	}
	if got := sump(arm(armDeclaredOnly), func(r rawRow) int64 { return int64(r.StaleAccepts) }); got != 6_746 {
		t.Fatalf("declared_only stale total = %d, want 6746", got)
	}
	if got := sump(arm(armDeclaredOnly), func(r rawRow) int64 { return int64(r.FutureAccepts) }); got != 1_966 {
		t.Fatalf("declared_only future total = %d, want 1966", got)
	}
	if got := sump(arm(armDeclaredOnly), func(r rawRow) int64 { return int64(r.ExpiredAccepts) }); got != 3_674 {
		t.Fatalf("declared_only expired total = %d, want 3674", got)
	}
	if got := sump(arm(armDeclaredOnly), func(r rawRow) int64 { return int64(r.FlaggedAccepts) }); got != 1_384 {
		t.Fatalf("declared_only flagged total = %d, want 1384", got)
	}
	if got := sump(arm(armDeclaredOnly), func(r rawRow) int64 { return int64(r.MissingAccepts) }); got != 1_688 {
		t.Fatalf("declared_only missing total = %d, want 1688", got)
	}

	if got := sump(arm(armGateOffAge), func(r rawRow) int64 { return int64(r.StaleAccepts) }); got != 5_935 {
		t.Fatalf("gate_off_age stale total = %d, want 5935", got)
	}
	if got := sump(arm(armGateOffAge), func(r rawRow) int64 { return int64(r.ExpiredAccepts) }); got != 3_967 {
		t.Fatalf("gate_off_age expired total = %d, want 3967", got)
	}
	if got := sump(arm(armGateOffAge), func(r rawRow) int64 { return int64(r.MissingAccepts) }); got != 1_968 {
		t.Fatalf("gate_off_age missing total = %d, want 1968", got)
	}
	if got := sump(arm(armGateOffAge), func(r rawRow) int64 { return int64(r.FutureAccepts) }); got != 0 {
		t.Fatalf("gate_off_age future total = %d, want 0", got)
	}
	if got := sump(arm(armGateOffAge), func(r rawRow) int64 { return int64(r.FlaggedAccepts) }); got != 0 {
		t.Fatalf("gate_off_age flagged total = %d, want 0", got)
	}
	if got := sump(arm(armGateOffAge), func(r rawRow) int64 { return int64(r.UnsafeAdmits) }); got != 55 {
		t.Fatalf("gate_off_age unsafe total = %d, want 55", got)
	}
	for load, want := range map[string]int64{"light": 1_067, "medium": 1_414, "tight": 1_486} {
		got := sump(func(r rawRow) bool { return r.Arm == armGateOffAge && r.Load == load }, func(r rawRow) int64 { return int64(r.ExpiredAccepts) })
		if got != want {
			t.Fatalf("gate_off_age %s expired total = %d, want %d", load, got, want)
		}
	}

	gateSlow := func(sigma int, margin int64, value func(rawRow) int64) int64 {
		return sump(func(r rawRow) bool {
			return r.Arm == armGate && r.Profile == profileSlow2000 &&
				r.NoiseSigmaMiB == sigma && r.MarginMiB == margin
		}, value)
	}
	type gatePin struct {
		sigma   int
		margin  int64
		unsafe  int64
		bandAcc int64
		bandRej int64
		short   int64
		falseRj int64
		waiting int64
	}
	gatePins := []gatePin{
		{0, 0, 461, 0, 0, 13_435, 15_703, 29_138},
		{0, 64, 0, 0, 4_388, 11_188, 16_888, 32_464},
		{0, 128, 0, 0, 4_388, 11_188, 16_888, 32_464},
		{0, 256, 0, 281, 5_891, 9_737, 18_511, 34_139},
		{64, 0, 699, 0, 0, 12_186, 17_114, 29_329},
		{64, 64, 223, 307, 4_067, 11_114, 16_247, 31_464},
		{64, 128, 42, 74, 4_251, 10_933, 16_960, 32_144},
		{64, 256, 0, 699, 5_716, 8_373, 20_128, 34_217},
	}
	for _, pin := range gatePins {
		if got := gateSlow(pin.sigma, pin.margin, func(r rawRow) int64 { return int64(r.UnsafeAdmits) }); got != pin.unsafe {
			t.Fatalf("gate slow_2000 sigma=%d margin=%d unsafe = %d, want %d", pin.sigma, pin.margin, got, pin.unsafe)
		}
		if got := gateSlow(pin.sigma, pin.margin, func(r rawRow) int64 { return int64(r.MarginBandAccepts) }); got != pin.bandAcc {
			t.Fatalf("gate slow_2000 sigma=%d margin=%d margin_band_accepts = %d, want %d", pin.sigma, pin.margin, got, pin.bandAcc)
		}
		if got := gateSlow(pin.sigma, pin.margin, func(r rawRow) int64 { return int64(r.MarginBandRejects) }); got != pin.bandRej {
			t.Fatalf("gate slow_2000 sigma=%d margin=%d margin_band_rejects = %d, want %d", pin.sigma, pin.margin, got, pin.bandRej)
		}
		if got := gateSlow(pin.sigma, pin.margin, func(r rawRow) int64 { return int64(r.TrueShortfallRejects) }); got != pin.short {
			t.Fatalf("gate slow_2000 sigma=%d margin=%d true_shortfall_rejects = %d, want %d", pin.sigma, pin.margin, got, pin.short)
		}
		if got := gateSlow(pin.sigma, pin.margin, func(r rawRow) int64 { return int64(r.FalseRejects) }); got != pin.falseRj {
			t.Fatalf("gate slow_2000 sigma=%d margin=%d false_rejects = %d, want %d", pin.sigma, pin.margin, got, pin.falseRj)
		}
		if got := gateSlow(pin.sigma, pin.margin, func(r rawRow) int64 { return r.WaitingPodTicks }); got != pin.waiting {
			t.Fatalf("gate slow_2000 sigma=%d margin=%d waiting_pod_ticks = %d, want %d", pin.sigma, pin.margin, got, pin.waiting)
		}
	}
	if got := sump(arm(armAdaptiveMargin), func(r rawRow) int64 { return int64(r.UnsafeAdmits) }); got != 0 {
		t.Fatalf("adaptive_margin unsafe total = %d, want 0", got)
	}
}

func readCSV(t *testing.T, path string) [][]string {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	records, err := csv.NewReader(file).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	return records
}

func parseRow(t *testing.T, record []string) rawRow {
	t.Helper()
	if len(record) != len(csvHeader) {
		t.Fatalf("row has %d columns, want %d: %v", len(record), len(csvHeader), record)
	}
	seed, err := strconv.ParseInt(record[1], 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return rawRow{
		Load:                  record[0],
		Seed:                  seed,
		Arm:                   record[2],
		Profile:               record[3],
		NoiseSigmaMiB:         atoi(t, record[4]),
		NoiseBiasMiB:          parseInt64(t, record[5]),
		RefreshTicks:          atoi(t, record[6]),
		MaxAgeMillis:          parseInt64(t, record[7]),
		MarginMiB:             parseInt64(t, record[8]),
		Cards:                 atoi(t, record[9]),
		Pods:                  atoi(t, record[10]),
		Ticks:                 atoi(t, record[11]),
		Attempts:              atoi(t, record[12]),
		Started:               atoi(t, record[13]),
		Completed:             atoi(t, record[14]),
		DeadlineMisses:        atoi(t, record[15]),
		DeadlineRejections:    atoi(t, record[16]),
		UnsafeAdmits:          atoi(t, record[17]),
		StaleAccepts:          atoi(t, record[18]),
		FutureAccepts:         atoi(t, record[19]),
		ExpiredAccepts:        atoi(t, record[20]),
		FlaggedAccepts:        atoi(t, record[21]),
		MissingAccepts:        atoi(t, record[22]),
		MarginBandAccepts:     atoi(t, record[23]),
		MarginBandRejects:     atoi(t, record[24]),
		TrueShortfallRejects:  atoi(t, record[25]),
		FalseRejects:          atoi(t, record[26]),
		SliceRejects:          atoi(t, record[27]),
		WaitP50Ticks:          parseMetric(t, record[28]),
		WaitP95Ticks:          parseMetric(t, record[29]),
		WaitingPodTicks:       parseInt64(t, record[30]),
		UtilizationPercent:    parseMetric(t, record[31]),
		EffectiveMarginMinMiB: parseInt64(t, record[32]),
		EffectiveMarginMaxMiB: parseInt64(t, record[33]),
	}
}

func rowKey(row rawRow) string {
	return cellKey(row.Load, row.Seed, row.NoiseSigmaMiB, row.Profile, row.Arm, row.MarginMiB)
}

func cellKey(load string, seed int64, sigma int, profile, arm string, marginMiB int64) string {
	return fmt.Sprintf("%s/%d/%d/%s/%s/%d", load, seed, sigma, profile, arm, marginMiB)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func atoi(t *testing.T, raw string) int {
	t.Helper()
	value, err := strconv.Atoi(raw)
	if err != nil {
		t.Fatalf("integer %q: %v", raw, err)
	}
	return value
}

func parseInt64(t *testing.T, raw string) int64 {
	t.Helper()
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		t.Fatalf("integer %q: %v", raw, err)
	}
	return value
}

func parseMetric(t *testing.T, raw string) float64 {
	t.Helper()
	if raw == "" {
		return math.NaN()
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		t.Fatalf("float %q: %v", raw, err)
	}
	return value
}
