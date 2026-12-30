package lease

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestStoreRejectsMalformedLeaseWindowWithoutMutation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	const now int64 = 1500
	cases := []struct {
		name           string
		scheduledStart int64
		scheduledEnd   int64
		hardEnd        int64
	}{
		{name: "scheduled start without end", scheduledStart: 2000},
		{name: "scheduled start at now without end", scheduledStart: now},
		{name: "negative scheduled start", scheduledStart: -1},
		{name: "negative scheduled end", scheduledEnd: -1},
		{name: "scheduled end before start", scheduledStart: 3000, scheduledEnd: 2000},
		{name: "scheduled end in the past", scheduledEnd: 1000},
		{name: "negative hard end", hardEnd: -1},
		{name: "hard end in the past", hardEnd: 1000},
		{name: "hard end before scheduled start", scheduledStart: 2000, scheduledEnd: 3000, hardEnd: 1900},
		{name: "hard end before scheduled end", scheduledStart: 2000, scheduledEnd: 3000, hardEnd: 2500},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			opts := CreateOptions{
				ScheduledStartMillis: test.scheduledStart,
				ScheduledEndMillis:   test.scheduledEnd,
				HardEndMillis:        test.hardEnd,
			}
			pod := model.Pod{ID: "pod-invalid-window", Slices: 1, MemoryMiB: 1024}
			created, replayed, err := store.AdmitWithOptions(pod, placement, card, now, opts)
			if !errors.Is(err, ErrInvalidCreate) {
				t.Fatalf("AdmitWithOptions error = %v, want ErrInvalidCreate", err)
			}
			if created.ID != "" || replayed {
				t.Fatalf("AdmitWithOptions returned lease=%+v replayed=%v on invalid window", created, replayed)
			}
			created, replayed, err = store.ReserveWithOptions(pod, placement, card, now, opts)
			if !errors.Is(err, ErrInvalidCreate) {
				t.Fatalf("ReserveWithOptions error = %v, want ErrInvalidCreate", err)
			}
			if created.ID != "" || replayed {
				t.Fatalf("ReserveWithOptions returned lease=%+v replayed=%v on invalid window", created, replayed)
			}
			if len(store.Manager().List()) != 0 || store.Revision() != 0 {
				t.Fatalf("rejected create mutated state: leases=%+v revision=%d", store.Manager().List(), store.Revision())
			}
		})
	}
	reopened, err := OpenStore(path)
	if err != nil {
		t.Fatalf("journal after rejected creates: %v", err)
	}
	if len(reopened.Manager().List()) != 0 || reopened.Revision() != 0 {
		t.Fatalf("rejected creates persisted state: leases=%+v revision=%d", reopened.Manager().List(), reopened.Revision())
	}
	valid, replayed, err := store.ReserveWithOptions(
		model.Pod{ID: "pod-valid-window", Slices: 1, MemoryMiB: 1024}, placement, card, now,
		CreateOptions{
			RequestID:            "request-valid-window",
			ScheduledStartMillis: now,
			ScheduledEndMillis:   3000,
			HardEndMillis:        4000,
		},
	)
	if err != nil || replayed || valid.ID == "" {
		t.Fatalf("valid window ReserveWithOptions = lease=%+v replayed=%v err=%v", valid, replayed, err)
	}
	if store.Revision() != 1 {
		t.Fatalf("revision after valid create = %d, want 1", store.Revision())
	}
}

func TestStoreRejectsManagerRejectedCreateWithoutMutation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	pod := model.Pod{ID: "pod-invalid-uid", PodUID: "uid\nwith-control", Slices: 1, MemoryMiB: 1024}
	created, replayed, err := store.ReserveWithOptions(pod, placement, card, 1500, CreateOptions{})
	if !errors.Is(err, ErrInvalidCreate) {
		t.Fatalf("ReserveWithOptions error = %v, want ErrInvalidCreate", err)
	}
	if created.ID != "" || replayed {
		t.Fatalf("ReserveWithOptions returned lease=%+v replayed=%v for rejected create", created, replayed)
	}
	if len(store.Manager().List()) != 0 || store.Revision() != 0 {
		t.Fatalf("rejected create mutated state: leases=%+v revision=%d", store.Manager().List(), store.Revision())
	}
}
