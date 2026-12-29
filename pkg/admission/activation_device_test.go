package admission

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

type mutableDeviceSource struct {
	mu       sync.Mutex
	bindings []DeviceBinding
}

func (s *mutableDeviceSource) Devices(int64) ([]DeviceBinding, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]DeviceBinding(nil), s.bindings...), nil
}

func (s *mutableDeviceSource) set(bindings []DeviceBinding) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bindings = append([]DeviceBinding(nil), bindings...)
}

func TestFreshActivationRevalidatesDeviceBinding(t *testing.T) {
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	source := &mutableCardSource{cards: []model.Card{activationCard()}}
	devices := &mutableDeviceSource{bindings: []DeviceBinding{{
		PoolID: "node-a", DeviceID: "gpu-0", CardID: "card-a",
	}}}
	now := int64(1500)
	handler, err := NewHandler(Config{
		Store:                  store,
		Gate:                   reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		Checker:                feasibility.Checker{},
		Cards:                  source,
		Devices:                devices,
		RequireFreshActivation: true,
		Now:                    func() int64 { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := doJSON(t, handler.Mux(), http.MethodPost, "/reserve", AdmitRequest{
		Pod:    protocol.Pod{ID: "pod-device", Slices: 1, MemoryMiB: 1024},
		CardID: "card-a", Node: "node-a", DeviceID: "node-a/gpu-0", RequestID: "reserve-device",
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("reserve code = %d body = %s", rec.Code, rec.Body.String())
	}
	var reserved LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &reserved); err != nil {
		t.Fatal(err)
	}
	revision := store.Revision()
	devices.set(nil)
	rec = doJSON(t, handler.Mux(), http.MethodPost, "/activate", LeaseIDRequest{
		LeaseID: reserved.Lease.ID, RequestID: "activate-device",
	}, "")
	if rec.Code != http.StatusConflict {
		t.Fatalf("activation after device removal code = %d body = %s", rec.Code, rec.Body.String())
	}
	body := decodeErrorResponse(t, rec.Body.Bytes())
	if body.Code != ErrorCodeActivationRejected || !strings.Contains(body.Error, "device") {
		t.Fatalf("activation rejection = %+v, want device activation_rejected", body)
	}
	assertLeasePendingUnchanged(t, store, reserved.Lease.ID, revision)

	// Restoring a different partition for the same device is also rejected: the
	// activation binding must still match the authoritative inventory.
	devices.set([]DeviceBinding{{
		PoolID: "node-a", DeviceID: "gpu-0", CardID: "card-a", PartitionID: "mig-0",
	}})
	rec = doJSON(t, handler.Mux(), http.MethodPost, "/activate", LeaseIDRequest{
		LeaseID: reserved.Lease.ID, RequestID: "activate-device",
	}, "")
	if rec.Code != http.StatusConflict {
		t.Fatalf("activation after partition change code = %d body = %s", rec.Code, rec.Body.String())
	}
}
