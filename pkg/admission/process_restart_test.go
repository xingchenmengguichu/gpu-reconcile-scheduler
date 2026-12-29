package admission

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

const (
	processRestartHelperEnv  = "ADMISSION_PROCESS_HELPER"
	processRestartJournalEnv = "ADMISSION_PROCESS_JOURNAL"
	processRestartURLFileEnv = "ADMISSION_PROCESS_URL_FILE"
	processRestartStrictEnv  = "ADMISSION_PROCESS_STRICT"
)

// TestAdmissionProcessRestartHelper is the subprocess entry point used by
// TestAdmissionProcessRestart. It serves the real admission handler over a
// file-backed lease journal and blocks until the parent forcibly kills it.
func TestAdmissionProcessRestartHelper(t *testing.T) {
	if os.Getenv(processRestartHelperEnv) != "1" {
		t.Skip("helper process only")
	}
	journalPath := os.Getenv(processRestartJournalEnv)
	urlFile := os.Getenv(processRestartURLFileEnv)
	if journalPath == "" || urlFile == "" {
		t.Fatal("helper: journal and URL file paths are required")
	}
	store, err := lease.OpenStore(journalPath)
	if err != nil {
		t.Fatalf("helper: open store: %v", err)
	}
	if err := store.SetOperationTimeout(5 * time.Second); err != nil {
		t.Fatalf("helper: set operation timeout: %v", err)
	}
	strict := os.Getenv(processRestartStrictEnv) == "1"
	if strict {
		// Mirror admission.Run: strict policy is persisted to the journal so a
		// restart that does not re-enable the option still enforces it.
		if err := store.SetRequireTerminalEvidence(true); err != nil {
			t.Fatalf("helper: persist strict evidence policy: %v", err)
		}
	}
	if err := store.CheckWritable(); err != nil {
		t.Fatalf("helper: journal not writable: %v", err)
	}
	handler, err := NewHandler(Config{
		Store:                   store,
		Gate:                    reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 60000},
		AllowRequestCards:       true,
		RequireTerminalEvidence: strict,
		Now:                     func() int64 { return time.Now().UnixMilli() },
	})
	if err != nil {
		t.Fatalf("helper: create handler: %v", err)
	}
	server := httptest.NewServer(handler.Mux())
	tmp := urlFile + ".tmp"
	if err := os.WriteFile(tmp, []byte(server.URL), 0o600); err != nil {
		server.Close()
		t.Fatalf("helper: write URL file: %v", err)
	}
	if err := os.Rename(tmp, urlFile); err != nil {
		server.Close()
		t.Fatalf("helper: publish URL file: %v", err)
	}
	// The parent tests crash recovery by killing this process; there is no
	// graceful shutdown path.
	for {
		time.Sleep(time.Hour)
	}
}

func TestAdmissionProcessRestart(t *testing.T) {
	t.Run("pending_lease_survives_process_kill", testProcessRestartPendingLease)
	t.Run("active_lease_survives_process_kill", testProcessRestartActiveLease)
}

