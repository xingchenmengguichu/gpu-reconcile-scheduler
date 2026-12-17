// Command admission-restart drives the single-writer admission HTTP API
// through a synthetic restart/failure-injection scenario: it admits a set of
// pods, restarts the service from the same journal and audit log while those
// leases are live, verifies they survived, then completes them and runs a
// concurrent load with a second restart. It is a single-host loopback test,
// not a production soak, HA deployment, or multi-node result.
package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

type options struct {
	Run            int
	Workers        int
	Pods           int
	Cards          int
	PreRestartPods int
	AuditMaxBytes  int64
	AuditBackups   int
	Token          string
}

func defaultOptions() options {
	return options{
		Run:            1,
		Workers:        8,
		Pods:           64,
		Cards:          8,
		PreRestartPods: 8,
		AuditMaxBytes:  16384,
		AuditBackups:   4,
		Token:          "admission-restart-token",
	}
}

func (o options) validate() error {
	if o.Run != 1 && o.Run != 2 {
		return fmt.Errorf("admission-restart: run must be 1 or 2")
	}
	if o.Workers < 1 || o.Pods < 1 || o.Cards < 1 {
		return fmt.Errorf("admission-restart: workers, pods, and cards must be >= 1")
	}
	if o.Pods < o.Workers {
		return fmt.Errorf("admission-restart: pods must be >= workers")
	}
	if o.Cards > o.Workers*4 {
		return fmt.Errorf("admission-restart: cards must be at most 4x workers")
	}
	if o.PreRestartPods < 1 || o.PreRestartPods >= o.Pods {
		return fmt.Errorf("admission-restart: pre-restart pods must be between 1 and pods-1")
	}
	if o.PreRestartPods > o.Cards {
		return fmt.Errorf("admission-restart: pre-restart pods must be <= cards (one active lease per card)")
	}
	if o.AuditMaxBytes < 0 {
		return fmt.Errorf("admission-restart: audit max bytes must be >= 0")
	}
	if o.AuditBackups < 0 {
		return fmt.Errorf("admission-restart: audit backups must be >= 0")
	}
	if o.AuditMaxBytes > 0 && o.AuditBackups < 1 {
		return fmt.Errorf("admission-restart: audit backups must be >= 1 when rotation is enabled")
	}
	if strings.TrimSpace(o.Token) == "" {
		return fmt.Errorf("admission-restart: token is required")
	}
	return nil
}

type summary struct {
	Run               int
	Workers           int
	Pods              int
	Cards             int
	PreRestartPods    int
	Restarts          int
	DowntimeProbes    int
	TransportRetries  int
	Requests          int
	StatusRequests    int
	AdmitConflicts    int
	Replays           int
	Errors            int
	ElapsedMillis     float64
	ThroughputRPS     float64
	P50Millis         float64
	P95Millis         float64
	P99Millis         float64
	JournalLeases     int
	JournalLive       int
	JournalTerminal   int
	AuditLastSequence uint64
	AuditSegments     int
	GoVersion         string
	GOOS              string
	GOARCH            string
	CPU               string
}

type staticCards []model.Card

func (s staticCards) Cards(int64) ([]model.Card, error) {
	return append([]model.Card(nil), s...), nil
}

type requestRecorder struct {
	mu        sync.Mutex
	latencies []time.Duration
	requests  int
	status    int
	conflicts int
	replays   int
	errors    int
}

func (r *requestRecorder) observe(duration time.Duration) {
	r.mu.Lock()
	r.latencies = append(r.latencies, duration)
	r.requests++
	r.mu.Unlock()
}

