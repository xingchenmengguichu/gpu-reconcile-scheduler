package main

import (
	"fmt"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/internal/operations"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/capacityledger"
)

func nextDeterministicValue(state *uint64) uint64 {
	*state = *state*6364136223846793005 + 1442695040888963407
	return *state >> 33
}

func TestDuplicateIndexMatchesNaiveProperty(t *testing.T) {
	state := uint64(experimentSeed)
	for trial := 0; trial < 80; trial++ {
		size := 5 + int(nextDeterministicValue(&state)%45)
		samples := make([]catalogSample, 0, size)
		for index := 0; index < size; index++ {
			uuid := fmt.Sprintf("GPU-%04d", index)
			pci := fmt.Sprintf("0000:%02x:00.0", index)
			node := fmt.Sprintf("node-%d", int(nextDeterministicValue(&state)%4))
			if index > 0 && nextDeterministicValue(&state)%7 == 0 {
				uuid = samples[int(nextDeterministicValue(&state)%uint64(index))].uuid
			}
			if index > 0 && nextDeterministicValue(&state)%11 == 0 {
				peer := samples[int(nextDeterministicValue(&state)%uint64(index))]
				pci = peer.pci
				node = peer.node
			}
			samples = append(samples, catalogSample{uuid: uuid, pci: pci, node: node, cardID: fmt.Sprintf("%s/card-%d", node, index)})
		}
		naiveFound, naiveWork := naiveDuplicateKeys(samples)
		indexedFound, indexedWork := indexedDuplicateKeys(samples)
		if !duplicateKeysEqual(naiveFound, indexedFound) {
			t.Fatalf("trial %d duplicate sets differ: naive=%v indexed=%v", trial, naiveFound, indexedFound)
		}
		if naiveWork != int64(size*(size-1)/2) || indexedWork != int64(2*size) {
			t.Fatalf("trial %d work naive=%d indexed=%d size=%d", trial, naiveWork, indexedWork, size)
		}
	}
}

func TestOperationsIndexMatchesProductionProperty(t *testing.T) {
	state := uint64(experimentSeed)
	for trial := 0; trial < 60; trial++ {
		size := 20 + int(nextDeterministicValue(&state)%80)
		records := make([]operations.Record, 0, size)
		for index := 0; index < size; index++ {
			records = append(records, operations.Record{
				ID:          fmt.Sprintf("op-%d-%d", trial, index),
				Source:      []string{"cli", "api"}[int(nextDeterministicValue(&state)%2)],
				Status:      []string{"ok", "error", "denied"}[int(nextDeterministicValue(&state)%3)],
				Role:        []string{"viewer", "operator", "admin"}[int(nextDeterministicValue(&state)%3)],
				Action:      []string{"catalog.query", "status.query", "alert.confirm", "panel.view"}[int(nextDeterministicValue(&state)%4)],
				Target:      fmt.Sprintf("node-%d", int(nextDeterministicValue(&state)%6)),
				StartedAtMS: int64(1000 + index),
			})
		}
		index := buildOperationsIndex(records)
		query := operationsQuery{
			field: []string{"source", "status", "role", "action", "target"}[int(nextDeterministicValue(&state)%5)],
		}
		switch query.field {
		case "source":
			query.value = []string{"cli", "api"}[int(nextDeterministicValue(&state)%2)]
		case "status":
			query.value = []string{"ok", "error", "denied"}[int(nextDeterministicValue(&state)%3)]
		case "role":
			query.value = []string{"viewer", "operator", "admin"}[int(nextDeterministicValue(&state)%3)]
		case "action":
			query.value = []string{"catalog.query", "status.query", "alert.confirm", "panel.view"}[int(nextDeterministicValue(&state)%4)]
		case "target":
			query.value = fmt.Sprintf("node-%d", int(nextDeterministicValue(&state)%6))
		}
		limit := 1 + int(nextDeterministicValue(&state)%8)
		offset := int(nextDeterministicValue(&state) % 5)
		naivePage, naiveChecks := naiveOperationsFilter(records, query, limit, offset)
		indexedPage, candidateChecks := index.filter(query, limit, offset)
		if !sameStrings(naivePage, indexedPage) {
			t.Fatalf("trial %d naive=%v indexed=%v", trial, naivePage, indexedPage)
		}
		filter := operations.Filter{Limit: limit, Offset: offset}
		switch query.field {
		case "source":
			filter.Source = query.value
		case "status":
			filter.Status = query.value
		case "role":
			filter.Role = query.value
		case "action":
			filter.Action = query.value
		case "target":
			filter.Target = query.value
		}
		productionPage, _ := operations.FilterRecords(records, filter)
		productionIDs := make([]string, 0, len(productionPage))
		for _, record := range productionPage {
			productionIDs = append(productionIDs, record.ID)
		}
		if !sameStrings(indexedPage, productionIDs) {
			t.Fatalf("trial %d production mismatch query=%+v indexed=%v production=%v", trial, query, indexedPage, productionIDs)
		}
		if naiveChecks != int64(len(records)) || candidateChecks > naiveChecks {
			t.Fatalf("trial %d checks naive=%d candidates=%d size=%d", trial, naiveChecks, candidateChecks, len(records))
		}
	}
}

