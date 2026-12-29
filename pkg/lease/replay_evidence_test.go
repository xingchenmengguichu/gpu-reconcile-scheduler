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
