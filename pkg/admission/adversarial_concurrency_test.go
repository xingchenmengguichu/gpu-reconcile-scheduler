package admission

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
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

type barrierCardSource struct {
	mutex          sync.Mutex
	card           model.Card
	armed          bool
	waitBeforeRead bool
	entered        chan struct{}
	release        chan struct{}
}

func newBarrierCardSource(card model.Card) *barrierCardSource {
	return &barrierCardSource{card: card}
}

func (s *barrierCardSource) Cards(int64) ([]model.Card, error) {
	s.mutex.Lock()
	if s.armed {
		s.armed = false
		entered := s.entered
		release := s.release
		waitBeforeRead := s.waitBeforeRead
		if waitBeforeRead {
			s.mutex.Unlock()
			close(entered)
			<-release
			s.mutex.Lock()
			card := s.card
			s.mutex.Unlock()
			return []model.Card{card}, nil
		}
		card := s.card
		s.mutex.Unlock()
		close(entered)
		<-release
		return []model.Card{card}, nil
	}
	card := s.card
	s.mutex.Unlock()
	return []model.Card{card}, nil
}

func (s *barrierCardSource) arm(waitBeforeRead bool) (chan struct{}, chan struct{}) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.armed = true
	s.waitBeforeRead = waitBeforeRead
	s.entered = make(chan struct{})
	s.release = make(chan struct{})
	return s.entered, s.release
}

func (s *barrierCardSource) refresh(card model.Card) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.card = card
}

type barrierRequest struct {
	method string
	path   string
	body   any
	token  string
}

type barrierResult struct {
	index  int
	status int
	body   []byte
	err    error
}

func runBarrierRequests(t *testing.T, handler http.Handler, requests []barrierRequest) []barrierResult {
	t.Helper()
	payloads := make([][]byte, len(requests))
	for index, request := range requests {
		if request.body == nil {
			payloads[index] = nil
			continue
		}
		data, err := json.Marshal(request.body)
		if err != nil {
			t.Fatalf("marshal request %d: %v", index, err)
		}
		payloads[index] = data
	}
	results := make([]barrierResult, len(requests))
	start := make(chan struct{})
	var waitGroup sync.WaitGroup
	for index := range requests {
		waitGroup.Add(1)
		go func(index int) {
			defer waitGroup.Done()
			<-start
			request := httptest.NewRequest(requests[index].method, requests[index].path, bytes.NewReader(payloads[index]))
			if requests[index].token != "" {
				request.Header.Set("Authorization", "Bearer "+requests[index].token)
			}
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, request)
			results[index] = barrierResult{index: index, status: recorder.Code, body: recorder.Body.Bytes()}
		}(index)
	}
	close(start)
	waitGroup.Wait()
	return results
}

func newBarrierActiveHandler(t *testing.T, source CardSource, nowMillis int64) (*Handler, *lease.Store) {
	t.Helper()
	store, err := lease.OpenActiveStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatalf("OpenActiveStore: %v", err)
	}
	handler, err := NewActiveHandler(Config{
		Store:                store,
		Gate:                 reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		Cards:                source,
		Callers:              activeOwnerObserverCallers(),
		EvidenceMaxAgeMillis: 1000,
		Now:                  func() int64 { return nowMillis },
	})
	if err != nil {
		t.Fatalf("NewActiveHandler: %v", err)
	}
	return handler, store
}

