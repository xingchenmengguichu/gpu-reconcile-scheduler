package telemetry

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestDeclaredSourceStaticCapacityAndAllocatorContract(t *testing.T) {
	static := []byte(`{"sampled_at_millis":1000,"cards":[{"id":"node-a/card-0","node":"node-a","uuid":"GPU-abc","pci_address":"0000:01:00.0","slice_count":4,"memory_mib":8192,"free_mib":6144,"used_mib":2048,"declared_free_mib":4096,"declared_source":"static-capacity"}]}`)
	cards, snapshot, err := ParseSnapshot(static, 1000, 0)
	if err != nil {
		t.Fatal(err)
	}
	card := cards[0]
	if card.DeclaredSource != model.DeclaredSourceStaticCapacity || !card.DeclaredKnown ||
		card.DeclaredSampledAtMillis != 0 || card.UUID != "GPU-abc" || card.PCIAddress != "0000:01:00.0" {
		t.Fatalf("static card = %+v", card)
	}
	data, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"declared_source":"static-capacity"`) {
		t.Fatalf("static source not serialized: %s", data)
	}
	if strings.Contains(string(data), "declared_sampled_at_millis") {
		t.Fatalf("static source gained a declared timestamp: %s", data)
	}

	allocator := []byte(`{"sampled_at_millis":1000,"cards":[{"id":"node-a/card-0","node":"node-a","slice_count":4,"memory_mib":8192,"free_mib":6144,"used_mib":2048,"declared_free_mib":4096,"declared_source":"allocator","allocator_id":"alloc-a","allocator_epoch":2,"allocator_sequence":7,"declared_sampled_at_millis":900}]}`)
	cards, snapshot, err = ParseSnapshot(allocator, 1000, 0)
	if err != nil {
		t.Fatal(err)
	}
	card = cards[0]
	if card.DeclaredSource != model.DeclaredSourceAllocator || card.AllocatorID != "alloc-a" ||
		card.AllocatorEpoch != 2 || card.AllocatorSequence != 7 || card.DeclaredSampledAtMillis != 900 {
		t.Fatalf("allocator card = %+v", card)
	}
	if snapshot.Cards[0].DeclaredSource != model.DeclaredSourceAllocator ||
		snapshot.Cards[0].AllocatorID != "alloc-a" || snapshot.Cards[0].AllocatorEpoch != 2 ||
		snapshot.Cards[0].AllocatorSequence != 7 {
		t.Fatalf("allocator snapshot card = %+v", snapshot.Cards[0])
	}
}

func TestParseSnapshotRejectsInvalidDeclaredSource(t *testing.T) {
	base := `{"sampled_at_millis":1000,"cards":[{"id":"card-0","node":"node-a","slice_count":4,"memory_mib":8192,"free_mib":6144,"used_mib":2048,"declared_free_mib":4096`
	cases := []struct {
		name string
		data string
		want string
	}{
		{name: "unknown source", data: base + `,"declared_source":"bogus"}]}`, want: "unknown declared source"},
		{name: "static requires declared free", data: `{"sampled_at_millis":1000,"cards":[{"id":"card-0","node":"node-a","slice_count":4,"memory_mib":8192,"free_mib":6144,"used_mib":2048,"declared_source":"static-capacity"}]}`, want: "declared_free_mib"},
		{name: "static allocator metadata", data: base + `,"declared_source":"static-capacity","allocator_id":"alloc-a"}]}`, want: "allocator"},
		{name: "static timestamp", data: base + `,"declared_source":"static-capacity","declared_sampled_at_millis":900}]}`, want: "timestamp"},
		{name: "allocator missing id", data: base + `,"declared_source":"allocator","allocator_epoch":1,"allocator_sequence":1,"declared_sampled_at_millis":900}]}`, want: "allocator_id"},
		{name: "allocator missing epoch", data: base + `,"declared_source":"allocator","allocator_id":"alloc-a","allocator_sequence":1,"declared_sampled_at_millis":900}]}`, want: "allocator_epoch"},
		{name: "allocator missing sequence", data: base + `,"declared_source":"allocator","allocator_id":"alloc-a","allocator_epoch":1,"declared_sampled_at_millis":900}]}`, want: "allocator_sequence"},
		{name: "allocator missing timestamp", data: base + `,"declared_source":"allocator","allocator_id":"alloc-a","allocator_epoch":1,"allocator_sequence":1}]}`, want: "declared_sampled_at_millis"},
		{name: "allocator zero timestamp", data: base + `,"declared_source":"allocator","allocator_id":"alloc-a","allocator_epoch":1,"allocator_sequence":1,"declared_sampled_at_millis":0}]}`, want: "declared_sampled_at_millis"},
		{name: "allocator requires declared free", data: `{"sampled_at_millis":1000,"cards":[{"id":"card-0","node":"node-a","slice_count":4,"memory_mib":8192,"free_mib":6144,"used_mib":2048,"declared_source":"allocator","allocator_id":"alloc-a","allocator_epoch":1,"allocator_sequence":1,"declared_sampled_at_millis":900}]}`, want: "declared_free_mib"},
		{name: "legacy allocator metadata", data: base + `,"allocator_id":"alloc-a"}]}`, want: "allocator"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := ParseSnapshot([]byte(tc.data), 1000, 0); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("ParseSnapshot error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestLoadAndApplyDeclaredSourceMetadata(t *testing.T) {
	dir := t.TempDir()
	staticPath := filepath.Join(dir, "static.json")
	if err := os.WriteFile(staticPath, []byte(`{"cards":{"node-a/card-0":{"declared_free_mib":4096,"declared_source":"static-capacity"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	view, err := LoadDeclared(staticPath)
	if err != nil {
		t.Fatal(err)
	}
	if view.Cards["node-a/card-0"].DeclaredSource != model.DeclaredSourceStaticCapacity {
		t.Fatalf("static view = %+v", view.Cards["node-a/card-0"])
	}
	snapshot := Snapshot{Cards: []Card{{
		ID: "node-a/card-0", Node: "node-a", UUID: "GPU-abc", PCIAddress: "0000:01:00.0",
		SliceCount: 4, MemoryMiB: 8192, FreeMiB: 6144, UsedMiB: 2048,
	}}}
	if err := ApplyDeclared(&snapshot, view); err != nil {
		t.Fatal(err)
	}
	applied := snapshot.Cards[0]
	if applied.DeclaredSource != model.DeclaredSourceStaticCapacity || applied.DeclaredFreeMiB == nil ||
		*applied.DeclaredFreeMiB != 4096 || applied.DeclaredSampledAtMillis != 0 ||
		applied.UUID != "GPU-abc" || applied.PCIAddress != "0000:01:00.0" {
		t.Fatalf("applied static card = %+v", applied)
	}
	data, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "declared_sampled_at_millis") {
		t.Fatalf("static apply synthesized a declared timestamp: %s", data)
	}

	allocatorPath := filepath.Join(dir, "allocator.json")
	if err := os.WriteFile(allocatorPath, []byte(`{"cards":{"node-a/card-0":{"declared_free_mib":4096,"declared_source":"allocator","allocator_id":"alloc-a","allocator_epoch":2,"allocator_sequence":7,"declared_sampled_at_millis":900}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	allocatorView, err := LoadDeclared(allocatorPath)
	if err != nil {
		t.Fatal(err)
	}
	snapshot = Snapshot{Cards: []Card{{
		ID: "node-a/card-0", Node: "node-a", SliceCount: 4, MemoryMiB: 8192, FreeMiB: 6144, UsedMiB: 2048,
	}}}
	if err := ApplyDeclared(&snapshot, allocatorView); err != nil {
		t.Fatal(err)
	}
	applied = snapshot.Cards[0]
	if applied.DeclaredSource != model.DeclaredSourceAllocator || applied.AllocatorID != "alloc-a" ||
		applied.AllocatorEpoch != 2 || applied.AllocatorSequence != 7 || applied.DeclaredSampledAtMillis != 900 {
		t.Fatalf("applied allocator card = %+v", applied)
	}

	bad := map[string]string{
		"bad-source.json":    `{"cards":{"card-0":{"declared_free_mib":4096,"declared_source":"bogus"}}}`,
		"bad-static.json":    `{"cards":{"card-0":{"declared_free_mib":4096,"declared_source":"static-capacity","declared_sampled_at_millis":900}}}`,
		"bad-allocator.json": `{"cards":{"card-0":{"declared_free_mib":4096,"declared_source":"allocator","allocator_id":"alloc-a","allocator_epoch":2,"allocator_sequence":7}}}`,
	}
	for name, body := range bad {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadDeclared(path); err == nil {
			t.Fatalf("LoadDeclared accepted %s", name)
		}
	}

	// A declared source that conflicts with snapshot metadata is fail-closed.
	conflictSnapshot := Snapshot{Cards: []Card{{
		ID: "node-a/card-0", Node: "node-a", SliceCount: 4, MemoryMiB: 8192, FreeMiB: 6144, UsedMiB: 2048,
		DeclaredFreeMiB: int64Ptr(4096), DeclaredSource: model.DeclaredSourceAllocator,
		AllocatorID: "alloc-a", AllocatorEpoch: 2, AllocatorSequence: 7, DeclaredSampledAtMillis: 900,
	}}}
	if err := ApplyDeclared(&conflictSnapshot, view); err == nil || !strings.Contains(err.Error(), "conflicts") {
		t.Fatalf("conflicting declared source error = %v", err)
	}
}

func TestProjectDeclaredPropagatesSourceAndIdentity(t *testing.T) {
	staticCard := model.Card{
		ID: "node-a/card-0", Node: "node-a", UUID: "GPU-abc", PCIAddress: "0000:01:00.0",
		SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192,
		MeasuredFreeMiB: 8192, MeasuredAtMillis: 1000,
		DeclaredSource: model.DeclaredSourceStaticCapacity,
	}
	view, err := ProjectDeclared([]model.Card{staticCard}, nil)
	if err != nil {
		t.Fatal(err)
	}
	entry := view.Cards[staticCard.ID]
	if entry.DeclaredSource != model.DeclaredSourceStaticCapacity || entry.UUID == nil || *entry.UUID != "GPU-abc" ||
		entry.PCIAddress == nil || *entry.PCIAddress != "0000:01:00.0" || entry.DeclaredSampledAtMillis != nil {
		t.Fatalf("static projected entry = %+v", entry)
	}
	allocatorCard := staticCard
	allocatorCard.DeclaredSource = model.DeclaredSourceAllocator
	allocatorCard.AllocatorID = "alloc-a"
	allocatorCard.AllocatorEpoch = 2
	allocatorCard.AllocatorSequence = 7
	allocatorCard.DeclaredSampledAtMillis = 900
	view, err = ProjectDeclared([]model.Card{allocatorCard}, nil)
	if err != nil {
		t.Fatal(err)
	}
	entry = view.Cards[allocatorCard.ID]
	if entry.DeclaredSource != model.DeclaredSourceAllocator || entry.AllocatorID != "alloc-a" ||
		entry.AllocatorEpoch != 2 || entry.AllocatorSequence != 7 ||
		entry.DeclaredSampledAtMillis == nil || *entry.DeclaredSampledAtMillis != 900 {
		t.Fatalf("allocator projected entry = %+v", entry)
	}
	invalid := staticCard
	invalid.DeclaredSampledAtMillis = 900
	if _, err := ProjectDeclared([]model.Card{invalid}, nil); err == nil {
		t.Fatal("ProjectDeclared accepted static-capacity with timestamp")
	}
}