func testProcessRestartPendingLease(t *testing.T) {
	dir := t.TempDir()
	journalPath := filepath.Join(dir, "leases.json")
	client := &http.Client{Timeout: 5 * time.Second}

	first := startAdmissionProcess(t, dir, "first", journalPath, true)
	card := processRestartCard(time.Now().UnixMilli())
	status, body := processRestartRequest(t, client, http.MethodPost, first.url+"/reserve", AdmitRequest{
		Pod:       protocol.Pod{ID: "pod-pending", Slices: 1, MemoryMiB: 1024, Tenant: "tenant-a"},
		Card:      card,
		RequestID: "reserve-pending",
	})
	if status != http.StatusOK {
		t.Fatalf("reserve status = %d, body = %s", status, body)
	}
	var reserved LeaseResponse
	if err := json.Unmarshal(body, &reserved); err != nil {
		t.Fatalf("decode reserve response: %v", err)
	}
	leaseID := reserved.Lease.ID
	if leaseID != "lease-1" || reserved.Lease.State != string(model.LeasePending) {
		t.Fatalf("reserved lease = %+v, want lease-1 pending", reserved.Lease)
	}
	status, body = processRestartRequest(t, client, http.MethodPost, first.url+"/bind", BindRequest{
		LeaseID: leaseID, ClaimID: "ns/claim-pending", PodUID: "pod-uid-pending", RequestID: "bind-pending",
	})
	if status != http.StatusOK {
		t.Fatalf("bind status = %d, body = %s", status, body)
	}
	var initial StatusResponse
	status, body = processRestartRequest(t, client, http.MethodGet, first.url+"/status", nil)
	if status != http.StatusOK {
		t.Fatalf("status before kill = %d, body = %s", status, body)
	}
	if err := json.Unmarshal(body, &initial); err != nil {
		t.Fatalf("decode status before kill: %v", err)
	}
	if initial.Live != 1 || initial.Terminal != 0 || len(initial.Leases) != 1 {
		t.Fatalf("status before kill = %+v, want one live lease", initial)
	}
	startMillis := reserved.Lease.StartMillis
	oldURL := first.url

	first.kill()
	processRestartAssertOldServerDown(t, client, oldURL)

	persisted := processRestartOpenJournal(t, journalPath, true)
	stored, ok := persisted.Manager().Get(leaseID)
	if !ok {
		t.Fatalf("pending lease %q missing from journal after process kill", leaseID)
	}
	if stored.State != model.LeasePending || stored.PodID != "pod-pending" ||
		stored.ClaimID != "ns/claim-pending" || stored.PodUID != "pod-uid-pending" ||
		stored.StartMillis != startMillis {
		t.Fatalf("persisted pending lease = %+v, want identity/state preserved", stored)
	}
	if info, err := os.Stat(journalPath); err != nil || info.Size() == 0 {
		t.Fatalf("journal file after kill: info=%v err=%v", info, err)
	}

	// Restart without re-enabling strict mode: the journal-persisted policy must
	// still reject active completion without terminal evidence.
	second := startAdmissionProcess(t, dir, "second", journalPath, false)
	var recovered StatusResponse
	status, body = processRestartRequest(t, client, http.MethodGet, second.url+"/status", nil)
	if status != http.StatusOK {
		t.Fatalf("status after restart = %d, body = %s", status, body)
	}
	if err := json.Unmarshal(body, &recovered); err != nil {
		t.Fatalf("decode status after restart: %v", err)
	}
	if recovered.Live != 1 || recovered.Terminal != 0 || len(recovered.Leases) != 1 {
		t.Fatalf("status after restart = %+v, want one live lease", recovered)
	}
	if recovered.Revision != initial.Revision {
		t.Fatalf("revision after restart = %d, want %d", recovered.Revision, initial.Revision)
	}
	got := recovered.Leases[0]
	if got.ID != leaseID || got.PodID != "pod-pending" || got.State != string(model.LeasePending) ||
		got.StartMillis != startMillis || got.ClaimID != "ns/claim-pending" ||
		got.PodUID != "pod-uid-pending" || got.RequestID != "reserve-pending" {
		t.Fatalf("recovered pending lease = %+v, want same identity/state", got)
	}

	// The recovered pending hold still occupies capacity.
	processRestartExpectStatus(t, client, http.MethodPost, second.url+"/reserve", AdmitRequest{
		Pod:  protocol.Pod{ID: "pod-blocked", Slices: 2, MemoryMiB: 1024},
		Card: processRestartCard(time.Now().UnixMilli()),
	}, http.StatusConflict)

	status, body = processRestartRequest(t, client, http.MethodPost, second.url+"/activate", LeaseIDRequest{LeaseID: leaseID})
	if status != http.StatusOK {
		t.Fatalf("activate status = %d, body = %s", status, body)
	}
	var activated LeaseResponse
	if err := json.Unmarshal(body, &activated); err != nil {
		t.Fatalf("decode activate response: %v", err)
	}
	if activated.Lease.State != string(model.LeaseActive) || activated.Lease.ID != leaseID ||
		activated.Lease.StartMillis != startMillis || activated.Lease.ClaimID != "ns/claim-pending" ||
		activated.Lease.PodUID != "pod-uid-pending" {
		t.Fatalf("activated lease = %+v, want preserved identity and active state", activated.Lease)
	}

	status, body = processRestartRequest(t, client, http.MethodPost, second.url+"/complete", LeaseIDRequest{
		LeaseID: leaseID, RequestID: "complete-missing-evidence",
	})
	if status != http.StatusConflict {
		t.Fatalf("complete without evidence status = %d, body = %s", status, body)
	}
	var evidenceErr ErrorResponse
	if err := json.Unmarshal(body, &evidenceErr); err != nil {
		t.Fatalf("decode evidence error: %v", err)
	}
	if evidenceErr.Code != ErrorCodeTerminalEvidenceRequired {
		t.Fatalf("complete without evidence code = %q, want %q", evidenceErr.Code, ErrorCodeTerminalEvidenceRequired)
	}
	var stillActive StatusResponse
	status, body = processRestartRequest(t, client, http.MethodGet, second.url+"/status", nil)
	if status != http.StatusOK {
		t.Fatalf("status after rejected complete = %d, body = %s", status, body)
	}
	if err := json.Unmarshal(body, &stillActive); err != nil {
		t.Fatalf("decode status after rejected complete: %v", err)
	}
	if stillActive.Live != 1 || stillActive.Terminal != 0 || stillActive.Leases[0].State != string(model.LeaseActive) {
		t.Fatalf("status after rejected complete = %+v, want lease still active", stillActive)
	}

	evidenceTime := time.Now().UnixMilli()
	evidence := lease.TerminalEvidence{
		PodGone: true, DeviceReleased: true,
		ObservedAtMillis: evidenceTime, PodGoneAtMillis: evidenceTime, DeviceReleasedAtMillis: evidenceTime,
		LeaseID: leaseID, PodUID: "pod-uid-pending", CardID: "card-a", Node: "node-a",
	}
	status, body = processRestartRequest(t, client, http.MethodPost, second.url+"/complete", LeaseIDRequest{
		LeaseID: leaseID, RequestID: "complete-with-evidence", TerminalEvidence: &evidence,
	})
	if status != http.StatusOK {
		t.Fatalf("complete with evidence status = %d, body = %s", status, body)
	}
	var completed LeaseResponse
	if err := json.Unmarshal(body, &completed); err != nil {
		t.Fatalf("decode complete response: %v", err)
	}
	if completed.Lease.State != string(model.LeaseReleased) {
		t.Fatalf("completed lease = %+v, want released", completed.Lease)
	}

	// Capacity is restored and a fresh create gets a distinct lease ID.
	status, body = processRestartRequest(t, client, http.MethodPost, second.url+"/reserve", AdmitRequest{
		Pod:       protocol.Pod{ID: "pod-after-release", Slices: 2, MemoryMiB: 1024},
		Card:      processRestartCard(time.Now().UnixMilli()),
		RequestID: "reserve-after-release",
	})
	if status != http.StatusOK {
		t.Fatalf("reserve after release status = %d, body = %s", status, body)
	}
	var next LeaseResponse
	if err := json.Unmarshal(body, &next); err != nil {
		t.Fatalf("decode reserve after release: %v", err)
	}
	if next.Lease.ID == leaseID || next.Lease.State != string(model.LeasePending) {
		t.Fatalf("reserve after release = %+v, want distinct pending lease", next.Lease)
	}
	var finalStatus StatusResponse
	status, body = processRestartRequest(t, client, http.MethodGet, second.url+"/status", nil)
	if status != http.StatusOK {
		t.Fatalf("final status = %d, body = %s", status, body)
	}
	if err := json.Unmarshal(body, &finalStatus); err != nil {
		t.Fatalf("decode final status: %v", err)
	}
	if finalStatus.Live != 1 || finalStatus.Terminal != 1 || len(finalStatus.Leases) != 2 {
		t.Fatalf("final status = %+v, want one live, one terminal, two leases", finalStatus)
	}
	seen := make(map[string]bool, len(finalStatus.Leases))
	for _, l := range finalStatus.Leases {
		if seen[l.ID] {
			t.Fatalf("duplicate lease ID %q in final status", l.ID)
		}
		seen[l.ID] = true
	}
}

