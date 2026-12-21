package etcd

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	clientv3 "go.etcd.io/etcd/client/v3"
)

// TestEtcdHADrillAgainstRealEtcd is the automated local etcd HA drill. It is
// gated by ETCD_HA_DRILL=1 because it needs a prebuilt serve-etcd binary, real
// etcd binaries, and etcdctl/etcdutl. The script backends/etcd/run-local-etcd-tests.sh
// builds serve-etcd into its temporary directory and supplies all binaries.
func TestEtcdHADrillAgainstRealEtcd(t *testing.T) {
	if os.Getenv("ETCD_HA_DRILL") != "1" {
		t.Skip("ETCD_HA_DRILL is not set; skipping real etcd HA drill")
	}
	endpoints := testEndpoints(t)
	sourceEndpoints := strings.Join(endpoints, ",")
	serveBin := strings.TrimSpace(os.Getenv("SERVE_ETCD_BIN"))
	etcdBin := strings.TrimSpace(os.Getenv("ETCD_BIN"))
	etcdctlBin := strings.TrimSpace(os.Getenv("ETCDCTL_BIN"))
	etcdutlBin := strings.TrimSpace(os.Getenv("ETCDUTL_BIN"))
	for name, value := range map[string]string{
		"SERVE_ETCD_BIN": serveBin,
		"ETCD_BIN":       etcdBin,
		"ETCDCTL_BIN":    etcdctlBin,
		"ETCDUTL_BIN":    etcdutlBin,
	} {
		if value == "" {
			t.Fatalf("%s is required when ETCD_HA_DRILL=1", name)
		}
		if _, err := os.Stat(value); err != nil {
			t.Fatalf("%s %q is not accessible: %v", name, value, err)
		}
	}

	prefix := fmt.Sprintf("etcd-ha-drill-%d", time.Now().UnixNano())
	admin := newAdminClient(t, endpoints)
	cleanupPrefix(t, admin, prefix)
	token := randomDrillToken(t)
	cardID := "drill-card-0"
	nodeName := "drill-node"
	snapshotPath := writeDrillTelemetrySnapshot(t, cardID, nodeName)
	client := &http.Client{Timeout: 4 * time.Second}

	// Replica A becomes leader at term 1 and commits two leases.
	replicaA := startDrillServe(t, serveBin, sourceEndpoints, prefix, "drill-a", token, snapshotPath)
	statusA := waitDrillLeader(t, client, replicaA.baseURL(), token, "drill-a", 20*time.Second)
	if statusA.Epoch != 1 {
		t.Fatalf("replica-a epoch = %d, want 1", statusA.Epoch)
	}
	lease1 := drillMustAdmit(t, client, replicaA.baseURL(), token, cardID, nodeName, "drill-pod-1", "drill-req-1")
	if lease1.Replayed {
		t.Fatal("first admit was unexpectedly marked replayed")
	}
	lease2 := drillMustAdmit(t, client, replicaA.baseURL(), token, cardID, nodeName, "drill-pod-2", "drill-req-2")
	statusA = drillMustStatus(t, client, replicaA.baseURL(), token)
	if statusA.Epoch != 1 || statusA.Revision != 2 || statusA.Holder != "drill-a" || statusA.Live != 2 {
		t.Fatalf("replica-a status after two admits = %+v, want epoch=1 revision=2 holder=drill-a live=2", statusA)
	}
	drillRequireLeaseSet(t, statusA, lease1.Lease.ID, lease2.Lease.ID)

	// Replica B campaigns and blocks behind A.
	replicaB := startDrillServe(t, serveBin, sourceEndpoints, prefix, "drill-b", token, snapshotPath)
	time.Sleep(300 * time.Millisecond)
	if replicaB.exited() {
		t.Fatalf("replica-b exited before takeover: %s", replicaB.log.String())
	}

	// Pause the leader process. Its election TTL expires and replica-b takes
	// over at epoch/term 2 with both leases preserved.
	if err := pauseProcess(replicaA.cmd.Process); err != nil {
		t.Fatalf("pause replica-a: %v", err)
	}
	statusB := waitDrillLeader(t, client, replicaB.baseURL(), token, "drill-b", 25*time.Second)
	if statusB.Epoch != 2 || statusB.Revision != 2 || statusB.Live != 2 {
		t.Fatalf("replica-b status after takeover = %+v, want epoch=2 revision=2 live=2", statusB)
	}
	drillRequireLeaseSet(t, statusB, lease1.Lease.ID, lease2.Lease.ID)

	// Replaying the original request_id returns the same lease without a write.
	replayed := drillMustAdmit(t, client, replicaB.baseURL(), token, cardID, nodeName, "drill-pod-1", "drill-req-1")
	if !replayed.Replayed || replayed.Lease.ID != lease1.Lease.ID {
		t.Fatalf("replay on replica-b = %+v, want lease %s replayed", replayed, lease1.Lease.ID)
	}
	statusB = drillMustStatus(t, client, replicaB.baseURL(), token)
	if statusB.Epoch != 2 || statusB.Revision != 2 || statusB.Live != 2 {
		t.Fatalf("replica-b status after replay = %+v, want epoch=2 revision=2 live=2", statusB)
	}

	// A new admission on replica-b commits at revision 3.
	lease3 := drillMustAdmit(t, client, replicaB.baseURL(), token, cardID, nodeName, "drill-pod-3", "drill-req-3")
	if lease3.Lease.ID == lease1.Lease.ID || lease3.Lease.ID == lease2.Lease.ID {
		t.Fatalf("new admission reused lease id %q", lease3.Lease.ID)
	}
	statusB = drillMustStatus(t, client, replicaB.baseURL(), token)
	if statusB.Epoch != 2 || statusB.Revision != 3 || statusB.Holder != "drill-b" || statusB.Live != 3 {
		t.Fatalf("replica-b status after new admission = %+v, want epoch=2 revision=3 holder=drill-b live=3", statusB)
	}
	drillRequireLeaseSet(t, statusB, lease1.Lease.ID, lease2.Lease.ID, lease3.Lease.ID)

	// Capture the committed authority, fence, state, and active election key.
	authorityBefore, _, _, ok := readDrillKey(t, admin, prefix+"/authority")
	if !ok || authorityBefore != AuthorityServe {
		t.Fatalf("source authority = %q (present=%v), want %q", authorityBefore, ok, AuthorityServe)
	}
	fenceBefore, _, _, ok := readDrillKey(t, admin, prefix+"/fence")
	if !ok || fenceBefore != "2" {
		t.Fatalf("source fence = %q (present=%v), want 2", fenceBefore, ok)
	}
	stateBefore, _, _, ok := readDrillKey(t, admin, prefix+"/state")
	if !ok {
		t.Fatal("source state key is missing")
	}
	drillRequireJournal(t, stateBefore, 3, lease1.Lease.ID, lease2.Lease.ID, lease3.Lease.ID)
	oldLeaderKey, oldLeaderHolder, oldLeaderCreateRev, ok := readDrillElectionKey(t, admin, prefix)
	if !ok {
		t.Fatal("source election key is missing while replica-b is leader")
	}

	// Resume the paused stale leader. Its next mutation must be fenced and its
	// process must stop serving; committed state must not change.
	revBeforeResume := stateModRevision(t, admin, prefix)
	if err := resumeProcess(replicaA.cmd.Process); err != nil {
		t.Fatalf("resume replica-a: %v", err)
	}
	shortClient := &http.Client{Timeout: 1 * time.Second}
	code, body, err := drillRequest(shortClient, http.MethodPost, replicaA.baseURL()+"/admit", token, drillAdmitBody{
		Pod: drillPod{ID: "drill-pod-stale", Slices: 1, MemoryMiB: 512, Tenant: "drill"}, CardID: cardID, Node: nodeName, RequestID: "drill-req-stale",
	})
	if err == nil && code == http.StatusOK {
		t.Fatalf("resumed stale leader admitted a lease: %s", body)
	}
	t.Logf("resumed stale leader admit result: code=%d err=%v body=%s", code, err, strings.TrimSpace(string(body)))
	if !replicaA.waitExit(20 * time.Second) {
		t.Fatalf("resumed stale leader did not stop: %s", replicaA.log.String())
	}
	if replicaA.waitErr == nil {
		t.Fatalf("resumed stale leader exited with status 0; want non-zero after leadership loss (log: %s)", replicaA.log.String())
	}
	if got := stateModRevision(t, admin, prefix); got != revBeforeResume {
		t.Fatalf("state ModRevision changed after stale leader resumed: %d -> %d", revBeforeResume, got)
	}
	statusB = drillMustStatus(t, client, replicaB.baseURL(), token)
	if statusB.Epoch != 2 || statusB.Revision != 3 || statusB.Live != 3 {
		t.Fatalf("replica-b status after stale leader resumed = %+v, want epoch=2 revision=3 live=3", statusB)
	}
	for _, l := range statusB.Leases {
		if l.PodID == "drill-pod-stale" {
			t.Fatalf("stale leader committed %s", l.PodID)
		}
	}

	// Snapshot save (operator-style etcdctl), then stop all writers, then restore
	// to a temporary data directory. Nothing is written outside temp dirs.
	snapFile := filepath.Join(t.TempDir(), "drill-snapshot.db")
	saveOut := runDrillCommand(t, "etcdctl snapshot save", 30*time.Second, nil, etcdctlBin,
		"--endpoints="+sourceEndpoints, "snapshot", "save", snapFile)
	t.Logf("snapshot save: %s", strings.TrimSpace(saveOut))
	if info, err := os.Stat(snapFile); err != nil || info.Size() == 0 {
		t.Fatalf("snapshot file %s was not created: %v", snapFile, err)
	}

	replicaB.stop()
	if !replicaB.exited() || !replicaA.exited() {
		t.Fatal("writers are still running after stop")
	}

	restoredDataDir := filepath.Join(t.TempDir(), "restored-data")
	restoredName := "drill-restored"
	restoredClientPort := freeDrillPort(t)
	restoredPeerPort := freeDrillPort(t)
	restoredPeerURL := fmt.Sprintf("http://127.0.0.1:%d", restoredPeerPort)
	restoredEndpoint := fmt.Sprintf("http://127.0.0.1:%d", restoredClientPort)
	restoreOut := runDrillCommand(t, "etcdutl snapshot restore", 60*time.Second, nil, etcdutlBin,
		"snapshot", "restore", snapFile,
		"--name", restoredName,
		"--data-dir", restoredDataDir,
		"--initial-cluster", restoredName+"="+restoredPeerURL,
		"--initial-advertise-peer-urls", restoredPeerURL,
		"--initial-cluster-token", "etcd-ha-drill-restored",
	)
	t.Logf("snapshot restore: %s", strings.TrimSpace(restoreOut))

	restored := startDrillEtcd(t, etcdBin, restoredName, restoredDataDir, restoredEndpoint, restoredPeerPort)
	waitDrillEtcdReady(t, restored, restoredEndpoint, 25*time.Second)
	restoredAdmin := newAdminClient(t, []string{restoredEndpoint})
	t.Cleanup(func() { _ = restoredAdmin.Close() })

	// Verify the restored authority marker, persistent fence term, and state key.
	gotAuthority, _, _, ok := readDrillKey(t, restoredAdmin, prefix+"/authority")
	if !ok || gotAuthority != AuthorityServe {
		t.Fatalf("restored authority = %q (present=%v), want %q", gotAuthority, ok, AuthorityServe)
	}
	gotFence, _, _, ok := readDrillKey(t, restoredAdmin, prefix+"/fence")
	if !ok || gotFence != fenceBefore {
		t.Fatalf("restored fence = %q (present=%v), want %q", gotFence, ok, fenceBefore)
	}
	gotState, _, restoredStateMod, ok := readDrillKey(t, restoredAdmin, prefix+"/state")
	if !ok {
		t.Fatal("restored state key is missing")
	}
	if !bytes.Equal([]byte(gotState), []byte(stateBefore)) {
		t.Fatalf("restored state differs from snapshot state:\n got: %s\nwant: %s", gotState, stateBefore)
	}
	drillRequireJournal(t, gotState, 3, lease1.Lease.ID, lease2.Lease.ID, lease3.Lease.ID)
	t.Logf("restored keys ok: authority=%s fence=%s state_revision=3 state_mod_revision=%d old_election_key=%s", gotAuthority, gotFence, restoredStateMod, oldLeaderKey)

	// A writer requesting the wrong authority on the restored prefix must be
	// rejected without changing the fence or state. Wait out any pre-restore
	// election-key lease artifact from the snapshot first so the campaign does
	// not block behind the stopped writer's old session.
	waitDrillElectionKeysGone(t, restoredAdmin, prefix, 15*time.Second)
	adapterCtx, adapterCancel := context.WithTimeout(context.Background(), 15*time.Second)
	adapterBackend, adapterErr := New(adapterCtx, Config{
		Endpoints: []string{restoredEndpoint}, Prefix: prefix, Holder: "drill-adapter", Authority: AuthorityAdapter,
		TTL: 2 * time.Second, DialTimeout: 2 * time.Second, OperationTimeout: 2 * time.Second,
	})
	adapterCancel()
	if adapterErr == nil {
		_ = adapterBackend.Close()
		t.Fatal("restored prefix accepted adapter authority")
	}
	if !errors.Is(adapterErr, lease.ErrFenced) {
		t.Fatalf("restored adapter authority error = %v, want ErrFenced", adapterErr)
	}
	drillRequireRestoredKeysUnchanged(t, restoredAdmin, prefix, AuthorityServe, fenceBefore, stateBefore, restoredStateMod)

	// A single new serve leader advances the persistent term before serving and
	// loads the restored leases.
	leaderCtx, leaderCancel := context.WithTimeout(context.Background(), 20*time.Second)
	restoredLeader, err := New(leaderCtx, Config{
		Endpoints: []string{restoredEndpoint}, Prefix: prefix, Holder: "drill-restored-leader", Authority: AuthorityServe,
		TTL: 2 * time.Second, DialTimeout: 2 * time.Second, OperationTimeout: 2 * time.Second,
	})
	leaderCancel()
	if err != nil {
		t.Fatalf("restored serve leader: %v", err)
	}
	t.Cleanup(func() { _ = restoredLeader.Close() })
	if restoredLeader.Term() != 3 {
		t.Fatalf("restored leader term = %d, want 3 (old fence %s + 1)", restoredLeader.Term(), fenceBefore)
	}
	restoredStore, err := lease.OpenStoreWithBackend(restoredLeader)
	if err != nil {
		t.Fatalf("open restored store: %v", err)
	}
	restoredSnap, err := restoredStore.Snapshot()
	if err != nil {
		t.Fatalf("restored snapshot: %v", err)
	}
	if restoredSnap.Epoch != 3 || restoredSnap.Revision != 3 || len(restoredSnap.Leases) != 3 {
		t.Fatalf("restored store snapshot = epoch=%d revision=%d leases=%d, want epoch=3 revision=3 leases=3", restoredSnap.Epoch, restoredSnap.Revision, len(restoredSnap.Leases))
	}
	drillRequireLeaseIDs(t, restoredSnap.Leases, lease1.Lease.ID, lease2.Lease.ID, lease3.Lease.ID)
	gotFence, _, _, ok = readDrillKey(t, restoredAdmin, prefix+"/fence")
	if !ok || gotFence != "3" {
		t.Fatalf("restored fence after new leader = %q (present=%v), want 3", gotFence, ok)
	}
	if _, _, mod, ok := readDrillKey(t, restoredAdmin, prefix+"/state"); !ok || mod != restoredStateMod {
		t.Fatalf("new leader changed restored state key: present=%v mod=%d want %d", ok, mod, restoredStateMod)
	}

	// A stale-term handle and a pre-restore active-writer handle must both be
	// fenced by the advanced term without mutating restored state.
	oldTerm := uint64(2)
	staleTerm := newDrillStaleBackend(restoredLeader, oldTerm, restoredLeader.leaderKey, restoredLeader.leaderCreateRev, restoredLeader.holder)
	if _, _, _, err := staleTerm.Load(); !errors.Is(err, lease.ErrFenced) {
		t.Fatalf("stale-term Load error = %v, want ErrFenced", err)
	}
	if _, err := staleTerm.CompareAndSwap(restoredStateMod, []byte(`{"version":1,"revision":0,"leases":[]}`)); !errors.Is(err, lease.ErrFenced) {
		t.Fatalf("stale-term CompareAndSwap error = %v, want ErrFenced", err)
	}
	staleActive := newDrillStaleBackend(restoredLeader, oldTerm, oldLeaderKey, oldLeaderCreateRev, oldLeaderHolder)
	if err := staleActive.CheckWritable(); !errors.Is(err, lease.ErrFenced) {
		t.Fatalf("pre-restore active-writer CheckWritable error = %v, want ErrFenced", err)
	}
	if _, err := staleActive.CompareAndSwap(restoredStateMod, []byte(`{"version":1,"revision":0,"leases":[]}`)); !errors.Is(err, lease.ErrFenced) {
		t.Fatalf("pre-restore active-writer CompareAndSwap error = %v, want ErrFenced", err)
	}

	// A second writer cannot campaign while the restored leader is active.
	intruderCtx, intruderCancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	intruder, intruderErr := New(intruderCtx, Config{
		Endpoints: []string{restoredEndpoint}, Prefix: prefix, Holder: "drill-restored-intruder", Authority: AuthorityServe,
		TTL: 2 * time.Second, DialTimeout: 2 * time.Second, OperationTimeout: 2 * time.Second,
	})
	intruderCancel()
	if intruderErr == nil {
		_ = intruder.Close()
		t.Fatal("a second restored leader became active while the restored leader held leadership")
	}
	drillRequireRestoredKeysUnchanged(t, restoredAdmin, prefix, AuthorityServe, "3", stateBefore, restoredStateMod)
}

type drillLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *drillLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *drillLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

type drillServe struct {
	name    string
	addr    string
	holder  string
	token   string
	log     *drillLog
	cmd     *exec.Cmd
	done    chan struct{}
	waitErr error
}

func (s *drillServe) baseURL() string {
	return "http://" + s.addr
}

func (s *drillServe) exited() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

func (s *drillServe) waitExit(timeout time.Duration) bool {
	select {
	case <-s.done:
		return true
	case <-time.After(timeout):
		return false
	}
}

func (s *drillServe) stop() {
	if s.exited() {
		return
	}
	_ = s.cmd.Process.Kill()
	_ = s.waitExit(10 * time.Second)
}

func startDrillServe(t *testing.T, bin, endpoints, prefix, holder, token, snapshotPath string) *drillServe {
	t.Helper()
	port := freeDrillPort(t)
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	args := []string{
		"-addr=" + addr,
		"-etcd-endpoints=" + endpoints,
		"-etcd-prefix=" + prefix,
		"-etcd-holder=" + holder,
		"-etcd-ttl=2s",
		"-etcd-dial-timeout=2s",
		"-etcd-operation-timeout=2s",
		"-telemetry-snapshot=" + snapshotPath,
		"-margin-mib=0",
		"-max-age=0",
		"-idle-after=0",
		"-retention=0",
		"-interval=1h",
		"-operation-timeout=2s",
		"-auth-token=" + token,
	}
	cmd := exec.Command(bin, args...)
	log := &drillLog{}
	cmd.Stdout = log
	cmd.Stderr = log
	if err := cmd.Start(); err != nil {
		t.Fatalf("start serve-etcd %s: %v", holder, err)
	}
	s := &drillServe{name: holder, addr: addr, holder: holder, token: token, log: log, cmd: cmd, done: make(chan struct{})}
	go func() {
		s.waitErr = cmd.Wait()
		close(s.done)
	}()
	t.Cleanup(s.stop)
	return s
}

