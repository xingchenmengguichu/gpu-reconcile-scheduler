package lease

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func fuzzValidJournal(t testing.TB) []byte {
	t.Helper()
	file := journalFile{
		Version:  journalVersion,
		Revision: 1,
		NextSeq:  1,
		Leases: []model.Lease{{
			ID:               "lease-1",
			PodID:            "pod-1",
			PodUID:           "pod-uid-1",
			Placement:        model.Placement{Node: "node-a", CardID: "card-a"},
			State:            model.LeaseActive,
			StartMillis:      1000,
			PodBoundMillis:   1000,
			ActivationMillis: 1000,
			LastActiveMillis: 1000,
			Slices:           1,
			MemoryMiB:        1024,
		}},
		RequireTerminalEvidence: true,
		ActivePolicy:            true,
	}
	data, err := json.Marshal(file)
	if err != nil {
		t.Fatalf("marshal valid journal: %v", err)
	}
	return data
}

func fuzzValidTerminalJournal(t testing.TB) []byte {
	t.Helper()
	file := journalFile{
		Version:  journalVersion,
		Revision: 2,
		NextSeq:  1,
		Leases: []model.Lease{{
			ID:               "lease-1",
			PodID:            "pod-1",
			PodUID:           "pod-uid-1",
			Placement:        model.Placement{Node: "node-a", CardID: "card-a"},
			State:            model.LeaseReleased,
			StartMillis:      1000,
			PodBoundMillis:   1000,
			ActivationMillis: 1100,
			LastActiveMillis: 1100,
			EndMillis:        2000,
			Slices:           1,
			MemoryMiB:        1024,
		}},
		TerminalEvidence: map[string]TerminalEvidence{
			"lease-1": {
				PodGone:          true,
				DeviceReleased:   true,
				ObservedAtMillis: 1500,
				LeaseID:          "lease-1",
				PodUID:           "pod-uid-1",
				CardID:           "card-a",
				Node:             "node-a",
			},
		},
		RequireTerminalEvidence: true,
		ActivePolicy:            true,
	}
	data, err := json.Marshal(file)
	if err != nil {
		t.Fatalf("marshal valid terminal journal: %v", err)
	}
	return data
}

type fuzzLeaseStats struct {
	live       int
	terminal   int
	liveSlices int64
	liveMemory int64
}