func testProcessRestartActiveLease(t *testing.T) {
	dir := t.TempDir()
	journalPath := filepath.Join(dir, "leases.json")
	client := &http.Client{Timeout: 5 * time.Second}

	first := startAdmissionProcess(t, dir, "first", journalPath, true)
	status, body := processRestartRequest(t, client, http.MethodPost, first.url+"/admit", AdmitRequest{
		Pod:       protocol.Pod{ID: "pod-active", PodUID: "pod-uid-process-active", Slices: 1, MemoryMiB: 1024, Tenant: "tenant-a"},
		Card:      processRestartCard(time.Now().UnixMilli()),
		RequestID: "admit-active",
	})
	if status != http.StatusOK {
		t.Fatalf("admit status = %d, body = %s", status, body)
	}
	var admitted LeaseResponse
	if err := json.Unmarshal(body, &admitted); err != nil {
		t.Fatalf("decode admit response: %v", err)
	}
	leaseID := admitted.Lease.ID
	if leaseID != "lease-1" || admitted.Lease.State != string(model.LeaseActive) {
		t.Fatalf("admitted lease = %+v, want lease-1 active", admitted.Lease)
	}
	var initial StatusResponse
	status, body = processRestartRequest(t, client, http.MethodGet, first.url+"/status", nil)
	if status != http.StatusOK {
		t.Fatalf("status before kill = %d, body = %s", status, body)
	}
	if err := json.Unmarshal(body, &initial); err != nil {
		t.Fatalf("decode status before kill: %v", err)
	}
	if initial.Live != 1 || initial.Terminal != 0 || len(initial.Leases) != 1 {
		t.Fatalf("status before kill = %+v, want one live lease", initial)
	}
	startMillis := admitted.Lease.StartMillis
	oldURL := first.url

	first.kill()
	processRestartAssertOldServerDown(t, client, oldURL)

	persisted := processRestartOpenJournal(t, journalPath, true)
	stored, ok := persisted.Manager().Get(leaseID)
	if !ok {
		t.Fatalf("active lease %q missing from journal after process kill", leaseID)
	}
	if stored.State != model.LeaseActive || stored.PodID != "pod-active" ||
		stored.PodUID != "pod-uid-process-active" || stored.StartMillis != startMillis {
		t.Fatalf("persisted active lease = %+v, want identity/state preserved", stored)
	}

	second := startAdmissionProcess(t, dir, "second", journalPath, false)
	var recovered StatusResponse
	status, body = processRestartRequest(t, client, http.MethodGet, second.url+"/status", nil)
	if status != http.StatusOK {
		t.Fatalf("status after restart = %d, body = %s", status, body)
	}
	if err := json.Unmarshal(body, &recovered); err != nil {
		t.Fatalf("decode status after restart: %v", err)
	}
	if recovered.Live != 1 || recovered.Terminal != 0 || len(recovered.Leases) != 1 {
		t.Fatalf("status after restart = %+v, want one live lease", recovered)
	}
	if recovered.Revision != initial.Revision {
		t.Fatalf("revision after restart = %d, want %d", recovered.Revision, initial.Revision)
	}
	got := recovered.Leases[0]
	if got.ID != leaseID || got.PodID != "pod-active" || got.PodUID != "pod-uid-process-active" ||
		got.State != string(model.LeaseActive) || got.StartMillis != startMillis || got.RequestID != "admit-active" {
		t.Fatalf("recovered active lease = %+v, want same identity/state", got)
	}

	// Idempotent create replay across the process restart must not duplicate.
	status, body = processRestartRequest(t, client, http.MethodPost, second.url+"/admit", AdmitRequest{
		Pod:       protocol.Pod{ID: "pod-active", PodUID: "pod-uid-process-active", Slices: 1, MemoryMiB: 1024, Tenant: "tenant-a"},
		Card:      processRestartCard(time.Now().UnixMilli()),
		RequestID: "admit-active",
	})
	if status != http.StatusOK {
		t.Fatalf("replay admit status = %d, body = %s", status, body)
	}
	var replayed LeaseResponse
	if err := json.Unmarshal(body, &replayed); err != nil {
		t.Fatalf("decode replay admit response: %v", err)
	}
	if !replayed.Replayed || replayed.Lease.ID != leaseID || replayed.Lease.State != string(model.LeaseActive) {
		t.Fatalf("replayed admit = %+v, want replayed active lease %q", replayed, leaseID)
	}

	processRestartExpectStatus(t, client, http.MethodPost, second.url+"/reserve", AdmitRequest{
		Pod:  protocol.Pod{ID: "pod-blocked", Slices: 2, MemoryMiB: 1024},
		Card: processRestartCard(time.Now().UnixMilli()),
	}, http.StatusConflict)

	status, body = processRestartRequest(t, client, http.MethodPost, second.url+"/complete", LeaseIDRequest{
		LeaseID: leaseID, RequestID: "complete-missing-evidence",
	})
	if status != http.StatusConflict {
		t.Fatalf("complete without evidence status = %d, body = %s", status, body)
	}
	var evidenceErr ErrorResponse
	if err := json.Unmarshal(body, &evidenceErr); err != nil {
		t.Fatalf("decode evidence error: %v", err)
	}
	if evidenceErr.Code != ErrorCodeTerminalEvidenceRequired {
		t.Fatalf("complete without evidence code = %q, want %q", evidenceErr.Code, ErrorCodeTerminalEvidenceRequired)
	}

	evidenceTime := time.Now().UnixMilli()
	evidence := lease.TerminalEvidence{
		PodGone: true, DeviceReleased: true,
		ObservedAtMillis: evidenceTime, PodGoneAtMillis: evidenceTime, DeviceReleasedAtMillis: evidenceTime,
		LeaseID: leaseID, PodUID: "pod-uid-process-active", CardID: "card-a", Node: "node-a",
	}
	status, body = processRestartRequest(t, client, http.MethodPost, second.url+"/complete", LeaseIDRequest{
		LeaseID: leaseID, RequestID: "complete-with-evidence", TerminalEvidence: &evidence,
	})
	if status != http.StatusOK {
		t.Fatalf("complete with evidence status = %d, body = %s", status, body)
	}
	var completed LeaseResponse
	if err := json.Unmarshal(body, &completed); err != nil {
		t.Fatalf("decode complete response: %v", err)
	}
	if completed.Lease.State != string(model.LeaseReleased) {
		t.Fatalf("completed lease = %+v, want released", completed.Lease)
	}

	status, body = processRestartRequest(t, client, http.MethodPost, second.url+"/reserve", AdmitRequest{
		Pod:       protocol.Pod{ID: "pod-after-release", Slices: 2, MemoryMiB: 1024},
		Card:      processRestartCard(time.Now().UnixMilli()),
		RequestID: "reserve-after-release",
	})
	if status != http.StatusOK {
		t.Fatalf("reserve after release status = %d, body = %s", status, body)
	}
	var next LeaseResponse
	if err := json.Unmarshal(body, &next); err != nil {
		t.Fatalf("decode reserve after release: %v", err)
	}
	if next.Lease.ID == leaseID || next.Lease.State != string(model.LeasePending) {
		t.Fatalf("reserve after release = %+v, want distinct pending lease", next.Lease)
	}
	var finalStatus StatusResponse
	status, body = processRestartRequest(t, client, http.MethodGet, second.url+"/status", nil)
	if status != http.StatusOK {
		t.Fatalf("final status = %d, body = %s", status, body)
	}
	if err := json.Unmarshal(body, &finalStatus); err != nil {
		t.Fatalf("decode final status: %v", err)
	}
	if finalStatus.Live != 1 || finalStatus.Terminal != 1 || len(finalStatus.Leases) != 2 {
		t.Fatalf("final status = %+v, want one live, one terminal, two leases", finalStatus)
	}
}