func percentilesMs(latencies []time.Duration) (p50, p95, p99 float64) {
	if len(latencies) == 0 {
		return 0, 0, 0
	}
	sorted := append([]time.Duration(nil), latencies...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	pick := func(percentile float64) float64 {
		index := int(math.Ceil(percentile*float64(len(sorted)))) - 1
		if index < 0 {
			index = 0
		}
		if index >= len(sorted) {
			index = len(sorted) - 1
		}
		return float64(sorted[index]) / float64(time.Millisecond)
	}
	return pick(0.50), pick(0.95), pick(0.99)
}

type stackManager struct {
	journalPath string
	auditPath   string
	auditOpts   admission.AuditLogOptions
	cards       []model.Card
	token       string

	restartMu sync.Mutex
	mu        sync.Mutex
	server    *httptest.Server
	audit     *admission.AuditLog
}

func (m *stackManager) open() error {
	store, err := lease.OpenStore(m.journalPath)
	if err != nil {
		return fmt.Errorf("admission-restart: open store: %w", err)
	}
	if err := store.SetOperationTimeout(5 * time.Second); err != nil {
		return fmt.Errorf("admission-restart: set operation timeout: %w", err)
	}
	audit, err := admission.OpenAuditLogWithOptions(m.auditPath, m.auditOpts)
	if err != nil {
		return fmt.Errorf("admission-restart: open audit log: %w", err)
	}
	handler, err := admission.NewHandler(admission.Config{
		Store: store,
		Gate:  reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 0},
		Cards: staticCards(m.cards),
		Audit: audit,
		Token: m.token,
	})
	if err != nil {
		_ = audit.Close()
		return fmt.Errorf("admission-restart: create handler: %w", err)
	}
	server := httptest.NewServer(handler.Mux())
	m.mu.Lock()
	m.server = server
	m.audit = audit
	m.mu.Unlock()
	return nil
}

func (m *stackManager) url() (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.server == nil {
		return "", false
	}
	return m.server.URL, true
}

// restart stops the old HTTP server and audit file, waits briefly with no
// server, then reopens the journal and audit log from disk as a new server.
// It returns the old URL so the caller can probe that it is really down.
func (m *stackManager) restart() (string, error) {
	m.restartMu.Lock()
	defer m.restartMu.Unlock()
	m.mu.Lock()
	old := m.server
	m.server = nil
	m.mu.Unlock()
	oldURL := ""
	if old != nil {
		oldURL = old.URL
		old.Close()
	}
	m.mu.Lock()
	audit := m.audit
	m.audit = nil
	m.mu.Unlock()
	if audit != nil {
		if err := audit.Close(); err != nil {
			return oldURL, fmt.Errorf("admission-restart: close audit log: %w", err)
		}
	}
	time.Sleep(20 * time.Millisecond)
	if err := m.open(); err != nil {
		return oldURL, err
	}
	return oldURL, nil
}

func (m *stackManager) close() error {
	m.restartMu.Lock()
	defer m.restartMu.Unlock()
	m.mu.Lock()
	server := m.server
	m.server = nil
	audit := m.audit
	m.audit = nil
	m.mu.Unlock()
	if server != nil {
		server.Close()
	}
	if audit != nil {
		if err := audit.Close(); err != nil {
			return fmt.Errorf("admission-restart: close audit log: %w", err)
		}
	}
	return nil
}

type peer struct {
	mgr      *stackManager
	token    string
	client   *http.Client
	recorder *requestRecorder
	retries  *atomic.Int64
}

func (p *peer) sleepRetry(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(2 * time.Millisecond):
		return nil
	}
}

func (p *peer) postJSON(ctx context.Context, path string, body any, out any) (int, string, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return 0, "", err
	}
	for {
		if err := ctx.Err(); err != nil {
			return 0, "", err
		}
		baseURL, ok := p.mgr.url()
		if !ok {
			p.retries.Add(1)
			if err := p.sleepRetry(ctx); err != nil {
				return 0, "", err
			}
			continue
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+path, bytes.NewReader(data))
		if err != nil {
			return 0, "", err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+p.token)
		start := time.Now()
		resp, err := p.client.Do(req)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return 0, "", ctxErr
			}
			p.retries.Add(1)
			if err := p.sleepRetry(ctx); err != nil {
				return 0, "", err
			}
			continue
		}
		bodyBytes, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return 0, "", ctxErr
			}
			p.retries.Add(1)
			if err := p.sleepRetry(ctx); err != nil {
				return 0, "", err
			}
			continue
		}
		p.recorder.observe(time.Since(start))
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			if out != nil {
				if err := json.Unmarshal(bodyBytes, out); err != nil {
					return resp.StatusCode, "", fmt.Errorf("decode %s response: %w", path, err)
				}
			}
			return resp.StatusCode, "", nil
		}
		var decoded admission.ErrorResponse
		if json.Unmarshal(bodyBytes, &decoded) == nil {
			return resp.StatusCode, decoded.Error, nil
		}
		return resp.StatusCode, strings.TrimSpace(string(bodyBytes)), nil
	}
}

