package admission

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func TestAuditLogAppendReopenAndContinue(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	log, err := OpenAuditLog(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := log.Append(AuditEvent{AtMillis: 100, Kind: "admit", Outcome: "ok", PodID: "pod-1"}); err != nil {
		t.Fatal(err)
	}
	if err := log.Append(AuditEvent{AtMillis: 101, Kind: "complete", Outcome: "ok", LeaseID: "lease-1"}); err != nil {
		t.Fatal(err)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	if events, err := ReadAuditLog(path); err != nil || len(events) != 2 || events[0].Sequence != 1 || events[1].Sequence != 2 {
		t.Fatalf("events after close = %+v, err=%v", events, err)
	}
	reopened, err := OpenAuditLog(path)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.LastSequence() != 2 {
		t.Fatalf("LastSequence = %d, want 2", reopened.LastSequence())
	}
	if err := reopened.Append(AuditEvent{AtMillis: 102, Kind: "reclaim"}); err != nil {
		t.Fatal(err)
	}
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}
	events, err := ReadAuditLog(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 3 || events[2].Sequence != 3 || events[2].Kind != "reclaim" {
		t.Fatalf("events after reopen = %+v", events)
	}
	if err := reopened.Append(AuditEvent{AtMillis: 103, Kind: "admit"}); err == nil {
		t.Fatal("Append succeeded after Close")
	}
	var nilLog *AuditLog
	if nilLog.LastSequence() != 0 || nilLog.Path() != "" || nilLog.Close() != nil || nilLog.Append(AuditEvent{Kind: "admit"}) != nil {
		t.Fatal("nil AuditLog methods should be safe no-ops")
	}
}

func TestAuditLogRejectsCorruptLogs(t *testing.T) {
	dir := t.TempDir()
	valid := `{"sequence":1,"at_millis":100,"kind":"admit"}` + "\n"
	cases := map[string]string{
		"bad json":        "{",
		"empty line":      valid + "\n",
		"unknown field":   `{"sequence":1,"at_millis":100,"kind":"admit","extra":true}` + "\n",
		"missing kind":    `{"sequence":1,"at_millis":100}` + "\n",
		"zero sequence":   `{"sequence":0,"at_millis":100,"kind":"admit"}` + "\n",
		"duplicate seq":   valid + valid,
		"out of order":    `{"sequence":2,"at_millis":100,"kind":"admit"}` + "\n" + valid,
		"sequence gap":    `{"sequence":1,"at_millis":100,"kind":"admit"}` + "\n" + `{"sequence":3,"at_millis":101,"kind":"admit"}` + "\n",
		"multiple values": `{"sequence":1,"at_millis":100,"kind":"admit"}{"sequence":2,"at_millis":101,"kind":"admit"}` + "\n",
		"negative clock":  `{"sequence":1,"at_millis":-1,"kind":"admit"}` + "\n",
		"truncated tail":  strings.TrimSuffix(valid, "\n"),
	}
	for name, body := range cases {
		path := filepath.Join(dir, strings.ReplaceAll(name, " ", "-")+".jsonl")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadAuditLog(path); err == nil {
			t.Errorf("ReadAuditLog accepted %s log", name)
		}
		if _, err := OpenAuditLog(path); err == nil {
			t.Errorf("OpenAuditLog accepted %s log", name)
		}
	}
	if _, err := OpenAuditLog(""); err == nil {
		t.Error("OpenAuditLog accepted an empty path")
	}
	created, err := OpenAuditLog(filepath.Join(dir, "missing", "events.jsonl"))
	if err != nil {
		t.Fatalf("OpenAuditLog did not create parent dir: %v", err)
	}
	if err := created.Close(); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(dir, "empty.jsonl")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	log, err := OpenAuditLog(empty)
	if err != nil {
		t.Fatalf("OpenAuditLog rejected an empty log: %v", err)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestAuditLogConcurrentAppend(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	log, err := OpenAuditLog(path)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 5; j++ {
				_ = log.Append(AuditEvent{AtMillis: 100, Kind: "admit", PodID: "pod-concurrent"})
			}
		}()
	}
	wg.Wait()
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	events, err := ReadAuditLog(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 100 {
		t.Fatalf("events = %d, want 100", len(events))
	}
	for i, event := range events {
		if event.Sequence != uint64(i+1) {
			t.Fatalf("event %d has sequence %d", i, event.Sequence)
		}
	}
}

func TestHandlerAuditEvents(t *testing.T) {
	journal := filepath.Join(t.TempDir(), "leases.json")
	store, err := lease.OpenStore(journal)
	if err != nil {
		t.Fatal(err)
	}
	auditPath := filepath.Join(t.TempDir(), "events.jsonl")
	audit, err := OpenAuditLog(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(Config{
		Store:             store,
		Gate:              reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		AllowRequestCards: true,
		Token:             "secret",
		Audit:             audit,
		Now:               func() int64 { return 1500 },
	})
	if err != nil {
		t.Fatal(err)
	}
	mux := handler.Mux()
	card := testCard()
	req := AdmitRequest{
		Pod:       protocol.Pod{ID: "pod-audit", Slices: 1, MemoryMiB: 1024},
		Card:      card,
		RequestID: "audit-1",
	}
	if rec := doJSON(t, mux, http.MethodPost, "/admit", req, "secret"); rec.Code != http.StatusOK {
		t.Fatalf("admit code = %d, body = %s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(t, mux, http.MethodPost, "/admit", req, "secret"); rec.Code != http.StatusOK {
		t.Fatalf("replay code = %d, body = %s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(t, mux, http.MethodPost, "/complete", LeaseIDRequest{LeaseID: "lease-1"}, "secret"); rec.Code != http.StatusOK {
		t.Fatalf("complete code = %d, body = %s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(t, mux, http.MethodPost, "/complete", LeaseIDRequest{LeaseID: "lease-1"}, "secret"); rec.Code != http.StatusConflict {
		t.Fatalf("duplicate complete code = %d, want 409", rec.Code)
	}
	rec := doJSON(t, mux, http.MethodGet, "/status", nil, "secret")
	if rec.Code != http.StatusOK {
		t.Fatalf("status code = %d", rec.Code)
	}
	var status StatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if status.AuditSequence != 4 {
		t.Fatalf("status audit sequence = %d, want 4", status.AuditSequence)
	}
	if err := audit.Close(); err != nil {
		t.Fatal(err)
	}
	events, err := ReadAuditLog(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 4 {
		t.Fatalf("events = %d, want 4: %+v", len(events), events)
	}
	if events[0].Kind != "admit" || events[0].Outcome != "ok" || events[0].RequestID != "audit-1" ||
		events[0].LeaseID != "lease-1" || events[0].Caller != "default" || events[0].PodID != "pod-audit" {
		t.Fatalf("admit event = %+v", events[0])
	}
	if events[1].Kind != "admit" || events[1].Outcome != "replay" || events[1].LeaseID != "lease-1" {
		t.Fatalf("replay event = %+v", events[1])
	}
	if events[2].Kind != "complete" || events[2].Outcome != "ok" || events[2].State != string(model.LeaseReleased) {
		t.Fatalf("complete event = %+v", events[2])
	}
	if events[3].Kind != "complete" || events[3].Outcome != "error" || events[3].Reason == "" {
		t.Fatalf("error event = %+v", events[3])
	}
}

func TestServerMaintainRecordsReclaimAndCompactAudit(t *testing.T) {
	dir := t.TempDir()
	store, err := lease.OpenStore(filepath.Join(dir, "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 2, MemoryMiB: 2048}
	if _, err := store.Admit(model.Pod{ID: "pod-idle", Slices: 1, MemoryMiB: 1024},
		model.Placement{Node: "node-a", CardID: "card-a"}, card, 1000); err != nil {
		t.Fatal(err)
	}
	auditPath := filepath.Join(dir, "events.jsonl")
	audit, err := OpenAuditLog(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	opts := ServerOptions{Store: store, IdleAfterMillis: 1000, RetentionMillis: 1000, Audit: audit}
	if err := opts.maintain(5000); err != nil {
		t.Fatal(err)
	}
	if err := opts.maintain(10000); err != nil {
		t.Fatal(err)
	}
	if err := audit.Close(); err != nil {
		t.Fatal(err)
	}
	events, err := ReadAuditLog(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].Kind != "reclaim" || events[1].Kind != "compact" {
		t.Fatalf("maintenance events = %+v", events)
	}
	if events[0].PodID != "pod-idle" || events[0].LeaseID != "lease-1" || events[0].State != string(model.LeaseExpired) {
		t.Fatalf("reclaim event = %+v", events[0])
	}
	if !strings.Contains(events[1].Detail, "removed=1") {
		t.Fatalf("compact event detail = %q", events[1].Detail)
	}
}
