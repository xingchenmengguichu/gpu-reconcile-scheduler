package admission

import (
	"errors"
	"math"
	"net/http"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestAdmissionRejectsOverflowingRequestCard(t *testing.T) {
	handler, _ := newTestHandler(t, "")
	max := int64(math.MaxInt64)
	card := testCard()
	card.MemoryMiB = max
	card.DeclaredFreeMiB = max
	card.MeasuredFreeMiB = max
	card.MeasuredUsedMiB = max
	rec := doJSON(t, handler.Mux(), http.MethodPost, "/admit", AdmitRequest{
		Pod:  protocol.Pod{ID: "pod-overflow", Slices: 1, MemoryMiB: 1024, Tenant: "team-a"},
		Card: card,
	}, "")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("overflowing card status = %d, want 400; body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "inconsistent memory view") {
		t.Fatalf("overflowing card body = %s", rec.Body.String())
	}
}

func TestEffectiveCardSaturatesExtremeLeases(t *testing.T) {
	maxInt := int(^uint(0) >> 1)
	maxInt64 := int64(math.MaxInt64)
	card := model.Card{
		ID: "card-a", Node: "node-a", SliceCount: 4, UsedSlices: 0,
		MemoryMiB: 4096, DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096,
		MeasuredAtMillis: 1000,
	}
	leases := []model.Lease{
		{ID: "lease-1", State: model.LeaseActive, Placement: model.Placement{CardID: "card-a"}, Slices: maxInt, MemoryMiB: maxInt64, StartMillis: 2000},
		{ID: "lease-2", State: model.LeasePending, Placement: model.Placement{CardID: "card-a"}, Slices: maxInt, MemoryMiB: maxInt64, StartMillis: 2000},
	}
	effective := effectiveCard(card, leases)
	if effective.UsedSlices != card.SliceCount || effective.DeclaredFreeMiB != 0 || effective.MeasuredFreeMiB != 0 {
		t.Fatalf("effective card after extreme leases = %+v, want fully occupied", effective)
	}
}

func TestStoreAdmitRejectsCapacityOverflow(t *testing.T) {
	path := t.TempDir() + "/leases.json"
	store, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	maxInt := int(^uint(0) >> 1)
	maxInt64 := int64(math.MaxInt64)
	card := model.Card{
		ID: "card-a", Node: "node-a", SliceCount: maxInt, MemoryMiB: maxInt64,
		DeclaredFreeMiB: maxInt64, MeasuredFreeMiB: maxInt64,
	}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	if _, err := store.Admit(model.Pod{ID: "pod-big", Slices: maxInt, MemoryMiB: maxInt64}, placement, card, 1000); err != nil {
		t.Fatalf("first extreme admit: %v", err)
	}
	if _, err := store.Admit(model.Pod{ID: "pod-second", Slices: 1, MemoryMiB: 1}, placement, card, 2000); !errors.Is(err, lease.ErrConflict) {
		t.Fatalf("second admit after extreme capacity err = %v, want ErrConflict", err)
	}
}
