package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/directory"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/evaluate"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/execute"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func validEvidence(now int64) lease.TerminalEvidence {
	return lease.TerminalEvidence{
		PodGone: true, DeviceReleased: true,
		ObservedAtMillis: now, PodGoneAtMillis: now, DeviceReleasedAtMillis: now,
	}
}

func probePod(id string, memoryMiB int64) model.Pod {
	return model.Pod{
		ID:             id,
		Slices:         1,
		MemoryMiB:      memoryMiB,
		DurationMillis: 1000,
		DeadlineMillis: 1_000_000,
		Tenant:         "tenant-a",
	}
}

func probeCard(id, node string) model.Card {
	return model.Card{
		ID:               id,
		Node:             node,
		Form:             model.FormTimeSlice,
		SliceCount:       cardSlices,
		MemoryMiB:        cardMemoryMiB,
		DeclaredFreeMiB:  cardMemoryMiB,
		MeasuredFreeMiB:  cardMemoryMiB,
		MeasuredUsedMiB:  0,
		MeasuredAtMillis: 1000,
	}
}

func expectHTTPRejected(store *lease.Store, leaseID string, call func() (admission.LeaseResponse, error), wantCode string) error {
	beforeRevision := store.Revision()
	beforeLease, ok := store.Manager().Get(leaseID)
	if !ok {
		return fmt.Errorf("HTTP probe lease %q not found", leaseID)
	}
	_, err := call()
	if err == nil {
		return fmt.Errorf("HTTP evidence probe for lease %q unexpectedly succeeded", leaseID)
	}
	var apiErr *admissionclient.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != wantCode {
		return fmt.Errorf("HTTP evidence probe for lease %q error = %v, want code %q", leaseID, err, wantCode)
	}
	if store.Revision() != beforeRevision {
		return fmt.Errorf("HTTP evidence rejection changed revision from %d to %d", beforeRevision, store.Revision())
	}
	afterLease, ok := store.Manager().Get(leaseID)
	if !ok || afterLease.State != beforeLease.State || afterLease.EndMillis != beforeLease.EndMillis {
		return fmt.Errorf("HTTP evidence rejection changed lease %q: before=%+v after=%+v", leaseID, beforeLease, afterLease)
	}
	if _, exists := store.TerminalEvidenceFor(leaseID); exists {
		return fmt.Errorf("HTTP evidence rejection stored evidence for lease %q", leaseID)
	}
	return nil
}

