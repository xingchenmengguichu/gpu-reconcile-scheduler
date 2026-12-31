package main

import (
	"errors"
	"fmt"
	"strings"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/placement"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scheduling"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

const everyCardOccupiedMessage = "admission model: every card already has a live lease"

func fixtureCards(nowMillis int64) []model.Card {
	return []model.Card{
		fixtureCard(cardZeroID, nowMillis),
		fixtureCard(cardOneID, nowMillis),
	}
}

func fixtureCard(cardID string, nowMillis int64) model.Card {
	return model.Card{
		ID:                 cardID,
		Node:               nodeID,
		Form:               model.FormTimeSlice,
		SliceCount:         cardSliceCount,
		UsedSlices:         0,
		MeasuredUsedSlices: 0,
		MeasuredSliceKnown: true,
		MemoryMiB:          cardMemoryMiB,
		DeclaredFreeMiB:    cardMemoryMiB,
		DeclaredKnown:      true,
		DeclaredSource:     model.DeclaredSourceStaticCapacity,
		MeasuredFreeMiB:    cardMemoryMiB,
		MeasuredUsedMiB:    0,
		MeasuredAtMillis:   nowMillis,
	}
}

func fixtureDevices() []placement.Device {
	return []placement.Device{
		{
			PoolID:            nodeID,
			DeviceID:          gpuZeroDeviceName,
			CardID:            cardZeroID,
			CapacitySlices:    cardSliceCount,
			CapacityMemoryMiB: cardMemoryMiB,
			Healthy:           true,
		},
		{
			PoolID:            nodeID,
			DeviceID:          gpuOneDeviceName,
			CardID:            cardOneID,
			CapacitySlices:    cardSliceCount,
			CapacityMemoryMiB: cardMemoryMiB,
			Healthy:           true,
		},
	}
}

func fixturePlanner() placement.Planner {
	return placement.Planner{
		Gate:    reconcile.Gate{MarginMiB: gateMarginMiB, MaxAgeMillis: telemetryMaxAgeMillis},
		Checker: feasibility.Checker{},
		Policy: scheduling.Policy{
			Base: scoring.Scorer{Weights: scoring.Weights{Interference: 1, Packing: 1}},
		},
	}
}

func primaryPod(trial int, prefix string) model.Pod {
	return model.Pod{
		ID:        fmt.Sprintf("pod-%s-%d", prefix, trial),
		PodUID:    fmt.Sprintf("uid-%s-%d", prefix, trial),
		Slices:    primaryPodSliceCount,
		MemoryMiB: primaryPodMemoryMiB,
	}
}

func smallPod(trial int, prefix string) model.Pod {
	return model.Pod{
		ID:        fmt.Sprintf("pod-%s-%d", prefix, trial),
		PodUID:    fmt.Sprintf("uid-%s-%d", prefix, trial),
		Slices:    primaryPodSliceCount,
		MemoryMiB: smallPodMemoryMiB,
	}
}

func liveLeaseCountForCard(leases []model.Lease, cardID string) int {
	count := 0
	for _, current := range leases {
		if current.State != model.LeasePending && current.State != model.LeaseActive {
			continue
		}
		if current.Placement.CardID == cardID {
			count++
		}
	}
	return count
}

func totalLiveLeases(leases []model.Lease) int {
	count := 0
	for _, current := range leases {
		if current.State == model.LeasePending || current.State == model.LeaseActive {
			count++
		}
	}
	return count
}

// selectWithOneLiveLeasePerCard models the admission selection contract:
// max-live-leases-per-card=1 removes occupied cards before the shared planner
// runs, while the planner still applies the measured gate, feasibility, live
// lease overlay, scoring, and exact device selection.
func selectWithOneLiveLeasePerCard(planner placement.Planner, nowMillis int64, pod model.Pod, cards []model.Card, leases []model.Lease) (placement.Plan, error) {
	candidates := make([]model.Card, 0, len(cards))
	for _, card := range cards {
		if liveLeaseCountForCard(leases, card.ID) == 0 {
			candidates = append(candidates, card)
		}
	}
	if len(candidates) == 0 {
		return placement.Plan{}, errors.New(everyCardOccupiedMessage)
	}
	return planner.Decide(nowMillis, pod, candidates, leases, fixtureDevices())
}

func exactDeviceIdentity(plan placement.Plan) string {
	return plan.PoolID + "/" + plan.DeviceID
}

func deterministicClaimName(pod model.Pod) string {
	var builder strings.Builder
	for _, character := range strings.ToLower(pod.ID) {
		if (character >= 'a' && character <= 'z') || (character >= '0' && character <= '9') || character == '-' {
			builder.WriteRune(character)
		} else {
			builder.WriteByte('-')
		}
	}
	trimmed := strings.Trim(builder.String(), "-")
	if trimmed == "" {
		return "gpu-claim-pod"
	}
	return "gpu-claim-" + trimmed
}

func deterministicClaimID(pod model.Pod) string {
	return claimNamespace + "/" + deterministicClaimName(pod)
}

func deterministicAllocationID(pod model.Pod) string {
	return claimNamespace + "/" + pod.ID + "/" + pod.PodUID
}

func deterministicClaimUID(pod model.Pod) string {
	return "claim-uid-" + pod.PodUID
}

func activeLeaseFromPlan(leaseID string, plan placement.Plan, pod model.Pod, nowMillis int64) model.Lease {
	return model.Lease{
		ID:               leaseID,
		PodID:            pod.ID,
		PodUID:           pod.PodUID,
		Placement:        model.Placement{Node: plan.Placement.Node, CardID: plan.Placement.CardID},
		State:            model.LeaseActive,
		StartMillis:      nowMillis,
		ActivationMillis: nowMillis,
		PodBoundMillis:   nowMillis,
		LastActiveMillis: nowMillis,
		DeviceID:         exactDeviceIdentity(plan),
		ClaimID:          deterministicClaimID(pod),
		ClaimUID:         deterministicClaimUID(pod),
		AllocationID:     deterministicAllocationID(pod),
		Source:           deviceSourceLabel,
		Slices:           pod.Slices,
		MemoryMiB:        pod.MemoryMiB,
	}
}

func releaseEvidence(current model.Lease, podGoneAtMillis, deviceReleasedAtMillis int64) lease.TerminalEvidence {
	return lease.TerminalEvidence{
		PodGone:                true,
		DeviceReleased:         true,
		ObservedAtMillis:       deviceReleasedAtMillis,
		PodGoneAtMillis:        podGoneAtMillis,
		DeviceReleasedAtMillis: deviceReleasedAtMillis,
		LeaseID:                current.ID,
		PodUID:                 current.PodUID,
		CardID:                 current.Placement.CardID,
		Node:                   current.Placement.Node,
		DeviceID:               current.DeviceID,
		PartitionID:            current.PartitionID,
		ClaimUID:               current.ClaimUID,
		ObservedBy:             "observer",
	}
}

// evidenceMatchesLease applies the v2 ordered evidence and identity rules to
// one active lease for the deterministic model.
func evidenceMatchesLease(current model.Lease, evidence lease.TerminalEvidence, nowMillis int64) bool {
	if current.State != model.LeaseActive && current.State != model.LeasePending {
		return false
	}
	if !evidence.PodGone || !evidence.DeviceReleased {
		return false
	}
	if evidence.PodGoneAtMillis <= 0 || evidence.DeviceReleasedAtMillis <= 0 {
		return false
	}
	lowerBound := current.StartMillis
	if current.ActivationMillis > lowerBound {
		lowerBound = current.ActivationMillis
	}
	if current.PodBoundMillis > lowerBound {
		lowerBound = current.PodBoundMillis
	}
	if evidence.PodGoneAtMillis < lowerBound || evidence.DeviceReleasedAtMillis < evidence.PodGoneAtMillis {
		return false
	}
	if evidence.ObservedAtMillis < 0 || evidence.ObservedAtMillis > nowMillis || evidence.DeviceReleasedAtMillis > nowMillis {
		return false
	}
	if nowMillis-evidence.DeviceReleasedAtMillis > lease.DefaultEvidenceMaxAgeMillis {
		return false
	}
	if evidence.LeaseID != current.ID || evidence.PodUID != current.PodUID ||
		evidence.CardID != current.Placement.CardID || evidence.Node != current.Placement.Node ||
		evidence.DeviceID != current.DeviceID || evidence.PartitionID != current.PartitionID ||
		evidence.ClaimUID != current.ClaimUID {
		return false
	}
	return true
}
