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
	if first.ID != "card-0" || first.MemoryMiB != 8188 || first.UsedMiB != 1234 || first.FreeMiB != 6954 {
		t.Fatalf("unexpected card: %+v", first)
	}
	if snapshot.SampledAtMillis <= 0 || first.SampledAtMillis != snapshot.SampledAtMillis {
		t.Fatalf("missing sample timestamp: %+v", snapshot)
	}
}

func TestParseRejectsBadRow(t *testing.T) {
	if _, err := Parse("0, 8188, 1234\n", "node-0", "timeslice", 4); err == nil {
		t.Fatal("expected a field-count error")
	}
	if _, err := Parse("", "node-0", "timeslice", 4); err == nil {
		t.Fatal("expected an empty-output error")
	}
	if _, err := Parse("0, 8188, 1234, 6954\n0, 8188, 1234, 6954\n", "node-0", "timeslice", 4); err == nil {
		t.Fatal("expected a duplicate-index error")
	}
}