func (p *peer) status(ctx context.Context) (admission.StatusResponse, error) {
	for {
		if err := ctx.Err(); err != nil {
			return admission.StatusResponse{}, err
		}
		baseURL, ok := p.mgr.url()
		if !ok {
			p.retries.Add(1)
			if err := p.sleepRetry(ctx); err != nil {
				return admission.StatusResponse{}, err
			}
			continue
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/status", nil)
		if err != nil {
			return admission.StatusResponse{}, err
		}
		req.Header.Set("Authorization", "Bearer "+p.token)
		start := time.Now()
		resp, err := p.client.Do(req)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return admission.StatusResponse{}, ctxErr
			}
			p.retries.Add(1)
			if err := p.sleepRetry(ctx); err != nil {
				return admission.StatusResponse{}, err
			}
			continue
		}
		bodyBytes, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			p.retries.Add(1)
			if err := p.sleepRetry(ctx); err != nil {
				return admission.StatusResponse{}, err
			}
			continue
		}
		p.recorder.observe(time.Since(start))
		p.recorder.mu.Lock()
		p.recorder.status++
		p.recorder.mu.Unlock()
		if resp.StatusCode != http.StatusOK {
			return admission.StatusResponse{}, fmt.Errorf("/status returned HTTP %d", resp.StatusCode)
		}
		var body admission.StatusResponse
		if err := json.Unmarshal(bodyBytes, &body); err != nil {
			return body, fmt.Errorf("decode status: %w", err)
		}
		return body, nil
	}
}

func capacityConflictMessage(message string) bool {
	return strings.Contains(message, "gate: measured_shortfall")
}

func countAuditSegments(auditPath string) (int, error) {
	entries, err := os.ReadDir(filepath.Dir(auditPath))
	if err != nil {
		return 0, err
	}
	prefix := filepath.Base(auditPath) + "."
	count := 0
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), prefix) {
			continue
		}
		suffix := strings.TrimPrefix(entry.Name(), prefix)
		suffix = strings.TrimSuffix(suffix, ".gz")
		if index, err := strconv.Atoi(suffix); err == nil && index >= 1 && strconv.Itoa(index) == suffix {
			count++
		}
	}
	return count, nil
}

func protocolPod(pod model.Pod) protocol.Pod {
	return protocol.Pod{
		ID:        pod.ID,
		Slices:    pod.Slices,
		MemoryMiB: pod.MemoryMiB,
		Tenant:    pod.Tenant,
		Sensitive: pod.Sensitive,
	}
}

type runnerState struct {
	peer      *peer
	recorder  *requestRecorder
	retries   atomic.Int64
	restarts  atomic.Int64
	downtime  atomic.Int64
	conflicts atomic.Int64
}

func (r *runnerState) restart() error {
	oldURL, err := r.peer.mgr.restart()
	if err != nil {
		return err
	}
	r.restarts.Add(1)
	// The old listener is closed; a request to its URL must fail. This makes
	// the downtime window an asserted property rather than an assumption.
	probeClient := &http.Client{Timeout: 500 * time.Millisecond}
	req, err := http.NewRequest(http.MethodGet, oldURL+"/healthz", nil)
	if err != nil {
		return err
	}
	resp, err := probeClient.Do(req)
	if err == nil {
		_ = resp.Body.Close()
		return fmt.Errorf("admission-restart: old server %s still answered during restart", oldURL)
	}
	r.downtime.Add(1)
	return nil
}

func (r *runnerState) admitOnce(ctx context.Context, pod model.Pod, cardID, requestID string) (admission.LeaseResponse, error) {
	req := admission.AdmitRequest{Pod: protocolPod(pod), CardID: cardID, Node: "node-a", RequestID: requestID}
	for {
		var created admission.LeaseResponse
		status, message, err := r.peer.postJSON(ctx, "/admit", req, &created)
		if err != nil {
			return admission.LeaseResponse{}, err
		}
		if status == http.StatusOK {
			if created.Lease.ID == "" || created.Lease.State != string(model.LeaseActive) {
				return admission.LeaseResponse{}, fmt.Errorf("pod %s admit = %+v, want active lease", pod.ID, created)
			}
			if created.Replayed {
				r.recorder.mu.Lock()
				r.recorder.replays++
				r.recorder.mu.Unlock()
			}
			return created, nil
		}
		if status == http.StatusConflict {
			if !capacityConflictMessage(message) {
				return admission.LeaseResponse{}, fmt.Errorf("pod %s admit returned unexpected conflict: %s", pod.ID, message)
			}
			r.conflicts.Add(1)
			r.recorder.mu.Lock()
			r.recorder.conflicts++
			r.recorder.mu.Unlock()
			if err := r.peer.sleepRetry(ctx); err != nil {
				return admission.LeaseResponse{}, err
			}
			continue
		}
		return admission.LeaseResponse{}, fmt.Errorf("pod %s admit returned HTTP %d", pod.ID, status)
	}
}

