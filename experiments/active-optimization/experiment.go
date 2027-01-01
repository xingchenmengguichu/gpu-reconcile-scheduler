package main

import (
	"errors"
	"fmt"
	"sort"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/internal/operations"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/capacityledger"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/catalog"
)

const (
	evidenceClassOptimization       = "deterministic_model"
	experimentSeed            int64 = 20270101

	scenarioCatalogIndex = "catalog_duplicate_index"
	scenarioOperations   = "operations_filter_index"
	scenarioLedgerReplay = "ledger_idempotency_index"

	armNaive   = "naive"
	armIndexed = "indexed"
)

type metricRow struct {
	Scenario      string
	Arm           string
	Size          int
	EvidenceClass string
	Metric        string
	Observed      int64
	Expected      int64
	Pass          bool
}

type catalogSample struct {
	uuid     string
	pci      string
	node     string
	cardID   string
	declared catalog.DeclaredSample
}

func addMetric(rows *[]metricRow, scenario, arm string, size int, metric string, observed, expected int64) {
	*rows = append(*rows, metricRow{
		Scenario: scenario, Arm: arm, Size: size, EvidenceClass: evidenceClassOptimization,
		Metric: metric, Observed: observed, Expected: expected, Pass: observed == expected,
	})
}

func addBool(rows *[]metricRow, scenario, arm string, size int, metric string, value bool) {
	observed := int64(0)
	if value {
		observed = 1
	}
	addMetric(rows, scenario, arm, size, metric, observed, 1)
}

func boolInt(value bool) int64 {
	if value {
		return 1
	}
	return 0
}

func failedCheckCount(rows []metricRow) int {
	failed := 0
	for _, row := range rows {
		if !row.Pass {
			failed++
		}
	}
	return failed
}

func catalogFixture(size int) []catalogSample {
	samples := make([]catalogSample, 0, size)
	for index := 0; index < size; index++ {
		node := fmt.Sprintf("node-%d", index%4)
		uuid := fmt.Sprintf("GPU-%04d", index)
		pci := fmt.Sprintf("0000:%02x:00.0", index)
		if index == 1 || index == 2 {
			uuid = "GPU-DUPLICATE"
		}
		if index == 3 || index == 4 {
			node = "node-0"
			pci = "0000:ff:00.0"
		}
		cardID := fmt.Sprintf("%s/card-%d", node, index)
		samples = append(samples, catalogSample{
			uuid: uuid, pci: pci, node: node, cardID: cardID,
			declared: catalog.DeclaredSample{
				Cluster: "cluster-a", Node: node, CardID: cardID,
				UUID: uuid, PCIAddress: pci, Form: catalog.FormTimeSlice,
				SliceCount: 4, MemoryMiB: 8192, FreeSlices: 4, FreeMemoryMiB: 8192, Static: true,
			},
		})
	}
	return samples
}

func naiveDuplicateKeys(samples []catalogSample) (map[string]int, int64) {
	found := make(map[string]int)
	comparisons := int64(0)
	for left := 0; left < len(samples); left++ {
		for right := left + 1; right < len(samples); right++ {
			comparisons++
			if samples[left].uuid != "" && samples[left].uuid == samples[right].uuid {
				found["uuid:"+samples[left].uuid]++
			}
			if samples[left].node == samples[right].node && samples[left].pci != "" && samples[left].pci == samples[right].pci {
				found["pci:"+samples[left].node+":"+samples[left].pci]++
			}
		}
	}
	return found, comparisons
}

func indexedDuplicateKeys(samples []catalogSample) (map[string]int, int64) {
	uuidCounts := make(map[string]int, len(samples))
	pciCounts := make(map[string]int, len(samples))
	work := int64(0)
	for _, sample := range samples {
		if sample.uuid != "" {
			uuidCounts[sample.uuid]++
		}
		work++
		if sample.pci != "" {
			pciCounts[sample.node+"\x00"+sample.pci]++
		}
		work++
	}
	found := make(map[string]int)
	for uuid, count := range uuidCounts {
		if count > 1 {
			found["uuid:"+uuid] = count * (count - 1) / 2
		}
	}
	for key, count := range pciCounts {
		if count > 1 {
			parts := splitOnce(key, '\x00')
			found["pci:"+parts[0]+":"+parts[1]] = count * (count - 1) / 2
		}
	}
	return found, work
}

