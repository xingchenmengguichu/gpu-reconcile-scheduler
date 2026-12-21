// Command controller-progress runs the pre-registered bounded reservation
// queue progress experiment with contract and mutant controller loops.
package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reservation"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

const (
	armContract    = "contract"
	armNoReplan    = "mutant_no_replan"
	armNoCancel    = "mutant_no_cancel"
	maxSteps       = 6
	holdBefore     = int64(100)
	searchHorizon  = int64(5000)
	durationMillis = int64(500)
)

var (
	seeds     = []int64{1, 2, 3}
	scenarios = []string{"normal", "hold_failure_replan", "deadline_reject", "restart_adopt"}
)

type row struct {
	Scenario        string
	Arm             string
	Seed            int64
	Rejected        bool
	Held            bool
	TerminalState   string
	Steps           int
	Stuck           int
	Deadlock        int
	ReleaseCalls    int
	EventCount      int
	OracleViolation int
	Verdict         string
}

var csvHeader = []string{
	"scenario", "arm", "seed", "rejected", "held", "terminal_state", "steps",
	"stuck", "deadlock", "release_calls", "event_count", "oracle_violation", "verdict",
}

type fakeLeaseReleaser struct {
	releases int
}

func (f *fakeLeaseReleaser) UnreserveWithRequestID(_ context.Context, _ string, _ string) (admission.LeaseResponse, error) {
	f.releases++
	return admission.LeaseResponse{}, nil
}

func testCard() model.Card {
	return model.Card{
		ID: "node-a/card-a", Node: "node-a", Form: model.FormTimeSlice,
		SliceCount: 4, MemoryMiB: 4096, DeclaredFreeMiB: 4096,
		MeasuredFreeMiB: 4096, MeasuredAtMillis: 900,
	}
}

func options(now int64) reservation.Options {
	return reservation.Options{
		NowMillis: now, HoldBeforeMillis: holdBefore,
		SearchHorizonMillis: searchHorizon,
		Gate:                reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000, NowMillis: 1000},
		Checker:             feasibility.Checker{}, Scorer: scoring.Scorer{},
		Inventory: []model.Card{testCard()},
	}
}

func findBooking(bookings []reservation.Booking, id string) (reservation.Booking, bool) {
	for _, b := range bookings {
		if b.RequestID == id {
			return b, true
		}
	}
	return reservation.Booking{}, false
}

func applyReplanEvents(r *row, reqID string, events []reservation.Event) {
	r.EventCount += len(events)
	for _, ev := range events {
		if ev.Kind == reservation.EventRejected && ev.RequestID == reqID {
			r.Rejected = true
		}
	}
}

func runScenario(scenario, arm string, seed int64) (row, error) {
	dir, err := os.MkdirTemp("", "controller-progress-*")
	if err != nil {
		return row{}, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "reservations.json")
	q, err := reservation.NewQueue(path)
	if err != nil {
		return row{}, err
	}
	base := int64(1000) + seed*100
	deadline := int64(0)
	if scenario == "deadline_reject" {
		deadline = base + 10
	}
	req := reservation.Request{
		ID: "req-1", Pod: model.Pod{
			ID: "pod-1", Slices: 1, MemoryMiB: 1024, DurationMillis: durationMillis,
			DeadlineMillis: deadline,
		},
		EarliestStartMillis: base, DurationMillis: durationMillis,
	}
	if err := q.AddRequest(req); err != nil {
		return row{}, err
	}
	ctx := context.Background()
	releaser := &fakeLeaseReleaser{}
	acquireCalls := 0
	failFirst := scenario == "hold_failure_replan"
	acquire := func(_ context.Context, booking reservation.Booking) (reservation.HoldOutcome, error) {
		acquireCalls++
		if failFirst && acquireCalls == 1 {
			return reservation.HoldOutcome{}, errors.New("synthetic hold failure")
		}
		return reservation.HoldOutcome{LeaseID: "lease-" + booking.RequestID, LeaseState: string(model.LeasePending)}, nil
	}

	r := row{Scenario: scenario, Arm: arm, Seed: seed}
	_, events, err := q.ReplanSafe(options(base))
	if err != nil {
		return row{}, err
	}
	applyReplanEvents(&r, req.ID, events)
	reopened := false
	for r.Steps < maxSteps {
		r.Steps++
		if r.Rejected {
			r.TerminalState = "rejected"
			break
		}
		booking, found := findBooking(q.Bookings(), req.ID)
		if !found {
			break
		}
		if booking.State == "planned" {
			holdEvents, holdErr := q.HoldDueWith(ctx, base, acquire)
			if holdErr != nil {
				return row{}, holdErr
			}
			r.EventCount += len(holdEvents)
			holdFailed := false
			for _, ev := range holdEvents {
				if ev.Kind == reservation.EventHoldFail {
					holdFailed = true
				}
			}
			if holdFailed {
				if arm == armNoReplan {
					break
				}
				_, replanEvents, replanErr := q.ReplanSafe(options(base))
				if replanErr != nil {
					return row{}, replanErr
				}
				applyReplanEvents(&r, req.ID, replanEvents)
				continue
			}
			booking, found = findBooking(q.Bookings(), req.ID)
			if !found {
				continue
			}
		}
		if booking.State == "held" {
			r.Held = true
			if scenario == "restart_adopt" && !reopened {
				reopened = true
				reopenedQueue, reopenErr := reservation.NewQueue(path)
				if reopenErr != nil {
					return row{}, reopenErr
				}
				q = reopenedQueue
				booking, found = findBooking(q.Bookings(), req.ID)
				if !found || booking.State != "held" {
					return row{}, fmt.Errorf("reopened queue lost held booking: %+v", booking)
				}
			}
			if arm == armNoCancel {
				continue
			}
			cancelled, cancelEvents, cancelErr := q.CancelAndRelease(ctx, req.ID, base, releaser)
			if cancelErr != nil {
				return row{}, cancelErr
			}
			r.EventCount += len(cancelEvents)
			if cancelled {
				r.TerminalState = "cancelled"
				break
			}
			continue
		}
		if booking.State == "active" {
			r.Held = true
			r.TerminalState = "active"
			break
		}
	}
	if r.TerminalState == "" {
		if r.Rejected {
			r.TerminalState = "rejected"
		} else if r.Held {
			r.TerminalState = "held"
		} else {
			r.TerminalState = "planned"
		}
		r.Stuck = 1
		r.Deadlock = 1
	}
	r.ReleaseCalls = releaser.releases
	checkOracle(&r)
	return r, nil
}

