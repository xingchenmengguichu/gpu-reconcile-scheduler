package telemetry

import (
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func dcgmFixture(node, gpu, uuid string, total, free, used int64) string {
	key := ""
	if gpu != "" {
		key += `,gpu="` + gpu + `"`
	}
	if uuid != "" {
		key += `,uuid="` + uuid + `"`
	}
	return `DCGM_FI_DEV_FB_TOTAL{node="` + node + `"` + key + `} ` + itoa(total) + "\n" +
		`DCGM_FI_DEV_FB_FREE{node="` + node + `"` + key + `} ` + itoa(free) + "\n" +
		`DCGM_FI_DEV_FB_USED{node="` + node + `"` + key + `} ` + itoa(used) + "\n"
}

func itoa(v int64) string {
	if v == 0 {
		return "0"
	}
	negative := v < 0
	if negative {
		v = -v
	}
	var buf [24]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if negative {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func cardsByID(cards []model.Card) map[string]model.Card {
	out := make(map[string]model.Card, len(cards))
	for _, card := range cards {
		out[card.ID] = card
	}
	return out
}

func TestDCGMAdapterConvertsBytesAndQualifiesIDs(t *testing.T) {
	input := "# fixture\n" +
		dcgmFixture("node-a", "0", "", 8<<30, 6<<30, 2<<30) +
		`DCGM_FI_DEV_FB_TOTAL{node="node-a",uuid="MIG-abc"} 1572864` + "\n" +
		`DCGM_FI_DEV_FB_FREE{node="node-a",uuid="MIG-abc"} 1048576` + "\n" +
		`DCGM_FI_DEV_FB_USED{node="node-a",uuid="MIG-abc"} 524288` + "\n" +
		`DCGM_FI_DEV_GPU_TEMP{node="node-a",gpu="0"} 42.5` + "\n"
	adapter := DCGMAdapter{Node: "node-a", SliceCount: 4, NowMillis: 2000, MaxAgeMillis: 1000}
	cards, snapshot, err := adapter.Parse(input, 1500)
	if err != nil {
		t.Fatal(err)
	}
	if len(cards) != 2 || len(snapshot.Cards) != 2 || snapshot.SampledAtMillis != 1500 {
		t.Fatalf("cards/snapshot = %+v / %+v", cards, snapshot)
	}
	byID := cardsByID(cards)
	main, ok := byID["node-a/card-0"]
	if !ok || main.MemoryMiB != 8192 || main.DeclaredFreeMiB != 6144 || main.MeasuredFreeMiB != 6144 ||
		main.MeasuredUsedMiB != 2048 || main.Form != "timeslice" || main.SliceCount != 4 || main.Node != "node-a" || main.Stale {
		t.Fatalf("main card = %+v", main)
	}
	mig, ok := byID["node-a/MIG-abc"]
	if !ok || mig.MemoryMiB != 2 || mig.DeclaredFreeMiB != 1 || mig.MeasuredUsedMiB != 1 {
		t.Fatalf("rounding/MIG card = %+v", mig)
	}
}

func TestDCGMAdapterSeparatesNodes(t *testing.T) {
	first, _, err := (DCGMAdapter{Node: "node-a", SliceCount: 4, NowMillis: 1500}).Parse(dcgmFixture("node-a", "0", "", 4<<30, 4<<30, 0), 1000)
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := (DCGMAdapter{Node: "node-b", SliceCount: 4, NowMillis: 1500}).Parse(dcgmFixture("node-b", "0", "", 4<<30, 4<<30, 0), 1000)
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 1 || len(second) != 1 || first[0].ID != "node-a/card-0" || second[0].ID != "node-b/card-0" || first[0].ID == second[0].ID {
		t.Fatalf("node-qualified cards = %+v / %+v", first, second)
	}
}

func TestDCGMAdapterRejectsInvalidInput(t *testing.T) {
	base := dcgmFixture("node-a", "0", "", 4<<30, 2<<30, 2<<30)
	cases := []struct {
		name    string
		adapter DCGMAdapter
		input   string
		sample  int64
		want    string
	}{
		{name: "missing node", adapter: DCGMAdapter{SliceCount: 4, NowMillis: 1500}, input: base, sample: 1000, want: "node"},
		{name: "node slash", adapter: DCGMAdapter{Node: "node/a", SliceCount: 4, NowMillis: 1500}, input: base, sample: 1000, want: "node"},
		{name: "zero slices", adapter: DCGMAdapter{Node: "node-a", NowMillis: 1500}, input: base, sample: 1000, want: "slice count"},
		{name: "missing metric", adapter: DCGMAdapter{Node: "node-a", SliceCount: 4, NowMillis: 1500}, input: "DCGM_FI_DEV_FB_TOTAL{node=\"node-a\",gpu=\"0\"} 1073741824\nDCGM_FI_DEV_FB_USED{node=\"node-a\",gpu=\"0\"} 0\n", sample: 1000, want: "missing total/free/used"},
		{name: "unknown node", adapter: DCGMAdapter{Node: "node-a", SliceCount: 4, NowMillis: 1500}, input: dcgmFixture("node-b", "0", "", 4<<30, 4<<30, 0), sample: 1000, want: "unknown node"},
		{name: "missing node label", adapter: DCGMAdapter{Node: "node-a", SliceCount: 4, NowMillis: 1500}, input: "DCGM_FI_DEV_FB_TOTAL{gpu=\"0\"} 1073741824\nDCGM_FI_DEV_FB_FREE{gpu=\"0\"} 1073741824\nDCGM_FI_DEV_FB_USED{gpu=\"0\"} 0\n", sample: 1000, want: "no node label"},
		{name: "missing gpu uuid", adapter: DCGMAdapter{Node: "node-a", SliceCount: 4, NowMillis: 1500}, input: "DCGM_FI_DEV_FB_TOTAL{node=\"node-a\"} 1073741824\nDCGM_FI_DEV_FB_FREE{node=\"node-a\"} 1073741824\nDCGM_FI_DEV_FB_USED{node=\"node-a\"} 0\n", sample: 1000, want: "neither gpu nor uuid"},
		{name: "duplicate metric", adapter: DCGMAdapter{Node: "node-a", SliceCount: 4, NowMillis: 1500}, input: base + "DCGM_FI_DEV_FB_TOTAL{node=\"node-a\",gpu=\"0\"} 1073741824\n", sample: 1000, want: "duplicate"},
		{name: "fractional bytes", adapter: DCGMAdapter{Node: "node-a", SliceCount: 4, NowMillis: 1500}, input: "DCGM_FI_DEV_FB_TOTAL{node=\"node-a\",gpu=\"0\"} 1.5\nDCGM_FI_DEV_FB_FREE{node=\"node-a\",gpu=\"0\"} 0\nDCGM_FI_DEV_FB_USED{node=\"node-a\",gpu=\"0\"} 0\n", sample: 1000, want: "integer"},
		{name: "exponent bytes", adapter: DCGMAdapter{Node: "node-a", SliceCount: 4, NowMillis: 1500}, input: "DCGM_FI_DEV_FB_TOTAL{node=\"node-a\",gpu=\"0\"} 1e9\nDCGM_FI_DEV_FB_FREE{node=\"node-a\",gpu=\"0\"} 0\nDCGM_FI_DEV_FB_USED{node=\"node-a\",gpu=\"0\"} 0\n", sample: 1000, want: "integer"},
		{name: "negative bytes", adapter: DCGMAdapter{Node: "node-a", SliceCount: 4, NowMillis: 1500}, input: "DCGM_FI_DEV_FB_TOTAL{node=\"node-a\",gpu=\"0\"} -1\nDCGM_FI_DEV_FB_FREE{node=\"node-a\",gpu=\"0\"} 0\nDCGM_FI_DEV_FB_USED{node=\"node-a\",gpu=\"0\"} 0\n", sample: 1000, want: ">= 0"},
		{name: "overflow bytes", adapter: DCGMAdapter{Node: "node-a", SliceCount: 4, NowMillis: 1500}, input: "DCGM_FI_DEV_FB_TOTAL{node=\"node-a\",gpu=\"0\"} 99999999999999999999\nDCGM_FI_DEV_FB_FREE{node=\"node-a\",gpu=\"0\"} 0\nDCGM_FI_DEV_FB_USED{node=\"node-a\",gpu=\"0\"} 0\n", sample: 1000, want: "out of range"},
		{name: "no cards", adapter: DCGMAdapter{Node: "node-a", SliceCount: 4, NowMillis: 1500}, input: "# only a comment\n", sample: 1000, want: "no cards"},
		{name: "zero sample timestamp", adapter: DCGMAdapter{Node: "node-a", SliceCount: 4, NowMillis: 1500}, input: base, sample: 0, want: "timestamp"},
		{name: "mixed line timestamps", adapter: DCGMAdapter{Node: "node-a", SliceCount: 4, NowMillis: 1500}, input: "DCGM_FI_DEV_FB_TOTAL{node=\"node-a\",gpu=\"0\"} 4294967296 1000\nDCGM_FI_DEV_FB_FREE{node=\"node-a\",gpu=\"0\"} 2147483648\nDCGM_FI_DEV_FB_USED{node=\"node-a\",gpu=\"0\"} 2147483648\nDCGM_FI_DEV_FB_TOTAL{node=\"node-a\",gpu=\"1\"} 4294967296 1001\n", sample: 0, want: "mixes sample timestamps"},
		{name: "conflicting requested timestamp", adapter: DCGMAdapter{Node: "node-a", SliceCount: 4, NowMillis: 1500}, input: strings.Replace(base, " 4294967296", " 4294967296 1000", 1), sample: 999, want: "conflicts"},
		{name: "malformed labels", adapter: DCGMAdapter{Node: "node-a", SliceCount: 4, NowMillis: 1500}, input: "DCGM_FI_DEV_FB_TOTAL{node=\"node-a\",gpu=\"0\" 1073741824\n", sample: 1000, want: "unterminated"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := tc.adapter.Parse(tc.input, tc.sample); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Parse error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestDCGMAdapterFreshnessAndDeclaredView(t *testing.T) {
	const gjb = int64(1 << 30)
	input := dcgmFixture("node-a", "0", "", 4*gjb, 3*gjb, gjb)
	cases := []struct {
		name      string
		now       int64
		sample    int64
		maxAge    int64
		wantStale bool
	}{
		{name: "fresh", now: 2000, sample: 1500, maxAge: 1000, wantStale: false},
		{name: "stale", now: 5000, sample: 1500, maxAge: 1000, wantStale: true},
		{name: "future", now: 1000, sample: 1500, maxAge: 1000, wantStale: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cards, _, err := (DCGMAdapter{Node: "node-a", SliceCount: 4, NowMillis: tc.now, MaxAgeMillis: tc.maxAge}).Parse(input, tc.sample)
			if err != nil {
				t.Fatal(err)
			}
			if len(cards) != 1 || cards[0].Stale != tc.wantStale {
				t.Fatalf("card stale = %+v, want stale=%v", cards, tc.wantStale)
			}
		})
	}

	cards, snapshot, err := (DCGMAdapter{Node: "node-a", SliceCount: 4, NowMillis: 2000, MaxAgeMillis: 1000}).Parse(input, 1500)
	if err != nil || len(cards) != 1 {
		t.Fatalf("parse = %+v, err=%v", cards, err)
	}
	declared := int64(3072)
	sensitive := int64(2048) // > used 1024 MiB
	if err := ApplyDeclared(&snapshot, DeclaredView{Cards: map[string]DeclaredCard{
		"node-a/card-0": {DeclaredFreeMiB: &declared, SensitiveUsedMiB: &sensitive},
	}}); err == nil || !strings.Contains(err.Error(), "sensitive used") {
		t.Fatalf("ApplyDeclared error = %v, want sensitive used range error", err)
	}
	unknown := int64(1)
	if err := ApplyDeclared(&snapshot, DeclaredView{Cards: map[string]DeclaredCard{
		"node-a/card-9": {DeclaredFreeMiB: &unknown},
	}}); err == nil || !strings.Contains(err.Error(), "unknown card") {
		t.Fatalf("ApplyDeclared unknown card error = %v", err)
	}
}

func TestDCGMAdapterMarksInconsistentMemoryStale(t *testing.T) {
	// total 2 GiB, free 2 GiB, used 1 GiB violates free+used <= total.
	input := dcgmFixture("node-a", "0", "", 2<<30, 2<<30, 1<<30)
	cards, _, err := (DCGMAdapter{Node: "node-a", SliceCount: 4, NowMillis: 1500}).Parse(input, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if len(cards) != 1 || !cards[0].Stale {
		t.Fatalf("inconsistent memory card = %+v, want stale", cards)
	}
}