func splitOnce(value string, separator byte) [2]string {
	for index := 0; index < len(value); index++ {
		if value[index] == separator {
			return [2]string{value[:index], value[index+1:]}
		}
	}
	return [2]string{value, ""}
}

func duplicatePairTotal(found map[string]int) int64 {
	total := int64(0)
	for _, count := range found {
		total += int64(count)
	}
	return total
}

func duplicateKeysEqual(left, right map[string]int) bool {
	if len(left) != len(right) {
		return false
	}
	for key, value := range left {
		if right[key] != value {
			return false
		}
	}
	return true
}

func productionDuplicateConflictCount(samples []catalogSample) (int64, error) {
	declared := make([]catalog.DeclaredSample, 0, len(samples))
	for _, sample := range samples {
		declared = append(declared, sample.declared)
	}
	snapshot, err := catalog.Reconcile(catalog.Config{NowMillis: 1000, MaxAgeMillis: 1000}, declared, nil, nil)
	if err != nil {
		return 0, err
	}
	conflicts := int64(0)
	for _, difference := range snapshot.Differences {
		switch difference.Kind {
		case catalog.DifferenceDuplicateUUID, catalog.DifferenceDuplicatePCI:
			conflicts++
		}
	}
	return conflicts, nil
}

func runCatalogDuplicateScenario() ([]metricRow, error) {
	rows := make([]metricRow, 0, 48)
	sizes := []int{8, 32, 128, 512}
	for _, size := range sizes {
		samples := catalogFixture(size)
		naiveFound, naiveWork := naiveDuplicateKeys(samples)
		indexedFound, indexedWork := indexedDuplicateKeys(samples)
		equal := duplicateKeysEqual(naiveFound, indexedFound)
		productionCount, err := productionDuplicateConflictCount(samples)
		if err != nil {
			return nil, fmt.Errorf("catalog size %d: %w", size, err)
		}
		for _, arm := range []struct {
			name string
			work int64
			want int64
		}{
			{armNaive, naiveWork, int64(size * (size - 1) / 2)},
			{armIndexed, indexedWork, int64(size * 2)},
		} {
			addMetric(&rows, scenarioCatalogIndex, arm.name, size, "work_units", arm.work, arm.want)
			addMetric(&rows, scenarioCatalogIndex, arm.name, size, "duplicate_groups", int64(len(indexedFound)), 2)
			addMetric(&rows, scenarioCatalogIndex, arm.name, size, "duplicate_pairs", duplicatePairTotal(indexedFound), 2)
			addBool(&rows, scenarioCatalogIndex, arm.name, size, "outputs_equal", equal)
			addMetric(&rows, scenarioCatalogIndex, arm.name, size, "production_conflicts", productionCount, 4)
		}
	}
	return rows, nil
}

func operationsFixture(size int) []operations.Record {
	statuses := []string{"ok", "error", "denied"}
	roles := []string{"viewer", "operator", "admin"}
	actions := []string{"catalog.query", "status.query", "alert.confirm", "panel.view"}
	records := make([]operations.Record, 0, size)
	for index := 0; index < size; index++ {
		source := "cli"
		if index%2 == 1 {
			source = "api"
		}
		records = append(records, operations.Record{
			ID:             fmt.Sprintf("op-%04d", index),
			Source:         source,
			Status:         statuses[index%len(statuses)],
			Role:           roles[index%len(roles)],
			Action:         actions[index%len(actions)],
			Target:         fmt.Sprintf("node-%d", index%8),
			Actor:          fmt.Sprintf("actor-%d", index%5),
			StartedAtMS:    int64(1000 + index),
			EndedAtMS:      int64(1000 + index),
			Output:         []string{"fixture record"},
			AuditSequence:  uint64(index + 1),
			Command:        "fixture",
			RequestID:      fmt.Sprintf("req-%04d", index),
			IdempotencyKey: fmt.Sprintf("idem-%04d", index),
		})
	}
	return records
}

type operationsQuery struct {
	field string
	value string
}

