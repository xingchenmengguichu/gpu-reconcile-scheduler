package telemetry

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestParseSnapshotPreservesMeasuredSliceAccounting(t *testing.T) {
	raw := `{
		"sampled_at_millis": 1000,
		"cards": [{
			"id": "card-0", "node": "node-a", "slice_count": 4, "used_slices": 0,
			"measured_used_slices": 3, "measured_slice_known": true,
			"memory_mib": 8192, "free_mib": 8192, "used_mib": 0
		}]
	}`
	cards, snapshot, err := ParseSnapshot([]byte(raw), 1500, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if len(cards) != 1 || !cards[0].MeasuredSliceKnown || cards[0].MeasuredUsedSlices != 3 {
		t.Fatalf("parsed model card = %+v, want measured slice fields", cards)
	}
	if len(snapshot.Cards) != 1 || snapshot.Cards[0].MeasuredUsedSlices != 3 || !snapshot.Cards[0].MeasuredSliceKnown {
		t.Fatalf("parsed snapshot card = %+v, want measured slice fields", snapshot.Cards)
	}
	legacyRaw := `{"sampled_at_millis":1000,"cards":[{"id":"card-0","node":"node-a","slice_count":4,"used_slices":0,"memory_mib":8192,"free_mib":8192,"used_mib":0}]}`
	legacy, _, err := ParseSnapshot([]byte(legacyRaw), 1500, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if legacy[0].MeasuredSliceKnown || legacy[0].MeasuredUsedSlices != 0 {
		t.Fatalf("legacy card gained measured slice accounting: %+v", legacy[0])
	}
}

func TestParseSnapshotRejectsInvalidMeasuredSliceAccounting(t *testing.T) {
	cases := map[string]string{
		"negative":     `{"id":"card-0","node":"node-a","slice_count":4,"measured_used_slices":-1,"measured_slice_known":true,"memory_mib":8192,"free_mib":8192,"used_mib":0}`,
		"over":         `{"id":"card-0","node":"node-a","slice_count":4,"measured_used_slices":5,"measured_slice_known":true,"memory_mib":8192,"free_mib":8192,"used_mib":0}`,
		"inconsistent": `{"id":"card-0","node":"node-a","slice_count":4,"measured_used_slices":1,"measured_slice_known":false,"memory_mib":8192,"free_mib":8192,"used_mib":0}`,
	}
	for name, card := range cases {
		t.Run(name, func(t *testing.T) {
			raw := `{"sampled_at_millis":1000,"cards":[` + card + `]}`
			if _, _, err := ParseSnapshot([]byte(raw), 1500, 1000); err == nil {
				t.Fatalf("ParseSnapshot accepted invalid measured slice accounting: %s", raw)
			}
		})
	}
}

func TestSnapshotRoundTripPreservesMeasuredSliceAccounting(t *testing.T) {
	snapshot := Snapshot{
		SampledAtMillis: 1000,
		Cards: []Card{{
			ID: "card-0", Node: "node-a", SliceCount: 4, UsedSlices: 0,
			MeasuredUsedSlices: 2, MeasuredSliceKnown: true,
			MemoryMiB: 8192, FreeMiB: 8192, UsedMiB: 0,
		}},
	}
	data, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"measured_used_slices":2`) || !strings.Contains(string(data), `"measured_slice_known":true`) {
		t.Fatalf("snapshot JSON missing measured slice fields: %s", data)
	}
	var decoded Snapshot
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	cards, _, err := ParseSnapshot(data, 1500, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if !decoded.Cards[0].MeasuredSliceKnown || decoded.Cards[0].MeasuredUsedSlices != 2 ||
		!cards[0].MeasuredSliceKnown || cards[0].MeasuredUsedSlices != 2 {
		t.Fatalf("round-trip lost measured slice accounting: decoded=%+v cards=%+v", decoded, cards)
	}
}

func TestProjectAndApplyDeclaredPreserveMeasuredSliceAccounting(t *testing.T) {
	card := model.Card{
		ID: "card-a", Node: "node-a", SliceCount: 4, UsedSlices: 0,
		MeasuredUsedSlices: 2, MeasuredSliceKnown: true,
		MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
		MeasuredAtMillis: 1000,
	}
	view, err := ProjectDeclared([]model.Card{card}, nil)
	if err != nil {
		t.Fatal(err)
	}
	entry := view.Cards["card-a"]
	if entry.MeasuredUsedSlices == nil || *entry.MeasuredUsedSlices != 2 ||
		entry.MeasuredSliceKnown == nil || !*entry.MeasuredSliceKnown {
		t.Fatalf("projected measured slice fields = %+v", entry)
	}

	snapshot := Snapshot{SampledAtMillis: 1000, Cards: []Card{{
		ID: "card-a", Node: "node-a", SliceCount: 4,
		MemoryMiB: 8192, FreeMiB: 8192, UsedMiB: 0,
	}}}
	if err := ApplyDeclared(&snapshot, view); err != nil {
		t.Fatal(err)
	}
	if !snapshot.Cards[0].MeasuredSliceKnown || snapshot.Cards[0].MeasuredUsedSlices != 2 {
		t.Fatalf("ApplyDeclared lost projected measured slice fields: %+v", snapshot.Cards[0])
	}
	// Known-zero and explicit overlay overrides also survive.
	known := true
	used := 1
	if err := ApplyDeclared(&snapshot, DeclaredView{Cards: map[string]DeclaredCard{
		"card-a": {MeasuredUsedSlices: &used, MeasuredSliceKnown: &known},
	}}); err != nil {
		t.Fatal(err)
	}
	if snapshot.Cards[0].MeasuredUsedSlices != 1 || !snapshot.Cards[0].MeasuredSliceKnown {
		t.Fatalf("declared overlay measured slices = %+v", snapshot.Cards[0])
	}
	unknown := false
	if err := ApplyDeclared(&snapshot, DeclaredView{Cards: map[string]DeclaredCard{
		"card-a": {MeasuredUsedSlices: &used, MeasuredSliceKnown: &unknown},
	}}); err == nil || !strings.Contains(err.Error(), "measured_slice_known=false") {
		t.Fatalf("inconsistent measured slice overlay error = %v", err)
	}
}

func TestProjectDeclaredRejectsInvalidMeasuredSliceAccounting(t *testing.T) {
	cards := []model.Card{
		{ID: "card-a", Node: "node-a", SliceCount: 4, MeasuredUsedSlices: 1},
		{ID: "card-a", Node: "node-a", SliceCount: 4, MeasuredUsedSlices: 5, MeasuredSliceKnown: true},
	}
	for _, card := range cards {
		if _, err := ProjectDeclared([]model.Card{card}, nil); err == nil {
			t.Fatalf("ProjectDeclared accepted invalid measured slice card: %+v", card)
		}
	}
}
