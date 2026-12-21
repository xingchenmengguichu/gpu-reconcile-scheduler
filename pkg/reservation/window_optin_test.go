package reservation

import (
	"errors"
	"reflect"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestPlanRespectHoldIntervalsPassThrough(t *testing.T) {
	opts := baseOptions(1_000)
	opts.Inventory = opts.Inventory[:1]
	opts.Leases = []model.Lease{{
		ID: "lease-1", Placement: model.Placement{Node: "node-a", CardID: "card-a"},
		State: model.LeasePending, Slices: 1, MemoryMiB: 4096,
		StartMillis: 1_000, ScheduledStartMillis: 1_000, ScheduledEndMillis: 8_000,
	}}
	request := testRequest("r1", 1_000, 6_000)

	legacy, errs := Plan([]Request{request}, opts)
	if len(errs) != 0 || len(legacy) != 1 || legacy[0].StartMillis != 8_000 || legacy[0].HoldStartMillis != 7_500 {
		t.Fatalf("legacy bookings=%+v errs=%v", legacy, errs)
	}
	holdSafe := opts
	holdSafe.RespectHoldIntervals = true
	bookings, errs := Plan([]Request{request}, holdSafe)
	if len(errs) != 0 || len(bookings) != 1 || bookings[0].StartMillis != 8_500 || bookings[0].HoldStartMillis != 8_000 {
		t.Fatalf("hold-safe bookings=%+v errs=%v", bookings, errs)
	}
}

func TestPlanStrictHardEndPassThrough(t *testing.T) {
	opts := baseOptions(1_000)
	opts.Inventory = opts.Inventory[:1]
	opts.Leases = []model.Lease{{
		ID: "active", Placement: model.Placement{Node: "node-a", CardID: "card-a"},
		State: model.LeaseActive, Slices: 1, MemoryMiB: 4096,
		StartMillis: 1_000, ActivationMillis: 1_000, HardEndMillis: 5_000,
	}}
	request := testRequest("r1", 1_000, 1_000)

	legacy, errs := Plan([]Request{request}, opts)
	if len(errs) != 0 || len(legacy) != 1 || legacy[0].StartMillis != 5_000 {
		t.Fatalf("legacy bookings=%+v errs=%v", legacy, errs)
	}
	strict := opts
	strict.StrictHardEnd = true
	bookings, errs := Plan([]Request{request}, strict)
	if len(bookings) != 0 || len(errs) != 1 || !errors.Is(errs[0], ErrNoCapacity) {
		t.Fatalf("strict bookings=%+v errs=%v, want ErrNoCapacity", bookings, errs)
	}
}

func TestPlanDefaultOptionsMatchExplicitFalse(t *testing.T) {
	opts := baseOptions(1_000)
	opts.Inventory = opts.Inventory[:1]
	opts.Commitments = []Commitment{{
		ID: "locked", CardID: "card-a", StartMillis: 5_000, EndMillis: 8_000,
		Slices: 1, MemoryMiB: 4096,
	}}
	requests := []Request{testRequest("high", 2_000, 3_000), testRequest("low", 1_000, 4_000)}
	defaultBookings, defaultErrs := Plan(requests, opts)
	explicit := opts
	explicit.RespectHoldIntervals = false
	explicit.StrictHardEnd = false
	explicitBookings, explicitErrs := Plan(requests, explicit)
	if len(defaultErrs) != len(explicitErrs) || len(defaultBookings) != len(explicitBookings) {
		t.Fatalf("default=%+v/%v explicit=%+v/%v", defaultBookings, defaultErrs, explicitBookings, explicitErrs)
	}
	for i := range defaultBookings {
		if !reflect.DeepEqual(defaultBookings[i], explicitBookings[i]) {
			t.Fatalf("booking %d changed: default=%+v explicit=%+v", i, defaultBookings[i], explicitBookings[i])
		}
	}
	for i := range defaultErrs {
		if defaultErrs[i].Error() != explicitErrs[i].Error() {
			t.Fatalf("error %d changed: default=%v explicit=%v", i, defaultErrs[i], explicitErrs[i])
		}
	}
}
