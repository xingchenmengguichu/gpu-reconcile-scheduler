package admission

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

type recordingCardSource struct {
	mu    sync.Mutex
	cards []model.Card
	nows  []int64
}

func (s *recordingCardSource) Cards(now int64) ([]model.Card, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nows = append(s.nows, now)
	return append([]model.Card(nil), s.cards...), nil
}

func (s *recordingCardSource) nowSnapshot() []int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]int64(nil), s.nows...)
}

func (s *recordingCardSource) resetNowRecording() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nows = nil
}

type stepClock struct {
	now         atomic.Int64
	calls       atomic.Int64
	signalEntry atomic.Bool
	entry       chan struct{}
	entryOnce   sync.Once
}

func newStepClock(start int64) *stepClock {
	clock := &stepClock{entry: make(chan struct{})}
	clock.now.Store(start)
	return clock
}

func (c *stepClock) Now() int64 {
	value := c.now.Load()
	c.calls.Add(1)
	if c.signalEntry.CompareAndSwap(true, false) {
		c.entryOnce.Do(func() { close(c.entry) })
	}
	return value
}

// holdStoreWriterLock acquires the store writer lock in a goroutine and keeps
// it held until release is closed. The returned entered channel fires inside
// CheckAt, after the lock and reloaded lease state are held.
func holdStoreWriterLock(t *testing.T, store *lease.Store) (entered <-chan struct{}, release chan<- struct{}, done <-chan error) {
	t.Helper()
	enteredCh := make(chan struct{})
	releaseCh := make(chan struct{})
	doneCh := make(chan error, 1)
	otherCard := model.Card{ID: "card-holder", Node: "node-a", SliceCount: 4, MemoryMiB: 4096}
	go func() {
		_, _, err := store.ReserveWithOptions(
			model.Pod{ID: "pod-holder", Slices: 1, MemoryMiB: 1024},
			model.Placement{Node: "node-a", CardID: "card-holder"},
			otherCard, 1000,
			lease.CreateOptions{
				RequestID: "holder-request",
				CheckAt: func([]model.Lease, int64) error {
					close(enteredCh)
					<-releaseCh
					return nil
				},
			},
		)
		doneCh <- err
	}()
	return enteredCh, releaseCh, doneCh
}

func sendJSONAsync(handler http.Handler, method, path string, body any) (<-chan *httptest.ResponseRecorder, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	recCh := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		req := httptest.NewRequest(method, path, bytes.NewReader(data))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		recCh <- rec
	}()
	return recCh, nil
}

