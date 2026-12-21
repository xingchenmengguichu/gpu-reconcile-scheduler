package placement

import (
	"errors"
	"reflect"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func holdWindowOverlapsCommitment(booking WindowBooking, opts WindowOptions) bool {
	holdStart := booking.HoldStartMillis
	if holdStart <= 0 || holdStart > booking.StartMillis {
		holdStart = booking.StartMillis
	}
	end := booking.EndMillis
	for _, commitment := range opts.Commitments {
		if commitment.CardID != booking.Placement.CardID {
			continue
		}
		if commitment.StartMillis < end && commitment.EndMillis > holdStart {
			return true
		}
	}
	for _, lease := range opts.Leases {
		if lease.State != model.LeasePending && lease.State != model.LeaseActive {
			continue
		}
		if lease.Placement.CardID != booking.Placement.CardID {
			continue
		}
		leaseStart := lease.StartMillis
		leaseEnd := int64(0)
		switch {
		case lease.State == model.LeaseActive && lease.HardEndMillis > 0:
			leaseEnd = lease.HardEndMillis
		case lease.ScheduledEndMillis > 0:
			leaseEnd = lease.ScheduledEndMillis
		case lease.DurationMillis > 0:
			leaseEnd = leaseStart + lease.DurationMillis
		}
		if leaseEnd <= 0 {
			return true
		}
		if leaseStart < end && leaseEnd > holdStart {
			return true
		}
	}
	return false
}

func TestPlanWindowsRespectHoldIntervalsMovesPastBackToBackRelease(t *testing.T) {
	cases := []struct {
		name  string
		apply func(*WindowOptions)
	}{
		{
			name: "live lease release",
			apply: func(opts *WindowOptions) {
				opts.Leases = []model.Lease{{
					ID: "lease-1", Placement: model.Placement{Node: "node-a", CardID: "node-a/card-0"},
					State: model.LeasePending, Slices: 4, MemoryMiB: 8192,
					StartMillis: 1_000, ScheduledStartMillis: 1_000, ScheduledEndMillis: 8_000,
				}}
			},
		},
		{
			name: "commitment release",
			apply: func(opts *WindowOptions) {
				opts.Commitments = []WindowCommitment{{
					ID: "locked", CardID: "node-a/card-0", StartMillis: 1_000, EndMillis: 8_000,
					Slices: 4, MemoryMiB: 8192,
				}}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts := windowTestOptions(1_000)
			opts.HoldBeforeMillis = 500
			tc.apply(&opts)
			request := windowTestRequest("r1", 1_000, 6_000)

			legacy, errs := PlanWindows([]WindowRequest{request}, opts)
			if len(errs) != 0 || len(legacy) != 1 {
				t.Fatalf("legacy bookings=%+v errs=%v", legacy, errs)
			}
			if legacy[0].StartMillis != 8_000 || legacy[0].HoldStartMillis != 7_500 {
				t.Fatalf("legacy booking=%+v, want back-to-back start 8000 with hold 7500", legacy[0])
			}
			if !holdWindowOverlapsCommitment(legacy[0], opts) {
				t.Fatalf("legacy booking did not reproduce the hold conflict: %+v", legacy[0])
			}

			holdSafe := opts
			holdSafe.RespectHoldIntervals = true
			bookings, errs := PlanWindows([]WindowRequest{request}, holdSafe)
			if len(errs) != 0 || len(bookings) != 1 {
				t.Fatalf("hold-safe bookings=%+v errs=%v", bookings, errs)
			}
			if bookings[0].StartMillis != 8_500 || bookings[0].HoldStartMillis != 8_000 {
				t.Fatalf("hold-safe booking=%+v, want start 8500 with hold 8000", bookings[0])
			}
			if holdWindowOverlapsCommitment(bookings[0], holdSafe) {
				t.Fatalf("hold-safe booking still conflicts with the earlier occupancy: %+v", bookings[0])
			}
		})
	}
}

func TestPlanWindowsRespectHoldIntervalsChecksMemoryAndSlices(t *testing.T) {
	cases := []struct {
		name      string
		lease     model.Lease
		request   model.Pod
		wantStart int64
	}{
		{
			name: "memory",
			lease: model.Lease{
				Slices: 1, MemoryMiB: 4_096, StartMillis: 1_000,
				ScheduledStartMillis: 1_000, ScheduledEndMillis: 8_000,
			},
			request:   model.Pod{Slices: 1, MemoryMiB: 6_144},
			wantStart: 8_500,
		},
		{
			name: "slices",
			lease: model.Lease{
				Slices: 3, MemoryMiB: 1_024, StartMillis: 1_000,
				ScheduledStartMillis: 1_000, ScheduledEndMillis: 8_000,
			},
			request:   model.Pod{Slices: 2, MemoryMiB: 1_024},
			wantStart: 8_500,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts := windowTestOptions(1_000)
			opts.HoldBeforeMillis = 500
			lease := tc.lease
			lease.ID = "lease-1"
			lease.Placement = model.Placement{Node: "node-a", CardID: "node-a/card-0"}
			lease.State = model.LeasePending
			opts.Leases = []model.Lease{lease}
			request := windowTestRequest("r1", 1_000, 6_000)
			request.Pod.Slices = tc.request.Slices
			request.Pod.MemoryMiB = tc.request.MemoryMiB

			legacy, errs := PlanWindows([]WindowRequest{request}, opts)
			if len(errs) != 0 || len(legacy) != 1 || legacy[0].StartMillis != 8_000 {
				t.Fatalf("legacy bookings=%+v errs=%v, want start 8000", legacy, errs)
			}
			opts.RespectHoldIntervals = true
			bookings, errs := PlanWindows([]WindowRequest{request}, opts)
			if len(errs) != 0 || len(bookings) != 1 || bookings[0].StartMillis != tc.wantStart {
				t.Fatalf("hold-safe bookings=%+v errs=%v, want start %d", bookings, errs, tc.wantStart)
			}
			if holdWindowOverlapsCommitment(bookings[0], opts) {
				t.Fatalf("hold-safe booking overlaps occupancy: %+v", bookings[0])
			}
		})
	}
}