func TestBarrierTelemetryRefreshVersusActivation(t *testing.T) {
	const nowMillis int64 = 1500
	freshCard := activationCard()
	freshCard.MeasuredAtMillis = 1000
	freshCard.DeclaredSampledAtMillis = 1000
	staleCard := freshCard
	staleCard.MeasuredAtMillis = 100

	for _, testCase := range []struct {
		name           string
		waitBeforeRead bool
		wantStatus     int
		wantState      model.LeaseState
	}{
		{name: "telemetry refresh before sample", waitBeforeRead: true, wantStatus: http.StatusConflict, wantState: model.LeasePending},
		{name: "telemetry refresh after sample", waitBeforeRead: false, wantStatus: http.StatusOK, wantState: model.LeaseActive},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			source := newBarrierCardSource(freshCard)
			handler, store := newBarrierActiveHandler(t, source, nowMillis)
			reserved := doJSON(t, handler.Mux(), http.MethodPost, "/reserve", AdmitRequest{
				Pod:       protocol.Pod{ID: "pod-refresh", PodUID: "pod-uid-refresh", Slices: 1, MemoryMiB: 1024},
				CardID:    "card-a",
				Node:      "node-a",
				RequestID: "reserve-refresh",
			}, "owner-token")
			if reserved.Code != http.StatusOK {
				t.Fatalf("reserve status = %d body = %s", reserved.Code, reserved.Body.String())
			}
			var reservedResponse LeaseResponse
			if err := json.Unmarshal(reserved.Body.Bytes(), &reservedResponse); err != nil {
				t.Fatalf("decode reserve response: %v", err)
			}
			leaseID := reservedResponse.Lease.ID
			revision := store.Revision()

			entered, release := source.arm(testCase.waitBeforeRead)
			startRefresh := make(chan struct{})
			refreshed := make(chan struct{})
			go func() {
				<-startRefresh
				source.refresh(staleCard)
				close(refreshed)
			}()
			responseChannel := make(chan *httptest.ResponseRecorder, 1)
			go func() {
				request := httptest.NewRequest(http.MethodPost, "/activate", bytes.NewReader([]byte(
					`{"lease_id":"`+leaseID+`","request_id":"activate-refresh"}`)))
				request.Header.Set("Authorization", "Bearer owner-token")
				recorder := httptest.NewRecorder()
				handler.Mux().ServeHTTP(recorder, request)
				responseChannel <- recorder
			}()
			<-entered
			close(startRefresh)
			<-refreshed
			close(release)
			recorder := <-responseChannel

			if recorder.Code != testCase.wantStatus {
				t.Fatalf("activate status = %d body = %s, want %d", recorder.Code, recorder.Body.String(), testCase.wantStatus)
			}
			snapshot, err := store.Snapshot()
			if err != nil {
				t.Fatalf("snapshot store: %v", err)
			}
			checkFuzzLeaseInvariants(t, snapshot, freshCard)
			current, ok := findFuzzLease(snapshot.Leases, leaseID)
			if !ok {
				t.Fatalf("lease %s missing after activation race", leaseID)
			}
			if current.State != testCase.wantState {
				t.Fatalf("lease state after activation race = %q, want %q", current.State, testCase.wantState)
			}
			if _, hasEvidence := store.TerminalEvidenceFor(leaseID); hasEvidence {
				t.Fatalf("activation race stored terminal evidence for %s", leaseID)
			}
			if testCase.wantStatus == http.StatusOK {
				if snapshot.Revision != revision+1 || current.ActivationMillis != nowMillis {
					t.Fatalf("accepted activation revision/millis = %d/%d, want %d/%d", snapshot.Revision, current.ActivationMillis, revision+1, nowMillis)
				}
				var response LeaseResponse
				if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
					t.Fatalf("decode activate response: %v", err)
				}
				checkFuzzLeaseViewMatchesStored(t, response.Lease, current)
				return
			}
			if snapshot.Revision != revision || current.ActivationMillis != 0 {
				t.Fatalf("rejected activation changed store: revision=%d activation=%d, want %d/0", snapshot.Revision, current.ActivationMillis, revision)
			}
			var response ErrorResponse
			if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
				t.Fatalf("decode activation rejection: %v", err)
			}
			if response.Code != ErrorCodeActivationRejected || !strings.Contains(response.Error, "gate: "+reconcile.ReasonStale) {
				t.Fatalf("activation rejection = %+v, want stale activation rejection", response)
			}
		})
	}
}

