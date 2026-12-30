package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/leaseagent"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

type observerCardSource struct {
	cards []model.Card
}

func (s observerCardSource) Cards(int64) ([]model.Card, error) {
	return append([]model.Card(nil), s.cards...), nil
}

type observerLoopbackFixture struct {
	server   *httptest.Server
	store    *lease.Store
	owner    *admissionclient.Client
	observer *admissionclient.Client
	reader   *admissionclient.Client
	clock    *int64
}

func newObserverLoopbackFixture(t *testing.T) *observerLoopbackFixture {
	t.Helper()
	clock := int64(1500)
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	card := model.Card{
		ID: "card-a", Node: "node-a", Form: model.FormTimeSlice,
		SliceCount: 4, MemoryMiB: 4096,
		DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096, MeasuredUsedMiB: 0,
		MeasuredSliceKnown: true, MeasuredUsedSlices: 0,
		MeasuredAtMillis: 1500,
	}
	handler, err := admission.NewActiveHandler(admission.Config{
		Store: store,
		Gate:  reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		Cards: observerCardSource{cards: []model.Card{card}},
		Callers: []admission.Caller{
			{Name: "owner", Token: "owner-token"},
			{Name: "observer", Token: "observer-token", EvidenceObserver: true},
			{Name: "reader", Token: "reader-token", ReadOnly: true},
		},
		EvidenceMaxAgeMillis: 1000,
		Now:                  func() int64 { return clock },
	})
	if err != nil {
		t.Fatalf("NewActiveHandler: %v", err)
	}
	server := httptest.NewServer(handler.Mux())
	t.Cleanup(server.Close)
	owner, err := admissionclient.New(server.URL, "owner-token")
	if err != nil {
		t.Fatal(err)
	}
	observerClient, err := admissionclient.New(server.URL, "observer-token")
	if err != nil {
		t.Fatal(err)
	}
	reader, err := admissionclient.New(server.URL, "reader-token")
	if err != nil {
		t.Fatal(err)
	}
	return &observerLoopbackFixture{
		server:   server,
		store:    store,
		owner:    owner,
		observer: observerClient,
		reader:   reader,
		clock:    &clock,
	}
}