func checkFuzzLoadedLeases(t *testing.T, leases []model.Lease) fuzzLeaseStats {
	t.Helper()
	seenIDs := make(map[string]bool, len(leases))
	seenRequests := make(map[string]string, len(leases))
	liveAllocations := make(map[string]string)
	liveClaims := make(map[string]string)
	liveClaimUIDs := make(map[string]string)
	liveDevices := make(map[string]string)
	livePartitions := make(map[string]string)
	var stats fuzzLeaseStats
	for _, current := range leases {
		if current.ID == "" || seenIDs[current.ID] {
			t.Fatalf("loaded invalid or duplicate lease id: %+v", current)
		}
		seenIDs[current.ID] = true
		if current.RequestID != "" {
			if previous, exists := seenRequests[current.RequestID]; exists {
				t.Fatalf("loaded request_id %q shared by %q and %q", current.RequestID, previous, current.ID)
			}
			seenRequests[current.RequestID] = current.ID
		}
		if current.LastTransitionRequestID != "" && current.LastTransition == "" {
			t.Fatalf("loaded lease has transition request_id without kind: %+v", current)
		}
		if current.LastTransition != "" {
			switch current.LastTransition {
			case "activate", "unreserve", "complete", "abort", "heartbeat", "bind":
			default:
				t.Fatalf("loaded lease has unknown last transition %q: %+v", current.LastTransition, current)
			}
		}
		if current.MemoryMiB < 0 || current.Slices < 0 || current.DurationMillis < 0 ||
			current.Priority < 0 || current.DeadlineMillis < 0 {
			t.Fatalf("loaded lease has negative resource or priority: %+v", current)
		}
		if !validLeaseToken(current.PodUID) || !validLeaseToken(current.DeviceID) || !validLeaseToken(current.PartitionID) ||
			!validLeaseToken(current.Source) || !validLeaseToken(current.ClaimID) ||
			!validLeaseToken(current.AllocationID) || !validLeaseToken(current.ClaimUID) {
			t.Fatalf("loaded lease has invalid identity metadata: %+v", current)
		}
		if current.ClaimUID != "" && current.ClaimID == "" {
			t.Fatalf("loaded lease has claim UID without claim id: %+v", current)
		}
		if current.PartitionID != "" && current.DeviceID == "" {
			t.Fatalf("loaded lease has partition without device: %+v", current)
		}
		if current.CreateKind != "" && current.CreateKind != "admit" && current.CreateKind != "reserve" {
			t.Fatalf("loaded lease has unknown create kind %q: %+v", current.CreateKind, current)
		}
		if current.StartMillis < 0 || current.LastActiveMillis < 0 || current.EndMillis < 0 ||
			current.ActivationMillis < 0 || current.ScheduledStartMillis < 0 || current.ScheduledEndMillis < 0 ||
			current.HardEndMillis < 0 || current.PodBoundMillis < 0 {
			t.Fatalf("loaded lease has negative timestamp: %+v", current)
		}
		if current.PodBoundMillis > 0 {
			if current.PodUID == "" {
				t.Fatalf("loaded lease has pod bound time without pod UID: %+v", current)
			}
			if current.PodBoundMillis < current.StartMillis {
				t.Fatalf("loaded lease pod bound time precedes start: %+v", current)
			}
			if current.EndMillis > 0 && current.PodBoundMillis > current.EndMillis {
				t.Fatalf("loaded lease pod bound time follows end: %+v", current)
			}
		}
		if !ValidLeaseWindow(current.StartMillis, current.ScheduledStartMillis, current.ScheduledEndMillis) {
			t.Fatalf("loaded lease has invalid scheduled window: %+v", current)
		}
		if !ValidHardEnd(current.StartMillis, current.ScheduledStartMillis, current.ScheduledEndMillis, current.HardEndMillis) {
			t.Fatalf("loaded lease has invalid hard end: %+v", current)
		}
		if current.LastActiveMillis < current.StartMillis {
			t.Fatalf("loaded lease activity precedes start: %+v", current)
		}
		if current.ActivationMillis > 0 && current.ActivationMillis < current.StartMillis {
			t.Fatalf("loaded lease activation precedes start: %+v", current)
		}
		if current.Placement.CardID == "" {
			t.Fatalf("loaded lease has no card: %+v", current)
		}
		switch current.State {
		case model.LeasePending:
			if current.ActivationMillis != 0 {
				t.Fatalf("loaded pending lease has activation timestamp: %+v", current)
			}
			if current.PodID == "" {
				t.Fatalf("loaded pending lease has no pod: %+v", current)
			}
		case model.LeaseActive:
			if current.PodID == "" {
				t.Fatalf("loaded active lease has no pod: %+v", current)
			}
		case model.LeaseReleased, model.LeaseExpired, model.LeaseFailed:
			if current.EndMillis < current.StartMillis {
				t.Fatalf("loaded terminal lease ends before start: %+v", current)
			}
			if current.ActivationMillis > 0 && current.EndMillis > 0 && current.ActivationMillis > current.EndMillis {
				t.Fatalf("loaded terminal lease activates after end: %+v", current)
			}
		default:
			t.Fatalf("loaded lease with unknown state: %+v", current)
		}
		if err := model.ValidateLeaseTransitionHistory(current); err != nil {
			t.Fatalf("loaded lease has invalid transition history: %v (%+v)", err, current)
		}
		if current.State == model.LeasePending || current.State == model.LeaseActive {
			stats.live++
			stats.liveSlices += int64(current.Slices)
			stats.liveMemory += current.MemoryMiB
			checkLive := func(label, value string, seen map[string]string) {
				if value == "" {
					return
				}
				if previous, exists := seen[value]; exists {
					t.Fatalf("loaded live %s %q shared by %q and %q", label, value, previous, current.ID)
				}
				seen[value] = current.ID
			}
			checkLive("allocation", current.AllocationID, liveAllocations)
			checkLive("claim", current.ClaimID, liveClaims)
			checkLive("claim UID", current.ClaimUID, liveClaimUIDs)
			checkLive("device", current.DeviceID, liveDevices)
			if current.PartitionID != "" {
				key := current.Placement.CardID + "\x00" + current.PartitionID
				if previous, exists := livePartitions[key]; exists {
					t.Fatalf("loaded live partition %q on card %q shared by %q and %q", current.PartitionID, current.Placement.CardID, previous, current.ID)
				}
				livePartitions[key] = current.ID
			}
			if current.Slices < 0 || current.MemoryMiB < 0 {
				t.Fatalf("loaded live lease has negative capacity: %+v", current)
			}
		} else {
			stats.terminal++
		}
	}
	return stats
}