func operationsQueries() []operationsQuery {
	queries := make([]operationsQuery, 0, 17)
	for _, value := range []string{"cli", "api"} {
		queries = append(queries, operationsQuery{"source", value})
	}
	for _, value := range []string{"ok", "error", "denied"} {
		queries = append(queries, operationsQuery{"status", value})
	}
	for _, value := range []string{"viewer", "operator", "admin"} {
		queries = append(queries, operationsQuery{"role", value})
	}
	for _, value := range []string{"catalog.query", "status.query", "alert.confirm"} {
		queries = append(queries, operationsQuery{"action", value})
	}
	for index := 0; index < 6; index++ {
		queries = append(queries, operationsQuery{"target", fmt.Sprintf("node-%d", index)})
	}
	return queries
}

func recordValue(record operations.Record, field string) string {
	switch field {
	case "source":
		return record.Source
	case "status":
		return record.Status
	case "role":
		return record.Role
	case "action":
		return record.Action
	case "target":
		return record.Target
	default:
		return ""
	}
}

func operationsFilter(record operations.Record, query operationsQuery) bool {
	return recordValue(record, query.field) == query.value
}

func sortOperationsRecords(records []operations.Record) {
	sort.SliceStable(records, func(left, right int) bool {
		if records[left].StartedAtMS != records[right].StartedAtMS {
			return records[left].StartedAtMS > records[right].StartedAtMS
		}
		if records[left].Source != records[right].Source {
			return records[left].Source < records[right].Source
		}
		return records[left].ID < records[right].ID
	})
}

func pageOperationIDs(records []operations.Record, limit, offset int) []string {
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 {
		limit = operations.DefaultListLimit
	}
	if offset >= len(records) {
		return []string{}
	}
	end := offset + limit
	if end > len(records) {
		end = len(records)
	}
	page := make([]string, 0, end-offset)
	for _, record := range records[offset:end] {
		page = append(page, record.ID)
	}
	return page
}

func naiveOperationsFilter(records []operations.Record, query operationsQuery, limit, offset int) ([]string, int64) {
	matched := make([]operations.Record, 0)
	checks := int64(0)
	for _, record := range records {
		checks++
		if operationsFilter(record, query) {
			matched = append(matched, record)
		}
	}
	sortOperationsRecords(matched)
	return pageOperationIDs(matched, limit, offset), checks
}

type operationsIndex struct {
	buckets map[string]map[string][]operations.Record
	work    int64
}

func buildOperationsIndex(records []operations.Record) operationsIndex {
	index := operationsIndex{buckets: make(map[string]map[string][]operations.Record)}
	for _, field := range []string{"source", "status", "role", "action", "target"} {
		index.buckets[field] = make(map[string][]operations.Record)
		for _, record := range records {
			value := recordValue(record, field)
			index.buckets[field][value] = append(index.buckets[field][value], record)
			index.work++
		}
	}
	for field, values := range index.buckets {
		for value, bucket := range values {
			sortOperationsRecords(bucket)
			index.buckets[field][value] = bucket
		}
	}
	return index
}

func (index operationsIndex) filter(query operationsQuery, limit, offset int) ([]string, int64) {
	values, ok := index.buckets[query.field]
	if !ok {
		return []string{}, 0
	}
	bucket := values[query.value]
	checks := int64(len(bucket))
	return pageOperationIDs(bucket, limit, offset), checks
}

func sameStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

func operationsFilterEqual(left operations.Record, right operations.Record) bool {
	return left.ID == right.ID && left.Source == right.Source && left.Status == right.Status &&
		left.Role == right.Role && left.Action == right.Action && left.Target == right.Target &&
		left.StartedAtMS == right.StartedAtMS
}

