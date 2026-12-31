package catalog

import (
	"errors"
	"reflect"
	"testing"
)

func testConfig() Config {
	return Config{NowMillis: 2000, MaxAgeMillis: 1000, DeclaredMaxAgeMillis: 1500}
}

func declaredA() DeclaredSample {
	return DeclaredSample{
		Cluster: "cluster-a", Node: "node-a", Zone: "zone-a", CardID: "card-a",
		UUID: "GPU-A", PCIAddress: "0000:01:00.0", Owner: "lease", Form: FormTimeSlice,
		SliceCount: 4, MemoryMiB: 8192, FreeSlices: 3, FreeMemoryMiB: 6144,
		SampledAtMillis: 1500, Epoch: 1, Sequence: 1,
	}
}

func measuredA() MeasuredSample {
	return MeasuredSample{
		Cluster: "cluster-a", Node: "node-a", Zone: "zone-a", CardID: "card-a",
		UUID: "GPU-A", PCIAddress: "0000:01:00.0", Owner: "lease", Form: FormTimeSlice,
		SliceCount: 4, MemoryMiB: 8192, FreeSlices: 2, UsedSlices: 2, SliceKnown: true,
		FreeMemoryMiB: 4096, UsedMemoryMiB: 4096, SampledAtMillis: 1600, Epoch: 1, Sequence: 1,
	}
}

func leaseA() LeaseSample {
	return LeaseSample{ID: "lease-1", Cluster: "cluster-a", Node: "node-a", CardID: "card-a", Slices: 2, MemoryMiB: 4096}
}

func hasDiff(snapshot Snapshot, kind, cardID string) bool {
	for _, diff := range snapshot.Differences {
		if diff.Kind == kind && (cardID == "" || diff.CardID == cardID) {
			return true
		}
	}
	return false
}

func TestReconcileMergesFreshViewsAndComputesAvailableCapacity(t *testing.T) {
	snapshot, err := Reconcile(testConfig(), []DeclaredSample{declaredA()}, []MeasuredSample{measuredA()}, []LeaseSample{leaseA()})
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Entries) != 1 || len(snapshot.Differences) != 0 {
		t.Fatalf("snapshot = %+v", snapshot)
	}
	entry := snapshot.Entries[0]
	if entry.Status != StatusOK || !entry.DeclaredPresent || !entry.MeasuredPresent || entry.Stale ||
		entry.Cluster != "cluster-a" || entry.Node != "node-a" || entry.Zone != "zone-a" || entry.CardID != "card-a" ||
		entry.UUID != "GPU-A" || entry.PCIAddress != "0000:01:00.0" || entry.Owner != "lease" ||
		entry.DeclaredFreeMiB != 6144 || entry.MeasuredFreeMiB != 4096 || entry.GapMiB != 2048 ||
		entry.AvailableFreeMiB != 4096 || entry.DeclaredFreeSlices != 3 || entry.AvailableFreeSlices != 2 ||
		entry.LeaseMemoryMiB != 4096 || entry.LeaseSlices != 2 || entry.LeaseMemoryDifferenceMiB != 0 ||
		entry.LeaseSliceDifference != 0 {
		t.Fatalf("entry = %+v", entry)
	}
	if snapshot.Summary.Total != 1 || snapshot.Summary.OK != 1 || snapshot.Summary.AvailableFreeMiB != 4096 ||
		snapshot.Summary.PositiveGapEntries != 1 || snapshot.GeneratedAtMillis != 2000 {
		t.Fatalf("summary = %+v", snapshot.Summary)
	}
}