func checkFuzzLoadedEvidence(t *testing.T, leases []model.Lease, evidence map[string]TerminalEvidence, activePolicy bool) {
	t.Helper()
	byID := make(map[string]model.Lease, len(leases))
	for _, current := range leases {
		byID[current.ID] = current
	}
	for leaseID, record := range evidence {
		target, ok := byID[leaseID]
		if !ok {
			t.Fatalf("loaded evidence references unknown lease %q: %+v", leaseID, record)
		}
		if target.State != model.LeaseReleased && target.State != model.LeaseExpired && target.State != model.LeaseFailed {
			t.Fatalf("loaded evidence references live lease %q: %+v", leaseID, target)
		}
		if err := record.Validate(); err != nil {
			t.Fatalf("loaded evidence for %q fails validation: %v (%+v)", leaseID, err, record)
		}
		if record.ObservedAtMillis == 0 {
			t.Fatalf("loaded evidence for %q has zero observed_at_millis: %+v", leaseID, record)
		}
		lower := target.StartMillis
		if target.ActivationMillis > lower {
			lower = target.ActivationMillis
		}
		if target.PodBoundMillis > lower {
			lower = target.PodBoundMillis
		}
		if record.ObservedAtMillis < lower || record.ObservedAtMillis > target.EndMillis {
			t.Fatalf("loaded evidence for %q observed_at_millis %d outside [%d,%d]", leaseID, record.ObservedAtMillis, lower, target.EndMillis)
		}
		if record.LeaseID != "" && record.LeaseID != target.ID {
			t.Fatalf("loaded evidence lease id mismatch: %+v target=%+v", record, target)
		}
		if record.PodUID != "" && record.PodUID != target.PodUID {
			t.Fatalf("loaded evidence pod UID mismatch: %+v target=%+v", record, target)
		}
		if record.CardID != "" && record.CardID != target.Placement.CardID {
			t.Fatalf("loaded evidence card mismatch: %+v target=%+v", record, target)
		}
		if record.Node != "" && record.Node != target.Placement.Node {
			t.Fatalf("loaded evidence node mismatch: %+v target=%+v", record, target)
		}
		if record.DeviceID != "" && record.DeviceID != target.DeviceID {
			t.Fatalf("loaded evidence device mismatch: %+v target=%+v", record, target)
		}
		if record.PartitionID != "" && record.PartitionID != target.PartitionID {
			t.Fatalf("loaded evidence partition mismatch: %+v target=%+v", record, target)
		}
		if record.ClaimUID != "" && record.ClaimUID != target.ClaimUID {
			t.Fatalf("loaded evidence claim UID mismatch: %+v target=%+v", record, target)
		}
		if activePolicy {
			if record.PodUID == "" || record.LeaseID == "" || record.CardID == "" ||
				(target.Placement.Node != "" && record.Node == "") ||
				(target.DeviceID != "" && record.DeviceID == "") ||
				(target.PartitionID != "" && record.PartitionID == "") ||
				(target.ClaimUID != "" && record.ClaimUID == "") {
				t.Fatalf("active-policy evidence for %q is missing identity fields: %+v target=%+v", leaseID, record, target)
			}
		}
	}
}