type drillEtcd struct {
	cmd  *exec.Cmd
	log  *drillLog
	done chan struct{}
}

func startDrillEtcd(t *testing.T, bin, name, dataDir, endpoint string, peerPort int) *drillEtcd {
	t.Helper()
	peerURL := fmt.Sprintf("http://127.0.0.1:%d", peerPort)
	args := []string{
		"--name", name,
		"--data-dir", dataDir,
		"--listen-client-urls", endpoint,
		"--advertise-client-urls", endpoint,
		"--listen-peer-urls", peerURL,
		"--initial-advertise-peer-urls", peerURL,
		"--initial-cluster", name + "=" + peerURL,
		"--initial-cluster-token", "etcd-ha-drill-restored",
		"--log-level", "error",
	}
	cmd := exec.Command(bin, args...)
	log := &drillLog{}
	cmd.Stdout = log
	cmd.Stderr = log
	if err := cmd.Start(); err != nil {
		t.Fatalf("start restored etcd: %v", err)
	}
	e := &drillEtcd{cmd: cmd, log: log, done: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		close(e.done)
	}()
	t.Cleanup(func() {
		select {
		case <-e.done:
		default:
			_ = cmd.Process.Kill()
			select {
			case <-e.done:
			case <-time.After(10 * time.Second):
			}
		}
	})
	return e
}