func TestBarrierConcurrentBindAndActivateIdentityCollisions(t *testing.T) {
	const nowMillis int64 = 1500
	card := activationCard()
	card.SliceCount = 32
	card.MemoryMiB = 1 << 20
	card.DeclaredFreeMiB = 1 << 20
	card.MeasuredFreeMiB = 1 << 20
	card.MeasuredUsedMiB = 0
	card.MeasuredAtMillis = 1000

	t.Run("conflicting binds choose one identity", func(t *testing.T) {
		source := &mutableCardSource{cards: []model.Card{card}}
		handler, store := newBarrierActiveHandler(t, source, nowMillis)
		reserved := doJSON(t, handler.Mux(), http.MethodPost, "/reserve", AdmitRequest{
			Pod:       protocol.Pod{ID: "pod-bind-collision", Slices: 1, MemoryMiB: 1024},
			CardID:    "card-a",
			Node:      "node-a",
			RequestID: "reserve-bind-collision",
		}, "owner-token")
		if reserved.Code != http.StatusOK {
			t.Fatalf("reserve status = %d body = %s", reserved.Code, reserved.Body.String())
		}
		var reservedResponse LeaseResponse
		if err := json.Unmarshal(reserved.Body.Bytes(), &reservedResponse); err != nil {
			t.Fatalf("decode reserve response: %v", err)
		}
		leaseID := reservedResponse.Lease.ID
		revision := store.Revision()

		results := runBarrierRequests(t, handler.Mux(), []barrierRequest{
			{method: http.MethodPost, path: "/bind", token: "owner-token", body: BindRequest{
				LeaseID: leaseID, PodUID: "pod-uid-bind-a", RequestID: "bind-a",
			}},
			{method: http.MethodPost, path: "/bind", token: "owner-token", body: BindRequest{
				LeaseID: leaseID, PodUID: "pod-uid-bind-b", RequestID: "bind-b",
			}},
		})
		winner := ""
		successes := 0
		conflicts := 0
		for _, result := range results {
			if result.err != nil {
				t.Fatalf("bind request %d failed: %v", result.index, result.err)
			}
			switch result.status {
			case http.StatusOK:
				var response LeaseResponse
				if err := json.Unmarshal(result.body, &response); err != nil {
					t.Fatalf("decode bind response: %v", err)
				}
				if response.Lease.PodUID == "" {
					t.Fatalf("bind response missing pod UID: %+v", response)
				}
				if winner != "" && response.Lease.PodUID != winner {
					t.Fatalf("bind winners disagree: %q and %q", winner, response.Lease.PodUID)
				}
				winner = response.Lease.PodUID
				successes++
			case http.StatusConflict:
				conflicts++
			default:
				t.Fatalf("bind request %d status = %d body = %s", result.index, result.status, result.body)
			}
		}
		if successes != 1 || conflicts != 1 || winner == "" {
			t.Fatalf("conflicting binds successes=%d conflicts=%d winner=%q, want 1/1", successes, conflicts, winner)
		}
		snapshot, err := store.Snapshot()
		if err != nil {
			t.Fatalf("snapshot store: %v", err)
		}
		checkFuzzLeaseInvariants(t, snapshot, card)
		current, ok := findFuzzLease(snapshot.Leases, leaseID)
		if !ok || current.PodUID != winner || current.State != model.LeasePending || snapshot.Revision != revision+1 {
			t.Fatalf("lease after conflicting binds = %+v revision=%d, want pod_uid %q pending revision %d", current, snapshot.Revision, winner, revision+1)
		}
		if _, hasEvidence := store.TerminalEvidenceFor(leaseID); hasEvidence {
			t.Fatalf("conflicting binds stored terminal evidence for %s", leaseID)
		}
	})

	t.Run("bind racing activate", func(t *testing.T) {
		source := &mutableCardSource{cards: []model.Card{card}}
		handler, store := newBarrierActiveHandler(t, source, nowMillis)
		for iteration := 0; iteration < 8; iteration++ {
			podID := "pod-bind-activate-" + string(rune('a'+iteration))
			reserved := doJSON(t, handler.Mux(), http.MethodPost, "/reserve", AdmitRequest{
				Pod:       protocol.Pod{ID: podID, Slices: 1, MemoryMiB: 1024},
				CardID:    "card-a",
				Node:      "node-a",
				RequestID: "reserve-" + podID,
			}, "owner-token")
			if reserved.Code != http.StatusOK {
				t.Fatalf("iteration %d reserve status = %d body = %s", iteration, reserved.Code, reserved.Body.String())
			}
			var reservedResponse LeaseResponse
			if err := json.Unmarshal(reserved.Body.Bytes(), &reservedResponse); err != nil {
				t.Fatalf("decode reserve response: %v", err)
			}
			leaseID := reservedResponse.Lease.ID
			revision := store.Revision()
			podUID := "pod-uid-bind-activate-" + string(rune('a'+iteration))

			results := runBarrierRequests(t, handler.Mux(), []barrierRequest{
				{method: http.MethodPost, path: "/bind", token: "owner-token", body: BindRequest{
					LeaseID: leaseID, PodUID: podUID, RequestID: "bind-" + podID,
				}},
				{method: http.MethodPost, path: "/activate", token: "owner-token", body: LeaseIDRequest{
					LeaseID: leaseID, RequestID: "activate-" + podID,
				}},
			})
			if results[0].err != nil || results[1].err != nil {
				t.Fatalf("iteration %d bind/activate errors: %v / %v", iteration, results[0].err, results[1].err)
			}
			if results[0].status != http.StatusOK {
				t.Fatalf("iteration %d bind status = %d body = %s", iteration, results[0].status, results[0].body)
			}
			activateStatus := results[1].status
			if activateStatus != http.StatusOK && activateStatus != http.StatusConflict {
				t.Fatalf("iteration %d activate status = %d body = %s", iteration, activateStatus, results[1].body)
			}
			var bindResponse LeaseResponse
			if err := json.Unmarshal(results[0].body, &bindResponse); err != nil {
				t.Fatalf("iteration %d decode bind response: %v", iteration, err)
			}
			if bindResponse.Lease.PodUID != podUID {
				t.Fatalf("iteration %d bind response pod UID = %q, want %q", iteration, bindResponse.Lease.PodUID, podUID)
			}
			snapshot, err := store.Snapshot()
			if err != nil {
				t.Fatalf("iteration %d snapshot: %v", iteration, err)
			}
			checkFuzzLeaseInvariants(t, snapshot, card)
			current, ok := findFuzzLease(snapshot.Leases, leaseID)
			if !ok {
				t.Fatalf("iteration %d lease %s missing", iteration, leaseID)
			}
			if current.PodUID != podUID {
				t.Fatalf("iteration %d persisted pod UID = %q, want %q", iteration, current.PodUID, podUID)
			}
			switch activateStatus {
			case http.StatusOK:
				var activateResponse LeaseResponse
				if err := json.Unmarshal(results[1].body, &activateResponse); err != nil {
					t.Fatalf("iteration %d decode activate response: %v", iteration, err)
				}
				if current.State != model.LeaseActive || current.ActivationMillis != nowMillis {
					t.Fatalf("iteration %d lease after accepted activate = %+v", iteration, current)
				}
				checkFuzzLeaseViewMatchesStored(t, activateResponse.Lease, current)
				if snapshot.Revision != revision+2 {
					t.Fatalf("iteration %d revision = %d, want %d", iteration, snapshot.Revision, revision+2)
				}
			case http.StatusConflict:
				if current.State != model.LeasePending || current.ActivationMillis != 0 {
					t.Fatalf("iteration %d lease after rejected activate = %+v", iteration, current)
				}
				if snapshot.Revision != revision+1 {
					t.Fatalf("iteration %d revision = %d, want %d", iteration, snapshot.Revision, revision+1)
				}
				var rejection ErrorResponse
				if err := json.Unmarshal(results[1].body, &rejection); err != nil {
					t.Fatalf("iteration %d decode activate rejection: %v", iteration, err)
				}
				if !strings.Contains(rejection.Error, "pod_uid") {
					t.Fatalf("iteration %d activate rejection = %+v, want pod_uid reason", iteration, rejection)
				}
			}
			if _, hasEvidence := store.TerminalEvidenceFor(leaseID); hasEvidence {
				t.Fatalf("iteration %d stored terminal evidence for %s", iteration, leaseID)
			}
		}
	})
}

