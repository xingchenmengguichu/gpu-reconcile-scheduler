package lease

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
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

func checkFuzzLoadedLeases(t *testing.T, leases []model.Lease) {
	t.Helper()
	seen := make(map[string]bool, len(leases))
	for _, current := range leases {
		if current.ID == "" || seen[current.ID] {
			t.Fatalf("loaded invalid or duplicate lease id: %+v", current)
		}
		seen[current.ID] = true
		switch current.State {
		case model.LeasePending, model.LeaseActive, model.LeaseReleased, model.LeaseExpired, model.LeaseFailed:
		default:
			t.Fatalf("loaded lease with unknown state: %+v", current)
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
		} else {
			snapshot, err := store.Snapshot()
			if err != nil {
				t.Fatalf("snapshot of opened journal: %v", err)
			}
			checkFuzzLoadedLeases(t, snapshot.Leases)
			if activeErr == nil {
				if !activeStore.ActivePolicy() || !activeStore.RequireTerminalEvidence() {
					t.Fatal("OpenActiveStore did not enforce active policies")
				}
				activeSnapshot, err := activeStore.Snapshot()
				if err != nil {
					t.Fatalf("snapshot of active journal: %v", err)
				}
				checkFuzzLoadedLeases(t, activeSnapshot.Leases)
			}
		}

		beforeSave, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read journal before save: %v", err)
		}
		saveErr := (&Journal{Path: path}).Save(nil)
		if saveErr != nil {
			afterSave, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(afterSave, beforeSave) {
				t.Fatalf("failed Journal.Save modified the journal: err=%v", err)
			}
			return
		}
		reopened, err := OpenStore(path)
		if err != nil {
			t.Fatalf("OpenStore rejected the journal written by Journal.Save: %v", err)
		}
		snapshot, err := reopened.Snapshot()
		if err != nil {
			t.Fatalf("snapshot of saved journal: %v", err)
		}
		checkFuzzLoadedLeases(t, snapshot.Leases)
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