func runHTTPEvidenceProbes(arm string, clock *fakeClock, store *lease.Store, client *admissionclient.Client, row *rawRow) error {
	ctx := context.Background()
	now := clock.setMillis(100_000)
	const (
		probeCardID = "card-http-probe"
		probeNode   = "node-http-probe"
	)
	admitProbe := func(podID, requestID string) (string, error) {
		response, err := client.Admit(ctx, admission.AdmitRequest{
			Pod:       protocolPodFor(probePod(podID, 1024)),
			Card:      fullProtocolCard(probeCardID, probeNode, now),
			RequestID: requestID,
		})
		if err != nil {
			return "", err
		}
		if response.Lease.State != string(model.LeaseActive) {
			return "", fmt.Errorf("HTTP probe admit state = %q, want active", response.Lease.State)
		}
		return response.Lease.ID, nil
	}

	if strictArm(arm) {
		leaseID, err := admitProbe("http-probe", "http-probe-admit")
		if err != nil {
			return fmt.Errorf("admit HTTP probe: %w", err)
		}
		probes := []struct {
			label    string
			wantCode string
			call     func() (admission.LeaseResponse, error)
		}{
			{
				label:    "complete missing",
				wantCode: admission.ErrorCodeTerminalEvidenceRequired,
				call: func() (admission.LeaseResponse, error) {
					return client.CompleteWithRequestID(ctx, leaseID, "http-complete-missing")
				},
			},
			{
				label:    "complete partial pod gone",
				wantCode: admission.ErrorCodeTerminalEvidenceRequired,
				call: func() (admission.LeaseResponse, error) {
					return client.CompleteWithEvidence(ctx, leaseID, "http-complete-partial", lease.TerminalEvidence{PodGone: true, ObservedAtMillis: now})
				},
			},
			{
				label:    "complete future",
				wantCode: admission.ErrorCodeInvalidTerminalEvidence,
				call: func() (admission.LeaseResponse, error) {
					return client.CompleteWithEvidence(ctx, leaseID, "http-complete-future", lease.TerminalEvidence{
						PodGone: true, DeviceReleased: true,
						ObservedAtMillis: now + 1, PodGoneAtMillis: now + 1, DeviceReleasedAtMillis: now + 1,
					})
				},
			},
			{
				label:    "abort missing",
				wantCode: admission.ErrorCodeTerminalEvidenceRequired,
				call: func() (admission.LeaseResponse, error) {
					return client.AbortWithRequestID(ctx, leaseID, "http-abort-missing")
				},
			},
			{
				label:    "abort partial device released",
				wantCode: admission.ErrorCodeTerminalEvidenceRequired,
				call: func() (admission.LeaseResponse, error) {
					return client.AbortWithEvidence(ctx, leaseID, "http-abort-partial", lease.TerminalEvidence{DeviceReleased: true, ObservedAtMillis: now})
				},
			},
			{
				label:    "abort negative",
				wantCode: admission.ErrorCodeInvalidTerminalEvidence,
				call: func() (admission.LeaseResponse, error) {
					return client.AbortWithEvidence(ctx, leaseID, "http-abort-negative", lease.TerminalEvidence{
						PodGone: true, DeviceReleased: true,
						ObservedAtMillis: -1, PodGoneAtMillis: now, DeviceReleasedAtMillis: now,
					})
				},
			},
		}
		for _, probe := range probes {
			if err := expectHTTPRejected(store, leaseID, probe.call, probe.wantCode); err != nil {
				return fmt.Errorf("%s: %w", probe.label, err)
			}
			row.RejectedMissingEvidence++
		}
		completed, err := client.CompleteWithEvidence(ctx, leaseID, "http-complete-valid", validEvidence(now))
		if err != nil {
			return fmt.Errorf("HTTP valid complete: %w", err)
		}
		if completed.Lease.State != string(model.LeaseReleased) {
			return fmt.Errorf("HTTP valid complete state = %q, want released", completed.Lease.State)
		}
		if stored, ok := store.TerminalEvidenceFor(leaseID); !ok || stored != validEvidence(now) {
			return fmt.Errorf("HTTP valid complete stored evidence = %+v ok=%v", stored, ok)
		}

		abortID, err := admitProbe("http-probe-abort", "http-probe-abort-admit")
		if err != nil {
			return fmt.Errorf("admit HTTP abort probe: %w", err)
		}
		aborted, err := client.AbortWithEvidence(ctx, abortID, "http-abort-valid", validEvidence(now))
		if err != nil {
			return fmt.Errorf("HTTP valid abort: %w", err)
		}
		if aborted.Lease.State != string(model.LeaseFailed) {
			return fmt.Errorf("HTTP valid abort state = %q, want failed", aborted.Lease.State)
		}
		if stored, ok := store.TerminalEvidenceFor(abortID); !ok || stored != validEvidence(now) {
			return fmt.Errorf("HTTP valid abort stored evidence = %+v ok=%v", stored, ok)
		}
		return nil
	}

	leaseID, err := admitProbe("http-probe-legacy", "http-probe-legacy-admit")
	if err != nil {
		return fmt.Errorf("admit legacy HTTP probe: %w", err)
	}
	completed, err := client.CompleteWithRequestID(ctx, leaseID, "http-legacy-complete")
	if err != nil {
		return fmt.Errorf("legacy HTTP complete: %w", err)
	}
	if completed.Lease.State != string(model.LeaseReleased) {
		return fmt.Errorf("legacy HTTP complete state = %q, want released", completed.Lease.State)
	}
	if _, ok := store.TerminalEvidenceFor(leaseID); ok {
		return fmt.Errorf("legacy HTTP complete recorded evidence")
	}
	row.PrematureRelease++

	abortID, err := admitProbe("http-probe-legacy-abort", "http-probe-legacy-abort-admit")
	if err != nil {
		return fmt.Errorf("admit legacy HTTP abort probe: %w", err)
	}
	aborted, err := client.AbortWithRequestID(ctx, abortID, "http-legacy-abort")
	if err != nil {
		return fmt.Errorf("legacy HTTP abort: %w", err)
	}
	if aborted.Lease.State != string(model.LeaseFailed) {
		return fmt.Errorf("legacy HTTP abort state = %q, want failed", aborted.Lease.State)
	}
	if _, ok := store.TerminalEvidenceFor(abortID); ok {
		return fmt.Errorf("legacy HTTP abort recorded evidence")
	}
	row.PrematureRelease++
	return nil
}

func runHTTPPendingProbe(arm string, clock *fakeClock, store *lease.Store, client *admissionclient.Client, row *rawRow) error {
	ctx := context.Background()
	now := clock.now()
	response, err := client.Reserve(ctx, admission.AdmitRequest{
		Pod:       protocolPodFor(probePod("http-pending", 512)),
		Card:      fullProtocolCard("card-http-pending", "node-http-pending", now),
		RequestID: "http-pending-reserve",
	})
	if err != nil {
		return fmt.Errorf("HTTP pending reserve: %w", err)
	}
	if response.Lease.State != string(model.LeasePending) {
		return fmt.Errorf("HTTP pending reserve state = %q, want pending", response.Lease.State)
	}
	leaseID := response.Lease.ID
	if strictArm(arm) {
		aborted, err := client.AbortWithEvidence(ctx, leaseID, "http-pending-abort", lease.TerminalEvidence{})
		if err != nil {
			return fmt.Errorf("HTTP pending abort with evidence: %w", err)
		}
		if aborted.Lease.State != string(model.LeaseFailed) {
			return fmt.Errorf("HTTP pending abort state = %q, want failed", aborted.Lease.State)
		}
	} else {
		aborted, err := client.AbortWithRequestID(ctx, leaseID, "http-pending-abort")
		if err != nil {
			return fmt.Errorf("HTTP pending abort: %w", err)
		}
		if aborted.Lease.State != string(model.LeaseFailed) {
			return fmt.Errorf("HTTP pending abort state = %q, want failed", aborted.Lease.State)
		}
	}
	current, ok := store.Manager().Get(leaseID)
	if !ok || current.State != model.LeaseFailed {
		return fmt.Errorf("HTTP pending lease after abort = %+v ok=%v", current, ok)
	}
	if _, exists := store.TerminalEvidenceFor(leaseID); exists {
		return fmt.Errorf("HTTP pending abort stored terminal evidence")
	}
	row.PendingUnchanged++
	return nil
}

