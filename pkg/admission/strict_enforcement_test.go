package admission

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func seedActiveLeaseForRun(t *testing.T, store *lease.Store) string {
	t.Helper()
	card := model.Card{
		ID: "card-a", Node: "node-a", SliceCount: 2, MemoryMiB: 2048,
		DeclaredFreeMiB: 2048, MeasuredFreeMiB: 2048, MeasuredAtMillis: 1000,
	}
	created, err := store.Admit(
		model.Pod{ID: "pod-run", Slices: 1, MemoryMiB: 1024},
		model.Placement{Node: "node-a", CardID: "card-a"},
		card, 1000,
	)
	if err != nil {
		t.Fatal(err)
	}
	return created.ID
}

func runAdmissionOnce(t *testing.T, opts ServerOptions) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, opts) }()
	time.Sleep(100 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned %v after cancel, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not shut down within 5s")
	}
}

func TestRunTerminalEvidenceModeReclaimBehavior(t *testing.T) {
	for _, tc := range []struct {
		name     string
		require  bool
		want     model.LeaseState
		wantFlag bool
	}{
		{name: "legacy reclaim expires active", require: false, want: model.LeaseExpired, wantFlag: false},
		{name: "strict skips active reclaim", require: true, want: model.LeaseActive, wantFlag: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
			if err != nil {
				t.Fatal(err)
			}
			leaseID := seedActiveLeaseForRun(t, store)
			runAdmissionOnce(t, ServerOptions{
				Addr:                    "127.0.0.1:0",
				Store:                   store,
				Gate:                    reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 0},
				AllowRequestCards:       true,
				RequireTerminalEvidence: tc.require,
				IdleAfterMillis:         1000,
				Interval:                time.Hour,
				Now:                     func() int64 { return 100_000 },
			})
			if got := store.RequireTerminalEvidence(); got != tc.wantFlag {
				t.Fatalf("store RequireTerminalEvidence = %v, want %v", got, tc.wantFlag)
			}
			snap, err := store.Snapshot()
			if err != nil {
				t.Fatal(err)
			}
			for _, item := range snap.Leases {
				if item.ID == leaseID {
					if item.State != tc.want {
						t.Fatalf("lease state after Run maintenance = %q, want %q", item.State, tc.want)
					}
					return
				}
			}
			t.Fatalf("lease %q missing after Run maintenance", leaseID)
		})
	}
}

func TestServerOptionsAndHandlerStrictFlags(t *testing.T) {
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	opts := ServerOptions{
		Store:                   store,
		Gate:                    reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		AllowRequestCards:       true,
		RequireFreshActivation:  false,
		RequireActivationWindow: true,
		RequireTerminalEvidence: true,
		Interval:                time.Second,
	}
	if err := opts.validate(); err != nil {
		t.Fatalf("ServerOptions.validate: %v", err)
	}
	handler, err := NewHandler(Config{
		Store:                   store,
		Gate:                    opts.Gate,
		AllowRequestCards:       true,
		RequireActivationWindow: opts.RequireActivationWindow,
		RequireTerminalEvidence: opts.RequireTerminalEvidence,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !handler.requireActivationWindow || !handler.requireTerminalEvidence {
		t.Fatalf("handler strict flags activationWindow=%v terminalEvidence=%v, want both true",
			handler.requireActivationWindow, handler.requireTerminalEvidence)
	}
}

func TestActivationWindowEnforcement(t *testing.T) {
	for _, tc := range []struct {
		name       string
		require    bool
		wantStatus int
		wantCode   string
		wantState  model.LeaseState
	}{
		{name: "legacy activates after scheduled end", require: false, wantStatus: http.StatusOK, wantState: model.LeaseActive},
		{name: "strict rejects after scheduled end", require: true, wantStatus: http.StatusConflict, wantCode: ErrorCodeActivationWindowElapsed, wantState: model.LeasePending},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := int64(1000)
			store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
			if err != nil {
				t.Fatal(err)
			}
			handler, err := NewHandler(Config{
				Store:                   store,
				Gate:                    reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 0},
				AllowRequestCards:       true,
				RequireActivationWindow: tc.require,
				Now:                     func() int64 { return now },
			})
			if err != nil {
				t.Fatal(err)
			}
			rec := doJSON(t, handler.Mux(), http.MethodPost, "/reserve", AdmitRequest{
				Pod:                  protocol.Pod{ID: "pod-window", Slices: 1, MemoryMiB: 1024},
				Card:                 testCard(),
				ScheduledStartMillis: 1000,
				ScheduledEndMillis:   2000,
				RequestID:            "reserve-window",
			}, "")
			if rec.Code != http.StatusOK {
				t.Fatalf("reserve code = %d, body = %s", rec.Code, rec.Body.String())
			}
			var reserved LeaseResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &reserved); err != nil {
				t.Fatal(err)
			}
			revision := store.Revision()
			now = 3000
			rec = doJSON(t, handler.Mux(), http.MethodPost, "/activate", LeaseIDRequest{
				LeaseID: reserved.Lease.ID, RequestID: "activate-window",
			}, "")
			if rec.Code != tc.wantStatus {
				t.Fatalf("activate code = %d, want %d, body = %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if tc.wantCode != "" {
				body := decodeErrorResponse(t, rec.Body.Bytes())
				if body.Code != tc.wantCode {
					t.Fatalf("activate error body = %+v, want code %q", body, tc.wantCode)
				}
				if store.Revision() != revision {
					t.Fatalf("rejected activation changed revision: got %d want %d", store.Revision(), revision)
				}
			}
			snap, err := store.Snapshot()
			if err != nil {
				t.Fatal(err)
			}
			if len(snap.Leases) != 1 || snap.Leases[0].State != tc.wantState {
				t.Fatalf("leases after activate = %+v, want state %q", snap.Leases, tc.wantState)
			}
		})
	}
}

func TestRunKeepsStickyStrictPolicyAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetRequireTerminalEvidence(true); err != nil {
		t.Fatal(err)
	}
	leaseID := seedActiveLeaseForRun(t, store)
	reopened, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reopened.RequireTerminalEvidence() {
		t.Fatal("reopened store did not restore strict policy")
	}
	runAdmissionOnce(t, ServerOptions{
		Addr:                    "127.0.0.1:0",
		Store:                   reopened,
		Gate:                    reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 0},
		AllowRequestCards:       true,
		RequireTerminalEvidence: false,
		IdleAfterMillis:         1000,
		Interval:                time.Hour,
		Now:                     func() int64 { return 100_000 },
	})
	if !reopened.RequireTerminalEvidence() {
		t.Fatal("Run with default option downgraded sticky strict policy")
	}
	snap, err := reopened.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range snap.Leases {
		if item.ID == leaseID && item.State != model.LeaseActive {
			t.Fatalf("sticky strict maintenance expired active lease: %+v", item)
		}
	}
}