func (r *runnerState) replayAdmit(ctx context.Context, pod model.Pod, cardID, requestID, leaseID string) error {
	req := admission.AdmitRequest{Pod: protocolPod(pod), CardID: cardID, Node: "node-a", RequestID: requestID}
	var replay admission.LeaseResponse
	status, _, err := r.peer.postJSON(ctx, "/admit", req, &replay)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("pod %s admit replay returned HTTP %d", pod.ID, status)
	}
	if !replay.Replayed || replay.Lease.ID != leaseID || replay.Lease.State != string(model.LeaseActive) {
		return fmt.Errorf("pod %s admit replay = %+v, want replay of active %s", pod.ID, replay, leaseID)
	}
	r.recorder.mu.Lock()
	r.recorder.replays++
	r.recorder.mu.Unlock()
	return nil
}

func (r *runnerState) completePod(ctx context.Context, pod model.Pod, leaseID, requestID string) error {
	heartbeat := admission.LeaseIDRequest{LeaseID: leaseID, RequestID: requestID + "-heartbeat"}
	if status, _, err := r.peer.postJSON(ctx, "/heartbeat", heartbeat, nil); err != nil {
		return err
	} else if status != http.StatusOK {
		return fmt.Errorf("pod %s heartbeat returned HTTP %d", pod.ID, status)
	}
	completeRequest := admission.LeaseIDRequest{LeaseID: leaseID, RequestID: requestID + "-complete"}
	var completed admission.LeaseResponse
	status, _, err := r.peer.postJSON(ctx, "/complete", completeRequest, &completed)
	if err != nil {
		return err
	}
	if status != http.StatusOK || completed.Lease.State != string(model.LeaseReleased) {
		return fmt.Errorf("pod %s complete status=%d response=%+v", pod.ID, status, completed)
	}
	if completed.Replayed {
		r.recorder.mu.Lock()
		r.recorder.replays++
		r.recorder.mu.Unlock()
	}
	var replay admission.LeaseResponse
	status, _, err = r.peer.postJSON(ctx, "/complete", completeRequest, &replay)
	if err != nil {
		return err
	}
	if status != http.StatusOK || !replay.Replayed || replay.Lease.ID != leaseID || replay.Lease.State != string(model.LeaseReleased) {
		return fmt.Errorf("pod %s complete replay status=%d response=%+v", pod.ID, status, replay)
	}
	r.recorder.mu.Lock()
	r.recorder.replays++
	r.recorder.mu.Unlock()
	return nil
}

func podFor(index int) model.Pod {
	return model.Pod{
		ID:        fmt.Sprintf("pod-%04d", index),
		Slices:    1,
		MemoryMiB: 1024,
		Tenant:    fmt.Sprintf("tenant-%d", index%4),
	}
}

func requestIDFor(index int) string {
	return fmt.Sprintf("restart-%04d", index)
}

func cardFor(index, cards int) string {
	return fmt.Sprintf("card-%d", index%cards)
}