func runOperationsFilterScenario() ([]metricRow, error) {
	rows := make([]metricRow, 0, 24)
	sizes := []int{120, 240}
	queries := operationsQueries()
	const limit = 7
	const offset = 3
	for _, size := range sizes {
		records := operationsFixture(size)
		index := buildOperationsIndex(records)
		naiveTotal := int64(0)
		candidateTotal := int64(0)
		resultsEqual := true
		paginationEqual := true
		productionMatches := true
		for _, query := range queries {
			naivePage, naiveChecks := naiveOperationsFilter(records, query, limit, offset)
			indexedPage, candidateChecks := index.filter(query, limit, offset)
			naiveTotal += naiveChecks
			candidateTotal += candidateChecks
			if !sameStrings(naivePage, indexedPage) {
				resultsEqual = false
			}
			if len(naivePage) > limit || len(indexedPage) > limit {
				paginationEqual = false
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
			default:
				return nil, fmt.Errorf("unknown query field %q", query.field)
			}
			productionPage, _ := operations.FilterRecords(records, filter)
			productionIDs := make([]string, 0, len(productionPage))
			for _, record := range productionPage {
				productionIDs = append(productionIDs, record.ID)
			}
			if !sameStrings(indexedPage, productionIDs) {
				productionMatches = false
			}
		}
		naiveExpected := int64(size * len(queries))
		indexBuildExpected := int64(size * 5)
		candidateExpected := int64(size) + int64(size) + int64(size) + int64(size*3/4) + int64(size*3/4)
		indexTotalExpected := indexBuildExpected + candidateExpected
		addMetric(&rows, scenarioOperations, armNaive, size, "work_units", naiveTotal, naiveExpected)
		addMetric(&rows, scenarioOperations, armIndexed, size, "work_units", index.work+candidateTotal, indexTotalExpected)
		addMetric(&rows, scenarioOperations, armIndexed, size, "index_build_steps", index.work, indexBuildExpected)
		addMetric(&rows, scenarioOperations, armIndexed, size, "candidate_steps", candidateTotal, candidateExpected)
		for _, arm := range []string{armNaive, armIndexed} {
			addBool(&rows, scenarioOperations, arm, size, "results_equal", resultsEqual)
			addBool(&rows, scenarioOperations, arm, size, "pagination_equal", paginationEqual)
			addBool(&rows, scenarioOperations, arm, size, "production_matches", productionMatches)
			addBool(&rows, scenarioOperations, arm, size, "index_work_less_than_naive", index.work+candidateTotal < naiveTotal)
		}
	}
	return rows, nil
}

func transactionEqual(left, right capacityledger.Transaction) bool {
	if left.ID != right.ID || left.IdempotencyKey != right.IdempotencyKey || left.Kind != right.Kind ||
		left.Region != right.Region || left.Epoch != right.Epoch || left.PlanVersion != right.PlanVersion ||
		left.ReferenceID != right.ReferenceID || len(left.Entries) != len(right.Entries) {
		return false
	}
	for index := range left.Entries {
		if left.Entries[index] != right.Entries[index] {
			return false
		}
	}
	return true
}

func linearLedgerLookup(history []capacityledger.Transaction, target capacityledger.Transaction) (int, bool, int64) {
	steps := int64(0)
	for index, current := range history {
		steps++
		if current.IdempotencyKey != target.IdempotencyKey {
			continue
		}
		if transactionEqual(current, target) {
			return index, false, steps
		}
		return index, true, steps
	}
	return -1, false, steps
}

type ledgerIndex struct {
	positions map[string]int
	work      int64
}

func buildLedgerIndex(history []capacityledger.Transaction) ledgerIndex {
	index := ledgerIndex{positions: make(map[string]int, len(history))}
	for position, transaction := range history {
		index.positions[transaction.IdempotencyKey] = position
		index.work++
	}
	return index
}

func (index ledgerIndex) lookup(history []capacityledger.Transaction, target capacityledger.Transaction) (int, bool, int64) {
	position, ok := index.positions[target.IdempotencyKey]
	if !ok {
		return -1, false, 1
	}
	return position, !transactionEqual(history[position], target), 1
}

