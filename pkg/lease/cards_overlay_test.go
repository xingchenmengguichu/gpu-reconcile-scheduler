package lease

import (
	"fmt"
	"math/rand"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func overlayRandomCard(random *rand.Rand, index int) model.Card {
	sliceCount := random.Intn(9)
	usedSlices := 0
	if sliceCount > 0 {
		usedSlices = random.Intn(sliceCount + 1)
	}
	memory := int64(random.Intn(16385))
	declaredFree := int64(random.Intn(int(memory) + 1))
	measuredFree := int64(random.Intn(int(memory) + 1))
	measuredUsed := int64(random.Intn(int(memory) + 1))
	stamps := []int64{0, -1, 500, 1000, 1500, 2000, 2500, 3000, 4000, 5000}
	return model.Card{
		ID:                      fmt.Sprintf("card-%d", index%4),
		Node:                    fmt.Sprintf("node-%d", index%2),
		SliceCount:              sliceCount,
		UsedSlices:              usedSlices,
		MeasuredSliceKnown:      random.Intn(2) == 0,
		MeasuredUsedSlices:      random.Intn(sliceCount + 1),
		MemoryMiB:               memory,
		DeclaredFreeMiB:         declaredFree,
		DeclaredSampledAtMillis: stamps[random.Intn(len(stamps))],
		MeasuredFreeMiB:         measuredFree,
		MeasuredUsedMiB:         measuredUsed,
		MeasuredAtMillis:        stamps[random.Intn(len(stamps))],
	}
}

func overlayRandomLease(random *rand.Rand, index int) model.Lease {
	states := []model.LeaseState{
		model.LeasePending, model.LeaseActive, model.LeaseReleased,
		model.LeaseExpired, model.LeaseFailed,
	}
	podUIDs := []string{"", "pod-a", "pod-b", "pod-c"}
	cardIDs := []string{"card-0", "card-1", "card-2", "card-3", "card-other"}
	stamps := []int64{0, -1, 500, 1000, 1500, 2000, 2500, 3000, 4000, 5000}
	return model.Lease{
		ID:               fmt.Sprintf("lease-%d", index),
		PodUID:           podUIDs[random.Intn(len(podUIDs))],
		Placement:        model.Placement{Node: "node-0", CardID: cardIDs[random.Intn(len(cardIDs))]},
		State:            states[random.Intn(len(states))],
		StartMillis:      stamps[random.Intn(len(stamps))],
		ActivationMillis: stamps[random.Intn(len(stamps))],
		Slices:           random.Intn(5) - 1,
		MemoryMiB:        int64(random.Intn(8193)) - 512,
	}
}

func overlayFilterExcluding(leases []model.Lease, podUID string) []model.Lease {
	if podUID == "" {
		return leases
	}
	filtered := make([]model.Lease, 0, len(leases))
	for _, live := range leases {
		if live.PodUID == podUID {
			continue
		}
		filtered = append(filtered, live)
	}
	return filtered
}

func TestOverlayMatchesEffectiveCardRandomized(t *testing.T) {
	random := rand.New(rand.NewSource(20261230))
	for iteration := 0; iteration < 1500; iteration++ {
		leaseCount := random.Intn(8) + 1
		leases := make([]model.Lease, 0, leaseCount)
		for index := 0; index < leaseCount; index++ {
			lease := overlayRandomLease(random, index)
			leases = append(leases, lease)
			if random.Intn(5) == 0 {
				// Duplicate POD UIDs and lease records must not change the sum.
				leases = append(leases, lease)
			}
		}
		cardCount := random.Intn(4) + 1
		cards := make([]model.Card, 0, cardCount)
		for index := 0; index < cardCount; index++ {
			card := overlayRandomCard(random, iteration+index)
			cards = append(cards, card)
			if random.Intn(4) == 0 {
				sameID := card
				sameID.MeasuredAtMillis += 100
				sameID.DeclaredSampledAtMillis += 100
				cards = append(cards, sameID)
			}
		}
		withCards := NewOverlay(leases, cards...)
		withoutCards := NewOverlay(leases)
		for _, card := range cards {
			want := EffectiveCard(card, leases)
			if got := withCards.EffectiveCard(card); got != want {
				t.Fatalf("iteration %d card %+v: indexed overlay = %+v, want %+v", iteration, card, got, want)
			}
			if got := withoutCards.EffectiveCard(card); got != want {
				t.Fatalf("iteration %d card %+v: lease-only overlay = %+v, want %+v", iteration, card, got, want)
			}
			for _, podUID := range []string{"", "pod-a", "pod-b", "pod-c", "pod-missing"} {
				wantExcluding := EffectiveCard(card, overlayFilterExcluding(leases, podUID))
				if got := withCards.EffectiveCardExcluding(card, podUID); got != wantExcluding {
					t.Fatalf("iteration %d card %+v pod %q: indexed overlay = %+v, want %+v", iteration, card, podUID, got, wantExcluding)
				}
				if got := withoutCards.EffectiveCardExcluding(card, podUID); got != wantExcluding {
					t.Fatalf("iteration %d card %+v pod %q: lease-only overlay = %+v, want %+v", iteration, card, podUID, got, wantExcluding)
				}
			}
		}
	}
}

func TestOverlayMatchesEffectiveCardForExtremeLeases(t *testing.T) {
	maxInt := int(^uint(0) >> 1)
	maxInt64 := int64(^uint64(0) >> 1)
	card := model.Card{
		ID: "card-a", Node: "node-a", SliceCount: 4, UsedSlices: 0,
		MemoryMiB: 4096, DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096,
		MeasuredAtMillis: 1000,
	}
	leases := []model.Lease{
		{
			ID: "lease-1", PodUID: "pod-a", State: model.LeaseActive,
			Placement: model.Placement{CardID: "card-a"}, Slices: maxInt, MemoryMiB: maxInt64,
			StartMillis: 2000,
		},
		{
			ID: "lease-2", PodUID: "pod-b", State: model.LeasePending,
			Placement: model.Placement{CardID: "card-a"}, Slices: maxInt, MemoryMiB: maxInt64,
			StartMillis: 2000,
		},
	}
	overlay := NewOverlay(leases, card)
	if got, want := overlay.EffectiveCard(card), EffectiveCard(card, leases); got != want {
		t.Fatalf("extreme overlay = %+v, want %+v", got, want)
	}
	if got, want := overlay.EffectiveCardExcluding(card, "pod-a"), EffectiveCard(card, leases[1:]); got != want {
		t.Fatalf("extreme exclusion overlay = %+v, want %+v", got, want)
	}
	if got, want := overlay.EffectiveCardExcluding(card, "pod-b"), EffectiveCard(card, leases[:1]); got != want {
		t.Fatalf("extreme exclusion overlay = %+v, want %+v", got, want)
	}
}

func benchmarkOverlayInputs() ([]model.Card, []model.Lease) {
	cards := make([]model.Card, 16)
	for index := range cards {
		cards[index] = model.Card{
			ID: fmt.Sprintf("card-%d", index), Node: fmt.Sprintf("node-%d", index%4),
			SliceCount: 8, UsedSlices: index % 3, MemoryMiB: 16384,
			DeclaredFreeMiB: 12288, MeasuredFreeMiB: 11264, MeasuredUsedMiB: 5120,
			MeasuredAtMillis: 1000, DeclaredSampledAtMillis: 900,
		}
	}
	leases := make([]model.Lease, 0, 512)
	for index := 0; index < 512; index++ {
		card := cards[index%len(cards)]
		state := model.LeaseActive
		activation := int64(1000)
		if index%3 == 0 {
			state = model.LeasePending
			activation = 0
		}
		leases = append(leases, model.Lease{
			ID:          fmt.Sprintf("lease-%d", index),
			PodUID:      fmt.Sprintf("pod-%d", index%64),
			State:       state,
			Placement:   model.Placement{Node: card.Node, CardID: card.ID},
			StartMillis: 1000, ActivationMillis: activation,
			Slices: 1, MemoryMiB: 1024,
		})
	}
	return cards, leases
}

func BenchmarkEffectiveCardScan(b *testing.B) {
	cards, leases := benchmarkOverlayInputs()
	b.ReportAllocs()
	b.ResetTimer()
	for iteration := 0; iteration < b.N; iteration++ {
		for _, card := range cards {
			_ = EffectiveCard(card, leases)
		}
	}
}

func BenchmarkOverlayEffectiveCard(b *testing.B) {
	cards, leases := benchmarkOverlayInputs()
	overlay := NewOverlay(leases, cards...)
	podUIDs := make([]string, 64)
	for index := range podUIDs {
		podUIDs[index] = fmt.Sprintf("pod-%d", index)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for iteration := 0; iteration < b.N; iteration++ {
		podUID := podUIDs[iteration%len(podUIDs)]
		for _, card := range cards {
			_ = overlay.EffectiveCardExcluding(card, podUID)
		}
	}
}