type processRestartProcess struct {
	t       *testing.T
	cmd     *exec.Cmd
	url     string
	logPath string
	logFile *os.File
	waitCh  chan error
	done    bool
}

func startAdmissionProcess(t *testing.T, dir, name, journalPath string, strict bool) *processRestartProcess {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatalf("locate test binary: %v", err)
	}
	urlFile := filepath.Join(dir, name+".url")
	logPath := filepath.Join(dir, name+".log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		t.Fatalf("open helper log: %v", err)
	}
	cmd := exec.Command(executable, "-test.run=^TestAdmissionProcessRestartHelper$")
	strictValue := "0"
	if strict {
		strictValue = "1"
	}
	cmd.Env = append(os.Environ(),
		processRestartHelperEnv+"=1",
		processRestartJournalEnv+"="+journalPath,
		processRestartURLFileEnv+"="+urlFile,
		processRestartStrictEnv+"="+strictValue,
	)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		t.Fatalf("start admission helper: %v", err)
	}
	p := &processRestartProcess{
		t:       t,
		cmd:     cmd,
		logPath: logPath,
		logFile: logFile,
		waitCh:  make(chan error, 1),
	}
	go func() { p.waitCh <- cmd.Wait() }()
	t.Cleanup(p.cleanup)
	p.waitForURL(urlFile, 10*time.Second)
	return p
}