func TestPlanWindowsRespectHoldIntervalsChecksExactDevice(t *testing.T) {
	opts := windowTestOptions(1_000)
	opts.HoldBeforeMillis = 500
	opts.Inventory = []model.Card{{
		ID: "node-a/card-0", Node: "node-a", Form: model.FormWhole,
		SliceCount: 2, MemoryMiB: 8192, DeclaredFreeMiB: 8192,
		MeasuredFreeMiB: 8192, MeasuredAtMillis: 1_000,
	}}
	opts.Devices = []Device{{
		PoolID: "node-a", DeviceID: "gpu-0", PartitionID: "part-0",
		CardID: "node-a/card-0", Healthy: true,
	}}
	opts.Leases = []model.Lease{{
		ID: "lease-1", Placement: model.Placement{Node: "node-a", CardID: "node-a/card-0"},
		State: model.LeasePending, DeviceID: "node-a/gpu-0", PartitionID: "part-0",
		Slices: 1, MemoryMiB: 1024,
		StartMillis: 1_000, ScheduledStartMillis: 1_000, ScheduledEndMillis: 8_000,
	}}
	request := windowTestRequest("r1", 1_000, 6_000)
	request.Pod.Slices = 1
	request.Pod.MemoryMiB = 1024

	legacy, errs := PlanWindows([]WindowRequest{request}, opts)
	if len(errs) != 0 || len(legacy) != 1 || legacy[0].StartMillis != 8_000 {
		t.Fatalf("legacy bookings=%+v errs=%v, want start 8000", legacy, errs)
	}
	opts.RespectHoldIntervals = true
	bookings, errs := PlanWindows([]WindowRequest{request}, opts)
	if len(errs) != 0 || len(bookings) != 1 {
		t.Fatalf("hold-safe bookings=%+v errs=%v", bookings, errs)
	}
	if bookings[0].StartMillis != 8_500 || bookings[0].HoldStartMillis != 8_000 ||
		bookings[0].DeviceID != "gpu-0" || bookings[0].PartitionID != "part-0" {
		t.Fatalf("hold-safe booking=%+v, want exact device start 8500", bookings[0])
	}
}

