package admission

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
)

func TestLeaseMetadataRoundTripInStatusAndLiveLeases(t *testing.T) {
	handler, _ := newTestHandler(t, "")
	handler.devices = StaticDeviceSource{{PoolID: "node-a", DeviceID: "gpu-0", CardID: "card-a", PartitionID: "part-0"}}
	mux := handler.Mux()
	rec := doJSON(t, mux, http.MethodPost, "/reserve", AdmitRequest{
		Pod: protocol.Pod{
			ID: "pod-meta", PodUID: "uid-meta", Slices: 1, MemoryMiB: 1024, DurationMillis: 5000,
		},
		Card: testCard(), DeviceID: "node-a/gpu-0", PartitionID: "part-0",
		ClaimID: "node-a/claim-meta", ClaimUID: "claim-uid-meta", RequestID: "create-meta",
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("reserve status = %d body=%s", rec.Code, rec.Body.String())
	}
	var status StatusResponse
	rec = doJSON(t, mux, http.MethodGet, "/status", nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if len(status.Leases) != 1 {
		t.Fatalf("status leases = %+v", status.Leases)
	}
	lease := status.Leases[0]
	if lease.PodID != "pod-meta" || lease.PodUID != "uid-meta" || lease.PodBoundMillis != 1500 ||
		lease.DeviceID != "node-a/gpu-0" ||
		lease.PartitionID != "part-0" || lease.ClaimUID != "claim-uid-meta" || lease.DurationMillis != 5000 {
		t.Fatalf("lease metadata = %+v", lease)
	}
	rec = doJSON(t, mux, http.MethodGet, "/live-leases", nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("live-leases = %d body=%s", rec.Code, rec.Body.String())
	}
	var live LiveLeasesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &live); err != nil {
		t.Fatal(err)
	}
	if len(live.Leases) != 1 || live.Leases[0].PodID != "pod-meta" || live.Leases[0].PodUID != "uid-meta" ||
		live.Leases[0].PodBoundMillis != 1500 || live.Leases[0].DeviceID != "node-a/gpu-0" ||
		live.Leases[0].PartitionID != "part-0" || live.Leases[0].ClaimUID != "claim-uid-meta" {
		t.Fatalf("live leases = %+v", live.Leases)
	}
}