func TestObserverLoopbackAdmissionHTTPCapacityReturnedOnce(t *testing.T) {
	ctx := context.Background()
	fixture := newObserverLoopbackFixture(t)

	reserved, err := fixture.owner.Reserve(ctx, admission.AdmitRequest{
		Pod:    protocol.Pod{ID: "default/pod-a", PodUID: "uid-a", Slices: 4, MemoryMiB: 4096},
		CardID: "card-a", Node: "node-a", RequestID: "reserve-a",
	})
	if err != nil {
		t.Fatalf("owner Reserve: %v", err)
	}
	leaseID := reserved.Lease.ID
	activated, err := fixture.owner.ActivateWithRequestID(ctx, leaseID, "activate-a")
	if err != nil {
		t.Fatalf("owner Activate: %v", err)
	}
	if activated.Lease.State != string(model.LeaseActive) || activated.Lease.PodUID != "uid-a" {
		t.Fatalf("activated lease = %+v", activated.Lease)
	}

	*fixture.clock = 2000
	evidence := lease.TerminalEvidence{
		PodGone: true, DeviceReleased: true,
		ObservedAtMillis: 2000, PodGoneAtMillis: 2000, DeviceReleasedAtMillis: 2000,
		LeaseID: leaseID, PodUID: "uid-a", CardID: "card-a", Node: "node-a",
	}
	_, err = fixture.owner.CompleteWithEvidence(ctx, leaseID, "complete-owner", evidence)
	var apiError *admissionclient.APIError
	if !errors.As(err, &apiError) || apiError.StatusCode != http.StatusForbidden ||
		!strings.Contains(apiError.Message, "evidence observer") {
		t.Fatalf("owner CompleteWithEvidence error = %v, want 403 evidence observer", err)
	}
	current, ok := fixture.store.Manager().Get(leaseID)
	if !ok || current.State != model.LeaseActive {
		t.Fatalf("owner self-attestation changed lease = %+v ok=%v", current, ok)
	}
	if _, ok := fixture.store.TerminalEvidenceFor(leaseID); ok {
		t.Fatal("owner self-attestation persisted terminal evidence")
	}

	if _, err := fixture.observer.Status(ctx); !isForbiddenAdmissionError(err) {
		t.Fatalf("observer Status error = %v, want 403", err)
	}
	if _, err := fixture.observer.LiveLeases(ctx, ""); !isForbiddenAdmissionError(err) {
		t.Fatalf("observer LiveLeases error = %v, want 403", err)
	}
	if _, err := fixture.observer.HeartbeatWithRequestID(ctx, leaseID, "observer-heartbeat"); !isForbiddenAdmissionError(err) {
		t.Fatalf("observer Heartbeat error = %v, want 403", err)
	}
	if _, err := fixture.observer.Reserve(ctx, admission.AdmitRequest{
		Pod:    protocol.Pod{ID: "default/pod-observer", PodUID: "uid-observer", Slices: 1, MemoryMiB: 1024},
		CardID: "card-a", Node: "node-a", RequestID: "observer-reserve",
	}); !isForbiddenAdmissionError(err) {
		t.Fatalf("observer Reserve error = %v, want 403", err)
	}
	if _, err := fixture.reader.CompleteWithEvidence(ctx, leaseID, "reader-complete", evidence); !isForbiddenAdmissionError(err) {
		t.Fatalf("reader CompleteWithEvidence error = %v, want 403", err)
	}
	liveLeases, err := fixture.reader.LiveLeases(ctx, "")
	if err != nil || len(liveLeases) != 1 || liveLeases[0].ID != leaseID {
		t.Fatalf("reader LiveLeases = %+v err=%v, want lease %q", liveLeases, err, leaseID)
	}

	releases := newFakeDeviceReleaseProbe()
	agent, err := leaseagent.New(leaseagent.Policy{
		RequireTerminalEvidence: true,
		MissingGraceMillis:      500,
	})
	if err != nil {
		t.Fatal(err)
	}
	observer := newObserverReconciler(fixture.observer, fixture.reader, releases, agent, metrics.New())
	pod := leaseagent.PodObservation{
		Namespace: "default", Name: "pod-a", UID: "uid-a", NodeName: "node-a",
		Phase:       leaseagent.PodSucceeded,
		LeaseID:     leaseID,
		LeaseCardID: "card-a",
		LeaseNode:   "node-a",
	}

	// Without an independent release observation the observer sends nothing and
	// the active lease keeps its capacity committed.
	if err := observer.Reconcile(ctx, []leaseagent.PodObservation{pod}, *fixture.clock); err != nil {
		t.Fatal(err)
	}
	current, ok = fixture.store.Manager().Get(leaseID)
	if !ok || current.State != model.LeaseActive {
		t.Fatalf("lease without release evidence = %+v ok=%v, want active", current, ok)
	}
	if _, err := fixture.owner.Reserve(ctx, admission.AdmitRequest{
		Pod:    protocol.Pod{ID: "default/pod-blocked", PodUID: "uid-blocked", Slices: 4, MemoryMiB: 4096},
		CardID: "card-a", Node: "node-a", RequestID: "reserve-blocked",
	}); !isConflictAdmissionError(err) {
		t.Fatalf("reserve while release unconfirmed error = %v, want 409", err)
	}

	// A release sample observed before the terminal Pod observation cannot be
	// used as ordered evidence.
	releases.set("card-a", "node-a", 1900, true)
	if err := observer.Reconcile(ctx, []leaseagent.PodObservation{pod}, *fixture.clock); err != nil {
		t.Fatal(err)
	}
	current, ok = fixture.store.Manager().Get(leaseID)
	if !ok || current.State != model.LeaseActive {
		t.Fatalf("lease after pre-pod-gone sample = %+v ok=%v, want active", current, ok)
	}

	releases.set("card-a", "node-a", 2000, true)
	unavailableAgent, err := leaseagent.New(leaseagent.Policy{RequireTerminalEvidence: true})
	if err != nil {
		t.Fatal(err)
	}
	unavailable := newObserverReconciler(failingEvidenceClient{}, fixture.reader, releases, unavailableAgent, metrics.New())
	if err := unavailable.Reconcile(ctx, []leaseagent.PodObservation{pod}, *fixture.clock); err != nil {
		t.Fatal(err)
	}
	current, ok = fixture.store.Manager().Get(leaseID)
	if !ok || current.State != model.LeaseActive {
		t.Fatalf("lease while observer unavailable = %+v ok=%v, want active", current, ok)
	}

	if err := observer.Reconcile(ctx, []leaseagent.PodObservation{pod}, *fixture.clock); err != nil {
		t.Fatal(err)
	}
	completed, ok := fixture.store.Manager().Get(leaseID)
	if !ok || completed.State != model.LeaseReleased || completed.EndMillis != *fixture.clock {
		t.Fatalf("observer completed lease = %+v ok=%v", completed, ok)
	}
	stored, ok := fixture.store.TerminalEvidenceFor(leaseID)
	if !ok || stored.ObservedBy != "observer" || stored.LeaseID != leaseID ||
		stored.PodUID != "uid-a" || stored.CardID != "card-a" || stored.Node != "node-a" ||
		!stored.PodGone || !stored.DeviceReleased || stored.ObservedAtMillis != 2000 ||
		stored.PodGoneAtMillis != 2000 || stored.DeviceReleasedAtMillis != 2000 {
		t.Fatalf("stored terminal evidence = %+v ok=%v", stored, ok)
	}
	if completed.LastTransitionRequestID == "" {
		t.Fatal("completed lease has no transition request id")
	}

	revision := fixture.store.Revision()
	var replayed admission.LeaseResponse
	replayed, err = fixture.observer.CompleteWithEvidence(ctx, leaseID, completed.LastTransitionRequestID, stored)
	if err != nil {
		t.Fatalf("observer replay complete: %v", err)
	}
	if !replayed.Replayed || fixture.store.Revision() != revision {
		t.Fatalf("observer replay = %+v revision=%d want replayed revision %d", replayed, fixture.store.Revision(), revision)
	}
	if _, err := fixture.observer.CompleteWithEvidence(ctx, leaseID, "complete-duplicate", stored); !isConflictAdmissionError(err) {
		t.Fatalf("duplicate complete error = %v, want 409", err)
	}
	if fixture.store.Revision() != revision {
		t.Fatalf("duplicate complete changed revision to %d, want %d", fixture.store.Revision(), revision)
	}

	if err := observer.Reconcile(ctx, []leaseagent.PodObservation{pod}, *fixture.clock); err != nil {
		t.Fatal(err)
	}
	if fixture.store.Revision() != revision {
		t.Fatalf("repeated observer reconcile changed revision to %d, want %d", fixture.store.Revision(), revision)
	}

	// Capacity is returned once: one replacement lease fits, a second does not.
	if _, err := fixture.owner.Reserve(ctx, admission.AdmitRequest{
		Pod:    protocol.Pod{ID: "default/pod-b", PodUID: "uid-b", Slices: 4, MemoryMiB: 4096},
		CardID: "card-a", Node: "node-a", RequestID: "reserve-b",
	}); err != nil {
		t.Fatalf("reserve after release: %v", err)
	}
	if _, err := fixture.owner.Reserve(ctx, admission.AdmitRequest{
		Pod:    protocol.Pod{ID: "default/pod-c", PodUID: "uid-c", Slices: 4, MemoryMiB: 4096},
		CardID: "card-a", Node: "node-a", RequestID: "reserve-c",
	}); !isConflictAdmissionError(err) {
		t.Fatalf("reserve beyond returned capacity error = %v, want 409", err)
	}
	leases := fixture.store.Manager().List()
	live := 0
	terminal := 0
	for _, item := range leases {
		switch item.State {
		case model.LeasePending, model.LeaseActive:
			live++
		case model.LeaseReleased, model.LeaseExpired, model.LeaseFailed:
			terminal++
		}
	}
	if live != 1 || terminal != 1 || len(leases) != 2 {
		t.Fatalf("leases after capacity return = %+v, want one live and one terminal", leases)
	}
}