func TestLedgerReplayIndexMatchesLinearScanProperty(t *testing.T) {
	state := uint64(experimentSeed)
	for trial := 0; trial < 60; trial++ {
		size := 4 + int(nextDeterministicValue(&state)%40)
		history := make([]capacityledger.Transaction, 0, size)
		for index := 0; index < size; index++ {
			history = append(history, capacityledger.Transaction{
				ID:             fmt.Sprintf("tx-%d-%d", trial, index),
				IdempotencyKey: fmt.Sprintf("key-%d-%d", trial, index),
				Kind:           capacityledger.KindReserve,
				Region:         "region-a",
				Epoch:          1,
				PlanVersion:    1,
				ReferenceID:    fmt.Sprintf("res-%d", index),
				AtMillis:       int64(index + 1),
				Entries: []capacityledger.Entry{
					{Account: "free/region-a", Resource: capacityledger.ResourceCards, Delta: -1},
					{Account: "reserved/region-a/tenant-a", Resource: capacityledger.ResourceCards, Delta: 1},
				},
			})
		}
		index := buildLedgerIndex(history)
		queries := append([]capacityledger.Transaction(nil), history...)
		conflict := history[0].Clone()
		conflict.ReferenceID = "res-conflict"
		queries = append(queries, conflict)
		for _, query := range queries {
			naivePosition, naiveConflict, naiveSteps := linearLedgerLookup(history, query)
			indexPosition, indexConflict, indexSteps := index.lookup(history, query)
			if naivePosition != indexPosition || naiveConflict != indexConflict {
				t.Fatalf("trial %d query=%q naive=(%d,%t) index=(%d,%t)", trial, query.IdempotencyKey, naivePosition, naiveConflict, indexPosition, indexConflict)
			}
			if naiveSteps < 1 || indexSteps != 1 || indexSteps > naiveSteps {
				t.Fatalf("trial %d steps naive=%d index=%d", trial, naiveSteps, indexSteps)
			}
		}
	}
}

func BenchmarkDuplicateIndexNaive(b *testing.B) {
	samples := catalogFixture(512)
	b.ReportAllocs()
	for index := 0; index < b.N; index++ {
		_, _ = naiveDuplicateKeys(samples)
	}
}

func BenchmarkDuplicateIndexMap(b *testing.B) {
	samples := catalogFixture(512)
	b.ReportAllocs()
	for index := 0; index < b.N; index++ {
		_, _ = indexedDuplicateKeys(samples)
	}
}

func BenchmarkOperationsFilterNaive(b *testing.B) {
	records := operationsFixture(240)
	query := operationsQuery{field: "role", value: "operator"}
	b.ReportAllocs()
	for index := 0; index < b.N; index++ {
		_, _ = naiveOperationsFilter(records, query, 7, 3)
	}
}

func BenchmarkOperationsFilterIndexed(b *testing.B) {
	records := operationsFixture(240)
	index := buildOperationsIndex(records)
	query := operationsQuery{field: "role", value: "operator"}
	b.ReportAllocs()
	b.ResetTimer()
	for iteration := 0; iteration < b.N; iteration++ {
		_, _ = index.filter(query, 7, 3)
	}
}

func BenchmarkLedgerLookupLinear(b *testing.B) {
	history := make([]capacityledger.Transaction, 0, 512)
	for index := 0; index < 512; index++ {
		history = append(history, capacityledger.Transaction{
			ID: fmt.Sprintf("tx-%d", index), IdempotencyKey: fmt.Sprintf("key-%d", index),
			Kind: capacityledger.KindReserve, Region: "region-a", Epoch: 1, PlanVersion: 1,
			ReferenceID: fmt.Sprintf("res-%d", index), AtMillis: int64(index),
		})
	}
	target := history[len(history)-1]
	b.ReportAllocs()
	for index := 0; index < b.N; index++ {
		_, _, _ = linearLedgerLookup(history, target)
	}
}

func BenchmarkLedgerLookupIndex(b *testing.B) {
	history := make([]capacityledger.Transaction, 0, 512)
	for index := 0; index < 512; index++ {
		history = append(history, capacityledger.Transaction{
			ID: fmt.Sprintf("tx-%d", index), IdempotencyKey: fmt.Sprintf("key-%d", index),
			Kind: capacityledger.KindReserve, Region: "region-a", Epoch: 1, PlanVersion: 1,
			ReferenceID: fmt.Sprintf("res-%d", index), AtMillis: int64(index),
		})
	}
	index := buildLedgerIndex(history)
	target := history[len(history)-1]
	b.ReportAllocs()
	b.ResetTimer()
	for iteration := 0; iteration < b.N; iteration++ {
		_, _, _ = index.lookup(history, target)
	}
}
