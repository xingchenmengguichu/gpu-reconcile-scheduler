package client

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

type responseLossMode int

const (
	responseLossAbortConnection responseLossMode = iota
	responseLossServiceUnavailable
)

type responseLossGateway struct {
	mu        sync.Mutex
	method    string
	path      string
	mode      responseLossMode
	remaining int
}

func (g *responseLossGateway) arm(method, path string, mode responseLossMode) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.method = method
	g.path = path
	g.mode = mode
	g.remaining = 1
}

func (g *responseLossGateway) consume(method, path string) (responseLossMode, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.remaining == 0 || g.method != method || g.path != path {
		return 0, false
	}
	g.remaining--
	return g.mode, true
}

func (g *responseLossGateway) restore() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.remaining++
}

func (g *responseLossGateway) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mode, lost := g.consume(r.Method, r.URL.Path)
		if !lost {
			next.ServeHTTP(w, r)
			return
		}
		recorder := httptest.NewRecorder()
		next.ServeHTTP(recorder, r)
		if recorder.Code < http.StatusOK || recorder.Code >= http.StatusMultipleChoices {
			g.restore()
			for key, values := range recorder.Header() {
				for _, value := range values {
					w.Header().Add(key, value)
				}
			}
			w.WriteHeader(recorder.Code)
			_, _ = w.Write(recorder.Body.Bytes())
			return
		}
		switch mode {
		case responseLossAbortConnection:
			panic(http.ErrAbortHandler)
		case responseLossServiceUnavailable:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"error":"injected post-commit service unavailable"}`)
		default:
			panic("admission client test: unknown response loss mode")
		}
	})
}

type responseLossCardSource struct {
	card model.Card
}

func (s responseLossCardSource) Cards(int64) ([]model.Card, error) {
	return []model.Card{s.card}, nil
}

func responseLossCard() model.Card {
	return model.Card{
		ID:               "card-a",
		Node:             "node-a",
		Form:             model.FormTimeSlice,
		SliceCount:       2,
		UsedSlices:       0,
		MemoryMiB:        2048,
		DeclaredFreeMiB:  2048,
		MeasuredFreeMiB:  2048,
		MeasuredUsedMiB:  0,
		MeasuredAtMillis: 1000,
	}
}

type responseLossAdmission struct {
	store    *lease.Store
	server   *httptest.Server
	owner    *Client
	observer *Client
	gateway  *responseLossGateway
	close    func()
}

func startResponseLossAdmission(t *testing.T, journalPath string, now *int64, gateway *responseLossGateway) *responseLossAdmission {
	t.Helper()
	store, err := lease.OpenStore(journalPath)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	handler, err := admission.NewActiveHandler(admission.Config{
		Store: store,
		Gate:  reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		Cards: responseLossCardSource{card: responseLossCard()},
		Callers: []admission.Caller{
			{Name: "owner", Token: "owner-token"},
			{Name: "observer", Token: "observer-token", EvidenceObserver: true},
		},
		EvidenceMaxAgeMillis: 1000,
		Now:                  func() int64 { return *now },
	})
	if err != nil {
		t.Fatalf("NewActiveHandler: %v", err)
	}
	var handlerToServe http.Handler = handler.Mux()
	if gateway != nil {
		handlerToServe = gateway.wrap(handlerToServe)
	}
	server := httptest.NewServer(handlerToServe)
	owner, err := New(server.URL, "owner-token")
	if err != nil {
		t.Fatalf("owner client: %v", err)
	}
	observer, err := New(server.URL, "observer-token")
	if err != nil {
		t.Fatalf("observer client: %v", err)
	}
	var closeOnce sync.Once
	closeServer := func() {
		closeOnce.Do(server.Close)
	}
	t.Cleanup(closeServer)
	return &responseLossAdmission{
		store:    store,
		server:   server,
		owner:    owner,
		observer: observer,
		gateway:  gateway,
		close:    closeServer,
	}
}

func responseLossRequest(requestID string) admission.AdmitRequest {
	return admission.AdmitRequest{
		Pod:       protocol.Pod{ID: "default/pod-loss", Slices: 2, MemoryMiB: 2048},
		CardID:    "card-a",
		Node:      "node-a",
		RequestID: requestID,
	}
}

func responseLossEvidence(leaseID, podUID string, observedAt int64) lease.TerminalEvidence {
	return lease.TerminalEvidence{
		PodGone:                true,
		DeviceReleased:         true,
		ObservedAtMillis:       observedAt,
		PodGoneAtMillis:        observedAt,
		DeviceReleasedAtMillis: observedAt,
		LeaseID:                leaseID,
		PodUID:                 podUID,
		CardID:                 "card-a",
		Node:                   "node-a",
	}
}

func activeLeaseForResponseLoss(t *testing.T, fixture *responseLossAdmission, requestID, podUID string) string {
	t.Helper()
	ctx := context.Background()
	reserved, err := fixture.owner.Reserve(ctx, responseLossRequest(requestID))
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	bound, err := fixture.owner.BindWithRequestID(ctx, admission.BindRequest{
		LeaseID: reserved.Lease.ID, PodUID: podUID, RequestID: requestID + "-bind",
	})
	if err != nil {
		t.Fatalf("BindWithRequestID: %v", err)
	}
	if bound.Lease.PodUID != podUID {
		t.Fatalf("bound lease = %+v, want pod UID %q", bound.Lease, podUID)
	}
	activated, err := fixture.owner.ActivateWithRequestID(ctx, reserved.Lease.ID, requestID+"-activate")
	if err != nil {
		t.Fatalf("ActivateWithRequestID: %v", err)
	}
	if activated.Lease.State != string(model.LeaseActive) {
		t.Fatalf("activated lease = %+v, want active", activated.Lease)
	}
	return reserved.Lease.ID
}

func assertResponseLossError(t *testing.T, mode responseLossMode, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("request after committed response loss succeeded, want client error")
	}
	var apiErr *APIError
	switch mode {
	case responseLossAbortConnection:
		if errors.As(err, &apiErr) {
			t.Fatalf("connection abort error = %v, want transport error not APIError", err)
		}
	case responseLossServiceUnavailable:
		if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("service unavailable error = %v, want 503 APIError", err)
		}
	}
}

func assertReturnedCapacity(t *testing.T, fixture *responseLossAdmission) {
	t.Helper()
	leases := fixture.store.Manager().List()
	live, terminal := 0, 0
	for _, record := range leases {
		switch record.State {
		case model.LeasePending, model.LeaseActive:
			live++
		case model.LeaseReleased, model.LeaseExpired, model.LeaseFailed:
			terminal++
		}
	}
	if live != 0 || terminal != 1 || len(leases) != 1 {
		t.Fatalf("leases = %+v (live=%d terminal=%d), want one terminal lease", leases, live, terminal)
	}
	effective := lease.EffectiveCard(responseLossCard(), leases)
	if effective.UsedSlices != 0 || effective.MeasuredFreeMiB != 2048 || effective.DeclaredFreeMiB != 2048 {
		t.Fatalf("effective card = %+v, want full capacity returned once", effective)
	}
}

func TestClientRetriesAfterCommittedHTTPResponseLoss(t *testing.T) {
	modes := []struct {
		name string
		mode responseLossMode
	}{
		{name: "aborted connection", mode: responseLossAbortConnection},
		{name: "service unavailable", mode: responseLossServiceUnavailable},
	}
	operations := []string{"reserve", "bind", "activate", "complete", "abort"}
	for _, modeCase := range modes {
		modeCase := modeCase
		for _, operation := range operations {
			operation := operation
			t.Run(modeCase.name+"/"+operation, func(t *testing.T) {
				now := int64(1500)
				gateway := &responseLossGateway{}
				fixture := startResponseLossAdmission(t, filepath.Join(t.TempDir(), "leases.json"), &now, gateway)
				ctx := context.Background()
				const podUID = "pod-uid-response-loss"
				request := responseLossRequest("reserve-" + operation)
				var (
					leaseID        string
					revisionBefore uint64
					run            func() (admission.LeaseResponse, error)
					retry          func() (admission.LeaseResponse, error)
				)
				switch operation {
				case "reserve":
					revisionBefore = fixture.store.Revision()
					run = func() (admission.LeaseResponse, error) { return fixture.owner.Reserve(ctx, request) }
					retry = run
				case "bind":
					reserved, err := fixture.owner.Reserve(ctx, request)
					if err != nil {
						t.Fatalf("Reserve: %v", err)
					}
					leaseID = reserved.Lease.ID
					revisionBefore = fixture.store.Revision()
					bindRequest := admission.BindRequest{
						LeaseID: leaseID, PodUID: podUID, RequestID: "bind-" + operation,
					}
					run = func() (admission.LeaseResponse, error) {
						return fixture.owner.BindWithRequestID(ctx, bindRequest)
					}
					retry = run
				case "activate":
					reserved, err := fixture.owner.Reserve(ctx, request)
					if err != nil {
						t.Fatalf("Reserve: %v", err)
					}
					leaseID = reserved.Lease.ID
					if _, err := fixture.owner.BindWithRequestID(ctx, admission.BindRequest{
						LeaseID: leaseID, PodUID: podUID, RequestID: "bind-" + operation,
					}); err != nil {
						t.Fatalf("BindWithRequestID: %v", err)
					}
					revisionBefore = fixture.store.Revision()
					run = func() (admission.LeaseResponse, error) {
						return fixture.owner.ActivateWithRequestID(ctx, leaseID, "activate-"+operation)
					}
					retry = run
				case "complete", "abort":
					leaseID = activeLeaseForResponseLoss(t, fixture, request.RequestID+"-setup", podUID)
					revisionBefore = fixture.store.Revision()
					evidence := responseLossEvidence(leaseID, podUID, now)
					requestID := "finalize-" + operation
					if operation == "complete" {
						run = func() (admission.LeaseResponse, error) {
							return fixture.observer.CompleteWithEvidence(ctx, leaseID, requestID, evidence)
						}
					} else {
						run = func() (admission.LeaseResponse, error) {
							return fixture.observer.AbortWithEvidence(ctx, leaseID, requestID, evidence)
						}
					}
					retry = run
				}

				gateway.arm(http.MethodPost, "/"+operation, modeCase.mode)
				if _, err := run(); err != nil {
					assertResponseLossError(t, modeCase.mode, err)
				} else {
					t.Fatal("first request succeeded despite injected response loss")
				}
				if fixture.store.Revision() != revisionBefore+1 {
					t.Fatalf("revision after committed response loss = %d, want %d", fixture.store.Revision(), revisionBefore+1)
				}
				leases := fixture.store.Manager().List()
				if operation == "reserve" && (len(leases) != 1 || leases[0].State != model.LeasePending || leases[0].RequestID != request.RequestID) {
					t.Fatalf("leases after reserve response loss = %+v, want committed pending lease", leases)
				}
				switch operation {
				case "bind":
					if record, ok := fixture.store.Manager().Get(leaseID); !ok || record.State != model.LeasePending || record.PodUID != podUID {
						t.Fatalf("lease after bind response loss = %+v ok=%v, want bound pending", record, ok)
					}
				case "activate":
					if record, ok := fixture.store.Manager().Get(leaseID); !ok || record.State != model.LeaseActive {
						t.Fatalf("lease after activate response loss = %+v ok=%v, want active", record, ok)
					}
				case "complete", "abort":
					wantState := model.LeaseReleased
					if operation == "abort" {
						wantState = model.LeaseFailed
					}
					if record, ok := fixture.store.Manager().Get(leaseID); !ok || record.State != wantState {
						t.Fatalf("lease after %s response loss = %+v ok=%v, want %s", operation, record, ok, wantState)
					}
					if _, ok := fixture.store.TerminalEvidenceFor(leaseID); !ok {
						t.Fatalf("lease %q has no persisted evidence after %s response loss", leaseID, operation)
					}
				}

				replayed, err := retry()
				if err != nil {
					t.Fatalf("retry after committed response loss: %v", err)
				}
				if !replayed.Replayed {
					t.Fatalf("retry response = %+v, want replay", replayed)
				}
				if leaseID == "" {
					leaseID = replayed.Lease.ID
				} else if replayed.Lease.ID != leaseID {
					t.Fatalf("replayed lease ID = %q, want %q", replayed.Lease.ID, leaseID)
				}
				if fixture.store.Revision() != revisionBefore+1 {
					t.Fatalf("revision after replay = %d, want %d", fixture.store.Revision(), revisionBefore+1)
				}
				live, terminal := 0, 0
				for _, record := range fixture.store.Manager().List() {
					switch record.State {
					case model.LeasePending, model.LeaseActive:
						live++
					case model.LeaseReleased, model.LeaseExpired, model.LeaseFailed:
						terminal++
					}
				}
				switch operation {
				case "reserve", "bind", "activate":
					if live != 1 || terminal != 0 {
						t.Fatalf("lease counts after %s replay live=%d terminal=%d, want one live lease", operation, live, terminal)
					}
				case "complete", "abort":
					if live != 0 || terminal != 1 {
						t.Fatalf("lease counts after %s replay live=%d terminal=%d, want one terminal lease", operation, live, terminal)
					}
					assertReturnedCapacity(t, fixture)
				}

				status, err := fixture.owner.Status(ctx)
				if err != nil {
					t.Fatalf("Status: %v", err)
				}
				if operation == "complete" || operation == "abort" {
					if status.Live != 0 || status.Terminal != 1 || len(status.Leases) != 1 {
						t.Fatalf("status after %s replay = %+v, want one terminal lease", operation, status)
					}
				} else if status.Live != 1 || status.Terminal != 0 || len(status.Leases) != 1 {
					t.Fatalf("status after %s replay = %+v, want one live lease", operation, status)
				}
			})
		}
	}
}

func TestCommittedResponseLossRetryConflictIsDeterministic(t *testing.T) {
	t.Run("reserve changed payload", func(t *testing.T) {
		now := int64(1500)
		gateway := &responseLossGateway{}
		fixture := startResponseLossAdmission(t, filepath.Join(t.TempDir(), "leases.json"), &now, gateway)
		ctx := context.Background()
		request := responseLossRequest("reserve-conflict-loss")
		gateway.arm(http.MethodPost, "/reserve", responseLossAbortConnection)
		if _, err := fixture.owner.Reserve(ctx, request); err == nil {
			t.Fatal("reserve succeeded despite aborted connection")
		}
		revision := fixture.store.Revision()
		committed := fixture.store.Manager().List()
		if len(committed) != 1 || committed[0].State != model.LeasePending {
			t.Fatalf("leases after committed reserve loss = %+v, want one pending lease", committed)
		}
		changed := request
		changed.Pod.MemoryMiB = 1024
		_, err := fixture.owner.Reserve(ctx, changed)
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusConflict {
			t.Fatalf("changed reserve retry error = %v, want 409 APIError", err)
		}
		if fixture.store.Revision() != revision {
			t.Fatalf("conflicting reserve retry changed revision to %d, want %d", fixture.store.Revision(), revision)
		}
		replayed, err := fixture.owner.Reserve(ctx, request)
		if err != nil || !replayed.Replayed || replayed.Lease.ID != committed[0].ID {
			t.Fatalf("original reserve replay = %+v err=%v, want replayed lease %q", replayed, err, committed[0].ID)
		}
		if fixture.store.Revision() != revision {
			t.Fatalf("original reserve replay changed revision to %d, want %d", fixture.store.Revision(), revision)
		}
		live, terminal := 0, 0
		for _, record := range fixture.store.Manager().List() {
			switch record.State {
			case model.LeasePending, model.LeaseActive:
				live++
			case model.LeaseReleased, model.LeaseExpired, model.LeaseFailed:
				terminal++
			}
		}
		if live != 1 || terminal != 0 {
			t.Fatalf("lease counts after reserve conflict live=%d terminal=%d, want 1/0", live, terminal)
		}
	})

	t.Run("bind changed identity", func(t *testing.T) {
		now := int64(1500)
		gateway := &responseLossGateway{}
		fixture := startResponseLossAdmission(t, filepath.Join(t.TempDir(), "leases.json"), &now, gateway)
		ctx := context.Background()
		request := responseLossRequest("reserve-bind-conflict-loss")
		reserved, err := fixture.owner.Reserve(ctx, request)
		if err != nil {
			t.Fatalf("Reserve: %v", err)
		}
		bindRequest := admission.BindRequest{
			LeaseID: reserved.Lease.ID, PodUID: "pod-uid-original", RequestID: "bind-conflict-loss",
		}
		gateway.arm(http.MethodPost, "/bind", responseLossAbortConnection)
		if _, err := fixture.owner.BindWithRequestID(ctx, bindRequest); err == nil {
			t.Fatal("bind succeeded despite aborted connection")
		}
		revision := fixture.store.Revision()
		changed := bindRequest
		changed.PodUID = "pod-uid-other"
		_, err = fixture.owner.BindWithRequestID(ctx, changed)
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusConflict {
			t.Fatalf("changed bind retry error = %v, want 409 APIError", err)
		}
		if fixture.store.Revision() != revision {
			t.Fatalf("conflicting bind retry changed revision to %d, want %d", fixture.store.Revision(), revision)
		}
		record, ok := fixture.store.Manager().Get(reserved.Lease.ID)
		if !ok || record.State != model.LeasePending || record.PodUID != bindRequest.PodUID {
			t.Fatalf("lease after conflicting bind retry = %+v ok=%v, want pending bound to %q", record, ok, bindRequest.PodUID)
		}
		replayed, err := fixture.owner.BindWithRequestID(ctx, bindRequest)
		if err != nil || !replayed.Replayed || replayed.Lease.PodUID != bindRequest.PodUID {
			t.Fatalf("original bind replay = %+v err=%v, want replayed bound lease", replayed, err)
		}
		if fixture.store.Revision() != revision {
			t.Fatalf("original bind replay changed revision to %d, want %d", fixture.store.Revision(), revision)
		}
	})
}

func TestClientRetriesAfterAdmissionRestartFollowingCommittedResponseLoss(t *testing.T) {
	const podUID = "pod-uid-restart-response-loss"
	t.Run("reserve aborted connection", func(t *testing.T) {
		now := int64(1500)
		journalPath := filepath.Join(t.TempDir(), "leases.json")
		gateway := &responseLossGateway{}
		first := startResponseLossAdmission(t, journalPath, &now, gateway)
		request := responseLossRequest("reserve-restart-loss")
		gateway.arm(http.MethodPost, "/reserve", responseLossAbortConnection)
		if _, err := first.owner.Reserve(context.Background(), request); err == nil {
			t.Fatal("reserve succeeded despite aborted connection")
		}
		if leases := first.store.Manager().List(); len(leases) != 1 || leases[0].State != model.LeasePending || leases[0].RequestID != request.RequestID {
			t.Fatalf("leases after aborted reserve = %+v, want one committed pending lease", leases)
		}
		first.close()

		reopened := startResponseLossAdmission(t, journalPath, &now, nil)
		revision := reopened.store.Revision()
		response, err := reopened.owner.Reserve(context.Background(), request)
		if err != nil {
			t.Fatalf("reserve replay after restart: %v", err)
		}
		if !response.Replayed || response.Lease.State != string(model.LeasePending) {
			t.Fatalf("replay after restart = %+v, want replayed pending lease", response)
		}
		if reopened.store.Revision() != revision {
			t.Fatalf("replay after restart changed revision to %d, want %d", reopened.store.Revision(), revision)
		}
		leases := reopened.store.Manager().List()
		if len(leases) != 1 || leases[0].ID != response.Lease.ID {
			t.Fatalf("leases after restart replay = %+v, want one lease %q", leases, response.Lease.ID)
		}
	})

	t.Run("complete service unavailable", func(t *testing.T) {
		now := int64(1500)
		journalPath := filepath.Join(t.TempDir(), "leases.json")
		gateway := &responseLossGateway{}
		first := startResponseLossAdmission(t, journalPath, &now, gateway)
		ctx := context.Background()
		leaseID := activeLeaseForResponseLoss(t, first, "complete-restart-loss-setup", podUID)
		evidence := responseLossEvidence(leaseID, podUID, now)
		gateway.arm(http.MethodPost, "/complete", responseLossServiceUnavailable)
		if _, err := first.observer.CompleteWithEvidence(ctx, leaseID, "complete-restart-loss", evidence); err == nil {
			t.Fatal("complete succeeded despite injected service unavailable")
		}
		record, ok := first.store.Manager().Get(leaseID)
		if !ok || record.State != model.LeaseReleased {
			t.Fatalf("lease after failed complete response = %+v ok=%v, want released", record, ok)
		}
		if _, ok := first.store.TerminalEvidenceFor(leaseID); !ok {
			t.Fatal("released lease lost persisted evidence")
		}
		first.close()

		reopened := startResponseLossAdmission(t, journalPath, &now, nil)
		revision := reopened.store.Revision()
		assertReturnedCapacity(t, reopened)
		response, err := reopened.observer.CompleteWithEvidence(ctx, leaseID, "complete-restart-loss", evidence)
		if err != nil {
			t.Fatalf("complete replay after restart: %v", err)
		}
		if !response.Replayed || response.Lease.ID != leaseID || response.Lease.State != string(model.LeaseReleased) {
			t.Fatalf("complete replay after restart = %+v, want replayed released lease", response)
		}
		if reopened.store.Revision() != revision {
			t.Fatalf("complete replay after restart changed revision to %d, want %d", reopened.store.Revision(), revision)
		}
		stored, ok := reopened.store.TerminalEvidenceFor(leaseID)
		if !ok || stored.ObservedBy != "observer" || stored.PodGoneAtMillis != now || stored.DeviceReleasedAtMillis != now {
			t.Fatalf("restarted terminal evidence = %+v ok=%v, want observer evidence at %d", stored, ok, now)
		}
		assertReturnedCapacity(t, reopened)
	})
}
