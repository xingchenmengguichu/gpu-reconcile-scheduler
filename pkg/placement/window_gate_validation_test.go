package placement

import (
	"errors"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestPlanWindowsRejectsNegativeGateFields(t *testing.T) {
	cases := map[string]func(*WindowOptions){
		"margin":           func(o *WindowOptions) { o.Gate.MarginMiB = -1 },
		"max age":          func(o *WindowOptions) { o.Gate.MaxAgeMillis = -1 },
		"declared max age": func(o *WindowOptions) { o.Gate.DeclaredMaxAgeMillis = -1 },
		"gate now":         func(o *WindowOptions) { o.Gate.NowMillis = -1 },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			opts := windowTestOptions(1000)
			mutate(&opts)
			bookings, errs := PlanWindows([]WindowRequest{windowTestRequest("r1", 1000, 1000)}, opts)
			if len(bookings) != 0 || len(errs) != 1 || !errors.Is(errs[0], ErrInvalidWindow) {
				t.Fatalf("bookings=%+v errs=%v, want single ErrInvalidWindow", bookings, errs)
			}
		})
	}
}

func TestPlanWindowsCarriesSliceAccountingGate(t *testing.T) {
	opts := windowTestOptions(1000)
	opts.Gate.RequireSliceAccounting = true
	opts.Inventory[0].MeasuredSliceKnown = false
	if bookings, errs := PlanWindows([]WindowRequest{windowTestRequest("r1", 1000, 1000)}, opts); len(bookings) != 0 || len(errs) != 1 || !errors.Is(errs[0], ErrNoWindow) {
		t.Fatalf("unknown measured slices bookings=%+v errs=%v, want ErrNoWindow", bookings, errs)
	}
	opts.Inventory = []model.Card{{
		ID: "node-a/card-0", Node: "node-a", Form: model.FormWhole,
		SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192,
		MeasuredFreeMiB: 8192, MeasuredAtMillis: 1000,
		MeasuredSliceKnown: true, MeasuredUsedSlices: 3,
	}}
	bookings, errs := PlanWindows([]WindowRequest{windowTestRequest("r1", 1000, 1000)}, opts)
	if len(errs) != 0 || len(bookings) != 1 {
		t.Fatalf("known measured slices bookings=%+v errs=%v, want booking", bookings, errs)
	}
}