func expectedContract(scenario string) (terminal string, stuck int, release int) {
	if scenario == "deadline_reject" {
		return "rejected", 0, 0
	}
	return "cancelled", 0, 1
}

func checkOracle(r *row) {
	var wantTerminal string
	var wantStuck, wantRelease int
	switch r.Arm {
	case armContract:
		wantTerminal, wantStuck, wantRelease = expectedContract(r.Scenario)
	case armNoReplan:
		if r.Scenario == "hold_failure_replan" {
			wantTerminal, wantStuck, wantRelease = "planned", 1, 0
		} else {
			wantTerminal, wantStuck, wantRelease = expectedContract(r.Scenario)
		}
	case armNoCancel:
		if r.Scenario == "deadline_reject" {
			wantTerminal, wantStuck, wantRelease = "rejected", 0, 0
		} else {
			wantTerminal, wantStuck, wantRelease = "held", 1, 0
		}
	}
	if r.TerminalState != wantTerminal || r.Stuck != wantStuck || r.Deadlock != wantStuck || r.ReleaseCalls != wantRelease {
		r.OracleViolation = 1
	}
	if r.OracleViolation == 0 {
		r.Verdict = "pass"
	} else if r.Arm == armContract {
		r.Verdict = "contract_failed"
	} else {
		r.Verdict = "mutant_missed"
	}
}

func runExperiment() ([]row, error) {
	rows := make([]row, 0, len(scenarios)*3*len(seeds))
	for _, arm := range []string{armContract, armNoReplan, armNoCancel} {
		for _, scenario := range scenarios {
			for _, seed := range seeds {
				r, err := runScenario(scenario, arm, seed)
				if err != nil {
					return nil, fmt.Errorf("%s/%s/seed-%d: %w", scenario, arm, seed, err)
				}
				rows = append(rows, r)
			}
		}
	}
	return rows, nil
}

func validateCriteria(rows []row) error {
	if len(rows) != len(scenarios)*3*len(seeds) {
		return fmt.Errorf("got %d rows, want %d", len(rows), len(scenarios)*3*len(seeds))
	}
	for _, r := range rows {
		if r.OracleViolation != 0 || r.Verdict != "pass" {
			return fmt.Errorf("row %+v failed oracle", r)
		}
		if r.Arm == armContract && (r.Stuck != 0 || r.Deadlock != 0) {
			return fmt.Errorf("contract arm stuck: %+v", r)
		}
		if r.Arm == armNoReplan && r.Scenario == "hold_failure_replan" && r.Deadlock != 1 {
			return fmt.Errorf("no-replan mutant did not deadlock: %+v", r)
		}
		if r.Arm == armNoCancel && r.Scenario != "deadline_reject" && r.Deadlock != 1 {
			return fmt.Errorf("no-cancel mutant did not deadlock: %+v", r)
		}
	}
	return nil
}

func renderCSV(rows []row) ([]byte, error) {
	var buffer bytes.Buffer
	writer := csv.NewWriter(&buffer)
	if err := writer.Write(csvHeader); err != nil {
		return nil, err
	}
	for _, r := range rows {
		record := []string{
			r.Scenario, r.Arm, strconv.FormatInt(r.Seed, 10),
			strconv.FormatBool(r.Rejected), strconv.FormatBool(r.Held),
			r.TerminalState, strconv.Itoa(r.Steps), strconv.Itoa(r.Stuck),
			strconv.Itoa(r.Deadlock), strconv.Itoa(r.ReleaseCalls),
			strconv.Itoa(r.EventCount), strconv.Itoa(r.OracleViolation), r.Verdict,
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

func writeCSV(path string, rows []row) error {
	data, err := renderCSV(rows)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func main() {
	out := flag.String("out", "experiments/controller-progress/data/controller-progress.csv", "CSV output path")
	flag.Parse()
	rows, err := runExperiment()
	if err != nil {
		fmt.Fprintf(os.Stderr, "controller-progress: %v\n", err)
		os.Exit(1)
	}
	if err := validateCriteria(rows); err != nil {
		fmt.Fprintf(os.Stderr, "controller-progress: %v\n", err)
		os.Exit(1)
	}
	if err := writeCSV(*out, rows); err != nil {
		fmt.Fprintf(os.Stderr, "controller-progress: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("wrote %d rows to %s\n", len(rows), *out)
}
