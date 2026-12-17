// Command telemetry-noise runs the pre-registered noise experiment for the
// fixed reconciliation gate. It writes one deterministic CSV row per cell.
package main

import (
	"encoding/csv"
	"flag"
	"fmt"
	"hash/fnv"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"strconv"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

var (
	sigmas  = []int{0, 16, 32, 64, 128}
	margins = []int{0, 64, 128, 256, 512}
	ages    = []string{"fresh", "expired", "flagged"}
	seeds   = []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20}
)

const (
	trialsPerSeed = 10_000
	cardMemory    = 4096
	maxAgeMillis  = int64(10_000)
	nowMillis     = int64(100_000)
)

type cellKey struct {
	sigma  int
	margin int
	age    string
}

type counts struct {
	unsafe          int
	marginBand      int
	safe            int
	falseAdmit      int
	falseReject     int
	marginViolation int
	accepted        int
	h2Violations    int
	trials          int
}

func main() {
	var outPath string
	var run int
	flag.StringVar(&outPath, "out", "experiments/telemetry-noise/data/telemetry-noise.csv", "CSV output")
	flag.IntVar(&run, "run", 1, "run label for the operator (not written to the CSV)")
	flag.Parse()
	if err := validateRun(run); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}

	rows, h2Violations, err := runExperiment()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := writeCSV(outPath, rows); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("wrote %d rows to %s; h2_violations=%d\n", len(rows), outPath, h2Violations)
}

// runExperiment runs the grid. For a fixed sigma, age case, and seed, the same
// sequence of card/pod/noise draws is evaluated at every margin so the margin
// monotonicity property can be checked trial by trial.
func runExperiment() ([]cellRow, int, error) {
	countsByCell := make(map[cellKey]*counts, len(sigmas)*len(margins)*len(ages))
	h2Violations := 0
	for _, sigma := range sigmas {
		for _, age := range ages {
			for _, seed := range seeds {
				rng := rand.New(rand.NewSource(seedFor(sigma, age, seed)))
				for trial := 0; trial < trialsPerSeed; trial++ {
					trueFree := int64(rng.Intn(cardMemory + 1))
					request := int64(256 + rng.Intn(cardMemory-255))
					noise := rng.NormFloat64() * float64(sigma)
					measured := int64(math.Round(float64(trueFree) + noise))
					if measured < 0 {
						measured = 0
					}
					if measured > cardMemory {
						measured = cardMemory
					}
					card := model.Card{
						ID: "card-1", Node: "node-a", SliceCount: 8, MemoryMiB: cardMemory,
						DeclaredFreeMiB: cardMemory, MeasuredFreeMiB: measured,
						MeasuredUsedMiB: cardMemory - measured,
					}
					switch age {
					case "expired":
						card.MeasuredAtMillis = nowMillis - maxAgeMillis - 1
					case "flagged":
						card.MeasuredAtMillis = nowMillis - 500
						card.Stale = true
					default:
						card.MeasuredAtMillis = nowMillis - 500
					}
					pod := model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: request}

					rejectedAtSmaller := false
					for _, margin := range margins {
						gate := reconcile.Gate{MarginMiB: int64(margin), MaxAgeMillis: maxAgeMillis, NowMillis: nowMillis}
						admit := gate.Check(pod, card).Admit
						key := cellKey{sigma: sigma, margin: margin, age: age}
						c := countsByCell[key]
						if c == nil {
							c = &counts{}
							countsByCell[key] = c
						}
						if rejectedAtSmaller && admit {
							h2Violations++
							c.h2Violations++
						}
						if !admit {
							rejectedAtSmaller = true
						}
						c.trials++
						switch {
						case trueFree < request:
							c.unsafe++
							if admit {
								c.falseAdmit++
							}
						case trueFree < request+int64(margin):
							c.marginBand++
							if admit {
								c.marginViolation++
							}
						default:
							c.safe++
							if !admit {
								c.falseReject++
							}
						}
						if admit {
							c.accepted++
						}
					}
				}
			}
		}
	}
	rows := make([]cellRow, 0, len(countsByCell))
	for _, sigma := range sigmas {
		for _, margin := range margins {
			for _, age := range ages {
				c := countsByCell[cellKey{sigma: sigma, margin: margin, age: age}]
				rows = append(rows, cellRow{
					sigma: sigma, margin: margin, age: age, seeds: len(seeds),
					trials: c.trials, unsafe: c.unsafe, marginBand: c.marginBand, safe: c.safe,
					falseAdmit: c.falseAdmit, falseReject: c.falseReject,
					marginViolation: c.marginViolation, accepted: c.accepted,
					h2Violations: c.h2Violations,
				})
			}
		}
	}
	return rows, h2Violations, nil
}

type cellRow struct {
	sigma, margin   int
	age             string
	seeds           int
	trials          int
	unsafe          int
	marginBand      int
	safe            int
	falseAdmit      int
	falseReject     int
	marginViolation int
	accepted        int
	h2Violations    int
}

var header = []string{
	"sigma_mib", "margin_mib", "age_case", "seeds", "trials",
	"unsafe", "margin_band", "safe",
	"false_admit", "false_reject", "margin_violation_accept",
	"accepted", "h2_violations", "accept_rate",
}

func writeCSV(path string, rows []cellRow) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer file.Close()
	w := csv.NewWriter(file)
	if err := w.Write(header); err != nil {
		return err
	}
	for _, r := range rows {
		record := []string{
			strconv.Itoa(r.sigma), strconv.Itoa(r.margin), r.age,
			strconv.Itoa(r.seeds), strconv.Itoa(r.trials),
			strconv.Itoa(r.unsafe), strconv.Itoa(r.marginBand), strconv.Itoa(r.safe),
			strconv.Itoa(r.falseAdmit), strconv.Itoa(r.falseReject), strconv.Itoa(r.marginViolation),
			strconv.Itoa(r.accepted), strconv.Itoa(r.h2Violations), rate(r.accepted, r.trials),
		}
		if err := w.Write(record); err != nil {
			return err
		}
	}
	w.Flush()
	return w.Error()
}

func validateRun(run int) error {
	if run != 1 && run != 2 {
		return fmt.Errorf("telemetry-noise: -run must be 1 or 2")
	}
	return nil
}

func rate(numerator, denominator int) string {
	if denominator == 0 {
		return ""
	}
	return strconv.FormatFloat(float64(numerator)/float64(denominator), 'f', 6, 64)
}

func seedFor(sigma int, age string, seed int64) int64 {
	h := fnv.New64a()
	fmt.Fprintf(h, "%d/%s/%d", sigma, age, seed)
	return int64(h.Sum64())
}