func TestObserverLoopbackAdmissionBoundPendingFallsBackToAbort(t *testing.T) {
	ctx := context.Background()
	fixture := newObserverLoopbackFixture(t)
	reserved, err := fixture.owner.Reserve(ctx, admission.AdmitRequest{
		Pod:    protocol.Pod{ID: "default/pod-pending", PodUID: "uid-pending", Slices: 4, MemoryMiB: 4096},
		CardID: "card-a", Node: "node-a", RequestID: "reserve-pending",
	})
	if err != nil {
		t.Fatalf("owner Reserve: %v", err)
	}
	leaseID := reserved.Lease.ID
	if reserved.Lease.State != string(model.LeasePending) || reserved.Lease.PodUID != "uid-pending" {
		t.Fatalf("reserved lease = %+v", reserved.Lease)
	}
	releases := newFakeDeviceReleaseProbe()
	releases.set("card-a", "node-a", 2000, true)
	agent, err := leaseagent.New(leaseagent.Policy{RequireTerminalEvidence: true})
	if err != nil {
		t.Fatal(err)
	}
	observer := newObserverReconciler(fixture.observer, fixture.reader, releases, agent, metrics.New())
	*fixture.clock = 2000
	pod := leaseagent.PodObservation{
		Namespace: "default", Name: "pod-pending", UID: "uid-pending", NodeName: "node-a",
		Phase:       leaseagent.PodSucceeded,
		LeaseID:     leaseID,
		LeaseCardID: "card-a",
		LeaseNode:   "node-a",
	}
	if err := observer.Reconcile(ctx, []leaseagent.PodObservation{pod}, *fixture.clock); err != nil {
		t.Fatal(err)
	}
	aborted, ok := fixture.store.Manager().Get(leaseID)
	if !ok || aborted.State != model.LeaseFailed || aborted.EndMillis != *fixture.clock {
		t.Fatalf("bound pending observer lease = %+v ok=%v, want failed", aborted, ok)
	}
	if stored, ok := fixture.store.TerminalEvidenceFor(leaseID); !ok || stored.ObservedBy != "observer" ||
		!stored.PodGone || !stored.DeviceReleased || stored.PodUID != "uid-pending" ||
		stored.PodGoneAtMillis != 2000 || stored.DeviceReleasedAtMillis != 2000 || stored.ObservedAtMillis != 2000 {
		t.Fatalf("bound pending evidence = %+v ok=%v", stored, ok)
	}
	if _, err := fixture.owner.Reserve(ctx, admission.AdmitRequest{
		Pod:    protocol.Pod{ID: "default/pod-after-pending", PodUID: "uid-after-pending", Slices: 4, MemoryMiB: 4096},
		CardID: "card-a", Node: "node-a", RequestID: "reserve-after-pending",
	}); err != nil {
		t.Fatalf("reserve after bound pending abort: %v", err)
	}
}