type journalDocument struct {
	Version          int                               `json:"version"`
	Epoch            uint64                            `json:"epoch,omitempty"`
	Revision         uint64                            `json:"revision,omitempty"`
	NextSeq          int                               `json:"next_seq,omitempty"`
	Leases           []model.Lease                     `json:"leases"`
	Tombstones       []json.RawMessage                 `json:"request_tombstones,omitempty"`
	TerminalEvidence map[string]lease.TerminalEvidence `json:"terminal_evidence,omitempty"`
}

func expectStoreEvidenceRejected(store *lease.Store, leaseID string, now int64, evidence lease.TerminalEvidence, abort bool, want error) error {
	beforeRevision := store.Revision()
	beforeLease, ok := store.Manager().Get(leaseID)
	if !ok {
		return fmt.Errorf("store probe lease %q not found", leaseID)
	}
	var err error
	if abort {
		_, err = store.AbortWithEvidence(leaseID, now, evidence)
	} else {
		_, err = store.CompleteWithEvidence(leaseID, now, evidence)
	}
	if !errors.Is(err, want) {
		return fmt.Errorf("store evidence probe for lease %q error = %v, want %v", leaseID, err, want)
	}
	if store.Revision() != beforeRevision {
		return fmt.Errorf("store evidence rejection changed revision from %d to %d", beforeRevision, store.Revision())
	}
	afterLease, ok := store.Manager().Get(leaseID)
	if !ok || afterLease.State != beforeLease.State || afterLease.EndMillis != beforeLease.EndMillis {
		return fmt.Errorf("store evidence rejection changed lease %q: before=%+v after=%+v", leaseID, beforeLease, afterLease)
	}
	if _, exists := store.TerminalEvidenceFor(leaseID); exists {
		return fmt.Errorf("store evidence rejection stored evidence for lease %q", leaseID)
	}
	return nil
}

