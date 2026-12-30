//go:build k8s

package kubescheduler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func TestActiveRemoteAdapterClosedLoopLifecycle(t *testing.T) {
	ctx := context.Background()
	clockMillis := int64(1500)
	nowTime := func() time.Time { return time.UnixMilli(clockMillis) }
	card := activationBaseCard()

	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	handler, err := admission.NewActiveHandler(admission.Config{
		Store: store,
		Gate:  reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		Cards: staticAdmissionCards{card},
		Callers: []admission.Caller{
			{Name: "owner", Token: "owner-token"},
			{Name: "observer", Token: "observer-token", EvidenceObserver: true},
		},
		EvidenceMaxAgeMillis: 1000,
		Now:                  func() int64 { return clockMillis },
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
	observer, err := admissionclient.New(server.URL, "observer-token")
	if err != nil {
		t.Fatal(err)
	}

	binds := 0
	var boundPlacement model.Placement
	plugin := NewActiveWithConfig(Config{
		MarginMiB:            0,
		MaxAgeMillis:         1000,
		DeclaredMaxAgeMillis: 1000,
		Cards:                StaticCardSource{"node-a": {card}},
		Now:                  nowTime,
		BindFunc: func(_ model.Pod, placement model.Placement) error {
			binds++
			boundPlacement = placement
			return nil
		},
		Admission: owner,
	})
	if plugin.initErr != nil {
		t.Fatalf("NewActiveWithConfig: %v", plugin.initErr)
	}

	first := activeGPUPod("closed-loop-first", 3, 3072)
	firstState := newFakeState()
	if _, status := plugin.PreFilter(ctx, firstState, first, nil); !status.IsSuccess() {
		t.Fatalf("first PreFilter = %v: %s", status.Code(), status.Message())
	}
	if status := plugin.Filter(ctx, firstState, first, fakeNode("node-a")); !status.IsSuccess() {
		t.Fatalf("first Filter = %v: %s", status.Code(), status.Message())
	}
	if status := plugin.Reserve(ctx, firstState, first, "node-a"); !status.IsSuccess() {
		t.Fatalf("first Reserve = %v: %s", status.Code(), status.Message())
	}
	reserved := readCycleData(firstState)
	if reserved == nil || reserved.LeaseID == "" || reserved.RequestID == "" {
		t.Fatalf("cycle data after Reserve = %+v", reserved)
	}
	if reserved.Placement != (model.Placement{Node: "node-a", CardID: "card-a"}) {
		t.Fatalf("reserved placement = %+v, want node-a/card-a", reserved.Placement)
	}

	pending, ok := store.Manager().Get(reserved.LeaseID)
	if !ok || pending.State != model.LeasePending || pending.PodUID != string(first.UID) ||
		pending.PodID != "default/closed-loop-first" || pending.PodBoundMillis != 1500 {
		t.Fatalf("pending lease = %+v ok=%v, want pending bound to Pod UID %q", pending, ok, first.UID)
	}
	statusResponse, err := owner.Status(ctx)
	if err != nil {
		t.Fatalf("status after Reserve: %v", err)
	}
	if statusResponse.Live != 1 || statusResponse.Terminal != 0 || len(statusResponse.Leases) != 1 {
		t.Fatalf("status after Reserve = %+v, want one live pending lease", statusResponse)
	}
	if statusResponse.Leases[0].State != string(model.LeasePending) ||
		statusResponse.Leases[0].PodUID != string(first.UID) ||
		statusResponse.Leases[0].CardID != "card-a" ||
		statusResponse.Leases[0].Node != "node-a" {
		t.Fatalf("reserved lease view = %+v", statusResponse.Leases[0])
	}

	second := activeGPUPod("closed-loop-second", 2, 1024)
	if status := plugin.Filter(ctx, newFakeState(), second, fakeNode("node-a")); status.IsSuccess() {
		t.Fatal("Filter admitted a second pod while the pending lease held 3 of 4 slices")
	}

	if status := plugin.PreBind(ctx, firstState, first, "node-a"); !status.IsSuccess() {
		t.Fatalf("first PreBind = %v: %s", status.Code(), status.Message())
	}
	active, ok := store.Manager().Get(reserved.LeaseID)
	if !ok || active.State != model.LeaseActive || active.ActivationMillis != 1500 || active.PodUID != string(first.UID) {
		t.Fatalf("active lease = %+v ok=%v", active, ok)
	}
	statusResponse, err = owner.Status(ctx)
	if err != nil {
		t.Fatalf("status after PreBind: %v", err)
	}
	if statusResponse.Live != 1 || statusResponse.Terminal != 0 ||
		statusResponse.Leases[0].State != string(model.LeaseActive) ||
		statusResponse.Leases[0].ActivationMillis != 1500 {
		t.Fatalf("status after PreBind = %+v, want one active lease", statusResponse)
	}

	if status := plugin.Bind(ctx, firstState, first, "node-a"); !status.IsSuccess() {
		t.Fatalf("first Bind = %v: %s", status.Code(), status.Message())
	}
	if binds != 1 || boundPlacement != reserved.Placement {
		t.Fatalf("bind callback called %d times with %+v, want once with %+v", binds, boundPlacement, reserved.Placement)
	}

	evidence := activePluginEvidence(active, 1500)
	_, err = owner.CompleteWithEvidence(ctx, reserved.LeaseID, "complete-owner", evidence)
	var apiError *admissionclient.APIError
	if !errors.As(err, &apiError) || apiError.StatusCode != http.StatusForbidden ||
		!strings.Contains(apiError.Message, "evidence observer") {
		t.Fatalf("owner CompleteWithEvidence error = %v, want 403 evidence observer", err)
	}
	stillActive, ok := store.Manager().Get(reserved.LeaseID)
	if !ok || stillActive.State != model.LeaseActive {
		t.Fatalf("owner completion changed lease = %+v ok=%v", stillActive, ok)
	}
	if _, ok := store.TerminalEvidenceFor(reserved.LeaseID); ok {
		t.Fatal("owner completion persisted terminal evidence")
	}

	completed, err := observer.CompleteWithEvidence(ctx, reserved.LeaseID, "complete-observer", evidence)
	if err != nil {
		t.Fatalf("observer CompleteWithEvidence: %v", err)
	}
	if completed.Lease.State != string(model.LeaseReleased) || completed.Lease.PodUID != string(first.UID) {
		t.Fatalf("completed lease view = %+v, want released with Pod UID %q", completed.Lease, first.UID)
	}
	released, ok := store.Manager().Get(reserved.LeaseID)
	if !ok || released.State != model.LeaseReleased || released.EndMillis != 1500 {
		t.Fatalf("released lease = %+v ok=%v", released, ok)
	}
	storedEvidence, ok := store.TerminalEvidenceFor(reserved.LeaseID)
	if !ok || !storedEvidence.PodGone || !storedEvidence.DeviceReleased ||
		storedEvidence.ObservedAtMillis != 1500 || storedEvidence.ObservedBy != "observer" ||
		storedEvidence.LeaseID != released.ID || storedEvidence.PodUID != released.PodUID ||
		storedEvidence.CardID != released.Placement.CardID || storedEvidence.Node != released.Placement.Node {
		t.Fatalf("stored terminal evidence = %+v ok=%v", storedEvidence, ok)
	}
	statusResponse, err = owner.Status(ctx)
	if err != nil {
		t.Fatalf("status after observer completion: %v", err)
	}
	if statusResponse.Live != 0 || statusResponse.Terminal != 1 ||
		statusResponse.Leases[0].State != string(model.LeaseReleased) {
		t.Fatalf("status after observer completion = %+v, want only a released lease", statusResponse)
	}

	// A newer telemetry sample reflects the release, so the adapter stops
	// overlaying the old active lease and observes the returned capacity.
	clockMillis = 1600
	refreshed := activationBaseCard()
	refreshed.MeasuredAtMillis = 1600
	refreshed.DeclaredSampledAtMillis = 1600
	plugin.cards = StaticCardSource{"node-a": {refreshed}}

	secondState := newFakeState()
	if _, status := plugin.PreFilter(ctx, secondState, second, nil); !status.IsSuccess() {
		t.Fatalf("second PreFilter = %v: %s", status.Code(), status.Message())
	}
	if status := plugin.Filter(ctx, secondState, second, fakeNode("node-a")); !status.IsSuccess() {
		t.Fatalf("second Filter after release = %v: %s", status.Code(), status.Message())
	}
	if status := plugin.Reserve(ctx, secondState, second, "node-a"); !status.IsSuccess() {
		t.Fatalf("second Reserve after release = %v: %s", status.Code(), status.Message())
	}
	secondReserved := readCycleData(secondState)
	if secondReserved == nil || secondReserved.LeaseID == "" || secondReserved.LeaseID == reserved.LeaseID {
		t.Fatalf("second cycle data = %+v, want a new lease", secondReserved)
	}
	secondLease, ok := store.Manager().Get(secondReserved.LeaseID)
	if !ok || secondLease.State != model.LeasePending || secondLease.PodUID != string(second.UID) {
		t.Fatalf("second pending lease = %+v ok=%v", secondLease, ok)
	}
	statusResponse, err = owner.Status(ctx)
	if err != nil {
		t.Fatalf("status after second Reserve: %v", err)
	}
	if statusResponse.Live != 1 || statusResponse.Terminal != 1 {
		t.Fatalf("status after second Reserve = %+v, want one live and one terminal lease", statusResponse)
	}

	// Stale telemetry rejects PreBind without activating or leaking the pending
	// lease, and the bind callback is not called.
	stale := activationBaseCard()
	stale.MeasuredAtMillis = 100
	stale.DeclaredSampledAtMillis = 100
	plugin.cards = StaticCardSource{"node-a": {stale}}
	status := plugin.PreBind(ctx, secondState, second, "node-a")
	if status.IsSuccess() || !strings.Contains(status.Message(), "stale_telemetry") {
		t.Fatalf("stale PreBind = %v: %s, want stale_telemetry", status.Code(), status.Message())
	}
	if binds != 1 {
		t.Fatalf("bind callback called %d times after rejected PreBind, want 1", binds)
	}
	stillPending, ok := store.Manager().Get(secondReserved.LeaseID)
	if !ok || stillPending.State != model.LeasePending || stillPending.ActivationMillis != 0 {
		t.Fatalf("lease after rejected PreBind = %+v ok=%v, want unchanged pending", stillPending, ok)
	}
}