func FuzzJournalOpenAndSave(f *testing.F) {
	directory, err := os.MkdirTemp("", "lease-journal-fuzz-")
	if err != nil {
		f.Fatal(err)
	}
	f.Cleanup(func() { _ = os.RemoveAll(directory) })
	path := filepath.Join(directory, "leases.json")
	markerPath := RestoreMarkerPath(path)
	valid := fuzzValidJournal(f)
	validTerminal := fuzzValidTerminalJournal(f)
	truncated := valid[:len(valid)/2]
	marker := []byte("restore-in-progress\n")
	gzipMagic := []byte{0x1f, 0x8b, 0x08, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x03}
	seeds := []struct {
		journal     []byte
		marker      []byte
		markerState uint8
	}{
		{journal: valid},
		{journal: valid, markerState: 1},
		{journal: valid, marker: marker, markerState: 2},
		{journal: validTerminal},
		{journal: truncated},
		{journal: []byte(`{"version":99,"leases":[]}`)},
		{journal: []byte(`{"version":1,"leases":[`)},
		{journal: gzipMagic},
		{journal: []byte(`{}`)},
		{journal: []byte(`{"version":1,"leases":[{"ID":""}]}`)},
		{journal: []byte(`{"version":1,"leases":"not-an-array"}`)},
		{journal: []byte(`{"version":1,"leases":[]}{"version":1,"leases":[]}`)},
		{journal: []byte{}},
		{journal: truncated, marker: marker, markerState: 2},
		{journal: []byte(`{"version":1,"leases":[{"ID":"lease-1","PodID":"pod-1","PodUID":"pod-uid-1","Placement":{"Node":"node-a","CardID":"card-a"},"State":"active","StartMillis":1000,"LastActiveMillis":1000,"Slices":1,"MemoryMiB":1024,"ClaimID":"shared"},{"ID":"lease-2","PodID":"pod-2","PodUID":"pod-uid-2","Placement":{"Node":"node-a","CardID":"card-a"},"State":"pending","StartMillis":1000,"LastActiveMillis":1000,"Slices":1,"MemoryMiB":1024,"ClaimID":"shared"}]}`)},
		{journal: []byte(`{"version":1,"leases":[{"ID":"lease-1","PodID":"pod-1","PodUID":"pod-uid-1","Placement":{"Node":"node-a","CardID":"card-a"},"State":"released","StartMillis":1000,"ActivationMillis":1100,"LastActiveMillis":1100,"EndMillis":2000,"Slices":1,"MemoryMiB":1024}],"terminal_evidence":{"lease-1":{"pod_gone":true,"device_released":true,"observed_at_millis":1500,"lease_id":"lease-1","pod_uid":"pod-uid-1","card_id":"card-a","node":"node-a"}},"active_policy":true}`)},
	}
	for _, seed := range seeds {
		f.Add(seed.journal, seed.marker, seed.markerState)
	}

	f.Fuzz(func(t *testing.T, journalData, markerData []byte, markerState uint8) {
		if len(journalData) > 1<<20 || len(markerData) > 1<<20 {
			return
		}
		if err := os.Remove(markerPath); err != nil && !os.IsNotExist(err) {
			t.Fatalf("remove restore marker: %v", err)
		}
		markerPresent := markerState > 0
		if markerPresent {
			if err := os.WriteFile(markerPath, markerData, 0o600); err != nil {
				t.Fatalf("write restore marker: %v", err)
			}
		}
		if err := os.WriteFile(path, journalData, 0o600); err != nil {
			t.Fatalf("write journal fixture: %v", err)
		}
		original := append([]byte(nil), journalData...)

		store, openErr := OpenStore(path)
		activeStore, activeErr := OpenActiveStore(path)
		if markerPresent {
			if openErr == nil || !strings.Contains(openErr.Error(), "restore marker") {
				t.Fatalf("OpenStore with restore marker err = %v, want marker refusal", openErr)
			}
			if activeErr == nil || !strings.Contains(activeErr.Error(), "restore marker") {
				t.Fatalf("OpenActiveStore with restore marker err = %v, want marker refusal", activeErr)
			}
			if store != nil || activeStore != nil {
				t.Fatal("store accepted a journal with an incomplete restore marker")
			}
			if err := (&Journal{Path: path}).Save(nil); err == nil || !strings.Contains(err.Error(), "restore marker") {
				t.Fatalf("Journal.Save with restore marker err = %v, want marker refusal", err)
			}
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(after, original) {
				t.Fatalf("journal changed while restore marker existed: err=%v", err)
			}
			return
		}
		if openErr != nil {
			if activeErr == nil || activeStore != nil {
				t.Fatal("OpenActiveStore accepted a journal that OpenStore rejected")
			}
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(after, original) {
				t.Fatalf("rejected journal changed on disk: err=%v", err)
			}
			if saveErr := (&Journal{Path: path}).Save(nil); saveErr != nil {
				after, err = os.ReadFile(path)
				if err != nil || !bytes.Equal(after, original) {
					t.Fatalf("failed Journal.Save changed rejected journal: err=%v", err)
				}
				return
			}
			// A raw Journal.Save only checks the journal version; when it does
			// replace a semantically invalid journal, the written journal must
			// still load cleanly.
			reopened, err := OpenStore(path)
			if err != nil {
				t.Fatalf("OpenStore rejected the journal written after rejected open: %v", err)
			}
			reopenedSnapshot, err := reopened.Snapshot()
			if err != nil {
				t.Fatalf("snapshot of saved journal after rejected open: %v", err)
			}
			checkFuzzLoadedLeases(t, reopenedSnapshot.Leases)
			return
		}
		snapshot, err := store.Snapshot()
		if err != nil {
			t.Fatalf("snapshot of opened journal: %v", err)
		}
		beforeStats := checkFuzzLoadedLeases(t, snapshot.Leases)
		beforeEvidence := store.Manager().TerminalEvidenceSnapshot()
		checkFuzzLoadedEvidence(t, snapshot.Leases, beforeEvidence, store.ActivePolicy())
		if activeErr == nil {
			if !activeStore.ActivePolicy() || !activeStore.RequireTerminalEvidence() {
				t.Fatal("OpenActiveStore did not enforce active policies")
			}
			activeSnapshot, err := activeStore.Snapshot()
			if err != nil {
				t.Fatalf("snapshot of active journal: %v", err)
			}
			activeStats := checkFuzzLoadedLeases(t, activeSnapshot.Leases)
			if activeStats != beforeStats {
				t.Fatalf("active open changed live capacity: before=%+v after=%+v", beforeStats, activeStats)
			}
			if !reflect.DeepEqual(activeSnapshot.Leases, snapshot.Leases) {
				t.Fatalf("active open changed leases: before=%+v after=%+v", snapshot.Leases, activeSnapshot.Leases)
			}
			activeEvidence := activeStore.Manager().TerminalEvidenceSnapshot()
			checkFuzzLoadedEvidence(t, activeSnapshot.Leases, activeEvidence, true)
			if !reflect.DeepEqual(activeEvidence, beforeEvidence) {
				t.Fatalf("active open changed terminal evidence: before=%+v after=%+v", beforeEvidence, activeEvidence)
			}
		} else if activeStore != nil {
			t.Fatal("OpenActiveStore returned a store with an error")
		}

		// Saving the loaded snapshot must preserve every lease, resource total,
		// terminal record, and evidence entry.
		currentBytes, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read journal before round-trip save: %v", err)
		}
		beforeFile, existsBefore, err := (&Journal{Path: path}).loadFile()
		if err != nil || !existsBefore {
			t.Fatalf("load journal before round-trip save: exists=%v err=%v", existsBefore, err)
		}
		if saveErr := (&Journal{Path: path}).Save(snapshot.Leases); saveErr != nil {
			afterSave, readErr := os.ReadFile(path)
			if readErr != nil || !bytes.Equal(afterSave, currentBytes) {
				t.Fatalf("failed Journal.Save modified a valid journal: err=%v", readErr)
			}
			t.Fatalf("Journal.Save rejected a valid opened journal: %v", saveErr)
		}
		afterFile, existsAfter, err := (&Journal{Path: path}).loadFile()
		if err != nil || !existsAfter {
			t.Fatalf("load journal after round-trip save: exists=%v err=%v", existsAfter, err)
		}
		if afterFile.Revision != beforeFile.Revision+1 {
			t.Fatalf("save round-trip revision = %d, want %d", afterFile.Revision, beforeFile.Revision+1)
		}
		if afterFile.Epoch != beforeFile.Epoch || afterFile.NextSeq != beforeFile.NextSeq ||
			afterFile.RequireTerminalEvidence != beforeFile.RequireTerminalEvidence ||
			afterFile.ActivePolicy != beforeFile.ActivePolicy ||
			!reflect.DeepEqual(afterFile.Tombstones, beforeFile.Tombstones) {
			t.Fatalf("save round-trip changed journal metadata: before=%+v after=%+v", beforeFile, afterFile)
		}
		reopened, err := OpenStore(path)
		if err != nil {
			t.Fatalf("OpenStore rejected the journal written by Journal.Save: %v", err)
		}
		reopenedSnapshot, err := reopened.Snapshot()
		if err != nil {
			t.Fatalf("snapshot of saved journal: %v", err)
		}
		afterStats := checkFuzzLoadedLeases(t, reopenedSnapshot.Leases)
		if afterStats != beforeStats {
			t.Fatalf("save round-trip changed live capacity: before=%+v after=%+v", beforeStats, afterStats)
		}
		if !reflect.DeepEqual(reopenedSnapshot.Leases, snapshot.Leases) {
			t.Fatalf("save round-trip changed leases: before=%+v after=%+v", snapshot.Leases, reopenedSnapshot.Leases)
		}
		reopenedEvidence := reopened.Manager().TerminalEvidenceSnapshot()
		checkFuzzLoadedEvidence(t, reopenedSnapshot.Leases, reopenedEvidence, reopened.ActivePolicy())
		if !reflect.DeepEqual(reopenedEvidence, beforeEvidence) {
			t.Fatalf("save round-trip changed terminal evidence: before=%+v after=%+v", beforeEvidence, reopenedEvidence)
		}
	})
}