func TestPlanWindowsRespectHoldIntervalsHonorsEarlierBookingHoldWindow(t *testing.T) {
	opts := windowTestOptions(1_000)
	opts.HoldBeforeMillis = 500
	high := windowTestRequest("high", 1_000, 5_000)
	high.Pod.Priority = 10
	high.Pod.Slices = 4
	high.Pod.MemoryMiB = 8192
	low := windowTestRequest("low", 1_000, 1_000)
	low.Pod.Slices = 4
	low.Pod.MemoryMiB = 8192

	legacy, errs := PlanWindows([]WindowRequest{low, high}, opts)
	if len(errs) != 0 || len(legacy) != 2 {
		t.Fatalf("legacy bookings=%+v errs=%v", legacy, errs)
	}
	if legacy[0].RequestID != "high" || legacy[0].StartMillis != 1_000 ||
		legacy[1].RequestID != "low" || legacy[1].StartMillis != 6_000 || legacy[1].HoldStartMillis != 5_500 {
		t.Fatalf("legacy bookings=%+v, want low back-to-back at 6000 with hold 5500", legacy)
	}
	holdSafe := opts
	holdSafe.RespectHoldIntervals = true
	bookings, errs := PlanWindows([]WindowRequest{low, high}, holdSafe)
	if len(errs) != 0 || len(bookings) != 2 {
		t.Fatalf("hold-safe bookings=%+v errs=%v", bookings, errs)
	}
	if bookings[0].RequestID != "high" || bookings[0].StartMillis != 1_000 ||
		bookings[1].RequestID != "low" || bookings[1].StartMillis != 6_500 || bookings[1].HoldStartMillis != 6_000 {
		t.Fatalf("hold-safe bookings=%+v, want low at 6500 with hold 6000 after earlier booking", bookings)
	}
	if bookings[1].HoldStartMillis < bookings[0].EndMillis {
		t.Fatalf("low hold window overlaps earlier booking: high=%+v low=%+v", bookings[0], bookings[1])
	}
}

func TestPlanWindowsRespectHoldIntervalsAllowsFittingHoldBeforeCommitment(t *testing.T) {
	opts := windowTestOptions(1_000)
	opts.HoldBeforeMillis = 500
	opts.Commitments = []WindowCommitment{{
		ID: "locked", CardID: "node-a/card-0", StartMillis: 5_000, EndMillis: 8_000,
		Slices: 4, MemoryMiB: 8192,
	}}
	request := windowTestRequest("r1", 2_000, 3_000)

	legacy, errs := PlanWindows([]WindowRequest{request}, opts)
	if len(errs) != 0 || len(legacy) != 1 || legacy[0].StartMillis != 2_000 || legacy[0].HoldStartMillis != 1_500 {
		t.Fatalf("legacy bookings=%+v errs=%v", legacy, errs)
	}
	holdSafe := opts
	holdSafe.RespectHoldIntervals = true
	bookings, errs := PlanWindows([]WindowRequest{request}, holdSafe)
	if len(errs) != 0 || len(bookings) != 1 || bookings[0].StartMillis != 2_000 || bookings[0].HoldStartMillis != 1_500 {
		t.Fatalf("hold-safe bookings=%+v errs=%v", bookings, errs)
	}
	if !reflect.DeepEqual(legacy[0], bookings[0]) {
		t.Fatalf("hold-safe changed an already valid booking: legacy=%+v hold-safe=%+v", legacy[0], bookings[0])
	}
}

func TestPlanWindowsRespectHoldIntervalsRejectsHoldShiftPastDeadline(t *testing.T) {
	opts := windowTestOptions(1_000)
	opts.HoldBeforeMillis = 500
	opts.Leases = []model.Lease{{
		ID: "lease-1", Placement: model.Placement{Node: "node-a", CardID: "node-a/card-0"},
		State: model.LeasePending, Slices: 4, MemoryMiB: 8192,
		StartMillis: 1_000, ScheduledStartMillis: 1_000, ScheduledEndMillis: 8_000,
	}}
	request := windowTestRequest("r1", 1_000, 6_000)
	request.Pod.DeadlineMillis = 14_000

	legacy, errs := PlanWindows([]WindowRequest{request}, opts)
	if len(errs) != 0 || len(legacy) != 1 || legacy[0].StartMillis != 8_000 {
		t.Fatalf("legacy bookings=%+v errs=%v, want start 8000", legacy, errs)
	}
	opts.RespectHoldIntervals = true
	bookings, errs := PlanWindows([]WindowRequest{request}, opts)
	if len(bookings) != 0 || len(errs) != 1 || !errors.Is(errs[0], ErrNoWindow) {
		t.Fatalf("hold-safe bookings=%+v errs=%v, want ErrNoWindow", bookings, errs)
	}
}