func (p *processRestartProcess) waitForURL(path string, timeout time.Duration) {
	p.t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		select {
		case err := <-p.waitCh:
			p.done = true
			p.t.Fatalf("admission helper exited before becoming ready: %v\n%s", err, p.logTail())
		default:
		}
		data, err := os.ReadFile(path)
		if err == nil {
			url := strings.TrimSpace(string(data))
			if strings.HasPrefix(url, "http://") || strings.HasPrefix(url, "https://") {
				p.url = url
				return
			}
		}
		if time.Now().After(deadline) {
			p.t.Fatalf("timed out waiting for admission helper URL %s\n%s", path, p.logTail())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (p *processRestartProcess) kill() {
	p.t.Helper()
	select {
	case err := <-p.waitCh:
		p.done = true
		p.t.Fatalf("admission helper exited unexpectedly before kill: %v\n%s", err, p.logTail())
	default:
	}
	if p.cmd.Process == nil {
		p.t.Fatal("admission helper has no process")
	}
	if err := p.cmd.Process.Kill(); err != nil {
		p.t.Fatalf("kill admission helper: %v", err)
	}
	select {
	case err := <-p.waitCh:
		p.done = true
		if err == nil {
			p.t.Fatalf("admission helper exited cleanly after forced kill\n%s", p.logTail())
		}
	case <-time.After(10 * time.Second):
		p.t.Fatal("timed out waiting for killed admission helper to exit")
	}
	p.closeLog()
}

func (p *processRestartProcess) cleanup() {
	if !p.done {
		if p.cmd.Process != nil {
			_ = p.cmd.Process.Kill()
		}
		select {
		case err := <-p.waitCh:
			_ = err // killed helper exits non-zero; the exit status is not an error here
		case <-time.After(10 * time.Second):
		}
		p.done = true
	}
	p.closeLog()
}

func (p *processRestartProcess) closeLog() {
	if p.logFile != nil {
		_ = p.logFile.Close()
		p.logFile = nil
	}
}

func (p *processRestartProcess) logTail() string {
	data, err := os.ReadFile(p.logPath)
	if err != nil {
		return fmt.Sprintf("<helper log unavailable: %v>", err)
	}
	const maxTail = 8192
	if len(data) > maxTail {
		data = data[len(data)-maxTail:]
	}
	return string(data)
}

func processRestartAssertOldServerDown(t *testing.T, client *http.Client, oldURL string) {
	t.Helper()
	probe := &http.Client{Timeout: 2 * time.Second}
	resp, err := probe.Get(oldURL + "/status")
	if err == nil {
		_ = resp.Body.Close()
		t.Fatalf("old server at %s still answered after process kill", oldURL)
	}
}

func processRestartOpenJournal(t *testing.T, path string, wantStrict bool) *lease.Store {
	t.Helper()
	store, err := lease.OpenStore(path)
	if err != nil {
		t.Fatalf("reopen journal %s after process kill: %v", path, err)
	}
	if store.RequireTerminalEvidence() != wantStrict {
		t.Fatalf("reopened journal strict policy = %v, want %v", store.RequireTerminalEvidence(), wantStrict)
	}
	return store
}

func processRestartCard(nowMillis int64) protocol.Card {
	return protocol.Card{
		ID: "card-a", Node: "node-a", SliceCount: 2, MemoryMiB: 2048,
		DeclaredFreeMiB: 2048, MeasuredFreeMiB: 2048, MeasuredUsedMiB: 0,
		MeasuredAtMillis: nowMillis,
	}
}

func processRestartRequest(t *testing.T, client *http.Client, method, url string, body any) (int, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("encode %s %s body: %v", method, url, err)
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatalf("build %s %s: %v", method, url, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s %s response: %v", method, url, err)
	}
	return resp.StatusCode, data
}

func processRestartExpectStatus(t *testing.T, client *http.Client, method, url string, body any, want int) {
	t.Helper()
	status, respBody := processRestartRequest(t, client, method, url, body)
	if status != want {
		t.Fatalf("%s %s status = %d, want %d, body = %s", method, url, status, want, respBody)
	}
}
