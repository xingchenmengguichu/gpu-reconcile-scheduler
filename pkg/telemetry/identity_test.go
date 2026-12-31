package telemetry

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestParseLegacyFourColumnsUnchangedAndOptionalIdentity(t *testing.T) {
	legacy, err := ParseAt("0, 8192, 1024, 7168\n", "node-a", "timeslice", 4, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if len(legacy.Cards) != 1 || legacy.Cards[0].ID != "node-a/card-0" ||
		legacy.Cards[0].UUID != "" || legacy.Cards[0].PCIAddress != "" {
		t.Fatalf("legacy parse = %+v", legacy.Cards)
	}

	withIdentity, err := ParseAt("0, 8192, 1024, 7168, GPU-abc123, 0000:01:00.0\n", "node-a", "timeslice", 4, 1000)
	if err != nil {
		t.Fatal(err)
	}
	card := withIdentity.Cards[0]
	if card.ID != "node-a/card-0" || card.UUID != "GPU-abc123" || card.PCIAddress != "0000:01:00.0" {
		t.Fatalf("identity parse = %+v", card)
	}
}

func TestParseRejectsInvalidOrDuplicateIdentity(t *testing.T) {
	cases := []struct {
		name string
		rows string
		want string
	}{
		{name: "five columns", rows: "0, 8192, 1024, 7168, GPU-abc\n", want: "want 4 or 6"},
		{name: "empty uuid", rows: "0, 8192, 1024, 7168, , 0000:01:00.0\n", want: "empty uuid"},
		{name: "empty pci", rows: "0, 8192, 1024, 7168, GPU-abc, \n", want: "empty pci"},
		{name: "uuid whitespace", rows: "0, 8192, 1024, 7168, GPU abc, 0000:01:00.0\n", want: "printable"},
		{name: "pci control", rows: "0, 8192, 1024, 7168, GPU-abc, 0000:01\t:00.0\n", want: "printable"},
		{name: "duplicate uuid", rows: "0, 8192, 1024, 7168, GPU-abc, 0000:01:00.0\n1, 8192, 1024, 7168, GPU-abc, 0000:02:00.0\n", want: "duplicate card uuid"},
		{name: "duplicate pci", rows: "0, 8192, 1024, 7168, GPU-abc, 0000:01:00.0\n1, 8192, 1024, 7168, GPU-def, 0000:01:00.0\n", want: "duplicate card pci address"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseAt(tc.rows, "node-a", "timeslice", 4, 1000); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("ParseAt error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestParseSnapshotCarriesAndValidatesIdentity(t *testing.T) {
	valid := `{"sampled_at_millis":1000,"cards":[{"id":"node-a/card-0","node":"node-a","uuid":"GPU-abc","pci_address":"0000:01:00.0","slice_count":4,"memory_mib":8192,"free_mib":7168,"used_mib":1024}]}`
	cards, _, err := ParseSnapshot([]byte(valid), 1000, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(cards) != 1 || cards[0].UUID != "GPU-abc" || cards[0].PCIAddress != "0000:01:00.0" {
		t.Fatalf("cards = %+v", cards)
	}

	cases := []struct {
		name string
		data string
		want string
	}{
		{
			name: "uuid whitespace",
			data: `{"sampled_at_millis":1000,"cards":[{"id":"card-0","node":"node-a","uuid":" GPU-abc","slice_count":1,"memory_mib":8192,"free_mib":8192,"used_mib":0}]}`,
			want: "whitespace",
		},
		{
			name: "pci control",
			data: `{"sampled_at_millis":1000,"cards":[{"id":"card-0","node":"node-a","pci_address":"0000:01\u0000:00.0","slice_count":1,"memory_mib":8192,"free_mib":8192,"used_mib":0}]}`,
			want: "printable",
		},
		{
			name: "duplicate uuid across nodes",
			data: `{"sampled_at_millis":1000,"cards":[{"id":"node-a/card-0","node":"node-a","uuid":"GPU-abc","slice_count":1,"memory_mib":8192,"free_mib":8192,"used_mib":0},{"id":"node-b/card-0","node":"node-b","uuid":"GPU-abc","slice_count":1,"memory_mib":8192,"free_mib":8192,"used_mib":0}]}`,
			want: "duplicate card uuid",
		},
		{
			name: "duplicate pci same node",
			data: `{"sampled_at_millis":1000,"cards":[{"id":"node-a/card-0","node":"node-a","pci_address":"0000:01:00.0","slice_count":1,"memory_mib":8192,"free_mib":8192,"used_mib":0},{"id":"node-a/card-1","node":"node-a","pci_address":"0000:01:00.0","slice_count":1,"memory_mib":8192,"free_mib":8192,"used_mib":0}]}`,
			want: "duplicate card pci address",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := ParseSnapshot([]byte(tc.data), 1000, 0); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("ParseSnapshot error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestWriteFileOmitsLegacyIdentityFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "snapshot.json")
	if err := WriteFile(path, Snapshot{
		SampledAtMillis: 1000,
		Cards:           []Card{{ID: "card-0", Node: "node-a", SliceCount: 4, MemoryMiB: 8192, FreeMiB: 8192, UsedMiB: 0}},
	}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), `"uuid"`) || strings.Contains(string(data), `"pci_address"`) {
		t.Fatalf("legacy snapshot gained identity fields: %s", data)
	}
}

func TestApplyDeclaredIdentity(t *testing.T) {
	uuid := "GPU-abc"
	pci := "0000:01:00.0"
	snapshot := Snapshot{Cards: []Card{
		{ID: "card-0", Node: "node-a", MemoryMiB: 8192, SliceCount: 4, FreeMiB: 8192},
		{ID: "card-1", Node: "node-a", MemoryMiB: 8192, SliceCount: 4, FreeMiB: 8192},
	}}
	view := DeclaredView{Cards: map[string]DeclaredCard{
		"card-0": {UUID: &uuid, PCIAddress: &pci},
	}}
	if err := ApplyDeclared(&snapshot, view); err != nil {
		t.Fatal(err)
	}
	if snapshot.Cards[0].UUID != uuid || snapshot.Cards[0].PCIAddress != pci {
		t.Fatalf("identity not applied: %+v", snapshot.Cards[0])
	}

	conflict := "GPU-other"
	if err := ApplyDeclared(&snapshot, DeclaredView{Cards: map[string]DeclaredCard{
		"card-0": {UUID: &conflict},
	}}); err == nil || !strings.Contains(err.Error(), "conflicts") {
		t.Fatalf("conflicting uuid error = %v", err)
	}

	duplicate := "GPU-abc"
	dupSnapshot := Snapshot{Cards: []Card{
		{ID: "card-0", Node: "node-a", MemoryMiB: 8192, SliceCount: 4, FreeMiB: 8192},
		{ID: "card-1", Node: "node-a", MemoryMiB: 8192, SliceCount: 4, FreeMiB: 8192},
	}}
	if err := ApplyDeclared(&dupSnapshot, DeclaredView{Cards: map[string]DeclaredCard{
		"card-0": {UUID: &duplicate},
		"card-1": {UUID: &duplicate},
	}}); err == nil || !strings.Contains(err.Error(), "duplicate card uuid") {
		t.Fatalf("duplicate declared uuid error = %v", err)
	}

	empty := ""
	emptySnapshot := Snapshot{Cards: []Card{{ID: "card-0", Node: "node-a", MemoryMiB: 8192, SliceCount: 4, FreeMiB: 8192}}}
	if err := ApplyDeclared(&emptySnapshot, DeclaredView{Cards: map[string]DeclaredCard{
		"card-0": {UUID: &empty},
	}}); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("empty declared uuid error = %v", err)
	}
}

func dcgmIdentityFixture(node, gpu, uuid, pci string, total, free, used int64) string {
	labels := `node="` + node + `"`
	if gpu != "" {
		labels += `,gpu="` + gpu + `"`
	}
	if uuid != "" {
		labels += `,uuid="` + uuid + `"`
	}
	if pci != "" {
		labels += `,pci_bus_id="` + pci + `"`
	}
	return "DCGM_FI_DEV_FB_TOTAL{" + labels + "} " + itoa(total) + "\n" +
		"DCGM_FI_DEV_FB_FREE{" + labels + "} " + itoa(free) + "\n" +
		"DCGM_FI_DEV_FB_USED{" + labels + "} " + itoa(used) + "\n"
}

func TestDCGMAdapterCarriesAndValidatesIdentity(t *testing.T) {
	input := dcgmIdentityFixture("node-a", "0", "GPU-abc", "0000:01:00.0", 8<<30, 6<<30, 2<<30)
	cards, _, err := (DCGMAdapter{Node: "node-a", SliceCount: 4, NowMillis: 2000}).Parse(input, 1500)
	if err != nil {
		t.Fatal(err)
	}
	if len(cards) != 1 || cards[0].UUID != "GPU-abc" || cards[0].PCIAddress != "0000:01:00.0" {
		t.Fatalf("DCGM cards = %+v", cards)
	}

	duplicatePCI := dcgmIdentityFixture("node-a", "0", "GPU-abc", "0000:01:00.0", 8<<30, 6<<30, 2<<30) +
		dcgmIdentityFixture("node-a", "1", "GPU-def", "0000:01:00.0", 8<<30, 6<<30, 2<<30)
	if _, _, err := (DCGMAdapter{Node: "node-a", SliceCount: 4, NowMillis: 2000}).Parse(duplicatePCI, 1500); err == nil || !strings.Contains(err.Error(), "duplicate card pci address") {
		t.Fatalf("duplicate DCGM pci error = %v", err)
	}

	conflicting := `DCGM_FI_DEV_FB_TOTAL{node="node-a",gpu="0",pci_bus_id="0000:01:00.0",pci_address="0000:02:00.0"} 1073741824` + "\n" +
		`DCGM_FI_DEV_FB_FREE{node="node-a",gpu="0"} 1073741824` + "\n" +
		`DCGM_FI_DEV_FB_USED{node="node-a",gpu="0"} 0` + "\n"
	if _, _, err := (DCGMAdapter{Node: "node-a", SliceCount: 4, NowMillis: 2000}).Parse(conflicting, 1500); err == nil || !strings.Contains(err.Error(), "conflicting pci") {
		t.Fatalf("conflicting DCGM pci labels error = %v", err)
	}

	badUUID := dcgmIdentityFixture("node-a", "0", "GPU abc", "", 8<<30, 6<<30, 2<<30)
	if _, _, err := (DCGMAdapter{Node: "node-a", SliceCount: 4, NowMillis: 2000}).Parse(badUUID, 1500); err == nil || !strings.Contains(err.Error(), "printable") {
		t.Fatalf("bad DCGM uuid error = %v", err)
	}
}

func TestParseSnapshotIdentityErrorIsModelError(t *testing.T) {
	_, _, err := ParseSnapshot([]byte(`{"sampled_at_millis":1000,"cards":[{"id":"card-0","node":"node-a","uuid":"GPU abc","slice_count":1,"memory_mib":8192,"free_mib":8192,"used_mib":0}]}`), 1000, 0)
	if err == nil {
		t.Fatal("expected identity validation error")
	}
	var card model.Card
	card.UUID = "GPU abc"
	if model.ValidateCardUUID(card.UUID) == nil {
		t.Fatal("shared validator accepted invalid uuid")
	}
}

func TestParseMultiCardPreservesIdentityMapping(t *testing.T) {
	input := "0, 8192, 1024, 7168, GPU-a, 0000:01:00.0\n" +
		"1, 8192, 2048, 6144, GPU-b, 0000:02:00.0\n"
	snapshot, err := ParseAt(input, "node-a", "timeslice", 4, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Cards) != 2 {
		t.Fatalf("cards = %+v, want two", snapshot.Cards)
	}
	if snapshot.Cards[0].ID != "node-a/card-0" || snapshot.Cards[0].Node != "node-a" ||
		snapshot.Cards[0].UUID != "GPU-a" || snapshot.Cards[0].PCIAddress != "0000:01:00.0" {
		t.Fatalf("card 0 identity = %+v", snapshot.Cards[0])
	}
	if snapshot.Cards[1].ID != "node-a/card-1" || snapshot.Cards[1].Node != "node-a" ||
		snapshot.Cards[1].UUID != "GPU-b" || snapshot.Cards[1].PCIAddress != "0000:02:00.0" {
		t.Fatalf("card 1 identity = %+v", snapshot.Cards[1])
	}

	reordered, err := ParseAt(
		"0, 8192, 2048, 6144, GPU-b, 0000:02:00.0\n1, 8192, 1024, 7168, GPU-a, 0000:01:00.0\n",
		"node-a", "timeslice", 4, 1000,
	)
	if err != nil {
		t.Fatal(err)
	}
	if reordered.Cards[0].ID != "node-a/card-0" || reordered.Cards[0].UUID != "GPU-b" ||
		reordered.Cards[1].ID != "node-a/card-1" || reordered.Cards[1].UUID != "GPU-a" {
		t.Fatalf("reordered identities = %+v", reordered.Cards)
	}
}

func TestParseSnapshotMultiCardKeepsNodeCardAndIdentity(t *testing.T) {
	data := `{"sampled_at_millis":1000,"cards":[` +
		`{"id":"node-a/card-0","node":"node-a","uuid":"GPU-a","pci_address":"0000:01:00.0","slice_count":4,"memory_mib":8192,"free_mib":7168,"used_mib":1024},` +
		`{"id":"node-a/card-1","node":"node-a","uuid":"GPU-b","pci_address":"0000:02:00.0","slice_count":4,"memory_mib":8192,"free_mib":6144,"used_mib":2048}]}`
	cards, _, err := ParseSnapshot([]byte(data), 1000, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(cards) != 2 {
		t.Fatalf("cards = %+v, want two", cards)
	}
	for index, want := range []struct{ id, node, uuid, pci string }{
		{"node-a/card-0", "node-a", "GPU-a", "0000:01:00.0"},
		{"node-a/card-1", "node-a", "GPU-b", "0000:02:00.0"},
	} {
		card := cards[index]
		if card.ID != want.id || card.Node != want.node || card.UUID != want.uuid || card.PCIAddress != want.pci {
			t.Fatalf("card %d = %+v, want %+v", index, card, want)
		}
	}
}
