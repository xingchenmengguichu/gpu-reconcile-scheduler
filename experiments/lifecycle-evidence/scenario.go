package main

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"math/rand"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

type fakeClock struct {
	nowMillis atomic.Int64
}

func newFakeClock() *fakeClock {
	return &fakeClock{}
}

func (c *fakeClock) setMillis(value int64) int64 {
	c.nowMillis.Store(value)
	return value
}

func (c *fakeClock) now() int64 {
	return c.nowMillis.Load()
}

type tracePod struct {
	pod                   model.Pod
	arrivalTick           int
	durationTicks         int
	missingPodGone        bool
	missingDeviceReleased bool
	delayed               bool
}

type scenario struct {
	profile profile
	seed    int64
	pods    []tracePod
}

func buildScenario(p profile, seed int64) scenario {
	random := rand.New(rand.NewSource(seedFor(p.Name, seed)))
	sizes := []int64{512, 1024, 1536, 2048}
	pods := make([]tracePod, p.PodCount)
	for index := range pods {
		size := sizes[random.Intn(len(sizes))]
		duration := 3 + random.Intn(4)
		arrival := index * p.ArrivalTicks / p.PodCount
		pods[index] = tracePod{
			pod: model.Pod{
				ID:             fmt.Sprintf("pod-%02d", index),
				Slices:         1,
				MemoryMiB:      size,
				DurationMillis: int64(duration) * logicalClockStepMillis,
				SubmitMillis:   int64(arrival) * logicalClockStepMillis,
				DeadlineMillis: int64(arrival+p.HorizonTicks) * logicalClockStepMillis,
				Tenant:         "tenant-a",
				Sensitive:      index%10 == 0,
			},
			arrivalTick:   arrival,
			durationTicks: duration,
		}
	}
	if len(pods) >= 4 {
		pods[int(seed%4)].missingPodGone = true
		pods[int((seed+1)%4)].missingDeviceReleased = true
		pods[int((seed+2)%4)].delayed = true
	}
	return scenario{profile: p, seed: seed, pods: pods}
}

func seedFor(profileName string, seed int64) int64 {
	hash := fnv.New64a()
	fmt.Fprintf(hash, "%s/%d", profileName, seed)
	return int64(hash.Sum64())
}

type workloadSlot struct {
	occupied                  bool
	priorEvidenceCompleteTick int
}

type workloadCard struct {
	id         string
	node       string
	memoryMiB  int64
	slices     int
	usedMemory int64
	usedSlices int
	slots      []workloadSlot
}

type boundWorkload struct {
	active               bool
	released             bool
	leaseID              string
	cardIndex            int
	slotIndex            int
	doneTick             int
	evidenceCompleteTick int
	partialAttempted     bool
}

