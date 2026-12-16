// Command admission-load drives the single-writer admission HTTP API from
// concurrent loopback clients and records invariant checks plus descriptive
// throughput and latency. It is a synthetic single-host load harness, not a
// production benchmark or HA test.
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
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

type options struct {
	Run           int
	Workers       int
	Pods          int
	Cards         int
	StatusEvery   time.Duration
	AuditMaxBytes int64
	AuditBackups  int
	Token         string
}

func defaultOptions() options {
	return options{
		Run:           1,
		Workers:       16,
		Pods:          128,
		Cards:         8,
		StatusEvery:   10 * time.Millisecond,
		AuditMaxBytes: 16384,
		AuditBackups:  4,
		Token:         "admission-load-token",
	}
}

func (o options) validate() error {
	if o.Run != 1 && o.Run != 2 {
		return fmt.Errorf("admission-load: run must be 1 or 2")
	}
	if o.Workers < 1 || o.Pods < 1 || o.Cards < 1 {
		return fmt.Errorf("admission-load: workers, pods, and cards must be >= 1")
	}
	if o.Pods < o.Workers {
		return fmt.Errorf("admission-load: pods must be >= workers")
	}
	if o.Cards > o.Workers*4 {
		return fmt.Errorf("admission-load: cards must be at most 4x workers")
	}
	if o.StatusEvery <= 0 {
		return fmt.Errorf("admission-load: status interval must be > 0")
	}
	if o.AuditMaxBytes < 0 {
		return fmt.Errorf("admission-load: audit max bytes must be >= 0")
	}
	if o.AuditBackups < 0 {
		return fmt.Errorf("admission-load: audit backups must be >= 0")
	}
	if o.AuditMaxBytes > 0 && o.AuditBackups < 1 {
		return fmt.Errorf("admission-load: audit backups must be >= 1 when rotation is enabled")
	}
	if strings.TrimSpace(o.Token) == "" {
		return fmt.Errorf("admission-load: token is required")
	}
	return nil
}

type loadSummary struct {
	Run               int
	Workers           int
	Pods              int
	Cards             int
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

func protocolPod(pod model.Pod) protocol.Pod {
	return protocol.Pod{
		ID:        pod.ID,
		Slices:    pod.Slices,
		MemoryMiB: pod.MemoryMiB,
		Tenant:    pod.Tenant,
		Sensitive: pod.Sensitive,
	}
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

type peer struct {
	baseURL string
	token   string
	client  *http.Client
}

func (p *peer) postJSON(ctx context.Context, path string, body any, out any) (int, error) {
	status, _, err := p.postJSONDetailed(ctx, path, body, out)
	return status, err
}

func (p *peer) postJSONDetailed(ctx context.Context, path string, body any, out any) (int, string, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return 0, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+path, bytes.NewReader(data))
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+p.token)
	resp, err := p.client.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp.StatusCode, "", err
	}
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

func capacityConflictMessage(message string) bool {
	return strings.Contains(message, "gate: measured_shortfall")
}

func (p *peer) status(ctx context.Context) (admission.StatusResponse, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL+"/status", nil)
	if err != nil {
		return admission.StatusResponse{}, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+p.token)
	resp, err := p.client.Do(req)
	if err != nil {
		return admission.StatusResponse{}, 0, err
	}
	defer resp.Body.Close()
	var body admission.StatusResponse
	if resp.StatusCode == http.StatusOK {
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
			return body, resp.StatusCode, fmt.Errorf("decode status: %w", err)
		}
	}
	return body, resp.StatusCode, nil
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