func TestJournalFailClosedFixedCorpus(t *testing.T) {
	valid := fuzzValidJournal(t)
	corruptCases := map[string][]byte{
		"empty":         {},
		"invalid json":  []byte(`{"version":1`),
		"wrong version": []byte(`{"version":2,"leases":[]}`),
		"truncated":     valid[:len(valid)/2],
		"gzip bytes":    {0x1f, 0x8b, 0x08, 0x00, 0x00, 0x00, 0x00, 0x00},
		"trailing data": append(append([]byte(nil), valid...), []byte(`{"version":1,"leases":[]}`)...),
	}
	for name, data := range corruptCases {
		t.Run(name, func(t *testing.T) {
			directory := t.TempDir()
			path := filepath.Join(directory, "leases.json")
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := OpenStore(path); err == nil {
				t.Fatal("OpenStore accepted corrupt journal")
			}
			if _, err := OpenActiveStore(path); err == nil {
				t.Fatal("OpenActiveStore accepted corrupt journal")
			}
			if err := (&Journal{Path: path}).Save(nil); err == nil {
				t.Fatal("Journal.Save overwrote corrupt journal")
			}
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(after, data) {
				t.Fatalf("corrupt journal changed after failed operations: err=%v", err)
			}
		})
	}
	t.Run("restore marker", func(t *testing.T) {
		directory := t.TempDir()
		path := filepath.Join(directory, "leases.json")
		if err := os.WriteFile(path, valid, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(RestoreMarkerPath(path), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenStore(path); err == nil {
			t.Fatal("OpenStore accepted empty restore marker")
		}
		if err := (&Journal{Path: path}).Save(nil); err == nil {
			t.Fatal("Journal.Save accepted restore marker")
		}
	})
}
