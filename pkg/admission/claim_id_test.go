package admission

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestAdmissionPersistsAndReplaysClaimID(t *testing.T) {
	devices := StaticDeviceSource{{PoolID: "node-a", DeviceID: "gpu-0", CardID: "card-a"}}
	handler, store := deviceTestHandler(t, devices, nil, nil)
	mux := handler.Mux()
	req := AdmitRequest{
		Pod:    protocol.Pod{ID: "pod-claim", PodUID: "uid-claim", Slices: 1, MemoryMiB: 1024},
		CardID: "card-a", Node: "node-a", DeviceID: "node-a/gpu-0",
		ClaimID: "default/claim-1", Source: "placement", RequestID: "req-claim-1",
	}
	rec := doJSON(t, mux, http.MethodPost, "/reserve", req, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("reserve status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Lease.ClaimID != "default/claim-1" || resp.Lease.Source != "placement" {
		t.Fatalf("lease view = %+v", resp.Lease)
	}
	snap, err := store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	leases := snap.Leases
	if len(leases) != 1 || leases[0].ClaimID != "default/claim-1" {
		t.Fatalf("persisted leases = %+v", leases)
	}
	// Replaying the same request_id with a different claim identity must fail.
	changed := req
	changed.ClaimID = "default/claim-2"
	rec = doJSON(t, mux, http.MethodPost, "/reserve", changed, "")
	if rec.Code != http.StatusConflict {
		t.Fatalf("claim_id replay mismatch status=%d body=%s", rec.Code, rec.Body.String())
	}
	// Same request with a different claim device view is still detectable.
	statusRec := doJSON(t, mux, http.MethodGet, "/status", nil, "")

	if statusRec.Code != http.StatusOK {
		t.Fatalf("status=%d", statusRec.Code)
	}
	var status StatusResponse
	if err := json.Unmarshal(statusRec.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if len(status.Leases) != 1 || status.Leases[0].ClaimID != "default/claim-1" || status.Leases[0].State != string(model.LeasePending) {
		t.Fatalf("status leases=%+v", status.Leases)
	}
}
