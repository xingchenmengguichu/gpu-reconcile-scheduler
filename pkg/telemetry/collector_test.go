package telemetry

import "testing"

func TestParse(t *testing.T) {
	snapshot, err := Parse("0, 8188, 1234, 6954\n1, 24564, 100, 24464\n", "node-0", "timeslice", 4)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Cards) != 2 {
		t.Fatalf("cards = %d, want 2", len(snapshot.Cards))
	}
	first := snapshot.Cards[0]
	if first.ID != "node-0/card-0" || first.MemoryMiB != 8188 || first.UsedMiB != 1234 || first.FreeMiB != 6954 {
		t.Fatalf("unexpected card: %+v", first)
	}
	if snapshot.SampledAtMillis <= 0 || first.SampledAtMillis != snapshot.SampledAtMillis {
		t.Fatalf("missing sample timestamp: %+v", snapshot)
	}
}

func TestParseQualifiesCardIDsByNode(t *testing.T) {
	nodeA, err := ParseAt("0, 8192, 1024, 7168\n", "node-a", "timeslice", 4, 1000)
	if err != nil {
		t.Fatal(err)
	}
	nodeB, err := ParseAt("0, 8192, 1024, 7168\n", "node-b", "timeslice", 4, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if len(nodeA.Cards) != 1 || len(nodeB.Cards) != 1 {
		t.Fatalf("node snapshots = %+v / %+v", nodeA.Cards, nodeB.Cards)
	}
	if nodeA.Cards[0].ID != "node-a/card-0" || nodeB.Cards[0].ID != "node-b/card-0" {
		t.Fatalf("card IDs = %q / %q, want node-qualified IDs", nodeA.Cards[0].ID, nodeB.Cards[0].ID)
	}
	if nodeA.Cards[0].ID == nodeB.Cards[0].ID {
		t.Fatal("same GPU index on different nodes produced identical card IDs")
	}
}

func TestParseRejectsBadRow(t *testing.T) {
	if _, err := Parse("0, 8188, 1234\n", "node-0", "timeslice", 4); err == nil {
		t.Fatal("expected a field-count error")
	}
	if _, err := Parse("", "node-0", "timeslice", 4); err == nil {
		t.Fatal("expected an empty-output error")
	}
	if _, err := Parse("0, 8192, 4096, 4096", "", "timeslice", 4); err == nil {
		t.Fatal("expected a missing-node error")
	}
	if _, err := Parse("0, 8192, 4096, 4096", "node/with/slash", "timeslice", 4); err == nil {
		t.Fatal("expected a node separator error")
	}
	if _, err := Parse("0, 8188, 1234, 6954\n0, 8188, 1234, 6954\n", "node-0", "timeslice", 4); err == nil {
		t.Fatal("expected a duplicate-index error")
	}
}

func TestParseAtValidatesMemoryAndOptions(t *testing.T) {
	cases := []struct {
		name       string
		output     string
		form       string
		sliceCount int
		now        int64
	}{
		{"unknown form", "0, 8192, 4096, 4096", "bogus", 4, 1000},
		{"zero slices", "0, 8192, 4096, 4096", "timeslice", 0, 1000},
		{"negative slices", "0, 8192, 4096, 4096", "timeslice", -1, 1000},
		{"zero clock", "0, 8192, 4096, 4096", "timeslice", 4, 0},
		{"negative total", "0, -1, 0, 0", "timeslice", 4, 1000},
		{"negative used", "0, 8192, -1, 8192", "timeslice", 4, 1000},
		{"negative free", "0, 8192, 8192, -1", "timeslice", 4, 1000},
		{"inconsistent split", "0, 8192, 5000, 5000", "timeslice", 4, 1000},
		{"overflow split", "0, 9223372036854775807, 1, 9223372036854775807", "timeslice", 4, 1000},
	}
	for _, tc := range cases {
		if _, err := ParseAt(tc.output, "node-0", tc.form, tc.sliceCount, tc.now); err == nil {
			t.Fatalf("%s: ParseAt accepted invalid input", tc.name)
		}
	}
	snapshot, err := ParseAt("0, 8192, 4096, 4096", "node-0", "", 4, 1000)
	if err != nil || snapshot.Cards[0].Form != "timeslice" {
		t.Fatalf("default form parse = %+v, err=%v", snapshot, err)
	}
}
