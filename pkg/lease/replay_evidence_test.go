package lease

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestReplayTerminalEvidenceMustMatchPersistedRecord(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	created, err := store.Admit(
		model.Pod{ID: "pod-replay-evidence", Slices: 1, MemoryMiB: 1024},
		model.Placement{Node: "node-a", CardID: "card-a"},
		strictTestCard(), 1000,
	)
	if err != nil {
		t.Fatal(err)
	}
	evidence := TerminalEvidence{
		PodGone: true, DeviceReleased: true,
		ObservedAtMillis: 1500, PodGoneAtMillis: 1400, DeviceReleasedAtMillis: 1500,
	}
	opts := TransitionOptions{
		RequestID: "complete-replay-evidence", RequireEvidence: true, Evidence: &evidence,
	}
	if _, replayed, err := store.CompleteWithOptions(created.ID, 2000, opts); err != nil || replayed {
		t.Fatalf("initial complete = replayed=%v err=%v", replayed, err)
	}
	if _, replayed, err := store.CompleteWithOptions(created.ID, 2001, opts); err != nil || !replayed {
		t.Fatalf("matching replay = replayed=%v err=%v", replayed, err)
	}
	// Omitting the payload on a replay still returns the committed result and
	// does not alter the stored evidence.
	if _, replayed, err := store.CompleteWithOptions(created.ID, 2002, TransitionOptions{RequestID: opts.RequestID}); err != nil || !replayed {
		t.Fatalf("payload-less replay = replayed=%v err=%v", replayed, err)
	}
	for name, altered := range map[string]TerminalEvidence{
		"zero": {},
		"timestamp": {
			PodGone: true, DeviceReleased: true,
			ObservedAtMillis: 1600, PodGoneAtMillis: 1500, DeviceReleasedAtMillis: 1600,
		},
		"missing": {PodGone: true, ObservedAtMillis: 1500},
	} {
		altered := altered
		t.Run(name, func(t *testing.T) {
			badOpts := opts
			badOpts.Evidence = &altered
			if _, _, err := store.CompleteWithOptions(created.ID, 2003, badOpts); !errors.Is(err, ErrInvalidTerminalEvidence) {
				t.Fatalf("altered replay evidence error = %v, want ErrInvalidTerminalEvidence", err)
			}
			stored, ok := store.TerminalEvidenceFor(created.ID)
			if !ok || stored != evidence {
				t.Fatalf("stored evidence changed: %+v ok=%v", stored, ok)
			}
		})
	}
}

func TestActiveReplayTerminalEvidenceNormalizesObservedTimestamp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenActiveStore(path)
	if err != nil {
		t.Fatal(err)
	}
	pod := model.Pod{ID: "pod-normalized-replay", PodUID: "pod-uid-normalized-replay", Slices: 1, MemoryMiB: 1024}
	created, err := store.Admit(
		pod,
		model.Placement{Node: "node-a", CardID: "card-a"},
		strictTestCard(), 1000,
	)
	if err != nil {
		t.Fatal(err)
	}
	evidence := func() TerminalEvidence {
		return TerminalEvidence{
			PodGone: true, DeviceReleased: true,
			ObservedAtMillis: 1300, PodGoneAtMillis: 1400, DeviceReleasedAtMillis: 1500,
			LeaseID: created.ID, PodUID: pod.PodUID, CardID: "card-a", Node: "node-a",
		}
	}
	options := func() TransitionOptions {
		payload := evidence()
		return TransitionOptions{RequestID: "complete-normalized-evidence", Evidence: &payload}
	}
	completed, replayed, err := store.CompleteWithOptions(created.ID, 2000, options())
	if err != nil || replayed || completed.State != model.LeaseReleased || completed.EndMillis != 2000 {
		t.Fatalf("initial complete = %+v replayed=%v err=%v", completed, replayed, err)
	}
	want := evidence()
	want.ObservedAtMillis = want.DeviceReleasedAtMillis
	stored, ok := store.TerminalEvidenceFor(created.ID)
	if !ok || stored != want {
		t.Fatalf("stored evidence = %+v ok=%v, want %+v", stored, ok, want)
	}
	revision := store.Revision()
	again, replayed, err := store.CompleteWithOptions(created.ID, 2001, options())
	if err != nil || !replayed || again.State != model.LeaseReleased || again.EndMillis != 2000 || store.Revision() != revision {
		t.Fatalf("same-payload replay = %+v replayed=%v revision=%d err=%v", again, replayed, store.Revision(), err)
	}
	tampered := []struct {
		name   string
		mutate func(*TerminalEvidence)
	}{
		{name: "different pod gone timestamp", mutate: func(evidence *TerminalEvidence) { evidence.PodGoneAtMillis = 1300 }},
		{name: "different device release timestamp", mutate: func(evidence *TerminalEvidence) { evidence.DeviceReleasedAtMillis = 1600 }},
		{name: "missing pod gone", mutate: func(evidence *TerminalEvidence) { evidence.PodGone = false }},
		{name: "missing device released", mutate: func(evidence *TerminalEvidence) { evidence.DeviceReleased = false }},
		{name: "missing ordered timestamps", mutate: func(evidence *TerminalEvidence) {
			evidence.PodGoneAtMillis = 0
			evidence.DeviceReleasedAtMillis = 0
		}},
		{name: "wrong pod identity", mutate: func(evidence *TerminalEvidence) { evidence.PodUID = "pod-uid-other" }},
		{name: "wrong lease identity", mutate: func(evidence *TerminalEvidence) { evidence.LeaseID = "lease-other" }},
	}
	for _, testCase := range tampered {
		testCase := testCase
		t.Run(testCase.name, func(t *testing.T) {
			altered := evidence()
			testCase.mutate(&altered)
			alteredOptions := TransitionOptions{RequestID: "complete-normalized-evidence", Evidence: &altered}
			if _, _, err := store.CompleteWithOptions(created.ID, 2002, alteredOptions); !errors.Is(err, ErrInvalidTerminalEvidence) {
				t.Fatalf("altered replay error = %v, want ErrInvalidTerminalEvidence", err)
			}
			if store.Revision() != revision {
				t.Fatalf("altered replay changed revision to %d, want %d", store.Revision(), revision)
			}
			if current, ok := store.TerminalEvidenceFor(created.ID); !ok || current != want {
				t.Fatalf("altered replay changed stored evidence: %+v ok=%v", current, ok)
			}
		})
	}
	reopened, err := OpenActiveStore(path)
	if err != nil {
		t.Fatal(err)
	}
	restored, ok := reopened.TerminalEvidenceFor(created.ID)
	if !ok || restored != want {
		t.Fatalf("reopened evidence = %+v ok=%v, want %+v", restored, ok, want)
	}
	reopenedRevision := reopened.Revision()
	replayedLease, replayed, err := reopened.CompleteWithOptions(created.ID, 2003, options())
	if err != nil || !replayed || replayedLease.EndMillis != 2000 || reopened.Revision() != reopenedRevision {
		t.Fatalf("reopened replay = %+v replayed=%v revision=%d err=%v", replayedLease, replayed, reopened.Revision(), err)
	}
}