func runWorkload(p profile, seed int64, arm string, trace scenario, clock *fakeClock, store *lease.Store, client *admissionclient.Client, row *rawRow) error {
	ctx := context.Background()
	cards := make([]workloadCard, p.CardCount)
	for cardIndex := range cards {
		slots := make([]workloadSlot, cardSlices)
		cards[cardIndex] = workloadCard{
			id:        fmt.Sprintf("card-%02d", cardIndex),
			node:      fmt.Sprintf("node-%02d", cardIndex),
			memoryMiB: cardMemoryMiB,
			slices:    cardSlices,
			slots:     slots,
		}
	}
	bound := make([]boundWorkload, len(trace.pods))
	pending := make([]int, 0, len(trace.pods))
	nextArrival := 0
	strict := strictArm(arm)

	for tick := 0; tick < p.HorizonTicks; tick++ {
		now := clock.setMillis(int64(tick+1) * logicalClockStepMillis)

		// Apply evidence outcomes for pods whose logical completion time passed.
		for podIndex := range trace.pods {
			state := &bound[podIndex]
			if !state.active || state.released {
				continue
			}
			podTrace := trace.pods[podIndex]
			if strict {
				if podTrace.missingPodGone || podTrace.missingDeviceReleased || podTrace.delayed {
					partialTick := state.doneTick + p.EvidenceDelayTicks
					if tick == partialTick && !state.partialAttempted {
						evidence := lease.TerminalEvidence{ObservedAtMillis: now}
						switch {
						case podTrace.missingPodGone:
							evidence.DeviceReleased = true
						case podTrace.missingDeviceReleased:
							evidence.PodGone = true
						case podTrace.delayed:
							evidence.PodGone = true
						}
						requestID := fmt.Sprintf("partial-%02d", podIndex)
						if err := expectClientEvidenceRejected(ctx, store, client, state.leaseID, requestID, evidence, true, admission.ErrorCodeTerminalEvidenceRequired); err != nil {
							return err
						}
						state.partialAttempted = true
						row.RejectedMissingEvidence++
					}
				}
				if tick == state.evidenceCompleteTick {
					evidence := lease.TerminalEvidence{
						PodGone: true, DeviceReleased: true,
						ObservedAtMillis: now, PodGoneAtMillis: now, DeviceReleasedAtMillis: now,
					}
					requestID := fmt.Sprintf("complete-%02d", podIndex)
					response, err := client.CompleteWithEvidence(ctx, state.leaseID, requestID, evidence)
					if err != nil {
						return fmt.Errorf("complete pod %q at tick %d: %w", podTrace.pod.ID, tick, err)
					}
					if response.Lease.State != string(model.LeaseReleased) {
						return fmt.Errorf("complete pod %q state = %q, want released", podTrace.pod.ID, response.Lease.State)
					}
					stored, ok := store.TerminalEvidenceFor(state.leaseID)
					if !ok || stored != evidence {
						return fmt.Errorf("complete pod %q stored evidence = %+v ok=%v, want %+v", podTrace.pod.ID, stored, ok, evidence)
					}
					releaseWorkloadSlot(&cards[state.cardIndex], state.slotIndex, podTrace.pod)
					state.released = true
					row.Completed++
					row.EvidenceDelayTicks += tick - state.doneTick
				}
			} else if tick == state.doneTick {
				requestID := fmt.Sprintf("complete-%02d", podIndex)
				response, err := client.CompleteWithRequestID(ctx, state.leaseID, requestID)
				if err != nil {
					return fmt.Errorf("legacy complete pod %q at tick %d: %w", podTrace.pod.ID, tick, err)
				}
				if response.Lease.State != string(model.LeaseReleased) {
					return fmt.Errorf("legacy complete pod %q state = %q, want released", podTrace.pod.ID, response.Lease.State)
				}
				if _, ok := store.TerminalEvidenceFor(state.leaseID); ok {
					return fmt.Errorf("legacy complete pod %q recorded terminal evidence", podTrace.pod.ID)
				}
				if state.evidenceCompleteTick <= tick {
					return fmt.Errorf("legacy fixture evidence for pod %q was not pending", podTrace.pod.ID)
				}
				releaseWorkloadSlot(&cards[state.cardIndex], state.slotIndex, podTrace.pod)
				state.released = true
				row.Completed++
				row.PrematureRelease++
			}
		}

		// Arrivals in deterministic pod order.
		for nextArrival < len(trace.pods) && trace.pods[nextArrival].arrivalTick <= tick {
			pending = append(pending, nextArrival)
			nextArrival++
		}

		// Admit pending pods with first-fit over cards and slots.
		if len(pending) > 0 {
			remaining := make([]int, 0, len(pending))
			for _, podIndex := range pending {
				podTrace := trace.pods[podIndex]
				cardIndex, slotIndex, ok := findWorkloadSlot(cards, podTrace.pod)
				if !ok {
					remaining = append(remaining, podIndex)
					continue
				}
				card := &cards[cardIndex]
				slot := &card.slots[slotIndex]
				if tick < slot.priorEvidenceCompleteTick {
					row.DuplicateRebind++
				}
				requestID := fmt.Sprintf("admit-%02d", podIndex)
				response, err := client.Admit(ctx, admission.AdmitRequest{
					Pod:       protocolPodFor(podTrace.pod),
					Card:      fullProtocolCard(card.id, card.node, now),
					RequestID: requestID,
				})
				if err != nil {
					return fmt.Errorf("admit pod %q at tick %d: %w", podTrace.pod.ID, tick, err)
				}
				if response.Lease.State != string(model.LeaseActive) {
					return fmt.Errorf("admit pod %q state = %q, want active", podTrace.pod.ID, response.Lease.State)
				}
				evidenceCompleteTick := tick + podTrace.durationTicks + p.EvidenceDelayTicks
				if podTrace.delayed {
					evidenceCompleteTick += p.LateExtraTicks
				}
				if podTrace.missingPodGone || podTrace.missingDeviceReleased {
					evidenceCompleteTick = p.HorizonTicks + 1
				}
				slot.occupied = true
				slot.priorEvidenceCompleteTick = evidenceCompleteTick
				card.usedMemory += podTrace.pod.MemoryMiB
				card.usedSlices += podTrace.pod.Slices
				bound[podIndex] = boundWorkload{
					active:               true,
					leaseID:              response.Lease.ID,
					cardIndex:            cardIndex,
					slotIndex:            slotIndex,
					doneTick:             tick + podTrace.durationTicks,
					evidenceCompleteTick: evidenceCompleteTick,
				}
			}
			pending = remaining
		}

		row.WaitTicks += len(pending)
		for podIndex := range trace.pods {
			state := bound[podIndex]
			if state.active && !state.released && state.doneTick <= tick {
				row.CapacityHeldTicks++
			}
		}
	}
	return nil
}

func findWorkloadSlot(cards []workloadCard, pod model.Pod) (int, int, bool) {
	for cardIndex := range cards {
		card := &cards[cardIndex]
		if card.usedMemory+pod.MemoryMiB > card.memoryMiB || card.usedSlices+pod.Slices > card.slices {
			continue
		}
		for slotIndex := range card.slots {
			if !card.slots[slotIndex].occupied {
				return cardIndex, slotIndex, true
			}
		}
	}
	return -1, -1, false
}