func TestReconcileReportsMissingStaleAndFutureViews(t *testing.T) {
	measuredOnly := measuredA()
	measuredOnly.CardID = "card-b"
	measuredOnly.UUID = "GPU-B"
	measuredOnly.PCIAddress = "0000:02:00.0"
	declaredOnly := declaredA()
	declaredOnly.CardID = "card-c"
	declaredOnly.UUID = "GPU-C"
	declaredOnly.PCIAddress = "0000:03:00.0"
	stale := measuredA()
	stale.CardID = "card-d"
	stale.UUID = "GPU-D"
	stale.PCIAddress = "0000:04:00.0"
	stale.SampledAtMillis = 500
	staleDeclared := declaredA()
	staleDeclared.CardID = "card-e"
	staleDeclared.UUID = "GPU-E"
	staleDeclared.PCIAddress = "0000:05:00.0"
	staleDeclared.SampledAtMillis = 400
	future := measuredA()
	future.CardID = "card-f"
	future.UUID = "GPU-F"
	future.PCIAddress = "0000:06:00.0"
	future.SampledAtMillis = 3000
	declaredB := declaredA()
	declaredB.CardID = "card-b"
	declaredB.UUID = "GPU-B"
	declaredB.PCIAddress = "0000:02:00.0"
	declaredB.SampledAtMillis = 1600
	measuredC := measuredA()
	measuredC.CardID = "card-c"
	measuredC.UUID = "GPU-C"
	measuredC.PCIAddress = "0000:03:00.0"
	measuredC.SampledAtMillis = 1600

	snapshot, err := Reconcile(testConfig(),
		[]DeclaredSample{declaredB, declaredOnly, staleDeclared, declaredA()},
		[]MeasuredSample{measuredOnly, measuredC, stale, future, measuredA()},
		nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Entries) != 6 {
		t.Fatalf("entries = %+v", snapshot.Entries)
	}
	byID := make(map[string]Entry, len(snapshot.Entries))
	for _, entry := range snapshot.Entries {
		byID[entry.CardID] = entry
	}
	if byID["card-b"].Status != StatusOK || byID["card-c"].Status != StatusOK || byID["card-a"].Status != StatusOK {
		t.Fatalf("fresh entries = %+v", byID)
	}
	if byID["card-d"].Status != StatusStale || !byID["card-d"].MeasuredStale || byID["card-d"].AvailableFreeMiB != 0 ||
		byID["card-e"].Status != StatusStale || !byID["card-e"].DeclaredStale ||
		byID["card-f"].Status != StatusStale || !byID["card-f"].MeasuredStale {
		t.Fatalf("stale entries = %+v", byID)
	}
	if !hasDiff(snapshot, DifferenceStaleMeasured, "card-d") || !hasDiff(snapshot, DifferenceStaleDeclared, "card-e") ||
		!hasDiff(snapshot, DifferenceStaleMeasured, "card-f") {
		t.Fatalf("stale differences = %+v", snapshot.Differences)
	}

	missingDeclared, err := Reconcile(testConfig(), nil, []MeasuredSample{measuredOnly}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if missingDeclared.Entries[0].Status != StatusMissingDeclared || missingDeclared.Entries[0].AvailableFreeMiB != 0 ||
		!hasDiff(missingDeclared, DifferenceMissingDeclared, "card-b") {
		t.Fatalf("missing declared = %+v", missingDeclared)
	}
	missingMeasured, err := Reconcile(testConfig(), []DeclaredSample{declaredOnly}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if missingMeasured.Entries[0].Status != StatusMissingMeasured || missingMeasured.Entries[0].AvailableFreeMiB != 0 ||
		!hasDiff(missingMeasured, DifferenceMissingMeasured, "card-c") {
		t.Fatalf("missing measured = %+v", missingMeasured)
	}
}

func TestReconcileOrderingEpochAndConflictingDuplicates(t *testing.T) {
	old := declaredA()
	old.Epoch = 1
	old.Sequence = 9
	old.FreeMemoryMiB = 1000
	newer := declaredA()
	newer.Epoch = 2
	newer.Sequence = 1
	newer.FreeMemoryMiB = 7000
	laterInEpoch := declaredA()
	laterInEpoch.Epoch = 2
	laterInEpoch.Sequence = 4
	laterInEpoch.FreeMemoryMiB = 6000
	final := laterInEpoch
	final.Sequence = 5
	final.FreeMemoryMiB = 5500
	measured := measuredA()
	measured.UsedMemoryMiB = 4096
	measured.FreeMemoryMiB = 4096
	measured.SliceCount = 4
	snapshot, err := Reconcile(testConfig(),
		[]DeclaredSample{old, newer, laterInEpoch, final},
		[]MeasuredSample{measured}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Summary.SupersededDeclared != 3 || snapshot.Entries[0].DeclaredFreeMiB != 5500 ||
		snapshot.Entries[0].Status != StatusOK {
		t.Fatalf("superseded snapshot = %+v", snapshot)
	}

	first := declaredA()
	first.Sequence = 1
	first.FreeMemoryMiB = 6000
	second := declaredA()
	second.Sequence = 1
	second.FreeMemoryMiB = 5000
	a, err := Reconcile(testConfig(), []DeclaredSample{first, second}, []MeasuredSample{measured}, nil)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Reconcile(testConfig(), []DeclaredSample{second, first}, []MeasuredSample{measured}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("input order changed snapshot:\n%+v\n%+v", a, b)
	}
	if a.Entries[0].Status != StatusConflict || !hasDiff(a, DifferenceConflictingSample, "card-a") ||
		a.Entries[0].AvailableFreeMiB != 0 {
		t.Fatalf("conflicting duplicates = %+v", a)
	}
}

func TestReconcileIdentityOwnershipZoneAndDuplicateConflicts(t *testing.T) {
	declared := declaredA()
	measured := measuredA()
	measured.UUID = "GPU-OTHER"
	measured.PCIAddress = "0000:09:00.0"
	measured.Owner = "dra"
	measured.Zone = "zone-b"
	snapshot, err := Reconcile(testConfig(), []DeclaredSample{declared}, []MeasuredSample{measured}, nil)
	if err != nil {
		t.Fatal(err)
	}
	entry := snapshot.Entries[0]
	if entry.Status != StatusConflict || entry.AvailableFreeMiB != 0 {
		t.Fatalf("conflict entry = %+v", entry)
	}
	for _, kind := range []string{DifferenceUUIDMismatch, DifferencePCIMismatch, DifferenceOwnerMismatch, DifferenceZoneMismatch} {
		if !hasDiff(snapshot, kind, "card-a") {
			t.Fatalf("missing %s difference in %+v", kind, snapshot.Differences)
		}
		if !contains(entry.Conflicts, kind) {
			t.Fatalf("entry conflicts %v missing %s", entry.Conflicts, kind)
		}
	}

	declared1 := declaredA()
	measured1 := measuredA()
	measured1.SliceKnown = false
	measured1.UsedSlices = 0
	measured1.FreeSlices = 0
	declared2 := declaredA()
	declared2.CardID = "card-b"
	declared2.UUID = "GPU-A"
	declared2.PCIAddress = "0000:01:00.0"
	measured2 := measuredA()
	measured2.CardID = "card-b"
	measured2.UUID = "GPU-A"
	measured2.PCIAddress = "0000:01:00.0"
	snapshot, err = Reconcile(testConfig(), []DeclaredSample{declared1, declared2}, []MeasuredSample{measured1, measured2}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range snapshot.Entries {
		if entry.Status != StatusConflict || entry.AvailableFreeMiB != 0 || !contains(entry.Conflicts, DifferenceDuplicateUUID) ||
			!contains(entry.Conflicts, DifferenceDuplicatePCI) {
			t.Fatalf("duplicate conflict entry = %+v", entry)
		}
	}
	if !hasDiff(snapshot, DifferenceDuplicateUUID, "card-a") || !hasDiff(snapshot, DifferenceDuplicatePCI, "card-b") {
		t.Fatalf("duplicate differences = %+v", snapshot.Differences)
	}

	// The same PCI address on different nodes is node-local and allowed.
	otherNodeDeclared := declared2
	otherNodeDeclared.Node = "node-b"
	otherNodeDeclared.Zone = "zone-b"
	otherNodeDeclared.UUID = "GPU-OTHER-NODE"
	otherNodeMeasured := measured2
	otherNodeMeasured.Node = "node-b"
	otherNodeMeasured.Zone = "zone-b"
	otherNodeMeasured.UUID = "GPU-OTHER-NODE"
	nodeScoped, err := Reconcile(testConfig(),
		[]DeclaredSample{declared1, otherNodeDeclared},
		[]MeasuredSample{measured1, otherNodeMeasured}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range nodeScoped.Entries {
		if entry.Status == StatusConflict || contains(entry.Conflicts, DifferenceDuplicatePCI) {
			t.Fatalf("node-local PCI falsely conflicted: %+v", entry)
		}
	}
}

func TestReconcileLeaseDifferencesAndOrphanLease(t *testing.T) {
	declared := declaredA()
	measured := measuredA()
	underLeased := LeaseSample{ID: "lease-under", Cluster: "cluster-a", Node: "node-a", CardID: "card-a", Slices: 1, MemoryMiB: 2048}
	snapshot, err := Reconcile(testConfig(), []DeclaredSample{declared}, []MeasuredSample{measured}, []LeaseSample{underLeased})
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Entries[0].LeaseMemoryDifferenceMiB != 2048 || snapshot.Entries[0].LeaseSliceDifference != 1 ||
		!hasDiff(snapshot, DifferenceMeasuredExceedsLease, "card-a") {
		t.Fatalf("under-leased snapshot = %+v", snapshot)
	}
	overLeased := LeaseSample{ID: "lease-over", Cluster: "cluster-a", Node: "node-a", CardID: "card-a", Slices: 4, MemoryMiB: 8192}
	snapshot, err = Reconcile(testConfig(), []DeclaredSample{declared}, []MeasuredSample{measured}, []LeaseSample{overLeased})
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Entries[0].LeaseMemoryDifferenceMiB != -4096 || snapshot.Entries[0].LeaseSliceDifference != -2 ||
		!hasDiff(snapshot, DifferenceLeaseExceedsMeasured, "card-a") {
		t.Fatalf("over-leased snapshot = %+v", snapshot)
	}
	orphan := LeaseSample{ID: "lease-orphan", Cluster: "cluster-a", Node: "node-a", CardID: "card-missing", Slices: 1, MemoryMiB: 1024}
	snapshot, err = Reconcile(testConfig(), []DeclaredSample{declared}, []MeasuredSample{measured}, []LeaseSample{orphan})
	if err != nil {
		t.Fatal(err)
	}
	if !hasDiff(snapshot, DifferenceOrphanLease, "card-missing") {
		t.Fatalf("orphan differences = %+v", snapshot.Differences)
	}
	orphanByResource := make(map[string]Difference)
	for _, diff := range snapshot.Differences {
		if diff.Kind != DifferenceOrphanLease {
			continue
		}
		if diff.LeaseID != "lease-orphan" {
			t.Fatalf("unexpected orphan lease id: %+v", diff)
		}
		orphanByResource[diff.Resource] = diff
	}
	if len(orphanByResource) != 2 || orphanByResource["memory_mib"].Lease != 1024 ||
		orphanByResource["slices"].Lease != 1 {
		t.Fatalf("orphan differences by resource = %+v", orphanByResource)
	}
	slicesOnly := LeaseSample{ID: "lease-slices", Cluster: "cluster-a", Node: "node-a", CardID: "card-missing-slices", Slices: 2}
	snapshot, err = Reconcile(testConfig(), []DeclaredSample{declared}, []MeasuredSample{measured}, []LeaseSample{slicesOnly})
	if err != nil {
		t.Fatal(err)
	}
	foundSlices := false
	for _, diff := range snapshot.Differences {
		if diff.Kind != DifferenceOrphanLease || diff.LeaseID != "lease-slices" {
			continue
		}
		if diff.Resource != "slices" || diff.Lease != 2 {
			t.Fatalf("slices orphan difference = %+v", diff)
		}
		foundSlices = true
	}
	if !foundSlices {
		t.Fatalf("slices-only orphan not reported: %+v", snapshot.Differences)
	}
}

func TestReconcileValidationAndDeterministicOutput(t *testing.T) {
	for _, config := range []Config{{}, {NowMillis: 1}, {NowMillis: 1, MaxAgeMillis: 1, DeclaredMaxAgeMillis: -1}} {
		if _, err := Reconcile(config, nil, nil, nil); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("config %+v error = %v", config, err)
		}
	}
	badDeclared := []DeclaredSample{
		func() DeclaredSample { s := declaredA(); s.Cluster = ""; return s }(),
		func() DeclaredSample { s := declaredA(); s.Node = ""; return s }(),
		func() DeclaredSample { s := declaredA(); s.CardID = ""; return s }(),
		func() DeclaredSample { s := declaredA(); s.Form = "unknown"; return s }(),
		func() DeclaredSample { s := declaredA(); s.FreeMemoryMiB = 9000; return s }(),
		func() DeclaredSample { s := declaredA(); s.FreeSlices = 5; return s }(),
		func() DeclaredSample { s := declaredA(); s.SampledAtMillis = -1; return s }(),
	}
	for _, sample := range badDeclared {
		if _, err := Reconcile(testConfig(), []DeclaredSample{sample}, nil, nil); !errors.Is(err, ErrInvalidSample) {
			t.Fatalf("bad declared %+v error = %v", sample, err)
		}
	}
	badMeasured := []MeasuredSample{
		func() MeasuredSample { s := measuredA(); s.FreeMemoryMiB = 5000; return s }(),
		func() MeasuredSample { s := measuredA(); s.UsedSlices = 5; return s }(),
		func() MeasuredSample { s := measuredA(); s.SliceKnown = false; s.UsedSlices = 1; return s }(),
		func() MeasuredSample { s := measuredA(); s.FreeSlices = 1; s.UsedSlices = 1; return s }(),
		func() MeasuredSample {
			s := measuredA()
			s.SliceKnown = false
			s.FreeSlices = 1
			s.UsedSlices = 0
			return s
		}(),
		func() MeasuredSample { s := measuredA(); s.SampledAtMillis = -2; return s }(),
	}
	for _, sample := range badMeasured {
		if _, err := Reconcile(testConfig(), nil, []MeasuredSample{sample}, nil); !errors.Is(err, ErrInvalidSample) {
			t.Fatalf("bad measured %+v error = %v", sample, err)
		}
	}
	for _, lease := range []LeaseSample{
		{ID: "", Cluster: "cluster-a", Node: "node-a", CardID: "card-a", Slices: 1},
		{ID: "lease", Cluster: "", Node: "node-a", CardID: "card-a", Slices: 1},
		{ID: "lease", Cluster: "cluster-a", Node: "node-a", CardID: "card-a"},
		{ID: "lease", Cluster: "cluster-a", Node: "node-a", CardID: "card-a", Slices: -1},
	} {
		if _, err := Reconcile(testConfig(), nil, nil, []LeaseSample{lease}); !errors.Is(err, ErrInvalidLease) {
			t.Fatalf("bad lease %+v error = %v", lease, err)
		}
	}
	lease := leaseA()
	lease.ID = "dup"
	if _, err := Reconcile(testConfig(), nil, nil, []LeaseSample{lease, lease}); !errors.Is(err, ErrDuplicateLease) {
		t.Fatalf("duplicate lease error = %v", err)
	}
}

func TestReconcileInputOrderDoesNotChangeSnapshot(t *testing.T) {
	declared := []DeclaredSample{
		declaredA(),
		func() DeclaredSample {
			s := declaredA()
			s.CardID = "card-b"
			s.UUID = "GPU-B"
			s.PCIAddress = "0000:02:00.0"
			return s
		}(),
		func() DeclaredSample {
			s := declaredA()
			s.Node = "node-b"
			s.Zone = "zone-b"
			s.CardID = "card-c"
			s.UUID = "GPU-C"
			s.PCIAddress = "0000:01:00.0"
			return s
		}(),
	}
	measured := []MeasuredSample{
		measuredA(),
		func() MeasuredSample {
			s := measuredA()
			s.CardID = "card-b"
			s.UUID = "GPU-B"
			s.PCIAddress = "0000:02:00.0"
			return s
		}(),
		func() MeasuredSample {
			s := measuredA()
			s.Node = "node-b"
			s.Zone = "zone-b"
			s.CardID = "card-c"
			s.UUID = "GPU-C"
			s.PCIAddress = "0000:01:00.0"
			return s
		}(),
	}
	leases := []LeaseSample{leaseA(), {ID: "lease-b", Cluster: "cluster-a", Node: "node-a", CardID: "card-b", Slices: 1, MemoryMiB: 1024}}
	first, err := Reconcile(testConfig(), declared, measured, leases)
	if err != nil {
		t.Fatal(err)
	}
	reverseDeclared := []DeclaredSample{declared[2], declared[1], declared[0]}
	reverseMeasured := []MeasuredSample{measured[2], measured[1], measured[0]}
	reverseLeases := []LeaseSample{leases[1], leases[0]}
	second, err := Reconcile(testConfig(), reverseDeclared, reverseMeasured, reverseLeases)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("input order changed snapshot:\n%+v\n%+v", first, second)
	}
}

func TestReconcileCanonicalRankingIsDelimiterSafe(t *testing.T) {
	first := declaredA()
	first.Zone = "z|card-a"
	first.UUID = "x"
	first.PCIAddress = "y"
	first.Owner = "o"
	second := declaredA()
	second.Zone = "z"
	second.UUID = "card-a"
	second.PCIAddress = "x"
	second.Owner = "y|o"

	forward, err := Reconcile(testConfig(), []DeclaredSample{first, second}, []MeasuredSample{measuredA()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	reverse, err := Reconcile(testConfig(), []DeclaredSample{second, first}, []MeasuredSample{measuredA()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(forward, reverse) {
		t.Fatalf("equal-rank delimiter collision changed with input order:\n%+v\n%+v", forward, reverse)
	}
	if forward.Entries[0].Status != StatusConflict ||
		!hasDiff(forward, DifferenceConflictingSample, "card-a") {
		t.Fatalf("equal-rank delimiter collision was not reported: %+v", forward)
	}
}

func TestReconcileIndexesDuplicateIdentitiesFromBothViews(t *testing.T) {
	declaredFirst := declaredA()
	declaredFirst.UUID = "GPU-SHARED"
	declaredFirst.PCIAddress = "0000:aa:00.0"
	measuredFirst := measuredA()
	measuredFirst.UUID = "GPU-SECOND"
	measuredFirst.PCIAddress = "0000:bb:00.0"
	declaredSecond := declaredA()
	declaredSecond.CardID = "card-b"
	declaredSecond.UUID = "GPU-SECOND"
	declaredSecond.PCIAddress = "0000:bb:00.0"
	measuredSecond := measuredA()
	measuredSecond.CardID = "card-b"
	measuredSecond.UUID = "GPU-SECOND"
	measuredSecond.PCIAddress = "0000:bb:00.0"

	snapshot, err := Reconcile(testConfig(),
		[]DeclaredSample{declaredFirst, declaredSecond},
		[]MeasuredSample{measuredFirst, measuredSecond}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range snapshot.Entries {
		if entry.Status != StatusConflict || entry.AvailableFreeMiB != 0 {
			t.Fatalf("duplicate identity entry = %+v", entry)
		}
		if !contains(entry.Conflicts, DifferenceDuplicateUUID) || !contains(entry.Conflicts, DifferenceDuplicatePCI) {
			t.Fatalf("duplicate identity conflicts = %v, want uuid and pci", entry.Conflicts)
		}
	}
	if !hasDiff(snapshot, DifferenceDuplicateUUID, "card-b") || !hasDiff(snapshot, DifferenceDuplicatePCI, "card-a") {
		t.Fatalf("duplicate view differences = %+v", snapshot.Differences)
	}
}

func TestReconcileAvailableSlicesUseDeclaredAndMeasuredFree(t *testing.T) {
	declared := declaredA()
	declared.FreeSlices = 2
	measured := measuredA()
	measured.SliceCount = 4
	measured.FreeSlices = 3
	measured.UsedSlices = 1
	measured.SliceKnown = true
	snapshot, err := Reconcile(testConfig(), []DeclaredSample{declared}, []MeasuredSample{measured}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Entries[0].Status != StatusOK || snapshot.Entries[0].AvailableFreeSlices != 2 {
		t.Fatalf("available slices entry = %+v, want 2", snapshot.Entries[0])
	}
}

func TestReconcileStaticDeclaredSampleUsesNoTimestamp(t *testing.T) {
	declared := declaredA()
	declared.Static = true
	declared.SampledAtMillis = 0
	measured := measuredA()
	snapshot, err := Reconcile(testConfig(), []DeclaredSample{declared}, []MeasuredSample{measured}, nil)
	if err != nil {
		t.Fatal(err)
	}
	entry := snapshot.Entries[0]
	if entry.Status != StatusOK || entry.DeclaredStale || entry.AvailableFreeMiB != 4096 ||
		hasDiff(snapshot, DifferenceStaleDeclared, "card-a") {
		t.Fatalf("static declared entry = %+v differences=%+v", entry, snapshot.Differences)
	}
	declared.SampledAtMillis = 1500
	if _, err := Reconcile(testConfig(), []DeclaredSample{declared}, []MeasuredSample{measured}, nil); !errors.Is(err, ErrInvalidSample) {
		t.Fatalf("static declared with timestamp error = %v", err)
	}
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
