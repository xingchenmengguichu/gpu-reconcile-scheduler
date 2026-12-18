package admission

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func TestAdmissionCreateUsesCommitTimestamp(t *testing.T) {
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	handler, err := NewHandler(Config{
		Store:             store,
		Gate:              reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 0},
		AllowRequestCards: true,
		Now: func() int64 {
			calls++
			if calls == 1 {
				return 1000
			}
			return 2500
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	card := testCard()
	card.MeasuredAtMillis = 1000
	rec := doJSON(t, handler.Mux(), http.MethodPost, "/admit", AdmitRequest{
		Pod: protocol.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024}, Card: card,
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("admit status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var admitted LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &admitted); err != nil {
		t.Fatal(err)
	}
	if admitted.Lease.StartMillis != 2500 || admitted.Lease.LastActiveMillis != 2500 {
		t.Fatalf("lease timestamps = start %d last %d, want 2500/2500", admitted.Lease.StartMillis, admitted.Lease.LastActiveMillis)
	}
	if admitted.Lease.ActivationMillis != 2500 {
		t.Fatalf("active lease activation = %d, want 2500", admitted.Lease.ActivationMillis)
	}
}