func TestActivateFreshnessRejectsStaleCommitClockAfterLockWait(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	source := &recordingCardSource{cards: []model.Card{activationCard()}}
	clock := newStepClock(1500)
	handler, err := NewHandler(Config{
		Store:                  store,
		Gate:                   reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		Cards:                  source,
		RequireFreshActivation: true,
		Now:                    clock.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	reserved := reserveForActivation(t, handler, "pod-commit-stale", "create-commit-stale")
	revisionBeforeLock := store.Revision()
	source.resetNowRecording()

	// Hold the writer lock, let the activate request sample entry time 1500,
	// then advance the clock to 3000 before releasing the lock. The card sample
	// at 1000 exceeds MaxAgeMillis at the actual commit time.
	lockEntered, releaseLock, lockDone := holdStoreWriterLock(t, store)
	<-lockEntered
	clock.signalEntry.Store(true)
	recCh, err := sendJSONAsync(handler.Mux(), http.MethodPost, "/activate", LeaseIDRequest{
		LeaseID: reserved.Lease.ID, RequestID: "activate-commit-stale",
	})
	if err != nil {
		t.Fatal(err)
	}
	<-clock.entry
	clock.now.Store(3000)
	close(releaseLock)
	if err := <-lockDone; err != nil {
		t.Fatalf("holder reserve: %v", err)
	}
	rec := <-recCh
	if rec.Code != http.StatusConflict {
		t.Fatalf("stale commit clock activate code = %d, body = %s, want 409", rec.Code, rec.Body.String())
	}
	body := decodeErrorResponse(t, rec.Body.Bytes())
	if body.Code != ErrorCodeActivationRejected || !strings.Contains(body.Error, "gate: "+reconcile.ReasonStale) {
		t.Fatalf("stale commit clock body = %+v, want activation_rejected stale", body)
	}
	if store.Revision() != revisionBeforeLock+1 {
		t.Fatalf("revision after rejected activation = %d, want %d", store.Revision(), revisionBeforeLock+1)
	}
	assertLeasePendingUnchanged(t, store, reserved.Lease.ID, revisionBeforeLock+1)
	reopened, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	current, ok := reopened.Manager().Get(reserved.Lease.ID)
	if !ok || current.State != model.LeasePending || current.ActivationMillis != 0 {
		t.Fatalf("persisted lease after rejected activation = %+v ok=%v, want pending", current, ok)
	}
	nows := source.nowSnapshot()
	if len(nows) == 0 || nows[len(nows)-1] != 3000 {
		t.Fatalf("activation card source clocks = %v, want last 3000", nows)
	}
}

func TestActivateCommitClockRejectsScheduledAndHardEndAfterLockWait(t *testing.T) {
	cases := []struct {
		name           string
		scheduledStart int64
		scheduledEnd   int64
		hardEnd        int64
		advanceTo      int64
	}{
		{name: "scheduled end", scheduledStart: 1500, scheduledEnd: 2000, advanceTo: 2000},
		{name: "hard end", hardEnd: 2500, advanceTo: 2500},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "leases.json")
			store, err := lease.OpenStore(path)
			if err != nil {
				t.Fatal(err)
			}
			clock := newStepClock(1500)
			handler, err := NewHandler(Config{
				Store:                   store,
				Gate:                    reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 0},
				AllowRequestCards:       true,
				RequireActivationWindow: true,
				Now:                     clock.Now,
			})
			if err != nil {
				t.Fatal(err)
			}
			rec := doJSON(t, handler.Mux(), http.MethodPost, "/reserve", AdmitRequest{
				Pod:                  protocol.Pod{ID: "pod-window-commit", Slices: 1, MemoryMiB: 1024},
				Card:                 testCard(),
				ScheduledStartMillis: tc.scheduledStart,
				ScheduledEndMillis:   tc.scheduledEnd,
				HardEndMillis:        tc.hardEnd,
				RequestID:            "reserve-window-commit",
			}, "")
			if rec.Code != http.StatusOK {
				t.Fatalf("reserve code = %d, body = %s", rec.Code, rec.Body.String())
			}
			var reserved LeaseResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &reserved); err != nil {
				t.Fatal(err)
			}
			revisionBeforeLock := store.Revision()
			lockEntered, releaseLock, lockDone := holdStoreWriterLock(t, store)
			<-lockEntered
			clock.signalEntry.Store(true)
			recCh, err := sendJSONAsync(handler.Mux(), http.MethodPost, "/activate", LeaseIDRequest{
				LeaseID: reserved.Lease.ID, RequestID: "activate-window-commit",
			})
			if err != nil {
				t.Fatal(err)
			}
			<-clock.entry
			clock.now.Store(tc.advanceTo)
			close(releaseLock)
			if err := <-lockDone; err != nil {
				t.Fatalf("holder reserve: %v", err)
			}
			rec = <-recCh
			if rec.Code != http.StatusConflict {
				t.Fatalf("window commit activate code = %d, body = %s, want 409", rec.Code, rec.Body.String())
			}
			body := decodeErrorResponse(t, rec.Body.Bytes())
			if body.Code != ErrorCodeActivationWindowElapsed {
				t.Fatalf("window commit body = %+v, want %s", body, ErrorCodeActivationWindowElapsed)
			}
			if store.Revision() != revisionBeforeLock+1 {
				t.Fatalf("revision after rejected activation = %d, want %d", store.Revision(), revisionBeforeLock+1)
			}
			assertLeasePendingUnchanged(t, store, reserved.Lease.ID, revisionBeforeLock+1)
			reopened, err := lease.OpenStore(path)
			if err != nil {
				t.Fatal(err)
			}
			current, ok := reopened.Manager().Get(reserved.Lease.ID)
			if !ok || current.State != model.LeasePending || current.ActivationMillis != 0 {
				t.Fatalf("persisted lease after rejected window activation = %+v ok=%v, want pending", current, ok)
			}
		})
	}
}

func TestActivateReplaySurvivesAdvancedClockWithoutResampling(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	source := &recordingCardSource{cards: []model.Card{activationCard()}}
	clock := newStepClock(1500)
	handler, err := NewHandler(Config{
		Store:                  store,
		Gate:                   reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		Cards:                  source,
		RequireFreshActivation: true,
		Now:                    clock.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	reserved := reserveForActivation(t, handler, "pod-commit-replay", "create-commit-replay")
	activate := LeaseIDRequest{LeaseID: reserved.Lease.ID, RequestID: "activate-commit-replay"}
	rec := doJSON(t, handler.Mux(), http.MethodPost, "/activate", activate, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("first activate code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var first LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &first); err != nil {
		t.Fatal(err)
	}
	revision := store.Revision()
	nowCalls := clock.calls.Load()
	source.resetNowRecording()
	clock.now.Store(5000)
	rec = doJSON(t, handler.Mux(), http.MethodPost, "/activate", activate, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("replay activate code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var replayed LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &replayed); err != nil {
		t.Fatal(err)
	}
	if !replayed.Replayed || replayed.Lease.State != string(model.LeaseActive) {
		t.Fatalf("replay response = %+v, want active replayed", replayed)
	}
	if replayed.Lease.ActivationMillis != first.Lease.ActivationMillis || replayed.Lease.ActivationMillis != 1500 {
		t.Fatalf("replay activation = %d, want original 1500", replayed.Lease.ActivationMillis)
	}
	if store.Revision() != revision {
		t.Fatalf("replay changed revision: got %d want %d", store.Revision(), revision)
	}
	if got := clock.calls.Load() - nowCalls; got != 1 {
		t.Fatalf("replay clock samples = %d, want 1 entry sample (no commit resample)", got)
	}
	if nows := source.nowSnapshot(); len(nows) != 0 {
		t.Fatalf("replay called card source at %v, want none", nows)
	}
}
