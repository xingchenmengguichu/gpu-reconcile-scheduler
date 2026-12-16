package admission

import (
	"net/http"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
)

func TestAdmissionCreateReplayChecksOperationAndMetadata(t *testing.T) {
	handler, _ := newTestHandler(t, "")
	mux := handler.Mux()
	card := testCard()
	pod := protocol.Pod{
		ID: "pod-idem", Slices: 1, MemoryMiB: 1024, Tenant: "team-a",
		Priority: 3, DeadlineMillis: 5000,
	}
	admit := AdmitRequest{Pod: pod, Card: card, RequestID: "req-1"}
	if rec := doJSON(t, mux, http.MethodPost, "/admit", admit, ""); rec.Code != http.StatusOK {
		t.Fatalf("admit status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(t, mux, http.MethodPost, "/admit", admit, ""); rec.Code != http.StatusOK || !contains(rec.Body.String(), `"replayed":true`) {
		t.Fatalf("admit replay status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(t, mux, http.MethodPost, "/reserve", admit, ""); rec.Code != http.StatusConflict {
		t.Fatalf("reserve replay of admit id status = %d, want 409: %s", rec.Code, rec.Body.String())
	}
	changedPriority := pod
	changedPriority.Priority = 4
	if rec := doJSON(t, mux, http.MethodPost, "/admit", AdmitRequest{Pod: changedPriority, Card: card, RequestID: "req-1"}, ""); rec.Code != http.StatusConflict {
		t.Fatalf("changed priority replay status = %d, want 409: %s", rec.Code, rec.Body.String())
	}
	changedDeadline := pod
	changedDeadline.DeadlineMillis = 6000
	if rec := doJSON(t, mux, http.MethodPost, "/admit", AdmitRequest{Pod: changedDeadline, Card: card, RequestID: "req-1"}, ""); rec.Code != http.StatusConflict {
		t.Fatalf("changed deadline replay status = %d, want 409: %s", rec.Code, rec.Body.String())
	}

	reservePod := protocol.Pod{ID: "pod-reserve", Slices: 1, MemoryMiB: 1024, Tenant: "team-a"}
	reserve := AdmitRequest{Pod: reservePod, Card: card, RequestID: "req-2"}
	if rec := doJSON(t, mux, http.MethodPost, "/reserve", reserve, ""); rec.Code != http.StatusOK {
		t.Fatalf("reserve status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(t, mux, http.MethodPost, "/admit", reserve, ""); rec.Code != http.StatusConflict {
		t.Fatalf("admit replay of reserve id status = %d, want 409: %s", rec.Code, rec.Body.String())
	}
}

func contains(value, substring string) bool {
	for i := 0; i+len(substring) <= len(value); i++ {
		if value[i:i+len(substring)] == substring {
			return true
		}
	}
	return false
}