func runStoreProbes(_ profile, _ int64, arm string, workDir string, row *rawRow) error {
	strict := strictArm(arm)
	persistPath := filepath.Join(workDir, "persist.json")
	persistStore, err := lease.OpenStore(persistPath)
	if err != nil {
		return err
	}
	if strict {
		if err := persistStore.SetRequireTerminalEvidence(true); err != nil {
			return err
		}
	}
	card := probeCard("persist-card", "persist-node")
	placement := model.Placement{Node: "persist-node", CardID: "persist-card"}
	created, _, err := persistStore.AdmitWithOptions(probePod("persist-pod", 1024), placement, card, 1000, lease.CreateOptions{RequestID: "persist-create"})
	if err != nil {
		return fmt.Errorf("persist admit: %w", err)
	}
	evidence := validEvidence(2000)
	completeOptions := lease.TransitionOptions{RequestID: "persist-complete"}
	if strict {
		completeOptions.RequireEvidence = true
		completeOptions.Evidence = &evidence
	}
	completed, replayed, err := persistStore.CompleteWithOptions(created.ID, 2000, completeOptions)
	if err != nil || replayed || completed.State != model.LeaseReleased {
		return fmt.Errorf("persist complete = %+v replayed=%v err=%v", completed, replayed, err)
	}
	active, _, err := persistStore.AdmitWithOptions(probePod("persist-active", 1024), placement, card, 3000, lease.CreateOptions{RequestID: "persist-active"})
	if err != nil {
		return fmt.Errorf("persist active admit: %w", err)
	}

	reopened, err := lease.OpenStore(persistPath)
	if err != nil {
		return fmt.Errorf("reopen persist store: %w", err)
	}
	restored, ok := reopened.Manager().Get(created.ID)
	if !ok || restored.State != model.LeaseReleased || restored.EndMillis != 2000 {
		return fmt.Errorf("reopened persist lease = %+v ok=%v", restored, ok)
	}
	storedEvidence, hasEvidence := reopened.TerminalEvidenceFor(created.ID)
	if strict {
		if !hasEvidence || storedEvidence != evidence {
			return fmt.Errorf("reopened strict evidence = %+v ok=%v, want %+v", storedEvidence, hasEvidence, evidence)
		}
	} else if hasEvidence {
		return fmt.Errorf("reopened legacy evidence unexpectedly present: %+v", storedEvidence)
	}
	row.RestartFailClosed++

	replayOptions := lease.TransitionOptions{RequestID: "persist-complete"}
	if strict {
		replayOptions.RequireEvidence = true
		replayOptions.Evidence = &evidence
	}
	beforeRevision := reopened.Revision()
	replayedLease, replayed, err := reopened.CompleteWithOptions(created.ID, 2500, replayOptions)
	if err != nil || !replayed || replayedLease.State != model.LeaseReleased || replayedLease.EndMillis != 2000 || reopened.Revision() != beforeRevision {
		return fmt.Errorf("reopen replay = %+v replayed=%v revision=%d before=%d err=%v", replayedLease, replayed, reopened.Revision(), beforeRevision, err)
	}
	row.RestartFailClosed++

	newOptions := lease.TransitionOptions{RequestID: "persist-complete-2"}
	if strict {
		newOptions.RequireEvidence = true
		newOptions.Evidence = &evidence
	}
	beforeRevision = reopened.Revision()
	if _, _, err := reopened.CompleteWithOptions(created.ID, 2600, newOptions); !errors.Is(err, lease.ErrInvalidTransition) {
		return fmt.Errorf("reopen new transition error = %v, want ErrInvalidTransition", err)
	}
	afterLease, _ := reopened.Manager().Get(created.ID)
	if afterLease.State != model.LeaseReleased || reopened.Revision() != beforeRevision {
		return fmt.Errorf("terminal resurrection check failed: lease=%+v revision=%d before=%d", afterLease, reopened.Revision(), beforeRevision)
	}
	row.RestartFailClosed++

	if strict {
		original, err := os.ReadFile(persistPath)
		if err != nil {
			return err
		}
		var doc journalDocument
		if err := json.Unmarshal(original, &doc); err != nil {
			return err
		}
		doc.TerminalEvidence[created.ID] = lease.TerminalEvidence{PodGone: true, DeviceReleased: true, ObservedAtMillis: -1}
		encoded, err := json.Marshal(doc)
		if err != nil {
			return err
		}
		negativePath := filepath.Join(workDir, "persist-negative.json")
		if err := os.WriteFile(negativePath, encoded, 0o600); err != nil {
			return err
		}
		if _, err := lease.OpenStore(negativePath); !errors.Is(err, lease.ErrInvalidTerminalEvidence) {
			return fmt.Errorf("open negative stored evidence error = %v, want ErrInvalidTerminalEvidence", err)
		}
		row.RestartFailClosed++

		if err := json.Unmarshal(original, &doc); err != nil {
			return err
		}
		doc.TerminalEvidence[active.ID] = lease.TerminalEvidence{PodGone: true, DeviceReleased: true, ObservedAtMillis: 3000}
		encoded, err = json.Marshal(doc)
		if err != nil {
			return err
		}
		activePath := filepath.Join(workDir, "persist-active-evidence.json")
		if err := os.WriteFile(activePath, encoded, 0o600); err != nil {
			return err
		}
		if _, err := lease.OpenStore(activePath); !errors.Is(err, lease.ErrInvalidTerminalEvidence) {
			return fmt.Errorf("open active stored evidence error = %v, want ErrInvalidTerminalEvidence", err)
		}
		row.RestartFailClosed++
	}

	if strict {
		strictPath := filepath.Join(workDir, "strict-store.json")
		strictStore, err := lease.OpenStore(strictPath)
		if err != nil {
			return err
		}
		if err := strictStore.SetRequireTerminalEvidence(true); err != nil {
			return err
		}
		strictCard := probeCard("strict-card", "strict-node")
		strictPlacement := model.Placement{Node: "strict-node", CardID: "strict-card"}
		created, err := strictStore.Admit(probePod("strict-store-pod", 1024), strictPlacement, strictCard, 1000)
		if err != nil {
			return err
		}
		probes := []struct {
			label    string
			evidence lease.TerminalEvidence
			abort    bool
			want     error
		}{
			{"complete missing", lease.TerminalEvidence{}, false, lease.ErrTerminalEvidenceRequired},
			{"complete partial pod gone", lease.TerminalEvidence{PodGone: true, ObservedAtMillis: 2000}, false, lease.ErrTerminalEvidenceRequired},
			{"complete future", lease.TerminalEvidence{
				PodGone: true, DeviceReleased: true, ObservedAtMillis: 2001, PodGoneAtMillis: 2001, DeviceReleasedAtMillis: 2001,
			}, false, lease.ErrInvalidTerminalEvidence},
			{"complete negative", lease.TerminalEvidence{
				PodGone: true, DeviceReleased: true, ObservedAtMillis: -1, PodGoneAtMillis: 1999, DeviceReleasedAtMillis: 1999,
			}, false, lease.ErrInvalidTerminalEvidence},
			{"abort missing", lease.TerminalEvidence{}, true, lease.ErrTerminalEvidenceRequired},
			{"abort partial device", lease.TerminalEvidence{DeviceReleased: true, ObservedAtMillis: 2000}, true, lease.ErrTerminalEvidenceRequired},
			{"abort future", lease.TerminalEvidence{
				PodGone: true, DeviceReleased: true, ObservedAtMillis: 2001, PodGoneAtMillis: 2001, DeviceReleasedAtMillis: 2001,
			}, true, lease.ErrInvalidTerminalEvidence},
			{"abort negative", lease.TerminalEvidence{
				PodGone: true, DeviceReleased: true, ObservedAtMillis: -1, PodGoneAtMillis: 1999, DeviceReleasedAtMillis: 1999,
			}, true, lease.ErrInvalidTerminalEvidence},
		}
		for _, probe := range probes {
			if err := expectStoreEvidenceRejected(strictStore, created.ID, 2000, probe.evidence, probe.abort, probe.want); err != nil {
				return fmt.Errorf("%s: %w", probe.label, err)
			}
			row.RejectedMissingEvidence++
		}
		valid, err := strictStore.CompleteWithEvidence(created.ID, 2000, validEvidence(2000))
		if err != nil || valid.State != model.LeaseReleased {
			return fmt.Errorf("strict store valid complete = %+v err=%v", valid, err)
		}
		if stored, ok := strictStore.TerminalEvidenceFor(created.ID); !ok || stored != validEvidence(2000) {
			return fmt.Errorf("strict store valid evidence = %+v ok=%v", stored, ok)
		}

		pendingStorePath := filepath.Join(workDir, "pending-store.json")
		pendingStore, err := lease.OpenStore(pendingStorePath)
		if err != nil {
			return err
		}
		if err := pendingStore.SetRequireTerminalEvidence(true); err != nil {
			return err
		}
		pendingCard := probeCard("pending-store-card", "pending-store-node")
		pendingPlacement := model.Placement{Node: "pending-store-node", CardID: "pending-store-card"}
		pending, _, err := pendingStore.ReserveWithOptions(probePod("pending-store-pod", 512), pendingPlacement, pendingCard, 1000, lease.CreateOptions{RequestID: "pending-store-reserve"})
		if err != nil || pending.State != model.LeasePending {
			return fmt.Errorf("pending store reserve = %+v err=%v", pending, err)
		}
		aborted, err := pendingStore.AbortWithEvidence(pending.ID, 2000, lease.TerminalEvidence{})
		if err != nil || aborted.State != model.LeaseFailed {
			return fmt.Errorf("pending store abort = %+v err=%v", aborted, err)
		}
		if _, exists := pendingStore.TerminalEvidenceFor(pending.ID); exists {
			return fmt.Errorf("pending store abort stored evidence")
		}
		row.PendingUnchanged++
		return nil
	}

	legacyPath := filepath.Join(workDir, "legacy-store.json")
	legacyStore, err := lease.OpenStore(legacyPath)
	if err != nil {
		return err
	}
	legacyCard := probeCard("legacy-card", "legacy-node")
	legacyPlacement := model.Placement{Node: "legacy-node", CardID: "legacy-card"}
	legacyA, err := legacyStore.Admit(probePod("legacy-store-complete", 1024), legacyPlacement, legacyCard, 1000)
	if err != nil {
		return err
	}
	completedLegacy, err := legacyStore.Complete(legacyA.ID, 2000)
	if err != nil || completedLegacy.State != model.LeaseReleased {
		return fmt.Errorf("legacy store complete = %+v err=%v", completedLegacy, err)
	}
	if _, exists := legacyStore.TerminalEvidenceFor(legacyA.ID); exists {
		return fmt.Errorf("legacy store complete recorded evidence")
	}
	row.PrematureRelease++

	legacyB, err := legacyStore.Admit(probePod("legacy-store-abort", 1024), legacyPlacement, legacyCard, 1000)
	if err != nil {
		return err
	}
	abortedLegacy, err := legacyStore.Abort(legacyB.ID, 2000)
	if err != nil || abortedLegacy.State != model.LeaseFailed {
		return fmt.Errorf("legacy store abort = %+v err=%v", abortedLegacy, err)
	}
	if _, exists := legacyStore.TerminalEvidenceFor(legacyB.ID); exists {
		return fmt.Errorf("legacy store abort recorded evidence")
	}
	row.PrematureRelease++

	pendingPath := filepath.Join(workDir, "legacy-pending.json")
	pendingLegacyStore, err := lease.OpenStore(pendingPath)
	if err != nil {
		return err
	}
	pendingCard := probeCard("legacy-pending-card", "legacy-pending-node")
	pendingPlacement := model.Placement{Node: "legacy-pending-node", CardID: "legacy-pending-card"}
	pending, err := pendingLegacyStore.Reserve(probePod("legacy-pending-pod", 512), pendingPlacement, pendingCard, 1000)
	if err != nil || pending.State != model.LeasePending {
		return fmt.Errorf("legacy pending reserve = %+v err=%v", pending, err)
	}
	abortedPending, err := pendingLegacyStore.Abort(pending.ID, 2000)
	if err != nil || abortedPending.State != model.LeaseFailed {
		return fmt.Errorf("legacy pending abort = %+v err=%v", abortedPending, err)
	}
	if _, exists := pendingLegacyStore.TerminalEvidenceFor(pending.ID); exists {
		return fmt.Errorf("legacy pending abort stored evidence")
	}
	row.PendingUnchanged++
	return nil
}