func TestObserverLoopbackRestartAfterPodDeletionRecoversLease(t *testing.T) {
	ctx := context.Background()
	fixture := newObserverLoopbackFixture(t)
	reserved, err := fixture.owner.Reserve(ctx, admission.AdmitRequest{
		Pod:    protocol.Pod{ID: "default/pod-restart", PodUID: "uid-restart", Slices: 4, MemoryMiB: 4096},
		CardID: "card-a", Node: "node-a", RequestID: "reserve-restart",
	})
	if err != nil {
		t.Fatalf("owner Reserve: %v", err)
	}
	leaseID := reserved.Lease.ID
	if _, err := fixture.owner.ActivateWithRequestID(ctx, leaseID, "activate-restart"); err != nil {
		t.Fatalf("owner Activate: %v", err)
	}
	releases := newFakeDeviceReleaseProbe()
	agent, err := leaseagent.New(leaseagent.Policy{
		RequireTerminalEvidence: true,
		MissingGraceMillis:      500,
	})
	if err != nil {
		t.Fatal(err)
	}
	observer := newObserverReconciler(fixture.observer, fixture.reader, releases, agent, metrics.New())

	// The Pod was already deleted before this observer process started, and no
	// annotation is available anywhere in the loopback.
	*fixture.clock = 2000
	if err := observer.Reconcile(ctx, nil, *fixture.clock); err != nil {
		t.Fatal(err)
	}
	current, ok := fixture.store.Manager().Get(leaseID)
	if !ok || current.State != model.LeaseActive {
		t.Fatalf("lease after restart without release = %+v ok=%v, want active", current, ok)
	}
	releases.set("card-a", "node-a", 2050, true)
	*fixture.clock = 2600
	if err := observer.Reconcile(ctx, nil, *fixture.clock); err != nil {
		t.Fatal(err)
	}
	aborted, ok := fixture.store.Manager().Get(leaseID)
	if !ok || aborted.State != model.LeaseFailed || aborted.PodUID != "uid-restart" {
		t.Fatalf("lease after restart recovery = %+v ok=%v, want failed", aborted, ok)
	}
	stored, ok := fixture.store.TerminalEvidenceFor(leaseID)
	if !ok || stored.PodGoneAtMillis != 2000 || stored.DeviceReleasedAtMillis != 2050 ||
		stored.ObservedAtMillis != 2050 || stored.PodUID != "uid-restart" {
		t.Fatalf("restart recovery evidence = %+v ok=%v", stored, ok)
	}
}

type failingEvidenceClient struct{}

func (failingEvidenceClient) CompleteLeaseWithEvidence(context.Context, string, string, lease.TerminalEvidence) (model.Lease, error) {
	return model.Lease{}, errors.New("admission unavailable")
}

func (failingEvidenceClient) AbortLeaseWithEvidence(context.Context, string, string, lease.TerminalEvidence) (model.Lease, error) {
	return model.Lease{}, errors.New("admission unavailable")
}

func isForbiddenAdmissionError(err error) bool {
	var apiError *admissionclient.APIError
	return errors.As(err, &apiError) && apiError.StatusCode == http.StatusForbidden
}

func isConflictAdmissionError(err error) bool {
	var apiError *admissionclient.APIError
	return errors.As(err, &apiError) && apiError.StatusCode == http.StatusConflict
}
