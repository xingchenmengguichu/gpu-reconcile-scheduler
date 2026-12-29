package telemetry

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestLegacyFourColumnSnapshotKeepsDeclaredTimestampUnspecified(t *testing.T) {
	snapshot, err := ParseAt("0, 8192, 4096, 4096\n", "node-a", "timeslice", 4, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Cards[0].DeclaredFreeMiB != nil {
		t.Fatalf("legacy parse invented declared free: %+v", snapshot.Cards[0])
	}
	if snapshot.Cards[0].DeclaredSampledAtMillis != 0 {
		t.Fatalf("legacy parse invented declared timestamp: %+v", snapshot.Cards[0])
	}

	path := filepath.Join(t.TempDir(), "snapshot.json")
	if err := WriteFile(path, snapshot); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"declared_free_mib", "declared_sampled_at_millis"} {
		if strings.Contains(string(raw), field) {
			t.Fatalf("legacy snapshot wrote %q: %s", field, raw)
		}
	}
	cards, loaded, err := Load(path, 1000, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(cards) != 1 || cards[0].DeclaredFreeMiB != 4096 || cards[0].MeasuredFreeMiB != 4096 ||
		cards[0].GapMiB() != 0 || cards[0].DeclaredSampledAtMillis != 0 {
		t.Fatalf("legacy fallback card = %+v, want gap 0 and no declared timestamp", cards)
	}
	if loaded.Cards[0].DeclaredFreeMiB != nil || loaded.Cards[0].DeclaredSampledAtMillis != 0 {
		t.Fatalf("loaded legacy snapshot gained declared provenance: %+v", loaded.Cards[0])
	}
	if cards[0].DeclaredKnown {
		t.Fatalf("legacy measured fallback marked declared known: %+v", cards[0])
	}
}

func TestDeclaredKnownSetOnlyForExplicitDeclaredFreeMiB(t *testing.T) {
	explicit := []byte(`{"sampled_at_millis":1000,"cards":[{"id":"card-0","node":"node-a","slice_count":4,"memory_mib":8192,"free_mib":6144,"used_mib":2048,"declared_free_mib":4096,"declared_sampled_at_millis":900}]}`)
	cards, _, err := ParseSnapshot(explicit, 1000, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !cards[0].DeclaredKnown || cards[0].DeclaredFreeMiB != 4096 {
		t.Fatalf("explicit declared card = %+v, want DeclaredKnown=true", cards[0])
	}
	zero := []byte(`{"sampled_at_millis":1000,"cards":[{"id":"card-0","node":"node-a","slice_count":4,"memory_mib":8192,"free_mib":6144,"used_mib":2048,"declared_free_mib":0}]}`)
	cards, _, err = ParseSnapshot(zero, 1000, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !cards[0].DeclaredKnown || cards[0].DeclaredFreeMiB != 0 {
		t.Fatalf("explicit declared zero card = %+v, want DeclaredKnown=true", cards[0])
	}
	fallback := []byte(`{"sampled_at_millis":1000,"cards":[{"id":"card-0","node":"node-a","slice_count":4,"memory_mib":8192,"free_mib":6144,"used_mib":2048}]}`)
	cards, _, err = ParseSnapshot(fallback, 1000, 0)
	if err != nil {
		t.Fatal(err)
	}
	if cards[0].DeclaredKnown || cards[0].DeclaredFreeMiB != 6144 {
		t.Fatalf("legacy fallback card = %+v, want DeclaredKnown=false with measured fallback", cards[0])
	}
	timestampOnly := []byte(`{"sampled_at_millis":1000,"cards":[{"id":"card-0","node":"node-a","slice_count":4,"memory_mib":8192,"free_mib":6144,"used_mib":2048,"declared_sampled_at_millis":900}]}`)
	cards, _, err = ParseSnapshot(timestampOnly, 1000, 0)
	if err != nil {
		t.Fatal(err)
	}
	if cards[0].DeclaredKnown || cards[0].DeclaredFreeMiB != 6144 || cards[0].DeclaredSampledAtMillis != 900 {
		t.Fatalf("timestamp-only card = %+v, want DeclaredKnown=false", cards[0])
	}

	path := filepath.Join(t.TempDir(), "declared.json")
	if err := WriteFile(path, Snapshot{SampledAtMillis: 1000, Cards: []Card{{
		ID: "card-0", Node: "node-a", SliceCount: 4, MemoryMiB: 8192, FreeMiB: 6144, UsedMiB: 2048,
	}}}); err != nil {
		t.Fatal(err)
	}
	_, snapshot, err := Load(path, 1000, 0)
	if err != nil {
		t.Fatal(err)
	}
	declaredFree := int64(4096)
	declaredAt := int64(900)
	if err := ApplyDeclared(&snapshot, DeclaredView{Cards: map[string]DeclaredCard{
		"card-0": {DeclaredFreeMiB: &declaredFree, DeclaredSampledAtMillis: &declaredAt},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := WriteFile(path, snapshot); err != nil {
		t.Fatal(err)
	}
	cards, _, err = Load(path, 1000, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !cards[0].DeclaredKnown || cards[0].DeclaredFreeMiB != 4096 || cards[0].DeclaredSampledAtMillis != 900 {
		t.Fatalf("applied declared card = %+v, want DeclaredKnown=true", cards[0])
	}
}

func TestDeclaredTimestampRoundTrip(t *testing.T) {
	data := []byte(`{"sampled_at_millis":1000,"cards":[{"id":"card-0","node":"node-a","form":"timeslice","slice_count":4,"memory_mib":8192,"free_mib":6144,"used_mib":2048,"declared_free_mib":4096,"declared_sampled_at_millis":900}]}`)
	cards, snapshot, err := ParseSnapshot(data, 1000, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(cards) != 1 || cards[0].DeclaredSampledAtMillis != 900 || cards[0].DeclaredFreeMiB != 4096 ||
		cards[0].MeasuredFreeMiB != 6144 || cards[0].GapMiB() != -2048 {
		t.Fatalf("cards = %+v, want declared timestamp 900 and separate channels", cards)
	}
	if snapshot.Cards[0].DeclaredSampledAtMillis != 900 {
		t.Fatalf("snapshot card = %+v", snapshot.Cards[0])
	}

	path := filepath.Join(t.TempDir(), "snapshot.json")
	if err := WriteFile(path, snapshot); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"declared_sampled_at_millis": 900`) {
		t.Fatalf("declared timestamp missing from snapshot JSON: %s", raw)
	}
	loadedCards, loaded, err := Load(path, 1000, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(loadedCards) != 1 || loadedCards[0].DeclaredSampledAtMillis != 900 ||
		loadedCards[0].DeclaredFreeMiB != 4096 {
		t.Fatalf("loaded cards = %+v", loadedCards)
	}
	if loaded.Cards[0].DeclaredSampledAtMillis != 900 {
		t.Fatalf("loaded snapshot card = %+v", loaded.Cards[0])
	}

	omitted := []byte(`{"sampled_at_millis":1000,"cards":[{"id":"card-0","node":"node-a","slice_count":4,"memory_mib":8192,"free_mib":6144,"used_mib":2048,"declared_free_mib":4096}]}`)
	cards, snapshot, err = ParseSnapshot(omitted, 1000, 0)
	if err != nil {
		t.Fatal(err)
	}
	if cards[0].DeclaredSampledAtMillis != 0 || snapshot.Cards[0].DeclaredSampledAtMillis != 0 {
		t.Fatalf("omitted declared timestamp was synthesized: card=%+v snapshot=%+v", cards[0], snapshot.Cards[0])
	}
	data, err = json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "declared_sampled_at_millis") {
		t.Fatalf("omitted declared timestamp serialized: %s", data)
	}
}

func TestApplyDeclaredPropagatesDeclaredTimestamp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "snapshot.json")
	if err := WriteFile(path, Snapshot{
		SampledAtMillis: 1000,
		Cards: []Card{{
			ID: "node-a/card-0", Node: "node-a", SliceCount: 4,
			MemoryMiB: 8192, FreeMiB: 4096, UsedMiB: 4096, SampledAtMillis: 1000,
		}},
	}); err != nil {
		t.Fatal(err)
	}
	_, snapshot, err := ParseSnapshot([]byte(`{"sampled_at_millis":1000,"cards":[{"id":"node-a/card-0","node":"node-a","slice_count":4,"memory_mib":8192,"free_mib":4096,"used_mib":4096,"sampled_at_millis":1000}]}`), 1000, 0)
	if err != nil {
		t.Fatal(err)
	}
	declared := int64(2048)
	timestamp := int64(850)
	if err := ApplyDeclared(&snapshot, DeclaredView{Cards: map[string]DeclaredCard{
		"node-a/card-0": {DeclaredFreeMiB: &declared, DeclaredSampledAtMillis: &timestamp},
	}}); err != nil {
		t.Fatal(err)
	}
	if snapshot.Cards[0].DeclaredSampledAtMillis != 850 || snapshot.Cards[0].DeclaredFreeMiB == nil || *snapshot.Cards[0].DeclaredFreeMiB != 2048 {
		t.Fatalf("snapshot card = %+v", snapshot.Cards[0])
	}
	if err := WriteFile(path, snapshot); err != nil {
		t.Fatal(err)
	}
	cards, loaded, err := Load(path, 1000, 0)
	if err != nil {
		t.Fatal(err)
	}
	if cards[0].DeclaredSampledAtMillis != 850 || cards[0].DeclaredFreeMiB != 2048 || cards[0].GapMiB() != -2048 {
		t.Fatalf("loaded cards = %+v", cards)
	}
	if loaded.Cards[0].DeclaredSampledAtMillis != 850 {
		t.Fatalf("loaded snapshot card = %+v", loaded.Cards[0])
	}

	cleared := int64(0)
	if err := ApplyDeclared(&loaded, DeclaredView{Cards: map[string]DeclaredCard{
		"node-a/card-0": {DeclaredSampledAtMillis: &cleared},
	}}); err != nil {
		t.Fatal(err)
	}
	if loaded.Cards[0].DeclaredSampledAtMillis != 0 {
		t.Fatalf("zero timestamp did not clear declared provenance: %+v", loaded.Cards[0])
	}
	if err := WriteFile(path, loaded); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "declared_sampled_at_millis") {
		t.Fatalf("cleared declared timestamp serialized: %s", raw)
	}
}

func TestLoadDeclaredParsesAndValidatesDeclaredTimestamp(t *testing.T) {
	dir := t.TempDir()
	valid := filepath.Join(dir, "valid.json")
	if err := os.WriteFile(valid, []byte(`{"cards":{"card-0":{"declared_free_mib":4096,"declared_sampled_at_millis":900}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	view, err := LoadDeclared(valid)
	if err != nil {
		t.Fatal(err)
	}
	entry := view.Cards["card-0"]
	if entry.DeclaredSampledAtMillis == nil || *entry.DeclaredSampledAtMillis != 900 {
		t.Fatalf("declared timestamp not loaded: %+v", entry)
	}

	cases := []struct {
		name string
		data string
		want string
	}{
		{"negative timestamp", `{"cards":{"card-0":{"declared_sampled_at_millis":-1}}}`, "declared sample timestamp"},
		{"negative declared free", `{"cards":{"card-0":{"declared_free_mib":-1}}}`, "declared free"},
		{"negative used slices", `{"cards":{"card-0":{"used_slices":-1}}}`, "used slices"},
		{"negative sensitive used", `{"cards":{"card-0":{"sensitive_used_mib":-1}}}`, "sensitive used"},
		{"unknown field", `{"cards":{"card-0":{"declared_sampled_at":900}}}`, "unknown field"},
		{"wrong type", `{"cards":{"card-0":{"declared_sampled_at_millis":"900"}}}`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, tc.name+".json")
			if err := os.WriteFile(path, []byte(tc.data), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadDeclared(path); err == nil || tc.want != "" && !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("LoadDeclared error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestDeclaredTimestampStrictJSONRejection(t *testing.T) {
	valid := `{"sampled_at_millis":1000,"cards":[{"id":"card-0","node":"node-a","slice_count":4,"memory_mib":8192,"free_mib":6144,"used_mib":2048,"declared_free_mib":4096,"declared_sampled_at_millis":900}]}`
	if _, _, err := ParseSnapshot([]byte(valid), 1000, 0); err != nil {
		t.Fatalf("valid snapshot rejected: %v", err)
	}
	cases := []struct {
		name string
		data string
		want string
	}{
		{
			name: "negative declared timestamp",
			data: strings.Replace(valid, `"declared_sampled_at_millis":900`, `"declared_sampled_at_millis":-1`, 1),
			want: "declared sample timestamp",
		},
		{
			name: "declared timestamp overflow",
			data: strings.Replace(valid, `"declared_sampled_at_millis":900`, `"declared_sampled_at_millis":9223372036854775808`, 1),
			want: "",
		},
		{
			name: "declared timestamp string",
			data: strings.Replace(valid, `"declared_sampled_at_millis":900`, `"declared_sampled_at_millis":"900"`, 1),
			want: "",
		},
		{
			name: "unknown declared timestamp field",
			data: strings.Replace(valid, `"declared_sampled_at_millis":900`, `"declared_sampled_at":900`, 1),
			want: "unknown field",
		},
		{
			name: "trailing object",
			data: valid + `{"sampled_at_millis":2000,"cards":[]}`,
			want: "one JSON object",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := ParseSnapshot([]byte(tc.data), 1000, 0); err == nil || tc.want != "" && !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("ParseSnapshot error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestDeclaredConservationValidation(t *testing.T) {
	valid := `{"sampled_at_millis":1000,"cards":[{"id":"card-0","node":"node-a","slice_count":4,"memory_mib":8192,"free_mib":6144,"used_mib":2048,"declared_free_mib":4096,"declared_sampled_at_millis":900}]}`
	if _, _, err := ParseSnapshot([]byte(valid), 1000, 0); err != nil {
		t.Fatalf("valid explicit declared card rejected: %v", err)
	}
	cases := []struct {
		name string
		data string
		want string
	}{
		{
			name: "declared free negative",
			data: strings.Replace(valid, `"declared_free_mib":4096`, `"declared_free_mib":-1`, 1),
			want: "declared free",
		},
		{
			name: "declared free above capacity",
			data: strings.Replace(valid, `"declared_free_mib":4096`, `"declared_free_mib":9000`, 1),
			want: "declared free",
		},
		{
			name: "declared timestamp negative without declared free",
			data: `{"sampled_at_millis":1000,"cards":[{"id":"card-0","node":"node-a","slice_count":4,"memory_mib":8192,"free_mib":6144,"used_mib":2048,"declared_sampled_at_millis":-1}]}`,
			want: "declared sample timestamp",
		},
		{
			name: "explicit declared with invalid measured split",
			data: strings.Replace(valid, `"free_mib":6144,"used_mib":2048`, `"free_mib":8192,"used_mib":2048`, 1),
			want: "inconsistent",
		},
		{
			name: "explicit declared with sensitive above measured used",
			data: strings.Replace(valid, `"used_mib":2048`, `"used_mib":2048,"sensitive_used_mib":4096`, 1),
			want: "sensitive used",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := ParseSnapshot([]byte(tc.data), 1000, 0); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("ParseSnapshot error = %v, want substring %q", err, tc.want)
			}
		})
	}

	legacyInvalid := `{"sampled_at_millis":1000,"cards":[{"id":"card-0","node":"node-a","slice_count":4,"memory_mib":8192,"free_mib":8192,"used_mib":2048}]}`
	cards, _, err := ParseSnapshot([]byte(legacyInvalid), 1000, 0)
	if err != nil {
		t.Fatalf("legacy invalid measured split must remain a stale flag, not an error: %v", err)
	}
	if len(cards) != 1 || !cards[0].Stale {
		t.Fatalf("legacy invalid measured split = %+v, want stale", cards)
	}
}

func TestApplyDeclaredRejectsNegativeTimestamp(t *testing.T) {
	snapshot := Snapshot{Cards: []Card{{ID: "card-0", Node: "node-a", MemoryMiB: 8192, SliceCount: 4, FreeMiB: 8192}}}
	negative := int64(-1)
	if err := ApplyDeclared(&snapshot, DeclaredView{Cards: map[string]DeclaredCard{
		"card-0": {DeclaredSampledAtMillis: &negative},
	}}); err == nil || !strings.Contains(err.Error(), "declared sample timestamp") {
		t.Fatalf("ApplyDeclared error = %v, want declared timestamp error", err)
	}
}

func TestProjectDeclaredPropagatesDeclaredTimestamp(t *testing.T) {
	timestamp := int64(12_345)
	card := model.Card{
		ID: "card-a", Node: "node-a", Form: model.FormTimeSlice,
		SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192,
		MeasuredFreeMiB: 4096, MeasuredUsedMiB: 4096, MeasuredAtMillis: 1000,
		DeclaredSampledAtMillis: timestamp,
	}
	view, err := ProjectDeclared([]model.Card{card}, nil)
	if err != nil {
		t.Fatal(err)
	}
	entry := view.Cards["card-a"]
	if entry.DeclaredSampledAtMillis == nil || *entry.DeclaredSampledAtMillis != timestamp {
		t.Fatalf("projected declared timestamp = %+v", entry.DeclaredSampledAtMillis)
	}

	legacy := card
	legacy.DeclaredSampledAtMillis = 0
	view, err = ProjectDeclared([]model.Card{legacy}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if view.Cards["card-a"].DeclaredSampledAtMillis != nil {
		t.Fatalf("legacy card gained declared timestamp: %+v", view.Cards["card-a"])
	}

	leases := []model.Lease{{
		ID: "lease-pending", Placement: model.Placement{Node: "node-a", CardID: "card-a"},
		State: model.LeasePending, StartMillis: 1100, Slices: 1, MemoryMiB: 1024,
	}}
	view, err = ProjectDeclared([]model.Card{card}, leases)
	if err != nil {
		t.Fatal(err)
	}
	entry = view.Cards["card-a"]
	if entry.DeclaredSampledAtMillis == nil || *entry.DeclaredSampledAtMillis != timestamp ||
		entry.DeclaredFreeMiB == nil || *entry.DeclaredFreeMiB != 7168 {
		t.Fatalf("projected entry with lease = %+v", entry)
	}
}

func TestProjectDeclaredValidatesDeclaredInvariantsAndExtremes(t *testing.T) {
	max := int64(math.MaxInt64)
	cases := []struct {
		name string
		card model.Card
		want string
	}{
		{
			name: "negative declared timestamp",
			card: model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, DeclaredSampledAtMillis: -1},
			want: "negative declared sample timestamp",
		},
		{
			name: "declared free above capacity",
			card: model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 9000},
			want: "declared free",
		},
		{
			name: "declared free negative",
			card: model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: -1},
			want: "declared free",
		},
		{
			name: "invalid slice count",
			card: model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, UsedSlices: 5, MemoryMiB: 8192, DeclaredFreeMiB: 8192},
			want: "invalid slice counts",
		},
		{
			name: "negative memory",
			card: model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: -1, DeclaredFreeMiB: 0},
			want: "negative memory",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ProjectDeclared([]model.Card{tc.card}, nil); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("ProjectDeclared error = %v, want substring %q", err, tc.want)
			}
		})
	}

	extreme := model.Card{
		ID: "card-extreme", Node: "node-a", SliceCount: 4,
		MemoryMiB: max, DeclaredFreeMiB: max, MeasuredFreeMiB: max,
		DeclaredSampledAtMillis: max,
	}
	view, err := ProjectDeclared([]model.Card{extreme}, []model.Lease{{
		ID: "lease-extreme", State: model.LeaseActive,
		Placement: model.Placement{Node: "node-a", CardID: "card-extreme"},
		Slices:    1, MemoryMiB: max,
	}})
	if err != nil {
		t.Fatal(err)
	}
	entry := view.Cards["card-extreme"]
	if entry.DeclaredSampledAtMillis == nil || *entry.DeclaredSampledAtMillis != max ||
		entry.DeclaredFreeMiB == nil || *entry.DeclaredFreeMiB != 0 {
		t.Fatalf("extreme projection = %+v", entry)
	}
}