func runLedgerReplayScenario() ([]metricRow, error) {
	rows := make([]metricRow, 0, 16)
	coordinator := capacityledger.NewCoordinator()
	if err := coordinator.OpenRegion("region-a", 4, 4096, 1000); err != nil {
		return nil, err
	}
	if err := coordinator.SetQuota("tenant-a", 4, 4096, 1000); err != nil {
		return nil, err
	}
	for index := 0; index < 8; index++ {
		reservation := fmt.Sprintf("res-%d", index)
		leaseID := fmt.Sprintf("lease-%d", index)
		if _, err := coordinator.Reserve("region-a", "tenant-a", reservation, 1, 512, 1, 1, int64(1100+index*10)); err != nil {
			return nil, err
		}
		if _, err := coordinator.Settle("region-a", reservation, leaseID, 1, 1, int64(1150+index*10)); err != nil {
			return nil, err
		}
		if _, err := coordinator.Release("region-a", leaseID, 1, 1, int64(1200+index*10)); err != nil {
			return nil, err
		}
	}
	ledger := coordinator.Ledger()
	history := ledger.Transactions()
	if len(history) != 26 {
		return nil, fmt.Errorf("ledger history length = %d, want 26", len(history))
	}
	index := buildLedgerIndex(history)
	naiveSteps := int64(0)
	indexLookupSteps := int64(0)
	replays := int64(0)
	positionsMatch := true
	revisionBefore := ledger.Revision()
	for _, target := range history {
		naivePosition, naiveConflict, steps := linearLedgerLookup(history, target)
		indexPosition, indexConflict, lookupSteps := index.lookup(history, target)
		naiveSteps += steps
		indexLookupSteps += lookupSteps
		if naivePosition != indexPosition || naiveConflict != indexConflict || naiveConflict {
			positionsMatch = false
		}
		_, replayed, err := ledger.Append(target)
		if err != nil || !replayed {
			return nil, fmt.Errorf("replay %q: replayed=%v err=%w", target.IdempotencyKey, replayed, err)
		}
		replays++
	}
	if ledger.Revision() != revisionBefore {
		return nil, fmt.Errorf("replay changed revision from %d to %d", revisionBefore, ledger.Revision())
	}
	var reserveTransactions []capacityledger.Transaction
	for _, transaction := range history {
		if transaction.Kind == capacityledger.KindReserve {
			reserveTransactions = append(reserveTransactions, transaction)
		}
	}
	if len(reserveTransactions) < 2 {
		return nil, errors.New("ledger history lacks two reserve transactions")
	}
	conflictTransaction := reserveTransactions[0].Clone()
	conflictTransaction.ReferenceID = "res-conflict"
	conflictNaivePosition, conflictNaive, _ := linearLedgerLookup(history, conflictTransaction)
	conflictIndexPosition, conflictIndex, _ := index.lookup(history, conflictTransaction)
	conflictDetected := conflictNaive && conflictIndex && conflictNaivePosition == conflictIndexPosition
	_, replayedConflict, conflictErr := ledger.Append(conflictTransaction)
	if replayedConflict || !errors.Is(conflictErr, capacityledger.ErrIdempotencyConflict) {
		return nil, fmt.Errorf("conflicting replay: replayed=%v err=%w", replayedConflict, conflictErr)
	}
	freeCards := ledger.Balance(capacityledger.FreeAccount("region-a"), capacityledger.ResourceCards)
	quotaCards := ledger.Balance(capacityledger.QuotaAvailableAccount("tenant-a"), capacityledger.ResourceCards)
	addMetric(&rows, scenarioLedgerReplay, armNaive, len(history), "lookup_steps", naiveSteps, int64(len(history)*(len(history)+1)/2))
	addMetric(&rows, scenarioLedgerReplay, armIndexed, len(history), "build_steps", index.work, int64(len(history)))
	addMetric(&rows, scenarioLedgerReplay, armIndexed, len(history), "lookup_steps", indexLookupSteps, int64(len(history)))
	addMetric(&rows, scenarioLedgerReplay, armIndexed, len(history), "total_steps", index.work+indexLookupSteps, int64(2*len(history)))
	addMetric(&rows, scenarioLedgerReplay, armIndexed, len(history), "replays", replays, int64(len(history)))
	for _, arm := range []string{armNaive, armIndexed} {
		addBool(&rows, scenarioLedgerReplay, arm, len(history), "positions_match", positionsMatch)
		addBool(&rows, scenarioLedgerReplay, arm, len(history), "conflict_detected", conflictDetected)
		addBool(&rows, scenarioLedgerReplay, arm, len(history), "ledger_verifies", ledger.Verify() == nil)
		addMetric(&rows, scenarioLedgerReplay, arm, len(history), "free_region_cards", freeCards, 4)
		addMetric(&rows, scenarioLedgerReplay, arm, len(history), "quota_available_cards", quotaCards, 4)
	}
	return rows, nil
}

func runExperiment() ([]metricRow, error) {
	rows := make([]metricRow, 0)
	catalogRows, err := runCatalogDuplicateScenario()
	if err != nil {
		return nil, err
	}
	rows = append(rows, catalogRows...)
	operationsRows, err := runOperationsFilterScenario()
	if err != nil {
		return nil, err
	}
	rows = append(rows, operationsRows...)
	ledgerRows, err := runLedgerReplayScenario()
	if err != nil {
		return nil, err
	}
	rows = append(rows, ledgerRows...)
	return rows, nil
}
