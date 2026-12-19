package admission

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"sync"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/cardownership"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

type staticCards []model.Card

func (s staticCards) Cards(int64) ([]model.Card, error) {
	return append([]model.Card(nil), s...), nil
}

func deviceTestHandler(t *testing.T, devices DeviceSource, ownership *cardownership.Policy, callers []Caller) (*Handler, *lease.Store) {
	t.Helper()
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{
		Store:     store,
		Gate:      reconcile.Gate{Disabled: true},
		Cards:     staticCards{{ID: "card-a", Node: "node-a", SliceCount: 2, MemoryMiB: 2048, DeclaredFreeMiB: 2048, MeasuredFreeMiB: 2048, MeasuredAtMillis: 1000}},
		Devices:   devices,
		Ownership: ownership,
		Callers:   callers,
		Now:       func() int64 { return 1000 },
	}
	handler, err := NewHandler(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return handler, store
}

func deviceTestCard() protocol.Card {
	return protocol.Card{
		ID: "card-a", Node: "node-a", SliceCount: 2, MemoryMiB: 2048,
		DeclaredFreeMiB: 2048, MeasuredFreeMiB: 2048, MeasuredUsedMiB: 0, MeasuredAtMillis: 1000,
	}
}

func reserveDevice(t *testing.T, handler http.Handler, podID, deviceID, partitionID, requestID string, token string) int {
	t.Helper()
	rec := doJSON(t, handler, http.MethodPost, "/reserve", AdmitRequest{
		Pod:    protocol.Pod{ID: podID, PodUID: "uid-" + podID, Slices: 1, MemoryMiB: 1024},
		CardID: "card-a", Node: "node-a", DeviceID: deviceID, PartitionID: partitionID, RequestID: requestID,
	}, token)
	return rec.Code
}

func TestAdmissionRejectsExactDeviceAndPartitionConflicts(t *testing.T) {
	devices := StaticDeviceSource{
		{PoolID: "node-a", DeviceID: "gpu-0", CardID: "card-a", PartitionID: "part-0"},
		{PoolID: "node-a", DeviceID: "gpu-1", CardID: "card-a", PartitionID: "part-1"},
	}
	handler, _ := deviceTestHandler(t, devices, nil, nil)
	mux := handler.Mux()
	if code := reserveDevice(t, mux, "pod-1", "node-a/gpu-0", "part-0", "req-1", ""); code != http.StatusOK {
		t.Fatalf("first exact reserve status = %d, want 200", code)
	}
	// Same exact device: card capacity still has one slice/free memory, but
	// admission must reject the exact-device conflict.
	if code := reserveDevice(t, mux, "pod-2", "node-a/gpu-0", "part-0", "req-2", ""); code != http.StatusConflict {
		t.Fatalf("duplicate exact device status = %d, want 409", code)
	}
	// Same card partition on the other device also conflicts by (card, partition).
	if code := reserveDevice(t, mux, "pod-3", "node-a/gpu-0", "part-0", "req-3", ""); code != http.StatusConflict {
		t.Fatalf("duplicate partition status = %d, want 409", code)
	}
	// Wrong partition for the published device is an invalid request, not a
	// silent card-level reservation.
	if code := reserveDevice(t, mux, "pod-4", "node-a/gpu-1", "part-0", "req-4", ""); code != http.StatusBadRequest {
		t.Fatalf("partition mismatch status = %d, want 400", code)
	}
	// Unknown device and wrong card are rejected before the store.
	if code := reserveDevice(t, mux, "pod-5", "node-a/gpu-9", "", "req-5", ""); code != http.StatusBadRequest {
		t.Fatalf("unknown device status = %d, want 400", code)
	}
}

func TestAdmissionRejectsLegacyAndExactDeviceCoexistence(t *testing.T) {
	devices := StaticDeviceSource{{PoolID: "node-a", DeviceID: "gpu-0", CardID: "card-a"}}
	handler, _ := deviceTestHandler(t, devices, nil, nil)
	mux := handler.Mux()
	// Legacy request without a device holds card capacity; an exact-device
	// request must not pretend the whole card is free.
	rec := doJSON(t, mux, http.MethodPost, "/reserve", AdmitRequest{
		Pod:    protocol.Pod{ID: "legacy", PodUID: "uid-legacy", Slices: 1, MemoryMiB: 1024},
		CardID: "card-a", Node: "node-a", RequestID: "req-legacy",
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("legacy reserve status = %d body=%s", rec.Code, rec.Body.String())
	}
	if code := reserveDevice(t, mux, "pod-device", "node-a/gpu-0", "", "req-device", ""); code != http.StatusConflict {
		t.Fatalf("exact device with legacy lease status = %d, want 409", code)
	}

	// Reverse order: device lease first, then a legacy card-level create.
	store2, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases2.json"))
	if err != nil {
		t.Fatal(err)
	}
	h2, err := NewHandler(Config{
		Store: store2, Gate: reconcile.Gate{Disabled: true},
		Cards:   staticCards{{ID: "card-a", Node: "node-a", SliceCount: 2, MemoryMiB: 2048, DeclaredFreeMiB: 2048, MeasuredFreeMiB: 2048, MeasuredAtMillis: 1000}},
		Devices: devices, Now: func() int64 { return 1000 },
	})
	if err != nil {
		t.Fatal(err)
	}
	mux2 := h2.Mux()
	if code := reserveDevice(t, mux2, "pod-device", "node-a/gpu-0", "", "req-device", ""); code != http.StatusOK {
		t.Fatalf("device reserve status = %d", code)
	}
	rec = doJSON(t, mux2, http.MethodPost, "/reserve", AdmitRequest{
		Pod:    protocol.Pod{ID: "legacy2", PodUID: "uid-legacy2", Slices: 1, MemoryMiB: 1024},
		CardID: "card-a", Node: "node-a", RequestID: "req-legacy2",
	}, "")
	if rec.Code != http.StatusConflict {
		t.Fatalf("legacy reserve with device lease status = %d, want 409", rec.Code)
	}
}

func TestAdmissionExactDeviceConcurrentSingleWinner(t *testing.T) {
	devices := StaticDeviceSource{{PoolID: "node-a", DeviceID: "gpu-0", CardID: "card-a"}}
	handler, _ := deviceTestHandler(t, devices, nil, nil)
	mux := handler.Mux()
	var wg sync.WaitGroup
	results := make(chan int, 2)
	for i, pod := range []string{"pod-a", "pod-b"} {
		wg.Add(1)
		go func(pod, req string) {
			defer wg.Done()
			results <- reserveDevice(t, mux, pod, "node-a/gpu-0", "", req, "")
		}(pod, "req-"+pod)
		_ = i
	}
	wg.Wait()
	close(results)
	ok, conflict := 0, 0
	for code := range results {
		switch code {
		case http.StatusOK:
			ok++
		case http.StatusConflict:
			conflict++
		default:
			t.Fatalf("unexpected status %d", code)
		}
	}
	if ok != 1 || conflict != 1 {
		t.Fatalf("concurrent exact device results: ok=%d conflict=%d, want 1/1", ok, conflict)
	}
}

func TestAdmissionCallerOwnerAllowsDRACards(t *testing.T) {
	manifest, err := cardownership.ParseOwnershipManifest([]byte(`{"cards":[{"node":"node-a","card_id":"card-a","owner":"dra"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	policy, err := cardownership.CompilePolicy(manifest)
	if err != nil {
		t.Fatal(err)
	}
	devices := StaticDeviceSource{{PoolID: "node-a", DeviceID: "gpu-0", CardID: "card-a"}}
	handler, _ := deviceTestHandler(t, devices, policy, []Caller{
		{Name: "dra-controller", Token: "dra-token", Owner: "dra"},
		{Name: "scheduler", Token: "lease-token"},
	})
	mux := handler.Mux()
	if code := reserveDevice(t, mux, "pod-dra", "node-a/gpu-0", "", "req-dra", "dra-token"); code != http.StatusOK {
		t.Fatalf("DRA-owner caller status = %d, want 200", code)
	}
	// A normal caller remains restricted to lease-owned cards.
	if code := reserveDevice(t, mux, "pod-lease", "node-a/gpu-0", "", "req-lease", "lease-token"); code != http.StatusConflict {
		t.Fatalf("lease-owner caller on DRA card status = %d, want 409", code)
	}
	var status StatusResponse
	rec := doJSON(t, mux, http.MethodGet, "/status", nil, "dra-token")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if len(status.Leases) != 1 || status.Leases[0].Source != "" {
		t.Fatalf("status leases = %+v", status.Leases)
	}
}