func waitDrillEtcdReady(t *testing.T, e *drillEtcd, endpoint string, timeout time.Duration) {
	t.Helper()
	client := &http.Client{Timeout: 2 * time.Second}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		select {
		case <-e.done:
			t.Fatalf("restored etcd exited before becoming ready: %s", e.log.String())
		default:
		}
		resp, err := client.Get(endpoint + "/health")
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("restored etcd did not become ready at %s: %s", endpoint, e.log.String())
}

type drillPod struct {
	ID        string `json:"id"`
	Slices    int    `json:"slices"`
	MemoryMiB int64  `json:"memory_mib"`
	Tenant    string `json:"tenant"`
}

type drillAdmitBody struct {
	Pod       drillPod `json:"pod"`
	CardID    string   `json:"card_id"`
	Node      string   `json:"node"`
	RequestID string   `json:"request_id,omitempty"`
}

type drillLeaseView struct {
	ID    string `json:"id"`
	PodID string `json:"pod_id"`
	State string `json:"state"`
}

type drillLeaseResponse struct {
	Lease    drillLeaseView `json:"lease"`
	Replayed bool           `json:"replayed"`
}

type drillStatusResponse struct {
	Epoch    uint64           `json:"epoch"`
	Revision uint64           `json:"revision"`
	Holder   string           `json:"holder"`
	Live     int              `json:"live"`
	Terminal int              `json:"terminal"`
	Leases   []drillLeaseView `json:"leases"`
}