func runManagerProbes(arm string, row *rawRow) error {
	strict := strictArm(arm)
	manager := lease.New()
	if strict {
		manager.SetRequireTerminalEvidence(true)
	}
	placement := model.Placement{Node: "manager-node", CardID: "manager-card"}
	active := manager.Acquire(probePod("manager-active", 1024), placement, 1000)
	if active.ID == "" {
		return fmt.Errorf("manager acquire failed")
	}
	if strict {
		checkUnchanged := func(label string) error {
			current, ok := manager.Get(active.ID)
			if !ok || current.State != model.LeaseActive || current.EndMillis != 0 {
				return fmt.Errorf("%s mutated active lease: %+v", label, current)
			}
			if _, exists := manager.TerminalEvidenceFor(active.ID); exists {
				return fmt.Errorf("%s stored evidence", label)
			}
			return nil
		}
		if _, ok := manager.Claim(active.ID, []model.LeaseState{model.LeaseActive}, model.LeaseReleased, 2000); ok {
			return fmt.Errorf("strict manager claim without evidence succeeded")
		}
		if err := checkUnchanged("manager claim without evidence"); err != nil {
			return err
		}
		row.RejectedMissingEvidence++
		if _, ok := manager.Release(active.ID, model.LeaseFailed, 2000); ok {
			return fmt.Errorf("strict manager release without evidence succeeded")
		}
		if err := checkUnchanged("manager release without evidence"); err != nil {
			return err
		}
		row.RejectedMissingEvidence++
		if _, err := manager.ClaimWithEvidence(active.ID, []model.LeaseState{model.LeaseActive}, model.LeaseReleased, 2000, lease.TerminalEvidence{PodGone: true, ObservedAtMillis: 2000}); !errors.Is(err, lease.ErrTerminalEvidenceRequired) {
			return fmt.Errorf("strict manager partial claim error = %v, want ErrTerminalEvidenceRequired", err)
		}
		if err := checkUnchanged("manager partial claim"); err != nil {
			return err
		}
		row.RejectedMissingEvidence++
		if reclaimed := manager.Reclaim(100_000, 1000); len(reclaimed) != 0 {
			return fmt.Errorf("strict manager reclaimed active lease: %+v", reclaimed)
		}
		if err := checkUnchanged("manager reclaim"); err != nil {
			return err
		}
		released, err := manager.ClaimWithEvidence(active.ID, []model.LeaseState{model.LeaseActive}, model.LeaseReleased, 3000, validEvidence(3000))
		if err != nil || released.State != model.LeaseReleased {
			return fmt.Errorf("strict manager valid claim = %+v err=%v", released, err)
		}
		if stored, ok := manager.TerminalEvidenceFor(active.ID); !ok || stored != validEvidence(3000) {
			return fmt.Errorf("strict manager stored evidence = %+v ok=%v", stored, ok)
		}
		pending := manager.Reserve(probePod("manager-pending", 512), placement, 4000)
		if pending.ID == "" {
			return fmt.Errorf("manager pending reserve failed")
		}
		aborted, err := manager.ClaimWithEvidence(pending.ID, []model.LeaseState{model.LeasePending}, model.LeaseFailed, 4500, lease.TerminalEvidence{})
		if err != nil || aborted.State != model.LeaseFailed {
			return fmt.Errorf("manager pending abort = %+v err=%v", aborted, err)
		}
		if _, exists := manager.TerminalEvidenceFor(pending.ID); exists {
			return fmt.Errorf("manager pending abort stored evidence")
		}
		row.PendingUnchanged++
		return nil
	}

	released, ok := manager.Claim(active.ID, []model.LeaseState{model.LeaseActive}, model.LeaseReleased, 2000)
	if !ok || released.State != model.LeaseReleased {
		return fmt.Errorf("legacy manager claim = %+v ok=%v", released, ok)
	}
	if _, exists := manager.TerminalEvidenceFor(active.ID); exists {
		return fmt.Errorf("legacy manager claim recorded evidence")
	}
	row.PrematureRelease++
	pending := manager.Reserve(probePod("manager-pending", 512), placement, 4000)
	if pending.ID == "" {
		return fmt.Errorf("legacy manager pending reserve failed")
	}
	aborted, ok := manager.Claim(pending.ID, []model.LeaseState{model.LeasePending}, model.LeaseFailed, 4500)
	if !ok || aborted.State != model.LeaseFailed {
		return fmt.Errorf("legacy manager pending abort = %+v ok=%v", aborted, ok)
	}
	if _, exists := manager.TerminalEvidenceFor(pending.ID); exists {
		return fmt.Errorf("legacy manager pending abort recorded evidence")
	}
	row.PendingUnchanged++
	return nil
}