func releaseWorkloadSlot(card *workloadCard, slotIndex int, pod model.Pod) {
	card.slots[slotIndex].occupied = false
	card.usedMemory -= pod.MemoryMiB
	card.usedSlices -= pod.Slices
}

func protocolPodFor(pod model.Pod) protocol.Pod {
	return protocol.Pod{
		ID:             pod.ID,
		PodUID:         pod.PodUID,
		Slices:         pod.Slices,
		MemoryMiB:      pod.MemoryMiB,
		DurationMillis: pod.DurationMillis,
		DeadlineMillis: pod.DeadlineMillis,
		Priority:       pod.Priority,
		Tenant:         pod.Tenant,
		Sensitive:      pod.Sensitive,
	}
}

func fullProtocolCard(cardID, node string, now int64) protocol.Card {
	return protocol.Card{
		ID:               cardID,
		Node:             node,
		Form:             string(model.FormTimeSlice),
		SliceCount:       cardSlices,
		UsedSlices:       0,
		MemoryMiB:        cardMemoryMiB,
		DeclaredFreeMiB:  cardMemoryMiB,
		MeasuredFreeMiB:  cardMemoryMiB,
		MeasuredUsedMiB:  0,
		MeasuredAtMillis: now,
	}
}

func expectClientEvidenceRejected(ctx context.Context, store *lease.Store, client *admissionclient.Client, leaseID, requestID string, evidence lease.TerminalEvidence, complete bool, wantCode string) error {
	beforeRevision := store.Revision()
	beforeLease, ok := store.Manager().Get(leaseID)
	if !ok {
		return fmt.Errorf("evidence probe lease %q not found", leaseID)
	}
	var err error
	if complete {
		_, err = client.CompleteWithEvidence(ctx, leaseID, requestID, evidence)
	} else {
		_, err = client.AbortWithEvidence(ctx, leaseID, requestID, evidence)
	}
	if err == nil {
		return fmt.Errorf("evidence probe for lease %q unexpectedly succeeded", leaseID)
	}
	var apiErr *admissionclient.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != wantCode {
		return fmt.Errorf("evidence probe for lease %q error = %v, want code %q", leaseID, err, wantCode)
	}
	afterRevision := store.Revision()
	if afterRevision != beforeRevision {
		return fmt.Errorf("evidence rejection changed revision from %d to %d", beforeRevision, afterRevision)
	}
	afterLease, ok := store.Manager().Get(leaseID)
	if !ok || afterLease.State != beforeLease.State || afterLease.EndMillis != beforeLease.EndMillis {
		return fmt.Errorf("evidence rejection changed lease %q: before=%+v after=%+v", leaseID, beforeLease, afterLease)
	}
	if _, exists := store.TerminalEvidenceFor(leaseID); exists {
		return fmt.Errorf("evidence rejection stored evidence for lease %q", leaseID)
	}
	return nil
}

func runCell(p profile, seed int64, arm string) (rawRow, error) {
	workDir, err := os.MkdirTemp("", "lifecycle-evidence-")
	if err != nil {
		return rawRow{}, err
	}
	defer func() { _ = os.RemoveAll(workDir) }()

	row := rawRow{Profile: p.Name, Seed: seed, Arm: arm}
	trace := buildScenario(p, seed)
	clock := newFakeClock()
	storePath := filepath.Join(workDir, "workload.json")
	store, err := lease.OpenStore(storePath)
	if err != nil {
		return row, err
	}
	if strictArm(arm) {
		if err := store.SetRequireTerminalEvidence(true); err != nil {
			return row, err
		}
	}
	handler, err := admission.NewHandler(admission.Config{
		Store:                   store,
		AllowRequestCards:       true,
		RequireTerminalEvidence: strictArm(arm),
		Now:                     clock.now,
	})
	if err != nil {
		return row, err
	}
	server := httptest.NewServer(handler.Mux())
	client, err := admissionclient.New(server.URL, "")
	if err != nil {
		server.Close()
		return row, err
	}
	if err := runWorkload(p, seed, arm, trace, clock, store, client, &row); err != nil {
		server.Close()
		return row, err
	}
	if err := runHTTPEvidenceProbes(arm, clock, store, client, &row); err != nil {
		server.Close()
		return row, err
	}
	if err := runHTTPPendingProbe(arm, clock, store, client, &row); err != nil {
		server.Close()
		return row, err
	}
	server.Close()

	if err := runStoreProbes(p, seed, arm, workDir, &row); err != nil {
		return row, err
	}
	if err := runManagerProbes(arm, &row); err != nil {
		return row, err
	}
	if err := runExecutorProbes(arm, &row); err != nil {
		return row, err
	}
	if err := runPreemptionScenario(p, seed, arm, &row); err != nil {
		return row, err
	}
	if err := runDefaultParityChecks(workDir, &row); err != nil {
		return row, err
	}
	return row, nil
}
