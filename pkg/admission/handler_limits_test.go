package admission

import (
	"strings"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
)

func TestWriteTimeoutCoversOperationTimeout(t *testing.T) {
	if got := (ServerOptions{}).writeTimeout(); got != 15*time.Second {
		t.Fatalf("default write timeout = %s, want 15s", got)
	}
	if got := (ServerOptions{OperationTimeout: 30 * time.Second}).writeTimeout(); got != 35*time.Second {
		t.Fatalf("30s operation write timeout = %s, want 35s", got)
	}
}

func TestAuditLogRejectsOversizedEvent(t *testing.T) {
	path := t.TempDir() + "/events.jsonl"
	log, err := OpenAuditLog(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := log.Append(AuditEvent{AtMillis: 1, Kind: "admit", Reason: strings.Repeat("x", 2<<20)}); err == nil {
		t.Fatal("Append accepted an event above the line cap")
	}
	if err := log.Append(AuditEvent{AtMillis: 2, Kind: "admit"}); err != nil {
		t.Fatalf("Append after rejection: %v", err)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenAuditLog(path)
	if err != nil {
		t.Fatalf("reopen after rejected event: %v", err)
	}
	if reopened.LastSequence() != 1 {
		t.Fatalf("last sequence = %d, want 1", reopened.LastSequence())
	}
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestAdmissionRejectsOversizedIdentifiers(t *testing.T) {
	handler, _ := newTestHandler(t, "secret")
	huge := strings.Repeat("a", maxIdentifierBytes+1)
	card := testCard()
	cases := []struct {
		name string
		path string
		body any
	}{
		{
			name: "admit tenant",
			path: "/admit",
			body: AdmitRequest{Pod: protocol.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024, Tenant: huge}, Card: card},
		},
		{
			name: "admit card id",
			path: "/admit",
			body: AdmitRequest{Pod: protocol.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024}, CardID: huge, Node: "node-a"},
		},
		{
			name: "transition lease id",
			path: "/complete",
			body: LeaseIDRequest{LeaseID: huge},
		},
	}
	for _, tc := range cases {
		rec := doJSON(t, handler.Mux(), "POST", tc.path, tc.body, "secret")
		if rec.Code != 400 {
			t.Fatalf("%s code = %d, want 400; body=%s", tc.name, rec.Code, rec.Body.String())
		}
	}
}