func runLoad(parent context.Context, opts options) (summary, error) {
	if err := opts.validate(); err != nil {
		return summary{}, err
	}
	dir, err := os.MkdirTemp("", "gpu-reconcile-admission-restart-*")
	if err != nil {
		return summary{}, fmt.Errorf("admission-restart: create temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	journalPath := filepath.Join(dir, "leases.json")
	auditPath := filepath.Join(dir, "events.jsonl")
	cardList := make([]model.Card, 0, opts.Cards)
	for i := 0; i < opts.Cards; i++ {
		cardList = append(cardList, model.Card{
			ID: fmt.Sprintf("card-%d", i), Node: "node-a",
			SliceCount: 1, UsedSlices: 0, MemoryMiB: 1024,
			DeclaredFreeMiB: 1024, MeasuredFreeMiB: 1024, MeasuredUsedMiB: 0,
			MeasuredAtMillis: 1,
		})
	}
	mgr := &stackManager{
		journalPath: journalPath,
		auditPath:   auditPath,
		auditOpts: admission.AuditLogOptions{
			MaxBytes: opts.AuditMaxBytes,
			Backups:  opts.AuditBackups,
		},
		cards: cardList,
		token: opts.Token,
	}
	if err := mgr.open(); err != nil {
		return summary{}, err
	}
	closed := false
	defer func() {
		if !closed {
			_ = mgr.close()
		}
	}()
	recorder := &requestRecorder{}
	client := &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			MaxIdleConns:        opts.Workers*2 + 2,
			MaxIdleConnsPerHost: opts.Workers*2 + 2,
		},
	}
	state := &runnerState{
		recorder: recorder,
	}
	state.peer = &peer{
		mgr:      mgr,
		token:    opts.Token,
		client:   client,
		recorder: recorder,
		retries:  &state.retries,
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	var errOnce sync.Once
	var loadErrMu sync.Mutex
	var loadErr error
	loadErrValue := func() error {
		loadErrMu.Lock()
		defer loadErrMu.Unlock()
		return loadErr
	}
	fail := func(err error) {
		errOnce.Do(func() {
			loadErrMu.Lock()
			loadErr = err
			loadErrMu.Unlock()
			recorder.mu.Lock()
			recorder.errors++
			recorder.mu.Unlock()
			cancel()
		})
	}

	// Wait for readiness before starting the clock.
	readyReq, err := http.NewRequestWithContext(ctx, http.MethodGet, mgr.mustURL()+"/readyz", nil)
	if err != nil {
		return summary{}, err
	}
	readyResp, err := client.Do(readyReq)
	if err != nil {
		return summary{}, fmt.Errorf("admission-restart: readiness: %w", err)
	}
	_ = readyResp.Body.Close()
	if readyResp.StatusCode != http.StatusOK {
		return summary{}, fmt.Errorf("admission-restart: readiness status %d", readyResp.StatusCode)
	}

	start := time.Now()

	// Phase A: admit PreRestartPods pods and keep their leases live.
	leaseIDs := make([]string, opts.PreRestartPods)
	var admitWG sync.WaitGroup
	for i := 0; i < opts.PreRestartPods; i++ {
		admitWG.Add(1)
		go func(i int) {
			defer admitWG.Done()
			pod := podFor(i)
			created, err := state.admitOnce(ctx, pod, cardFor(i, opts.Cards), requestIDFor(i))
			if err != nil {
				fail(fmt.Errorf("admission-restart: pre-restart pod %s: %w", pod.ID, err))
				return
			}
			if created.Replayed {
				fail(fmt.Errorf("admission-restart: pre-restart pod %s initial admit was replayed", pod.ID))
				return
			}
			leaseIDs[i] = created.Lease.ID
		}(i)
	}
	admitWG.Wait()
	if err := loadErrValue(); err != nil {
		return summary{}, err
	}
	statusBefore, err := state.peer.status(ctx)
	if err != nil {
		return summary{}, fmt.Errorf("admission-restart: status before restart: %w", err)
	}
	expectedPre := opts.PreRestartPods
	if statusBefore.Live != expectedPre || statusBefore.Terminal != 0 || len(statusBefore.Leases) != expectedPre {
		return summary{}, fmt.Errorf("admission-restart: status before restart live=%d terminal=%d leases=%d, want %d/0/%d",
			statusBefore.Live, statusBefore.Terminal, len(statusBefore.Leases), expectedPre, expectedPre)
	}
	liveBefore := make(map[string]bool, expectedPre)
	for _, view := range statusBefore.Leases {
		if view.State != string(model.LeaseActive) {
			return summary{}, fmt.Errorf("admission-restart: pre-restart lease %s state = %s, want active", view.ID, view.State)
		}
		liveBefore[view.ID] = true
	}
	for _, id := range leaseIDs {
		if id == "" || !liveBefore[id] {
			return summary{}, fmt.Errorf("admission-restart: pre-restart lease %q missing from status", id)
		}
	}

	if err := state.restart(); err != nil {
		return summary{}, fmt.Errorf("admission-restart: pre-restart restart: %w", err)
	}
	statusAfterRestart, err := state.peer.status(ctx)
	if err != nil {
		return summary{}, fmt.Errorf("admission-restart: status after restart: %w", err)
	}
	if statusAfterRestart.Live != expectedPre || statusAfterRestart.Terminal != 0 || len(statusAfterRestart.Leases) != expectedPre {
		return summary{}, fmt.Errorf("admission-restart: after restart live=%d terminal=%d leases=%d, want %d/0/%d",
			statusAfterRestart.Live, statusAfterRestart.Terminal, len(statusAfterRestart.Leases), expectedPre, expectedPre)
	}
	liveAfter := make(map[string]bool, expectedPre)
	for _, view := range statusAfterRestart.Leases {
		if view.State != string(model.LeaseActive) {
			return summary{}, fmt.Errorf("admission-restart: lease %s after restart state = %s, want active", view.ID, view.State)
		}
		liveAfter[view.ID] = true
	}
	for _, id := range leaseIDs {
		if !liveAfter[id] {
			return summary{}, fmt.Errorf("admission-restart: lease %q was lost across restart", id)
		}
	}

	// Complete the pre-restart pods: replay after restart, heartbeat, complete, replay.
	var completeWG sync.WaitGroup
	for i := 0; i < opts.PreRestartPods; i++ {
		completeWG.Add(1)
		go func(i int) {
			defer completeWG.Done()
			pod := podFor(i)
			cardID := cardFor(i, opts.Cards)
			requestID := requestIDFor(i)
			if err := state.replayAdmit(ctx, pod, cardID, requestID, leaseIDs[i]); err != nil {
				fail(fmt.Errorf("admission-restart: pre-restart pod %s: %w", pod.ID, err))
				return
			}
			if err := state.completePod(ctx, pod, leaseIDs[i], requestID); err != nil {
				fail(fmt.Errorf("admission-restart: pre-restart pod %s: %w", pod.ID, err))
				return
			}
		}(i)
	}
	completeWG.Wait()
	if err := loadErrValue(); err != nil {
		return summary{}, err
	}
	statusAfterPre, err := state.peer.status(ctx)
	if err != nil {
		return summary{}, fmt.Errorf("admission-restart: status after pre-restart completion: %w", err)
	}
	if statusAfterPre.Live != 0 || statusAfterPre.Terminal != expectedPre || len(statusAfterPre.Leases) != expectedPre {
		return summary{}, fmt.Errorf("admission-restart: after pre completion live=%d terminal=%d leases=%d, want 0/%d/%d",
			statusAfterPre.Live, statusAfterPre.Terminal, len(statusAfterPre.Leases), expectedPre, expectedPre)
	}

	// Phase B: concurrent load for the remaining pods with a second restart
	// triggered after one quarter of them have completed.
	remaining := opts.Pods - opts.PreRestartPods
	restartThreshold := remaining / 4
	if restartThreshold < 1 {
		restartThreshold = 1
	}
	restartTrigger := make(chan struct{}, 1)
	var completedB atomic.Int64
	var triggerOnce sync.Once
	var workersWG sync.WaitGroup
	for worker := 0; worker < opts.Workers; worker++ {
		workersWG.Add(1)
		go func(worker int) {
			defer workersWG.Done()
			for offset := worker; offset < remaining; offset += opts.Workers {
				if ctx.Err() != nil {
					return
				}
				index := opts.PreRestartPods + offset
				pod := podFor(index)
				cardID := cardFor(index, opts.Cards)
				requestID := requestIDFor(index)
				created, err := state.admitOnce(ctx, pod, cardID, requestID)
				if err != nil {
					fail(fmt.Errorf("admission-restart: load pod %s admit: %w", pod.ID, err))
					return
				}
				if err := state.replayAdmit(ctx, pod, cardID, requestID, created.Lease.ID); err != nil {
					fail(fmt.Errorf("admission-restart: load pod %s: %w", pod.ID, err))
					return
				}
				if err := state.completePod(ctx, pod, created.Lease.ID, requestID); err != nil {
					fail(fmt.Errorf("admission-restart: load pod %s: %w", pod.ID, err))
					return
				}
				if completedB.Add(1) >= int64(restartThreshold) {
					triggerOnce.Do(func() { close(restartTrigger) })
				}
			}
		}(worker)
	}
	coordErrCh := make(chan error, 1)
	coordDone := make(chan struct{})
	restartStarted := atomic.Bool{}
	go func() {
		defer close(coordDone)
		select {
		case <-restartTrigger:
			restartStarted.Store(true)
			if err := state.restart(); err != nil {
				coordErrCh <- fmt.Errorf("admission-restart: load restart: %w", err)
				fail(fmt.Errorf("admission-restart: load restart: %w", err))
			}
		case <-ctx.Done():
		}
	}()
	workersWG.Wait()
	if loadErrValue() == nil && !restartStarted.Load() {
		cancel()
		<-coordDone
		return summary{}, fmt.Errorf("admission-restart: load restart did not trigger")
	}
	if loadErrValue() != nil {
		cancel()
	}
	<-coordDone
	select {
	case err := <-coordErrCh:
		if err != nil {
			return summary{}, err
		}
	default:
	}
	elapsed := time.Since(start)
	if err := loadErrValue(); err != nil {
		return summary{}, err
	}

	finalStatus, err := state.peer.status(context.Background())
	if err != nil {
		return summary{}, fmt.Errorf("admission-restart: final status: %w", err)
	}
	if finalStatus.Live != 0 || finalStatus.Terminal != opts.Pods || len(finalStatus.Leases) != opts.Pods {
		return summary{}, fmt.Errorf("admission-restart: final status live=%d terminal=%d leases=%d, want 0/%d/%d",
			finalStatus.Live, finalStatus.Terminal, len(finalStatus.Leases), opts.Pods, opts.Pods)
	}
	for _, view := range finalStatus.Leases {
		if view.State != string(model.LeaseReleased) {
			return summary{}, fmt.Errorf("admission-restart: final lease %s state = %s, want released", view.ID, view.State)
		}
	}
	if err := mgr.close(); err != nil {
		return summary{}, err
	}
	closed = true

	reopened, err := lease.OpenStore(journalPath)
	if err != nil {
		return summary{}, fmt.Errorf("admission-restart: reopen journal: %w", err)
	}
	snapshot, err := reopened.Snapshot()
	if err != nil {
		return summary{}, fmt.Errorf("admission-restart: snapshot reopened journal: %w", err)
	}
	if len(snapshot.Leases) != opts.Pods {
		return summary{}, fmt.Errorf("admission-restart: reopened journal has %d leases, want %d", len(snapshot.Leases), opts.Pods)
	}
	live := 0
	for _, l := range snapshot.Leases {
		if l.State == model.LeaseActive || l.State == model.LeasePending {
			live++
		}
		if l.State != model.LeaseReleased {
			return summary{}, fmt.Errorf("admission-restart: reopened lease %s state = %s, want released", l.ID, l.State)
		}
	}
	if live != 0 {
		return summary{}, fmt.Errorf("admission-restart: reopened journal has %d live leases", live)
	}
	validatedAudit, err := admission.OpenAuditLogWithOptions(auditPath, admission.AuditLogOptions{
		MaxBytes: opts.AuditMaxBytes,
		Backups:  opts.AuditBackups,
	})
	if err != nil {
		return summary{}, fmt.Errorf("admission-restart: reopen audit log: %w", err)
	}
	auditLast := validatedAudit.LastSequence()
	if err := validatedAudit.Close(); err != nil {
		return summary{}, fmt.Errorf("admission-restart: close validated audit log: %w", err)
	}
	if auditLast < uint64(5*opts.Pods) {
		return summary{}, fmt.Errorf("admission-restart: audit last sequence %d < %d", auditLast, 5*opts.Pods)
	}
	segments, err := countAuditSegments(auditPath)
	if err != nil {
		return summary{}, fmt.Errorf("admission-restart: count audit segments: %w", err)
	}
	if segments < 1 {
		return summary{}, fmt.Errorf("admission-restart: audit segments = %d, want at least one rotated segment", segments)
	}
	if got := state.restarts.Load(); got != 2 {
		return summary{}, fmt.Errorf("admission-restart: restarts = %d, want 2", got)
	}
	if got := state.downtime.Load(); got != 2 {
		return summary{}, fmt.Errorf("admission-restart: downtime probes = %d, want 2", got)
	}
	recorder.mu.Lock()
	requests := recorder.requests
	statusRequests := recorder.status
	conflicts := recorder.conflicts
	replays := recorder.replays
	errorsCount := recorder.errors
	latencies := append([]time.Duration(nil), recorder.latencies...)
	recorder.mu.Unlock()
	if errorsCount != 0 {
		return summary{}, fmt.Errorf("admission-restart: recorded %d errors", errorsCount)
	}
	if replays < 2*opts.Pods {
		return summary{}, fmt.Errorf("admission-restart: replays = %d, want >= %d", replays, 2*opts.Pods)
	}
	if requests != statusRequests+5*opts.Pods+conflicts {
		return summary{}, fmt.Errorf("admission-restart: requests = %d, want status(%d)+workload(%d)+conflicts(%d)",
			requests, statusRequests, 5*opts.Pods, conflicts)
	}
	p50, p95, p99 := percentilesMs(latencies)
	cpu := os.Getenv("PROCESSOR_IDENTIFIER")
	return summary{
		Run:               opts.Run,
		Workers:           opts.Workers,
		Pods:              opts.Pods,
		Cards:             opts.Cards,
		PreRestartPods:    opts.PreRestartPods,
		Restarts:          int(state.restarts.Load()),
		DowntimeProbes:    int(state.downtime.Load()),
		TransportRetries:  int(state.retries.Load()),
		Requests:          requests,
		StatusRequests:    statusRequests,
		AdmitConflicts:    conflicts,
		Replays:           replays,
		Errors:            errorsCount,
		ElapsedMillis:     float64(elapsed) / float64(time.Millisecond),
		ThroughputRPS:     float64(requests) / elapsed.Seconds(),
		P50Millis:         p50,
		P95Millis:         p95,
		P99Millis:         p99,
		JournalLeases:     len(snapshot.Leases),
		JournalLive:       live,
		JournalTerminal:   len(snapshot.Leases) - live,
		AuditLastSequence: auditLast,
		AuditSegments:     segments,
		GoVersion:         runtime.Version(),
		GOOS:              runtime.GOOS,
		GOARCH:            runtime.GOARCH,
		CPU:               cpu,
	}, nil
}

func (m *stackManager) mustURL() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.server == nil {
		return ""
	}
	return m.server.URL
}