type executorFixture struct {
	exec      *execute.Executor
	dir       *directory.Directory
	placement model.Placement
	cardID    string
}

func newExecutorFixture(prefix string, strict bool) executorFixture {
	cardID := prefix + "-card"
	node := prefix + "-node"
	dir := directory.New([]model.Card{probeCard(cardID, node)})
	manager := lease.New()
	return executorFixture{
		exec: &execute.Executor{
			Directory:               dir,
			Leases:                  manager,
			Recorder:                &evaluate.Recorder{},
			RequireTerminalEvidence: strict,
		},
		dir:       dir,
		placement: model.Placement{Node: node, CardID: cardID},
		cardID:    cardID,
	}
}

func runExecutorProbes(arm string, row *rawRow) error {
	strict := strictArm(arm)
	fixture := newExecutorFixture("exec", strict)
	exec := fixture.exec
	dir := fixture.dir
	placement := fixture.placement
	cardID := fixture.cardID

	if strict {
		created := exec.Bind(probePod("exec-active", 1024), placement, 1000)
		if created.ID == "" {
			return fmt.Errorf("strict executor bind failed")
		}
		beforeCard, _ := dir.Card(cardID)
		checkUnchanged := func(label string) error {
			current, ok := exec.Leases.Get(created.ID)
			if !ok || current.State != model.LeaseActive || current.EndMillis != 0 {
				return fmt.Errorf("%s mutated active lease: %+v", label, current)
			}
			afterCard, _ := dir.Card(cardID)
			if afterCard != beforeCard {
				return fmt.Errorf("%s changed directory: got %+v want %+v", label, afterCard, beforeCard)
			}
			if _, exists := exec.Leases.TerminalEvidenceFor(created.ID); exists {
				return fmt.Errorf("%s stored evidence", label)
			}
			return nil
		}
		if exec.Complete(created.ID, 2000) {
			return fmt.Errorf("strict executor Complete succeeded without evidence")
		}
		if err := checkUnchanged("executor complete without evidence"); err != nil {
			return err
		}
		row.RejectedMissingEvidence++
		if exec.Abort(created.ID, "fail", 2000) {
			return fmt.Errorf("strict executor Abort succeeded without evidence")
		}
		if err := checkUnchanged("executor abort without evidence"); err != nil {
			return err
		}
		row.RejectedMissingEvidence++
		if exec.Evict(created.ID, "preempt", 2000) {
			return fmt.Errorf("strict executor Evict succeeded without evidence")
		}
		if err := checkUnchanged("executor evict without evidence"); err != nil {
			return err
		}
		row.RejectedMissingEvidence++
		if err := exec.WithTransaction(func(tx *execute.Tx) error {
			if tx.Evict(created.ID, "preempt", 2000) {
				return fmt.Errorf("strict transaction evict succeeded without evidence")
			}
			return nil
		}); err != nil {
			return err
		}
		if err := checkUnchanged("executor transaction evict without evidence"); err != nil {
			return err
		}
		row.RejectedMissingEvidence++

		if ok, err := exec.CompleteWithEvidence(created.ID, 2000, lease.TerminalEvidence{PodGone: true, ObservedAtMillis: 2000}); ok || !errors.Is(err, lease.ErrTerminalEvidenceRequired) {
			return fmt.Errorf("strict executor partial complete = %v, %v; want ErrTerminalEvidenceRequired", ok, err)
		}
		if err := checkUnchanged("executor partial complete"); err != nil {
			return err
		}
		row.RejectedMissingEvidence++
		if ok, err := exec.AbortWithEvidence(created.ID, "fail", 2000, lease.TerminalEvidence{DeviceReleased: true, ObservedAtMillis: 2000}); ok || !errors.Is(err, lease.ErrTerminalEvidenceRequired) {
			return fmt.Errorf("strict executor partial abort = %v, %v; want ErrTerminalEvidenceRequired", ok, err)
		}
		if err := checkUnchanged("executor partial abort"); err != nil {
			return err
		}
		row.RejectedMissingEvidence++
		if ok, err := exec.EvictWithEvidence(created.ID, "preempt", 2000, lease.TerminalEvidence{
			PodGone: true, DeviceReleased: true, ObservedAtMillis: 2001, PodGoneAtMillis: 2001, DeviceReleasedAtMillis: 2001,
		}); ok || !errors.Is(err, lease.ErrInvalidTerminalEvidence) {
			return fmt.Errorf("strict executor future eviction = %v, %v; want ErrInvalidTerminalEvidence", ok, err)
		}
		if err := checkUnchanged("executor future eviction"); err != nil {
			return err
		}
		row.RejectedMissingEvidence++
		if ok, err := exec.EvictWithEvidence(created.ID, "preempt", 2000, lease.TerminalEvidence{
			PodGone: true, DeviceReleased: true, ObservedAtMillis: -1, PodGoneAtMillis: 1999, DeviceReleasedAtMillis: 1999,
		}); ok || !errors.Is(err, lease.ErrInvalidTerminalEvidence) {
			return fmt.Errorf("strict executor negative eviction = %v, %v; want ErrInvalidTerminalEvidence", ok, err)
		}
		if err := checkUnchanged("executor negative eviction"); err != nil {
			return err
		}
		row.RejectedMissingEvidence++

		if reclaimed := exec.Reclaim(100_000, 1); len(reclaimed) != 0 {
			return fmt.Errorf("strict executor reclaimed active lease: %+v", reclaimed)
		}
		if err := checkUnchanged("executor reclaim"); err != nil {
			return err
		}
		if ok, err := exec.CompleteWithEvidence(created.ID, 3000, validEvidence(3000)); err != nil || !ok {
			return fmt.Errorf("strict executor valid complete = %v, %v", ok, err)
		}
		current, _ := exec.Leases.Get(created.ID)
		if current.State != model.LeaseReleased {
			return fmt.Errorf("strict executor completed lease = %+v", current)
		}
		if stored, ok := exec.Leases.TerminalEvidenceFor(created.ID); !ok || stored != validEvidence(3000) {
			return fmt.Errorf("strict executor stored evidence = %+v ok=%v", stored, ok)
		}
		afterCard, _ := dir.Card(cardID)
		if afterCard.UsedSlices != 0 || afterCard.DeclaredFreeMiB != cardMemoryMiB {
			return fmt.Errorf("strict executor completion did not return capacity: %+v", afterCard)
		}

		pending := exec.Reserve(probePod("exec-pending", 512), placement, 4000)
		if pending.ID == "" {
			return fmt.Errorf("strict executor pending reserve failed")
		}
		ok, err := exec.AbortWithEvidence(pending.ID, "cancel", 4500, lease.TerminalEvidence{})
		if err != nil || !ok {
			return fmt.Errorf("strict executor pending abort = %v, %v", ok, err)
		}
		aborted, _ := exec.Leases.Get(pending.ID)
		if aborted.State != model.LeaseFailed {
			return fmt.Errorf("strict executor pending lease = %+v", aborted)
		}
		if _, exists := exec.Leases.TerminalEvidenceFor(pending.ID); exists {
			return fmt.Errorf("strict executor pending abort stored evidence")
		}
		pendingCard, _ := dir.Card(cardID)
		if pendingCard.UsedSlices != 0 || pendingCard.DeclaredFreeMiB != cardMemoryMiB {
			return fmt.Errorf("strict executor pending abort left capacity held: %+v", pendingCard)
		}
		row.PendingUnchanged++
		return nil
	}

	first := exec.Bind(probePod("exec-legacy-first", 1024), placement, 1000)
	if first.ID == "" {
		return fmt.Errorf("legacy executor first bind failed")
	}
	if !exec.Complete(first.ID, 2000) {
		return fmt.Errorf("legacy executor complete failed")
	}
	if _, exists := exec.Leases.TerminalEvidenceFor(first.ID); exists {
		return fmt.Errorf("legacy executor complete recorded evidence")
	}
	row.PrematureRelease++

	second := exec.Bind(probePod("exec-legacy-rebind", 1024), placement, 2000)
	if second.ID == "" {
		return fmt.Errorf("legacy executor rebind failed")
	}
	row.DuplicateRebind++
	if !exec.Evict(second.ID, "preempt", 2500) {
		return fmt.Errorf("legacy executor evict failed")
	}
	row.PrematureRelease++

	third := exec.Bind(probePod("exec-legacy-abort", 512), placement, 2500)
	if third.ID == "" {
		return fmt.Errorf("legacy executor third bind failed")
	}
	if !exec.Abort(third.ID, "fail", 3000) {
		return fmt.Errorf("legacy executor abort failed")
	}
	row.PrematureRelease++

	pending := exec.Reserve(probePod("exec-legacy-pending", 512), placement, 3500)
	if pending.ID == "" {
		return fmt.Errorf("legacy executor pending reserve failed")
	}
	if !exec.Abort(pending.ID, "cancel", 3600) {
		return fmt.Errorf("legacy executor pending abort failed")
	}
	aborted, _ := exec.Leases.Get(pending.ID)
	if aborted.State != model.LeaseFailed {
		return fmt.Errorf("legacy executor pending lease = %+v", aborted)
	}
	if _, exists := exec.Leases.TerminalEvidenceFor(pending.ID); exists {
		return fmt.Errorf("legacy executor pending abort recorded evidence")
	}
	card, _ := dir.Card(cardID)
	if card.UsedSlices != 0 || card.DeclaredFreeMiB != cardMemoryMiB {
		return fmt.Errorf("legacy executor pending abort left capacity held: %+v", card)
	}
	row.PendingUnchanged++
	return nil
}

