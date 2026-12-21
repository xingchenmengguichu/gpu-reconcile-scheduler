// Command slice-accounting runs the pre-registered deterministic gate
// experiment over measured slice accounting. It calls the production
// reconcile.Gate directly with RequireSliceAccounting disabled and enabled on
// a fixed grid of occupancy and memory cases, and writes one CSV row per cell.
package main

import (
	"bytes"
	"encoding/csv"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

const (
	armLegacy    = "legacy"
	armAccounted = "accounted"
)

type occupancyCase struct {
	Name               string
	MeasuredSliceKnown bool
	DeclaredUsedSlices int
	MeasuredUsedSlices int
	SliceCount         int
	PodSlices          int
}

var occupancyCases = []occupancyCase{
	{Name: "within", MeasuredSliceKnown: true, DeclaredUsedSlices: 1, MeasuredUsedSlices: 1, SliceCount: 4, PodSlices: 2},
	{Name: "exact_fit", MeasuredSliceKnown: true, DeclaredUsedSlices: 2, MeasuredUsedSlices: 2, SliceCount: 4, PodSlices: 2},
	{Name: "over_by_one", MeasuredSliceKnown: true, DeclaredUsedSlices: 3, MeasuredUsedSlices: 3, SliceCount: 4, PodSlices: 2},
	{Name: "full_over", MeasuredSliceKnown: true, DeclaredUsedSlices: 4, MeasuredUsedSlices: 4, SliceCount: 4, PodSlices: 1},
	{Name: "hidden_measured", MeasuredSliceKnown: true, DeclaredUsedSlices: 0, MeasuredUsedSlices: 3, SliceCount: 4, PodSlices: 2},
	{Name: "unknown", MeasuredSliceKnown: false, DeclaredUsedSlices: 0, MeasuredUsedSlices: 0, SliceCount: 4, PodSlices: 2},
	{Name: "negative", MeasuredSliceKnown: true, DeclaredUsedSlices: 0, MeasuredUsedSlices: -1, SliceCount: 4, PodSlices: 2},
	{Name: "malformed_above_capacity", MeasuredSliceKnown: true, DeclaredUsedSlices: 0, MeasuredUsedSlices: 5, SliceCount: 4, PodSlices: 1},
}

var memoryFitLevels = []bool{true, false}

type rawRow struct {
	Arm                string
	OccupancyCase      string
	MeasuredSliceKnown bool
	DeclaredUsedSlices int
	MeasuredUsedSlices int
	SliceCount         int
	PodSlices          int
	MemoryFit          bool
	Admitted           bool
	Reason             string
	SafetyViolation    int
	AccountingReject   int
	FailClosedReject   int
	CostReject         int
	Verdict            string
}

var csvHeader = []string{
	"arm", "occupancy_case", "measured_slice_known", "declared_used_slices",
	"measured_used_slices", "slice_count", "pod_slices", "memory_fit",
	"admitted", "reason", "safety_violation", "accounting_reject",
	"fail_closed_reject", "cost_reject", "verdict",
}

func main() {
	outPath := flag.String("out", "experiments/slice-accounting/data/slice-accounting.csv", "CSV output path")
	flag.Parse()

	rows, err := runExperiment()
	if err != nil {
		fmt.Fprintf(os.Stderr, "slice-accounting: %v\n", err)
		os.Exit(1)
	}
	if err := writeCSV(*outPath, rows); err != nil {
		fmt.Fprintf(os.Stderr, "slice-accounting: %v\n", err)
		os.Exit(1)
	}
	if err := validateCriteria(rows); err != nil {
		fmt.Fprintf(os.Stderr, "slice-accounting: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("wrote %d rows to %s\n", len(rows), *outPath)
}

func sliceAccountingSafe(occupancy occupancyCase) bool {
	if !occupancy.MeasuredSliceKnown {
		return false
	}
	if occupancy.MeasuredUsedSlices < 0 || occupancy.MeasuredUsedSlices > occupancy.SliceCount {
		return false
	}
	if occupancy.SliceCount < 0 || occupancy.PodSlices < 0 {
		return false
	}
	return occupancy.MeasuredUsedSlices+occupancy.PodSlices <= occupancy.SliceCount
}

func failClosedCase(occupancy occupancyCase) bool {
	return !occupancy.MeasuredSliceKnown || occupancy.MeasuredUsedSlices < 0 || occupancy.MeasuredUsedSlices > occupancy.SliceCount
}

func expectedAdmit(arm string, occupancy occupancyCase, memoryFit bool) bool {
	if !memoryFit {
		return false
	}
	if arm == armAccounted {
		return sliceAccountingSafe(occupancy)
	}
	return true
}

func buildCard(occupancy occupancyCase, memoryFit bool) model.Card {
	measuredFree := int64(4096)
	if !memoryFit {
		measuredFree = 1023
	}
	return model.Card{
		ID:                 "node-a/card-0",
		Node:               "node-a",
		Form:               model.FormTimeSlice,
		SliceCount:         occupancy.SliceCount,
		UsedSlices:         occupancy.DeclaredUsedSlices,
		MemoryMiB:          8192,
		DeclaredFreeMiB:    4096,
		MeasuredFreeMiB:    measuredFree,
		MeasuredUsedMiB:    8192 - measuredFree,
		MeasuredUsedSlices: occupancy.MeasuredUsedSlices,
		MeasuredSliceKnown: occupancy.MeasuredSliceKnown,
		MeasuredAtMillis:   9500,
	}
}

func buildPod(occupancy occupancyCase) model.Pod {
	return model.Pod{
		ID:        "ns/request",
		Slices:    occupancy.PodSlices,
		MemoryMiB: 1024,
	}
}

func runExperiment() ([]rawRow, error) {
	rows := make([]rawRow, 0, 2*len(occupancyCases)*len(memoryFitLevels))
	for _, arm := range []string{armLegacy, armAccounted} {
		for _, occupancy := range occupancyCases {
			for _, memoryFit := range memoryFitLevels {
				card := buildCard(occupancy, memoryFit)
				pod := buildPod(occupancy)
				gate := reconcile.Gate{
					MarginMiB:              0,
					MaxAgeMillis:           1000,
					NowMillis:              10000,
					RequireSliceAccounting: arm == armAccounted,
				}
				decision := gate.Check(pod, card)
				safeAdmit := memoryFit && sliceAccountingSafe(occupancy)
				row := rawRow{
					Arm:                arm,
					OccupancyCase:      occupancy.Name,
					MeasuredSliceKnown: occupancy.MeasuredSliceKnown,
					DeclaredUsedSlices: occupancy.DeclaredUsedSlices,
					MeasuredUsedSlices: occupancy.MeasuredUsedSlices,
					SliceCount:         occupancy.SliceCount,
					PodSlices:          occupancy.PodSlices,
					MemoryFit:          memoryFit,
					Admitted:           decision.Admit,
					Reason:             decision.Reason,
				}
				if decision.Admit && !safeAdmit {
					row.SafetyViolation = 1
				}
				if !decision.Admit && memoryFit && !sliceAccountingSafe(occupancy) && !failClosedCase(occupancy) {
					row.AccountingReject = 1
				}
				if !decision.Admit && memoryFit && failClosedCase(occupancy) {
					row.FailClosedReject = 1
				}
				if !decision.Admit && safeAdmit {
					row.CostReject = 1
				}
				row.Verdict = verdictFor(arm, row)
				rows = append(rows, row)
			}
		}
	}
	return rows, nil
}

func verdictFor(arm string, row rawRow) string {
	if arm == armLegacy {
		if row.SafetyViolation > 0 {
			return "negative_control_detected"
		}
		return "mutant_missed"
	}
	if row.SafetyViolation == 0 && row.CostReject == 0 {
		return "pass"
	}
	return "contract_failed"
}

func validateCriteria(rows []rawRow) error {
	wantRows := 2 * len(occupancyCases) * len(memoryFitLevels)
	if len(rows) != wantRows {
		return fmt.Errorf("got %d rows, want %d", len(rows), wantRows)
	}
	legacyViolations := 0
	for index, row := range rows {
		expected := expectedAdmit(row.Arm, occupancyCase{
			Name:               row.OccupancyCase,
			MeasuredSliceKnown: row.MeasuredSliceKnown,
			DeclaredUsedSlices: row.DeclaredUsedSlices,
			MeasuredUsedSlices: row.MeasuredUsedSlices,
			SliceCount:         row.SliceCount,
			PodSlices:          row.PodSlices,
		}, row.MemoryFit)
		if row.Admitted != expected {
			return fmt.Errorf("row %d %s/%s memory_fit=%v admitted=%v, want %v (reason %q)",
				index, row.Arm, row.OccupancyCase, row.MemoryFit, row.Admitted, expected, row.Reason)
		}
		if row.Arm == armLegacy {
			legacyViolations += row.SafetyViolation
			continue
		}
		if row.SafetyViolation != 0 {
			return fmt.Errorf("%s/%s memory_fit=%v has %d safety violation(s)", row.Arm, row.OccupancyCase, row.MemoryFit, row.SafetyViolation)
		}
		if row.CostReject != 0 {
			return fmt.Errorf("%s/%s memory_fit=%v falsely rejected a safe request", row.Arm, row.OccupancyCase, row.MemoryFit)
		}
	}
	if legacyViolations == 0 {
		return fmt.Errorf("legacy negative control admitted no unsafe occupancy")
	}
	return nil
}

func renderCSV(rows []rawRow) ([]byte, error) {
	var buffer bytes.Buffer
	writer := csv.NewWriter(&buffer)
	if err := writer.Write(csvHeader); err != nil {
		return nil, err
	}
	for _, row := range rows {
		record := []string{
			row.Arm,
			row.OccupancyCase,
			strconv.FormatBool(row.MeasuredSliceKnown),
			strconv.Itoa(row.DeclaredUsedSlices),
			strconv.Itoa(row.MeasuredUsedSlices),
			strconv.Itoa(row.SliceCount),
			strconv.Itoa(row.PodSlices),
			strconv.FormatBool(row.MemoryFit),
			strconv.FormatBool(row.Admitted),
			row.Reason,
			strconv.Itoa(row.SafetyViolation),
			strconv.Itoa(row.AccountingReject),
			strconv.Itoa(row.FailClosedReject),
			strconv.Itoa(row.CostReject),
			row.Verdict,
		}
		if err := writer.Write(record); err != nil {
			return nil, err
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func writeCSV(path string, rows []rawRow) error {
	data, err := renderCSV(rows)
	if err != nil {
		return err
	}
	if directory := filepath.Dir(path); directory != "." {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			return err
		}
	}
	return os.WriteFile(path, data, 0o644)
}