func writeSummary(path string, s summary) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer file.Close()
	writer := csv.NewWriter(file)
	header := []string{
		"run", "workers", "pods", "cards", "pre_restart_pods", "restarts",
		"downtime_probes", "transport_retries", "requests", "status_requests",
		"admit_conflicts", "replays", "errors", "elapsed_ms", "throughput_rps",
		"p50_ms", "p95_ms", "p99_ms", "journal_leases", "journal_live",
		"journal_terminal", "audit_last_sequence", "audit_segments",
		"go_version", "goos", "goarch", "cpu",
	}
	if err := writer.Write(header); err != nil {
		return err
	}
	format := func(value float64) string { return strconv.FormatFloat(value, 'f', 3, 64) }
	record := []string{
		strconv.Itoa(s.Run), strconv.Itoa(s.Workers), strconv.Itoa(s.Pods),
		strconv.Itoa(s.Cards), strconv.Itoa(s.PreRestartPods), strconv.Itoa(s.Restarts),
		strconv.Itoa(s.DowntimeProbes), strconv.Itoa(s.TransportRetries),
		strconv.Itoa(s.Requests), strconv.Itoa(s.StatusRequests),
		strconv.Itoa(s.AdmitConflicts), strconv.Itoa(s.Replays), strconv.Itoa(s.Errors),
		format(s.ElapsedMillis), format(s.ThroughputRPS),
		format(s.P50Millis), format(s.P95Millis), format(s.P99Millis),
		strconv.Itoa(s.JournalLeases), strconv.Itoa(s.JournalLive),
		strconv.Itoa(s.JournalTerminal), strconv.FormatUint(s.AuditLastSequence, 10),
		strconv.Itoa(s.AuditSegments), s.GoVersion, s.GOOS, s.GOARCH, s.CPU,
	}
	if err := writer.Write(record); err != nil {
		return err
	}
	writer.Flush()
	return writer.Error()
}