func runLoad(parent context.Context, opts options) (loadSummary, error) {
	if err := opts.validate(); err != nil {
		return loadSummary{}, err
	}
	dir, err := os.MkdirTemp("", "gpu-reconcile-admission-load-*")
	if err != nil {
		return loadSummary{}, fmt.Errorf("admission-load: create temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	journalPath := filepath.Join(dir, "leases.json")
	auditPath := filepath.Join(dir, "events.jsonl")
	store, err := lease.OpenStore(journalPath)
	if err != nil {
		return loadSummary{}, fmt.Errorf("admission-load: open store: %w", err)
	}
	if err := store.SetOperationTimeout(5 * time.Second); err != nil {
		return loadSummary{}, fmt.Errorf("admission-load: set operation timeout: %w", err)
	}
	audit, err := admission.OpenAuditLogWithOptions(auditPath, admission.AuditLogOptions{
		MaxBytes: opts.AuditMaxBytes,
		Backups:  opts.AuditBackups,
	})
	if err != nil {
		return loadSummary{}, fmt.Errorf("admission-load: open audit log: %w", err)
	}
	cardList := make([]model.Card, 0, opts.Cards)
	for i := 0; i < opts.Cards; i++ {
		cardList = append(cardList, model.Card{
			ID: fmt.Sprintf("card-%d", i), Node: "node-a",
			SliceCount: 1, UsedSlices: 0, MemoryMiB: 1024,
			DeclaredFreeMiB: 1024, MeasuredFreeMiB: 1024, MeasuredUsedMiB: 0,
			MeasuredAtMillis: 1,
		})
	}
	handler, err := admission.NewHandler(admission.Config{
		Store: store,
		Gate:  reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 0},
		Cards: staticCards(cardList),
		Audit: audit,
		Token: opts.Token,
	})
	if err != nil {
		_ = audit.Close()
		return loadSummary{}, fmt.Errorf("admission-load: create handler: %w", err)
	}
	server := httptest.NewServer(handler.Mux())
	defer server.Close()
	client := &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			MaxIdleConns:        opts.Workers*2 + 2,
			MaxIdleConnsPerHost: opts.Workers*2 + 2,
		},
	}
	p := &peer{baseURL: server.URL, token: opts.Token, client: client}
	recorder := &requestRecorder{}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	var errOnce sync.Once
	var loadErr error
	fail := func(err error) {
		errOnce.Do(func() {
			loadErr = err
			recorder.mu.Lock()
			recorder.errors++
			recorder.mu.Unlock()
			cancel()
		})
	}

	// Verify readiness before starting the clock.
	readyReq, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/readyz", nil)
	if err != nil {
		_ = audit.Close()
		return loadSummary{}, err
	}
	readyResp, err := client.Do(readyReq)
	if err != nil {
		_ = audit.Close()
		return loadSummary{}, fmt.Errorf("admission-load: readiness: %w", err)
	}
	_ = readyResp.Body.Close()
	if readyResp.StatusCode != http.StatusOK {
		_ = audit.Close()
		return loadSummary{}, fmt.Errorf("admission-load: readiness status %d", readyResp.StatusCode)
	}

	start := time.Now()
	var statusWG sync.WaitGroup
	if opts.StatusEvery > 0 {
		statusWG.Add(1)
		go func() {
			defer statusWG.Done()
			ticker := time.NewTicker(opts.StatusEvery)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					reqStart := time.Now()
					_, statusCode, err := p.status(ctx)
					if err != nil {
						if ctx.Err() == nil {
							recorder.observe(time.Since(reqStart))
							fail(fmt.Errorf("admission-load: status request: %w", err))
						}
						return
					}
					recorder.observe(time.Since(reqStart))
					if statusCode != http.StatusOK {
						fail(fmt.Errorf("admission-load: status returned HTTP %d", statusCode))
						return
					}
					recorder.mu.Lock()
					recorder.status++
					recorder.mu.Unlock()
				}
			}
		}()
	}

	startGate := make(chan struct{})
	var workersWG sync.WaitGroup
	for worker := 0; worker < opts.Workers; worker++ {
		workersWG.Add(1)
		go func(worker int) {
			defer workersWG.Done()
			select {
			case <-startGate:
			case <-ctx.Done():
				return
			}
			cardID := fmt.Sprintf("card-%d", worker%opts.Cards)
			for podIndex := worker; podIndex < opts.Pods; podIndex += opts.Workers {
				if ctx.Err() != nil {
					return
				}
				pod := model.Pod{
					ID:        fmt.Sprintf("pod-%04d", podIndex),
					Slices:    1,
					MemoryMiB: 1024,
					Tenant:    fmt.Sprintf("tenant-%d", podIndex%4),
				}
				requestID := fmt.Sprintf("load-%04d", podIndex)
				admitRequest := admission.AdmitRequest{
					Pod: protocolPod(pod), CardID: cardID, Node: "node-a", RequestID: requestID,
				}
				var created admission.LeaseResponse
				for {
					if ctx.Err() != nil {
						return
					}
					reqStart := time.Now()
					statusCode, errorMessage, err := p.postJSONDetailed(ctx, "/admit", admitRequest, &created)
					recorder.observe(time.Since(reqStart))
					if err != nil {
						if ctx.Err() == nil {
							fail(fmt.Errorf("admission-load: pod %s admit: %w", pod.ID, err))
						}
						return
					}
					if statusCode == http.StatusOK {
						break
					}
					if statusCode == http.StatusConflict {
						if !capacityConflictMessage(errorMessage) {
							fail(fmt.Errorf("admission-load: pod %s admit returned unexpected conflict: %s", pod.ID, errorMessage))
							return
						}
						recorder.mu.Lock()
						recorder.conflicts++
						recorder.mu.Unlock()
						select {
						case <-ctx.Done():
							return
						case <-time.After(500 * time.Microsecond):
						}
						continue
					}
					fail(fmt.Errorf("admission-load: pod %s admit returned HTTP %d", pod.ID, statusCode))
					return
				}
				if created.Replayed || created.Lease.State != string(model.LeaseActive) || created.Lease.ID == "" {
					fail(fmt.Errorf("admission-load: pod %s initial admit = %+v, want non-replayed active lease", pod.ID, created))
					return
				}
				leaseID := created.Lease.ID
				var replay admission.LeaseResponse
				reqStart := time.Now()
				statusCode, err := p.postJSON(ctx, "/admit", admitRequest, &replay)
				recorder.observe(time.Since(reqStart))
				if err != nil || statusCode != http.StatusOK {
					if ctx.Err() == nil {
						fail(fmt.Errorf("admission-load: pod %s admit replay status=%d err=%v", pod.ID, statusCode, err))
					}
					return
				}
				if !replay.Replayed || replay.Lease.ID != leaseID || replay.Lease.State != string(model.LeaseActive) {
					fail(fmt.Errorf("admission-load: pod %s admit replay = %+v, want replay of %s", pod.ID, replay, leaseID))
					return
				}
				recorder.mu.Lock()
				recorder.replays++
				recorder.mu.Unlock()

				heartbeatID := requestID + "-heartbeat"
				reqStart = time.Now()
				statusCode, err = p.postJSON(ctx, "/heartbeat", admission.LeaseIDRequest{LeaseID: leaseID, RequestID: heartbeatID}, nil)
				recorder.observe(time.Since(reqStart))
				if err != nil || statusCode != http.StatusOK {
					if ctx.Err() == nil {
						fail(fmt.Errorf("admission-load: pod %s heartbeat status=%d err=%v", pod.ID, statusCode, err))
					}
					return
				}

				completeRequest := admission.LeaseIDRequest{LeaseID: leaseID, RequestID: requestID + "-complete"}
				var completed admission.LeaseResponse
				reqStart = time.Now()
				statusCode, err = p.postJSON(ctx, "/complete", completeRequest, &completed)
				recorder.observe(time.Since(reqStart))
				if err != nil || statusCode != http.StatusOK {
					if ctx.Err() == nil {
						fail(fmt.Errorf("admission-load: pod %s complete status=%d err=%v", pod.ID, statusCode, err))
					}
					return
				}
				if completed.Replayed || completed.Lease.State != string(model.LeaseReleased) {
					fail(fmt.Errorf("admission-load: pod %s complete = %+v, want non-replayed released", pod.ID, completed))
					return
				}
				var completeReplay admission.LeaseResponse
				reqStart = time.Now()
				statusCode, err = p.postJSON(ctx, "/complete", completeRequest, &completeReplay)
				recorder.observe(time.Since(reqStart))
				if err != nil || statusCode != http.StatusOK {
					if ctx.Err() == nil {
						fail(fmt.Errorf("admission-load: pod %s complete replay status=%d err=%v", pod.ID, statusCode, err))
					}
					return
				}
				if !completeReplay.Replayed || completeReplay.Lease.ID != leaseID || completeReplay.Lease.State != string(model.LeaseReleased) {
					fail(fmt.Errorf("admission-load: pod %s complete replay = %+v, want replay of released %s", pod.ID, completeReplay, leaseID))
					return
				}
				recorder.mu.Lock()
				recorder.replays++
				recorder.mu.Unlock()
			}
		}(worker)
	}
	close(startGate)
	workersWG.Wait()
	cancel()
	statusWG.Wait()
	elapsed := time.Since(start)
	if loadErr != nil {
		_ = audit.Close()
		return loadSummary{}, loadErr
	}

	// Final status snapshot and journal reopen checks happen after all mutations.
	finalStatus, statusCode, err := p.status(context.Background())
	if err != nil || statusCode != http.StatusOK {
		_ = audit.Close()
		return loadSummary{}, fmt.Errorf("admission-load: final status HTTP %d: %w", statusCode, err)
	}
	if finalStatus.Live != 0 || finalStatus.Terminal != opts.Pods || len(finalStatus.Leases) != opts.Pods {
		_ = audit.Close()
		return loadSummary{}, fmt.Errorf("admission-load: final status live=%d terminal=%d leases=%d, want 0/%d/%d",
			finalStatus.Live, finalStatus.Terminal, len(finalStatus.Leases), opts.Pods, opts.Pods)
	}
	for _, leaseView := range finalStatus.Leases {
		if leaseView.State != string(model.LeaseReleased) {
			_ = audit.Close()
			return loadSummary{}, fmt.Errorf("admission-load: final status lease %s state = %s, want released", leaseView.ID, leaseView.State)
		}
	}
	server.Close()
	if err := audit.Close(); err != nil {
		return loadSummary{}, fmt.Errorf("admission-load: close audit log: %w", err)
	}
	reopened, err := lease.OpenStore(journalPath)
	if err != nil {
		return loadSummary{}, fmt.Errorf("admission-load: reopen journal: %w", err)
	}
	snapshot, err := reopened.Snapshot()
	if err != nil {
		return loadSummary{}, fmt.Errorf("admission-load: snapshot reopened journal: %w", err)
	}
	if len(snapshot.Leases) != opts.Pods {
		return loadSummary{}, fmt.Errorf("admission-load: reopened journal has %d leases, want %d", len(snapshot.Leases), opts.Pods)
	}
	live := 0
	for _, l := range snapshot.Leases {
		if l.State == model.LeaseActive || l.State == model.LeasePending {
			live++
		}
		if l.State != model.LeaseReleased {
			return loadSummary{}, fmt.Errorf("admission-load: reopened lease %s state = %s, want released", l.ID, l.State)
		}
	}
	if live != 0 {
		return loadSummary{}, fmt.Errorf("admission-load: reopened journal has %d live leases", live)
	}
	validatedAudit, err := admission.OpenAuditLogWithOptions(auditPath, admission.AuditLogOptions{
		MaxBytes: opts.AuditMaxBytes,
		Backups:  opts.AuditBackups,
	})
	if err != nil {
		return loadSummary{}, fmt.Errorf("admission-load: reopen audit log: %w", err)
	}
	auditLast := validatedAudit.LastSequence()
	if err := validatedAudit.Close(); err != nil {
		return loadSummary{}, fmt.Errorf("admission-load: close validated audit log: %w", err)
	}
	if auditLast < uint64(5*opts.Pods) {
		return loadSummary{}, fmt.Errorf("admission-load: audit last sequence %d < %d", auditLast, 5*opts.Pods)
	}
	segments, err := countAuditSegments(auditPath)
	if err != nil {
		return loadSummary{}, fmt.Errorf("admission-load: count audit segments: %w", err)
	}
	if segments < 1 {
		return loadSummary{}, fmt.Errorf("admission-load: audit segments = %d, want at least one rotated segment", segments)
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
		return loadSummary{}, fmt.Errorf("admission-load: recorded %d errors", errorsCount)
	}
	if replays != 2*opts.Pods {
		return loadSummary{}, fmt.Errorf("admission-load: replays = %d, want %d", replays, 2*opts.Pods)
	}
	if requests != statusRequests+5*opts.Pods+conflicts {
		return loadSummary{}, fmt.Errorf("admission-load: requests = %d, want status(%d)+workload(%d)+conflicts(%d)",
			requests, statusRequests, 5*opts.Pods, conflicts)
	}
	p50, p95, p99 := percentilesMs(latencies)
	cpu := os.Getenv("PROCESSOR_IDENTIFIER")
	return loadSummary{
		Run:               opts.Run,
		Workers:           opts.Workers,
		Pods:              opts.Pods,
		Cards:             opts.Cards,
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

func writeSummary(path string, summary loadSummary) error {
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
		"run", "workers", "pods", "cards", "requests", "status_requests",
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
		strconv.Itoa(summary.Run), strconv.Itoa(summary.Workers), strconv.Itoa(summary.Pods),
		strconv.Itoa(summary.Cards), strconv.Itoa(summary.Requests), strconv.Itoa(summary.StatusRequests),
		strconv.Itoa(summary.AdmitConflicts), strconv.Itoa(summary.Replays), strconv.Itoa(summary.Errors),
		format(summary.ElapsedMillis), format(summary.ThroughputRPS),
		format(summary.P50Millis), format(summary.P95Millis), format(summary.P99Millis),
		strconv.Itoa(summary.JournalLeases), strconv.Itoa(summary.JournalLive),
		strconv.Itoa(summary.JournalTerminal), strconv.FormatUint(summary.AuditLastSequence, 10),
		strconv.Itoa(summary.AuditSegments), summary.GoVersion, summary.GOOS, summary.GOARCH, summary.CPU,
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
	flag.IntVar(&opts.Pods, "pods", opts.Pods, "total pods across all workers")
	flag.IntVar(&opts.Cards, "cards", opts.Cards, "cards (one slice each) shared by workers")
	flag.DurationVar(&opts.StatusEvery, "status-interval", opts.StatusEvery, "status polling interval")
	flag.Int64Var(&opts.AuditMaxBytes, "audit-max-bytes", opts.AuditMaxBytes, "audit rotation threshold")
	flag.IntVar(&opts.AuditBackups, "audit-backups", opts.AuditBackups, "audit rotation backups")
	flag.StringVar(&outPath, "out", "experiments/admission-load/data/admission-load.csv", "summary CSV output")
	flag.Parse()
	if err := opts.validate(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	summary, err := runLoad(context.Background(), opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := writeSummary(outPath, summary); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("run=%d pods=%d requests=%d conflicts=%d replays=%d elapsed_ms=%.1f rps=%.1f p99_ms=%.3f audit_seq=%d audit_segments=%d\n",
		summary.Run, summary.Pods, summary.Requests, summary.AdmitConflicts, summary.Replays,
		summary.ElapsedMillis, summary.ThroughputRPS, summary.P99Millis, summary.AuditLastSequence, summary.AuditSegments)
}