type drillJournal struct {
	Version  int           `json:"version"`
	Epoch    uint64        `json:"epoch"`
	Revision uint64        `json:"revision"`
	Leases   []model.Lease `json:"leases"`
}

func drillRequest(client *http.Client, method, endpoint, token string, payload any) (int, []byte, error) {
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return 0, nil, err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, endpoint, body)
	if err != nil {
		return 0, nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	return resp.StatusCode, data, err
}

func tryDrillStatus(client *http.Client, baseURL, token string) (drillStatusResponse, error) {
	var status drillStatusResponse
	code, body, err := drillRequest(client, http.MethodGet, baseURL+"/status", token, nil)
	if err != nil {
		return status, err
	}
	if code != http.StatusOK {
		return status, fmt.Errorf("status HTTP %d: %s", code, strings.TrimSpace(string(body)))
	}
	if err := json.Unmarshal(body, &status); err != nil {
		return status, err
	}
	return status, nil
}

func drillMustStatus(t *testing.T, client *http.Client, baseURL, token string) drillStatusResponse {
	t.Helper()
	status, err := tryDrillStatus(client, baseURL, token)
	if err != nil {
		t.Fatalf("GET %s/status: %v", baseURL, err)
	}
	return status
}

func waitDrillLeader(t *testing.T, client *http.Client, baseURL, token, holder string, timeout time.Duration) drillStatusResponse {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last drillStatusResponse
	var lastErr error
	for time.Now().Before(deadline) {
		status, err := tryDrillStatus(client, baseURL, token)
		if err == nil {
			last = status
			if status.Holder == holder {
				return status
			}
		} else {
			lastErr = err
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s at %s: last status=%+v err=%v", holder, baseURL, last, lastErr)
	return drillStatusResponse{}
}

func drillMustAdmit(t *testing.T, client *http.Client, baseURL, token, cardID, nodeName, podID, requestID string) drillLeaseResponse {
	t.Helper()
	code, body, err := drillRequest(client, http.MethodPost, baseURL+"/admit", token, drillAdmitBody{
		Pod:       drillPod{ID: podID, Slices: 1, MemoryMiB: 512, Tenant: "drill"},
		CardID:    cardID,
		Node:      nodeName,
		RequestID: requestID,
	})
	if err != nil {
		t.Fatalf("admit %s: %v", podID, err)
	}
	if code != http.StatusOK {
		t.Fatalf("admit %s HTTP %d: %s", podID, code, strings.TrimSpace(string(body)))
	}
	var resp drillLeaseResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("decode admit %s: %v", podID, err)
	}
	if resp.Lease.ID == "" {
		t.Fatalf("admit %s returned an empty lease id", podID)
	}
	return resp
}

func drillRequireLeaseSet(t *testing.T, status drillStatusResponse, want ...string) {
	t.Helper()
	got := make(map[string]bool, len(status.Leases))
	for _, l := range status.Leases {
		got[l.ID] = true
	}
	for _, id := range want {
		if !got[id] {
			t.Fatalf("status leaselist missing %s: %+v", id, status.Leases)
		}
	}
	if len(status.Leases) != len(want) {
		t.Fatalf("status leases = %d, want %d: %+v", len(status.Leases), len(want), status.Leases)
	}
}

func drillRequireLeaseIDs(t *testing.T, leases []model.Lease, want ...string) {
	t.Helper()
	got := make(map[string]bool, len(leases))
	for _, l := range leases {
		got[l.ID] = true
	}
	for _, id := range want {
		if !got[id] {
			t.Fatalf("leases missing %s: %+v", id, leases)
		}
	}
}

func drillRequireJournal(t *testing.T, raw string, revision uint64, leaseIDs ...string) {
	t.Helper()
	var journal drillJournal
	if err := json.Unmarshal([]byte(raw), &journal); err != nil {
		t.Fatalf("decode journal: %v", err)
	}
	if journal.Version != 1 {
		t.Fatalf("journal version = %d, want 1", journal.Version)
	}
	if journal.Revision != revision {
		t.Fatalf("journal revision = %d, want %d", journal.Revision, revision)
	}
	drillRequireLeaseIDs(t, journal.Leases, leaseIDs...)
	if len(journal.Leases) != len(leaseIDs) {
		t.Fatalf("journal leases = %d, want %d", len(journal.Leases), len(leaseIDs))
	}
}

func readDrillKey(t *testing.T, admin *clientv3.Client, key string) (string, int64, int64, bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp, err := admin.Get(ctx, key)
	if err != nil {
		t.Fatalf("read etcd key %s: %v", key, err)
	}
	if len(resp.Kvs) == 0 {
		return "", 0, 0, false
	}
	kv := resp.Kvs[0]
	return string(kv.Value), kv.CreateRevision, kv.ModRevision, true
}

func readDrillElectionKey(t *testing.T, admin *clientv3.Client, prefix string) (string, string, int64, bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp, err := admin.Get(ctx, prefix+"/election/", clientv3.WithPrefix())
	if err != nil {
		t.Fatalf("read election keys: %v", err)
	}
	if len(resp.Kvs) == 0 {
		return "", "", 0, false
	}
	kv := resp.Kvs[0]
	return string(kv.Key), string(kv.Value), kv.CreateRevision, true
}

func waitDrillElectionKeysGone(t *testing.T, admin *clientv3.Client, prefix string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		resp, err := admin.Get(ctx, prefix+"/election/", clientv3.WithPrefix())
		cancel()
		if err == nil && len(resp.Kvs) == 0 {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("restored pre-snapshot election key did not expire within %s", timeout)
}

func drillRequireRestoredKeysUnchanged(t *testing.T, admin *clientv3.Client, prefix, wantAuthority, wantFence, wantState string, wantStateMod int64) {
	t.Helper()
	authority, _, _, ok := readDrillKey(t, admin, prefix+"/authority")
	if !ok || authority != wantAuthority {
		t.Fatalf("restored authority = %q (present=%v), want %q", authority, ok, wantAuthority)
	}
	fence, _, _, ok := readDrillKey(t, admin, prefix+"/fence")
	if !ok || fence != wantFence {
		t.Fatalf("restored fence = %q (present=%v), want %q", fence, ok, wantFence)
	}
	state, _, mod, ok := readDrillKey(t, admin, prefix+"/state")
	if !ok {
		t.Fatal("restored state key is missing")
	}
	if state != wantState || mod != wantStateMod {
		t.Fatalf("restored state changed: mod=%d want=%d value_equal=%v", mod, wantStateMod, state == wantState)
	}
}

func newDrillStaleBackend(current *Backend, term uint64, leaderKey string, leaderCreateRev int64, holder string) *Backend {
	stale := &Backend{
		client:           current.client,
		session:          current.session,
		election:         current.election,
		prefix:           current.prefix,
		authority:        current.authority,
		authorityKey:     current.authorityKey,
		stateKey:         current.stateKey,
		fenceKey:         current.fenceKey,
		leaderKey:        leaderKey,
		leaderCreateRev:  leaderCreateRev,
		holder:           holder,
		operationTimeout: current.operationTimeout,
	}
	stale.term.Store(term)
	return stale
}

func randomDrillToken(t *testing.T) string {
	t.Helper()
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		t.Fatalf("generate drill token: %v", err)
	}
	return hex.EncodeToString(buf[:])
}

func writeDrillTelemetrySnapshot(t *testing.T, cardID, nodeName string) string {
	t.Helper()
	now := time.Now().UnixMilli()
	snapshot := fmt.Sprintf(`{"sampled_at_millis":%d,"cards":[{"id":%q,"node":%q,"form":"timeslice","slice_count":4,"used_slices":0,"memory_mib":8192,"free_mib":8192,"used_mib":0,"sampled_at_millis":%d}]}`, now, cardID, nodeName, now)
	path := filepath.Join(t.TempDir(), "snapshot.json")
	if err := os.WriteFile(path, []byte(snapshot), 0o600); err != nil {
		t.Fatalf("write drill telemetry snapshot: %v", err)
	}
	return path
}

func freeDrillPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve free port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func runDrillCommand(t *testing.T, what string, timeout time.Duration, extraEnv []string, bin string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	env := make([]string, 0, len(os.Environ())+len(extraEnv))
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(name, "ETCD") || strings.HasPrefix(name, "SERVE_ETCD") {
			continue
		}
		env = append(env, kv)
	}
	cmd.Env = append(env, extraEnv...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s failed: %v\n%s", what, err, output)
	}
	return string(output)
}