func TestPlanWindowsStrictHardEndKeepsActiveLeaseBlocking(t *testing.T) {
	opts := windowTestOptions(1_000)
	opts.Leases = []model.Lease{{
		ID: "active", Placement: model.Placement{Node: "node-a", CardID: "node-a/card-0"},
		State: model.LeaseActive, StartMillis: 1_000, ActivationMillis: 1_000,
		HardEndMillis: 5_000, Slices: 4, MemoryMiB: 8192,
	}}
	request := windowTestRequest("r1", 1_000, 1_000)

	legacy, errs := PlanWindows([]WindowRequest{request}, opts)
	if len(errs) != 0 || len(legacy) != 1 || legacy[0].StartMillis != 5_000 {
		t.Fatalf("legacy bookings=%+v errs=%v, want start at hard end 5000", legacy, errs)
	}
	strict := opts
	strict.StrictHardEnd = true
	bookings, errs := PlanWindows([]WindowRequest{request}, strict)
	if len(bookings) != 0 || len(errs) != 1 || !errors.Is(errs[0], ErrNoWindow) {
		t.Fatalf("strict bookings=%+v errs=%v, want ErrNoWindow while active lease stays blocking", bookings, errs)
	}
	// With another free card the strict planner still places the request away
	// from the still-blocking active lease.
	strict.Inventory = append(strict.Inventory, model.Card{
		ID: "node-b/card-0", Node: "node-b", Form: model.FormWhole,
		SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192,
		MeasuredFreeMiB: 8192, MeasuredAtMillis: 1_000,
	})
	bookings, errs = PlanWindows([]WindowRequest{request}, strict)
	if len(errs) != 0 || len(bookings) != 1 || bookings[0].Placement.CardID != "node-b/card-0" ||
		bookings[0].StartMillis != 1_000 {
		t.Fatalf("strict alternate bookings=%+v errs=%v", bookings, errs)
	}
}

func TestPlanWindowsDefaultOptionsMatchExplicitFalse(t *testing.T) {
	opts := windowTestOptions(1_000)
	opts.HoldBeforeMillis = 500
	opts.Inventory = []model.Card{{
		ID: "node-a/card-0", Node: "node-a", Form: model.FormWhole,
		SliceCount: 2, MemoryMiB: 8192, DeclaredFreeMiB: 8192,
		MeasuredFreeMiB: 8192, MeasuredAtMillis: 1_000,
	}}
	opts.Leases = []model.Lease{{
		ID: "active", Placement: model.Placement{Node: "node-a", CardID: "node-a/card-0"},
		State: model.LeaseActive, StartMillis: 1_000, ActivationMillis: 1_000,
		HardEndMillis: 5_000, Slices: 1, MemoryMiB: 1024,
	}}
	opts.Devices = []Device{{
		PoolID: "node-a", DeviceID: "gpu-0", PartitionID: "part-0",
		CardID: "node-a/card-0", Healthy: true,
	}}
	request := windowTestRequest("r1", 1_000, 1_000)
	request.Pod.Slices = 1
	request.Pod.MemoryMiB = 1024

	defaultBookings, defaultErrs := PlanWindows([]WindowRequest{request}, opts)
	explicit := opts
	explicit.RespectHoldIntervals = false
	explicit.StrictHardEnd = false
	explicitBookings, explicitErrs := PlanWindows([]WindowRequest{request}, explicit)
	if !reflect.DeepEqual(defaultBookings, explicitBookings) || len(defaultErrs) != len(explicitErrs) {
		t.Fatalf("zero-value options changed results: default=%+v/%v explicit=%+v/%v",
			defaultBookings, defaultErrs, explicitBookings, explicitErrs)
	}
	if len(defaultBookings) != 1 || defaultBookings[0].StartMillis != 5_000 {
		t.Fatalf("default bookings=%+v, want legacy hard-end start 5000", defaultBookings)
	}
}
