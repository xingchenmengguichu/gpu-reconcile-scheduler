// Command strict-hard-end runs the pre-registered isolation experiment for
// StrictHardEnd projection versus legacy hard-end planning. It calls the
// production placement.PlanWindows planner on a fixed single-card trace.
package main

import (
	"bytes"
	"encoding/csv"
	"flag"
	"fmt"
	"os"
	"strconv"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/placement"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

const (
	armLegacy     = "legacy_projection"
	armStrict     = "strict_hard_end"
	stateActive   = "active_no_terminal_evidence"
	stateTerminal = "terminal_released"
)

var seeds = []int64{1000, 1200, 1400}

type row struct {
	Arm             string
	LeaseState      string
	Seed            int64
	NowMillis       int64
	HardEndMillis   int64
	HorizonMillis   int64
	Booked          bool
	StartMillis     int64
	EndMillis       int64
	WaitMillis      int64
	PrematureReuse  int
	Rejected        int
	Reason          string
	OracleViolation int
	Verdict         string
}

var csvHeader = []string{
	"arm", "lease_state", "seed", "now_millis", "hard_end_millis",
	"horizon_millis", "booked", "start_millis", "end_millis", "wait_millis",
	"premature_reuse", "rejected", "reason", "oracle_violation", "verdict",
}

func card() model.Card {
	return model.Card{
		ID: "node-a/card-0", Node: "node-a", Form: model.FormTimeSlice,
		SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192,
		MeasuredFreeMiB: 8192, MeasuredAtMillis: 900,
	}
}

func leaseFor(state string, now int64) model.Lease {
	base := model.Lease{
		ID: "lease-hard", PodID: "old-pod", PodUID: "old-uid",
		Placement: model.Placement{Node: "node-a", CardID: "node-a/card-0"},
		Slices:    4, MemoryMiB: 8192, StartMillis: 500, LastActiveMillis: 900,
		HardEndMillis: 2000,
	}
	if state == stateActive {
		base.State = model.LeaseActive
		base.ActivationMillis = 500
		return base
	}
	base.State = model.LeaseReleased
	base.ActivationMillis = 500
	base.EndMillis = 2000
	return base
}

func oracleBooked(arm, state string) (bool, bool) {
	if state == stateTerminal {
		return true, false
	}
	if arm == armLegacy {
		return true, true
	}
	return false, false
}

func runExperiment() ([]row, error) {
	rows := make([]row, 0, 2*2*len(seeds))
	for _, arm := range []string{armLegacy, armStrict} {
		for _, state := range []string{stateActive, stateTerminal} {
			for _, now := range seeds {
				hardEnd := int64(2000)
				horizon := int64(10000)
				opts := placement.WindowOptions{
					NowMillis: now, HoldBeforeMillis: 100,
					SearchHorizonMillis: horizon,
					Gate: reconcile.Gate{
						MarginMiB: 0, MaxAgeMillis: 1000, NowMillis: 1000,
					},
					Checker:       feasibility.Checker{},
					Inventory:     []model.Card{card()},
					Leases:        []model.Lease{leaseFor(state, now)},
					StrictHardEnd: arm == armStrict,
				}
				req := placement.WindowRequest{
					ID: "incoming", EarliestStartMillis: now, DurationMillis: 500,
					Pod: model.Pod{ID: "incoming", Slices: 1, MemoryMiB: 1024, DurationMillis: 500},
				}
				bookings, errs := placement.PlanWindows([]placement.WindowRequest{req}, opts)
				r := row{
					Arm: arm, LeaseState: state, Seed: now, NowMillis: now,
					HardEndMillis: hardEnd, HorizonMillis: horizon,
				}
				wantBooked, wantPremature := oracleBooked(arm, state)
				if len(bookings) == 1 {
					b := bookings[0]
					r.Booked = true
					r.StartMillis = b.StartMillis
					r.EndMillis = b.EndMillis
					if b.StartMillis > now {
						r.WaitMillis = b.StartMillis - now
					}
					if state == stateActive && b.StartMillis >= hardEnd {
						r.PrematureReuse = 1
					}
				} else {
					r.Rejected = 1
					if len(errs) > 0 {
						r.Reason = errs[0].Error()
					}
				}
				if r.Booked != wantBooked || (r.PrematureReuse == 1) != wantPremature {
					r.OracleViolation = 1
				}
				if r.OracleViolation == 0 {
					r.Verdict = "pass"
				} else {
					r.Verdict = "contract_failed"
				}
				rows = append(rows, r)
			}
		}
	}
	return rows, nil
}

func renderCSV(rows []row) ([]byte, error) {
	var buffer bytes.Buffer
	writer := csv.NewWriter(&buffer)
	if err := writer.Write(csvHeader); err != nil {
		return nil, err
	}
	for _, r := range rows {
		record := []string{
			r.Arm, r.LeaseState, strconv.FormatInt(r.Seed, 10),
			strconv.FormatInt(r.NowMillis, 10), strconv.FormatInt(r.HardEndMillis, 10),
			strconv.FormatInt(r.HorizonMillis, 10), strconv.FormatBool(r.Booked),
			strconv.FormatInt(r.StartMillis, 10), strconv.FormatInt(r.EndMillis, 10),
			strconv.FormatInt(r.WaitMillis, 10), strconv.Itoa(r.PrematureReuse),
			strconv.Itoa(r.Rejected), r.Reason, strconv.Itoa(r.OracleViolation), r.Verdict,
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

func validateCriteria(rows []row) error {
	if len(rows) != 2*2*len(seeds) {
		return fmt.Errorf("got %d rows, want %d", len(rows), 2*2*len(seeds))
	}
	legacyPremature, strictRejected, terminalBooked := 0, 0, 0
	for _, r := range rows {
		if r.OracleViolation != 0 || r.Verdict != "pass" {
			return fmt.Errorf("row %+v failed independent oracle", r)
		}
		if r.Arm == armLegacy && r.LeaseState == stateActive {
			if !r.Booked || r.StartMillis != r.HardEndMillis || r.PrematureReuse != 1 {
				return fmt.Errorf("legacy active negative control did not reuse at hard end: %+v", r)
			}
			legacyPremature++
		}
		if r.Arm == armStrict && r.LeaseState == stateActive {
			if r.Booked || r.Rejected != 1 || r.PrematureReuse != 0 {
				return fmt.Errorf("strict active arm admitted capacity: %+v", r)
			}
			strictRejected++
		}
		if r.LeaseState == stateTerminal {
			if !r.Booked || r.StartMillis != r.NowMillis || r.WaitMillis != 0 || r.PrematureReuse != 0 {
				return fmt.Errorf("terminal lease row did not schedule normally: %+v", r)
			}
			terminalBooked++
		}
	}
	if legacyPremature != len(seeds) || strictRejected != len(seeds) || terminalBooked != 2*len(seeds) {
		return fmt.Errorf("counts legacyPremature=%d strictRejected=%d terminalBooked=%d", legacyPremature, strictRejected, terminalBooked)
	}
	return nil
}

func writeCSV(path string, rows []row) error {
	data, err := renderCSV(rows)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func main() {
	out := flag.String("out", "experiments/strict-hard-end/data/strict-hard-end.csv", "CSV output path")
	flag.Parse()
	rows, err := runExperiment()
	if err != nil {
		fmt.Fprintf(os.Stderr, "strict-hard-end: %v\n", err)
		os.Exit(1)
	}
	if err := validateCriteria(rows); err != nil {
		fmt.Fprintf(os.Stderr, "strict-hard-end: %v\n", err)
		os.Exit(1)
	}
	if err := writeCSV(*out, rows); err != nil {
		fmt.Fprintf(os.Stderr, "strict-hard-end: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("wrote %d rows to %s\n", len(rows), *out)
}