func TestBarrierBackupRestoreVersusLiveWriter(t *testing.T) {
	t.Run("backup refused while live writer holds lock", func(t *testing.T) {
		directory := t.TempDir()
		journalPath := filepath.Join(directory, "leases.json")
		store, err := lease.OpenStore(journalPath)
		if err != nil {
			t.Fatalf("OpenStore: %v", err)
		}
		card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096}
		if _, err := store.Admit(
			model.Pod{ID: "pod-before-backup", Slices: 1, MemoryMiB: 1024},
			model.Placement{Node: "node-a", CardID: "card-a"}, card, 900,
		); err != nil {
			t.Fatalf("admit lease before backup: %v", err)
		}
		entered := make(chan struct{})
		release := make(chan struct{})
		writeDone := make(chan error, 1)
		go func() {
			_, _, err := store.ReserveWithOptions(
				model.Pod{ID: "pod-live-writer", Slices: 1, MemoryMiB: 1024},
				model.Placement{Node: "node-a", CardID: "card-a"},
				card, 1000,
				lease.CreateOptions{
					RequestID: "live-writer-request",
					CheckAt: func([]model.Lease, int64) error {
						close(entered)
						<-release
						return nil
					},
				},
			)
			writeDone <- err
		}()
		<-entered
		backupDirectory := filepath.Join(directory, "backup")
		backupErr := make(chan error, 1)
		go func() {
			_, err := CreateBackup(BackupOptions{JournalPath: journalPath, OutputDir: backupDirectory, NowMillis: 5000})
			backupErr <- err
		}()
		err = <-backupErr
		if !errors.Is(err, lease.ErrWriterBusy) {
			t.Fatalf("CreateBackup during live write error = %v, want ErrWriterBusy", err)
		}
		if _, statErr := os.Stat(filepath.Join(backupDirectory, BackupManifestName)); !os.IsNotExist(statErr) {
			t.Fatalf("refused backup wrote a manifest: %v", statErr)
		}
		close(release)
		if err := <-writeDone; err != nil {
			t.Fatalf("live writer failed: %v", err)
		}
		manifest, err := CreateBackup(BackupOptions{JournalPath: journalPath, OutputDir: backupDirectory, NowMillis: 5000})
		if err != nil {
			t.Fatalf("CreateBackup after live write: %v", err)
		}
		if manifest.JournalRevision != store.Revision() {
			t.Fatalf("backup revision = %d, want %d", manifest.JournalRevision, store.Revision())
		}
		if _, err := VerifyBackup(backupDirectory); err != nil {
			t.Fatalf("VerifyBackup: %v", err)
		}
		restoredPath := filepath.Join(directory, "restored", "leases.json")
		if _, err := RestoreBackup(RestoreOptions{InputDir: backupDirectory, JournalPath: restoredPath}); err != nil {
			t.Fatalf("RestoreBackup: %v", err)
		}
		restored, err := lease.OpenStore(restoredPath)
		if err != nil {
			t.Fatalf("open restored journal: %v", err)
		}
		if len(restored.Manager().List()) != 2 {
			t.Fatalf("restored leases = %+v, want two", restored.Manager().List())
		}
	})

	t.Run("live writer and fresh open fail while restore marker is pending", func(t *testing.T) {
		directory := t.TempDir()
		sourceJournal := filepath.Join(directory, "source", "leases.json")
		sourceStore, err := lease.OpenStore(sourceJournal)
		if err != nil {
			t.Fatalf("open source store: %v", err)
		}
		card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096}
		sourceLease, err := sourceStore.Admit(
			model.Pod{ID: "pod-backup", Slices: 1, MemoryMiB: 1024},
			model.Placement{Node: "node-a", CardID: "card-a"}, card, 1000,
		)
		if err != nil {
			t.Fatalf("admit source lease: %v", err)
		}
		backupDirectory := filepath.Join(directory, "backup")
		if _, err := CreateBackup(BackupOptions{JournalPath: sourceJournal, OutputDir: backupDirectory, NowMillis: 5000}); err != nil {
			t.Fatalf("CreateBackup: %v", err)
		}
		backupJournal, err := os.ReadFile(filepath.Join(backupDirectory, backupJournalName))
		if err != nil {
			t.Fatalf("read backup journal: %v", err)
		}

		targetJournal := filepath.Join(directory, "target", "leases.json")
		liveStore, err := lease.OpenStore(targetJournal)
		if err != nil {
			t.Fatalf("open target store: %v", err)
		}
		for index := 0; index < 3; index++ {
			if _, err := liveStore.Admit(
				model.Pod{ID: "pod-live-" + string(rune('a'+index)), Slices: 1, MemoryMiB: 512},
				model.Placement{Node: "node-a", CardID: "card-a"}, card, int64(1000+index),
			); err != nil {
				t.Fatalf("admit live lease %d: %v", index, err)
			}
		}
		liveRevision := liveStore.Revision()
		if liveRevision <= sourceStore.Revision() {
			t.Fatalf("target revision %d must exceed backup revision %d", liveRevision, sourceStore.Revision())
		}
		markerPath := lease.RestoreMarkerPath(targetJournal)
		restorePaused := make(chan struct{})
		releaseRestore := make(chan struct{})
		var releaseOnce sync.Once
		releaseRestoreFunction := func() {
			releaseOnce.Do(func() { close(releaseRestore) })
		}
		var hookOnce sync.Once
		previousRename := restoreRename
		defer func() { restoreRename = previousRename }()
		restoreRename = func(source, destination string) error {
			if destination == targetJournal {
				hookOnce.Do(func() { close(restorePaused) })
				<-releaseRestore
			}
			return os.Rename(source, destination)
		}
		defer releaseRestoreFunction()

		type restoreOutcome struct {
			manifest BackupManifest
			err      error
		}
		restoreDone := make(chan restoreOutcome, 1)
		go func() {
			manifest, err := RestoreBackup(RestoreOptions{
				InputDir: backupDirectory, JournalPath: targetJournal, Force: true,
			})
			restoreDone <- restoreOutcome{manifest: manifest, err: err}
		}()
		<-restorePaused
		if _, err := os.Stat(markerPath); err != nil {
			t.Fatalf("restore marker missing while restore paused: %v", err)
		}
		if _, err := lease.OpenStore(targetJournal); err == nil || !strings.Contains(err.Error(), "restore marker") {
			t.Fatalf("OpenStore during restore error = %v, want restore marker refusal", err)
		}
		writerDone := make(chan error, 1)
		go func() {
			_, err := liveStore.Admit(
				model.Pod{ID: "pod-live-during-restore", Slices: 1, MemoryMiB: 512},
				model.Placement{Node: "node-a", CardID: "card-a"}, card, 2000,
			)
			writerDone <- err
		}()
		releaseRestoreFunction()
		outcome := <-restoreDone
		if outcome.err != nil {
			t.Fatalf("RestoreBackup: %v", outcome.err)
		}
		if outcome.manifest.JournalRevision != sourceStore.Revision() {
			t.Fatalf("restored manifest revision = %d, want %d", outcome.manifest.JournalRevision, sourceStore.Revision())
		}
		if writerErr := <-writerDone; !errors.Is(writerErr, lease.ErrStaleRevision) {
			t.Fatalf("live writer during restore error = %v, want ErrStaleRevision", writerErr)
		}
		if _, err := os.Stat(markerPath); !os.IsNotExist(err) {
			t.Fatalf("restore marker survived successful restore: %v", err)
		}
		restoredBytes, err := os.ReadFile(targetJournal)
		if err != nil {
			t.Fatalf("read restored journal: %v", err)
		}
		if !bytes.Equal(restoredBytes, backupJournal) {
			t.Fatalf("restored journal bytes differ from backup")
		}
		reopened, err := lease.OpenStore(targetJournal)
		if err != nil {
			t.Fatalf("open restored target: %v", err)
		}
		restoredLease, ok := reopened.Manager().Get(sourceLease.ID)
		if !ok || restoredLease.State != model.LeaseActive || restoredLease.PodID != sourceLease.PodID {
			t.Fatalf("restored lease = %+v ok=%v, want %+v", restoredLease, ok, sourceLease)
		}
		if len(reopened.Manager().List()) != 1 {
			t.Fatalf("restored leases = %+v, want only the backup lease", reopened.Manager().List())
		}
	})
}