func main() {
	opts := defaultOptions()
	var outPath string
	flag.IntVar(&opts.Run, "run", opts.Run, "run label (1 or 2)")
	flag.IntVar(&opts.Workers, "workers", opts.Workers, "concurrent worker goroutines")
	flag.IntVar(&opts.Pods, "pods", opts.Pods, "total pods")
	flag.IntVar(&opts.Cards, "cards", opts.Cards, "cards (one slice each)")
	flag.IntVar(&opts.PreRestartPods, "pre-restart-pods", opts.PreRestartPods, "pods admitted and left live across the first restart")
	flag.Int64Var(&opts.AuditMaxBytes, "audit-max-bytes", opts.AuditMaxBytes, "audit rotation threshold")
	flag.IntVar(&opts.AuditBackups, "audit-backups", opts.AuditBackups, "audit rotation backups")
	flag.StringVar(&outPath, "out", "experiments/admission-restart/data/admission-restart.csv", "summary CSV output")
	flag.Parse()
	if err := opts.validate(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	s, err := runLoad(context.Background(), opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := writeSummary(outPath, s); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("run=%d pods=%d restarts=%d retries=%d requests=%d conflicts=%d replays=%d elapsed_ms=%.1f rps=%.1f p99_ms=%.3f audit_seq=%d audit_segments=%d\n",
		s.Run, s.Pods, s.Restarts, s.TransportRetries, s.Requests, s.AdmitConflicts, s.Replays,
		s.ElapsedMillis, s.ThroughputRPS, s.P99Millis, s.AuditLastSequence, s.AuditSegments)
}