func runDefaultParityChecks(workDir string, row *rawRow) error {
	placement := model.Placement{Node: "parity-node", CardID: "parity-card"}

	manager := lease.New()
	active := manager.Acquire(probePod("parity-manager", 512), placement, 1000)
	if active.ID == "" {
		return fmt.Errorf("parity manager acquire failed")
	}
	released, ok := manager.Claim(active.ID, []model.LeaseState{model.LeaseActive}, model.LeaseReleased, 2000)
	if !ok || released.State != model.LeaseReleased {
		return fmt.Errorf("parity manager claim = %+v ok=%v", released, ok)
	}
	if _, exists := manager.TerminalEvidenceFor(active.ID); exists {
		return fmt.Errorf("parity manager claim recorded evidence")
	}
	row.DefaultParity++

	store, err := lease.OpenStore(filepath.Join(workDir, "parity-store.json"))
	if err != nil {
		return err
	}
	card := probeCard("parity-store-card", "parity-store-node")
	storePlacement := model.Placement{Node: "parity-store-node", CardID: "parity-store-card"}
	created, err := store.Admit(probePod("parity-store", 512), storePlacement, card, 1000)
	if err != nil {
		return err
	}
	completed, err := store.Complete(created.ID, 2000)
	if err != nil || completed.State != model.LeaseReleased {
		return fmt.Errorf("parity store complete = %+v err=%v", completed, err)
	}
	if _, exists := store.TerminalEvidenceFor(created.ID); exists {
		return fmt.Errorf("parity store complete recorded evidence")
	}
	row.DefaultParity++

	fixture := newExecutorFixture("parity-exec", false)
	bound := fixture.exec.Bind(probePod("parity-executor", 512), fixture.placement, 1000)
	if bound.ID == "" {
		return fmt.Errorf("parity executor bind failed")
	}
	if !fixture.exec.Complete(bound.ID, 2000) {
		return fmt.Errorf("parity executor complete failed")
	}
	parityCard, _ := fixture.dir.Card(fixture.cardID)
	if parityCard.UsedSlices != 0 || parityCard.DeclaredFreeMiB != cardMemoryMiB {
		return fmt.Errorf("parity executor completion did not return capacity: %+v", parityCard)
	}
	row.DefaultParity++

	parityStore, err := lease.OpenStore(filepath.Join(workDir, "parity-http-store.json"))
	if err != nil {
		return err
	}
	fixedNow := int64(2000)
	handler, err := admission.NewHandler(admission.Config{
		Store:             parityStore,
		AllowRequestCards: true,
		Now:               func() int64 { return fixedNow },
	})
	if err != nil {
		return err
	}
	mux := handler.Mux()
	admitBody, err := json.Marshal(admission.AdmitRequest{
		Pod:       protocolPodFor(probePod("parity-http-pod", 512)),
		Card:      fullProtocolCard("parity-http-card", "parity-http-node", fixedNow),
		RequestID: "parity-http-admit",
	})
	if err != nil {
		return err
	}
	admitRec := serveMuxJSON(mux, "/admit", admitBody)
	if admitRec.Code != http.StatusOK {
		return fmt.Errorf("parity HTTP admit code = %d body = %s", admitRec.Code, admitRec.Body.String())
	}
	var admitted admission.LeaseResponse
	if err := json.Unmarshal(admitRec.Body.Bytes(), &admitted); err != nil {
		return err
	}
	if admitted.Lease.State != string(model.LeaseActive) {
		return fmt.Errorf("parity HTTP admit state = %q, want active", admitted.Lease.State)
	}
	completeBody, err := json.Marshal(admission.LeaseIDRequest{LeaseID: admitted.Lease.ID, RequestID: "parity-http-complete"})
	if err != nil {
		return err
	}
	completeRec := serveMuxJSON(mux, "/complete", completeBody)
	if completeRec.Code != http.StatusOK {
		return fmt.Errorf("parity HTTP complete code = %d body = %s", completeRec.Code, completeRec.Body.String())
	}
	var completedHTTP admission.LeaseResponse
	if err := json.Unmarshal(completeRec.Body.Bytes(), &completedHTTP); err != nil {
		return err
	}
	if completedHTTP.Lease.State != string(model.LeaseReleased) {
		return fmt.Errorf("parity HTTP complete state = %q, want released", completedHTTP.Lease.State)
	}
	if _, exists := parityStore.TerminalEvidenceFor(admitted.Lease.ID); exists {
		return fmt.Errorf("parity HTTP complete recorded evidence")
	}
	row.DefaultParity++
	return nil
}

func serveMuxJSON(mux *http.ServeMux, path string, body []byte) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, request)
	return recorder
}
