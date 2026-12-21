package directory

import (
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func validHardeningCard(id string) model.Card {
	return model.Card{
		ID: id, Node: "node-0", SliceCount: 4, UsedSlices: 0,
		MemoryMiB: 8192, DeclaredFreeMiB: 8192,
		MeasuredFreeMiB: 6144, MeasuredUsedMiB: 2048,
		SensitiveUsedMiB: 512, MeasuredAtMillis: 1000,
	}
}

func TestNewCheckedValidatesInventory(t *testing.T) {
	valid := validHardeningCard("card-a")
	valid.UUID = "GPU-1111"
	valid.PCIAddress = "0000:01:00.0"
	second := validHardeningCard("card-b")
	second.Node = "node-1"
	second.PCIAddress = "0000:01:00.0"

	dir, err := NewChecked([]model.Card{valid, second})
	if err != nil {
		t.Fatalf("NewChecked rejected valid cards: %v", err)
	}
	if dir == nil {
		t.Fatal("NewChecked returned nil directory")
	}
	snap := dir.Snapshot()
	if len(snap.Cards) != 2 || snap.Cards[0].ID != "card-a" || snap.Cards[1].ID != "card-b" {
		t.Fatalf("snapshot = %+v, want sorted cards", snap.Cards)
	}

	cases := []struct {
		name  string
		cards []model.Card
	}{
		{"empty id", []model.Card{{ID: "", Node: "node-0", SliceCount: 1, MemoryMiB: 1024}}},
		{"duplicate id", []model.Card{validHardeningCard("dup"), validHardeningCard("dup")}},
		{"zero memory", []model.Card{{ID: "zero", Node: "node-0", SliceCount: 1, MemoryMiB: 0}}},
		{"negative slices", func() []model.Card {
			c := validHardeningCard("negative-slices")
			c.SliceCount = -1
			return []model.Card{c}
		}()},
		{"used slices exceed capacity", func() []model.Card {
			c := validHardeningCard("used-slices")
			c.UsedSlices = 5
			return []model.Card{c}
		}()},
		{"declared free exceeds total", func() []model.Card {
			c := validHardeningCard("declared-free")
			c.DeclaredFreeMiB = 8193
			return []model.Card{c}
		}()},
		{"measured split invalid", func() []model.Card {
			c := validHardeningCard("split")
			c.MeasuredFreeMiB = 6144
			c.MeasuredUsedMiB = 4096
			return []model.Card{c}
		}()},
		{"sensitive exceeds measured used", func() []model.Card {
			c := validHardeningCard("sensitive")
			c.SensitiveUsedMiB = 2049
			return []model.Card{c}
		}()},
		{"negative measured counter", func() []model.Card {
			c := validHardeningCard("negative-measured")
			c.MeasuredUsedMiB = -1
			return []model.Card{c}
		}()},
		{"invalid optional identity", func() []model.Card {
			c := validHardeningCard("bad-uuid")
			c.UUID = "GPU bad"
			return []model.Card{c}
		}()},
		{"duplicate uuid", func() []model.Card {
			first := validHardeningCard("uuid-a")
			first.UUID = "GPU-1111"
			second := validHardeningCard("uuid-b")
			second.UUID = "GPU-1111"
			return []model.Card{first, second}
		}()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NewChecked(tc.cards); err == nil {
				t.Fatalf("NewChecked accepted %s", tc.name)
			}
		})
	}

	// New keeps legacy map compatibility for callers that do not opt into
	// validation.
	legacy := New([]model.Card{validHardeningCard("dup"), validHardeningCard("dup")})
	if len(legacy.Snapshot().Cards) != 1 {
		t.Fatal("legacy New duplicate handling changed")
	}
}

func TestTryBindRejectsMalformedCardsAndKeepsState(t *testing.T) {
	base := validHardeningCard("card-a")
	cases := []struct {
		name   string
		mutate func(*model.Card)
	}{
		{"zero memory", func(c *model.Card) {
			c.MemoryMiB = 0
			c.DeclaredFreeMiB = 0
			c.MeasuredFreeMiB = 0
			c.MeasuredUsedMiB = 0
			c.SensitiveUsedMiB = 0
		}},
		{"negative slices", func(c *model.Card) { c.SliceCount = -1 }},
		{"used slices over capacity", func(c *model.Card) { c.UsedSlices = 5 }},
		{"negative declared free", func(c *model.Card) { c.DeclaredFreeMiB = -1 }},
		{"declared free over capacity", func(c *model.Card) { c.DeclaredFreeMiB = 8193 }},
		{"negative measured free", func(c *model.Card) { c.MeasuredFreeMiB = -1 }},
		{"negative measured used", func(c *model.Card) { c.MeasuredUsedMiB = -1 }},
		{"measured split overflow", func(c *model.Card) { c.MeasuredFreeMiB = 6144; c.MeasuredUsedMiB = 4096 }},
		{"sensitive exceeds measured used", func(c *model.Card) { c.SensitiveUsedMiB = 2049 }},
		{"sensitive negative", func(c *model.Card) { c.SensitiveUsedMiB = -1 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			card := base
			tc.mutate(&card)
			d := New([]model.Card{card})
			got, ok := d.TryBind("card-a", model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024})
			if ok {
				t.Fatalf("TryBind accepted malformed card: %+v", got)
			}
			after, _ := d.Card("card-a")
			if after != card {
				t.Fatalf("failed TryBind mutated card: got %+v, want %+v", after, card)
			}
		})
	}
}

func TestSetMeasuredRejectsInvalidUpdates(t *testing.T) {
	card := validHardeningCard("card-a")
	d := New([]model.Card{card})
	d.SetTime(1234)

	invalid := []struct {
		name       string
		cardID     string
		free, used int64
	}{
		{"negative free", "card-a", -1, 0},
		{"negative used", "card-a", 0, -1},
		{"free exceeds total", "card-a", 8193, 0},
		{"used exceeds total", "card-a", 0, 8193},
		{"split exceeds total", "card-a", 5000, 4096},
		{"used below sensitive", "card-a", 7000, 512 - 1},
		{"unknown card", "missing", 4096, 4096},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if err := d.SetMeasuredChecked(tc.cardID, tc.free, tc.used); err == nil {
				t.Fatalf("SetMeasuredChecked accepted %s", tc.name)
			}
			d.SetMeasured(tc.cardID, tc.free, tc.used)
			after, _ := d.Card("card-a")
			if after != card {
				t.Fatalf("invalid SetMeasured update mutated card: got %+v, want %+v", after, card)
			}
		})
	}

	if err := d.SetMeasuredChecked("card-a", 7168, 1024); err != nil {
		t.Fatalf("valid SetMeasuredChecked: %v", err)
	}
	after, _ := d.Card("card-a")
	if after.MeasuredFreeMiB != 7168 || after.MeasuredUsedMiB != 1024 || after.MeasuredAtMillis != 1234 {
		t.Fatalf("valid measured update = %+v", after)
	}

	// A malformed card rejects measured updates instead of deriving a valid
	// split from corrupted counters.
	malformed := validHardeningCard("bad")
	malformed.MeasuredUsedMiB = 4096
	badDir := New([]model.Card{malformed})
	if err := badDir.SetMeasuredChecked("bad", 4096, 4096); err == nil {
		t.Fatal("SetMeasuredChecked accepted update on malformed card")
	}
	got, _ := badDir.Card("bad")
	if got != malformed {
		t.Fatalf("malformed card changed after rejected update: %+v", got)
	}
}

func TestReleaseDoesNotRepairMalformedCard(t *testing.T) {
	malformed := validHardeningCard("bad")
	malformed.DeclaredFreeMiB = 9000
	malformed.MeasuredFreeMiB = 9000
	malformed.MeasuredUsedMiB = 0
	malformed.SensitiveUsedMiB = 0
	d := New([]model.Card{malformed})
	d.Release("bad", model.Pod{ID: "ghost", Slices: 4, MemoryMiB: 8192, Sensitive: true})
	got, _ := d.Card("bad")
	if got != malformed {
		t.Fatalf("Release repaired malformed card: got %+v, want %+v", got, malformed)
	}
}

func TestDirectoryCapacityInvariantsStayValid(t *testing.T) {
	d := New([]model.Card{validHardeningCard("card-a")})
	pods := []model.Pod{
		{ID: "pod-1", Slices: 1, MemoryMiB: 1024, Sensitive: true},
		{ID: "pod-2", Slices: 2, MemoryMiB: 2048},
		{ID: "pod-3", Slices: 1, MemoryMiB: 1024},
	}
	for _, pod := range pods {
		bound, ok := d.TryBind("card-a", pod)
		if !ok {
			t.Fatalf("TryBind(%+v) failed", pod)
		}
		if violations := ValidateSnapshot([]model.Card{bound}); len(violations) != 0 {
			t.Fatalf("bind produced invalid card: %v (%+v)", violations, bound)
		}
	}
	card, _ := d.Card("card-a")
	if violations := ValidateSnapshot([]model.Card{card}); len(violations) != 0 {
		t.Fatalf("full bind state invalid: %v (%+v)", violations, card)
	}
	if _, ok := d.TryBind("card-a", model.Pod{ID: "pod-4", Slices: 1, MemoryMiB: 1}); ok {
		t.Fatal("overcommitting bind succeeded")
	}
	// Duplicate/stale releases saturate without pushing used+freed over total.
	d.Release("card-a", model.Pod{ID: "ghost", Slices: 100, MemoryMiB: 1 << 30, Sensitive: true})
	released, _ := d.Card("card-a")
	if violations := ValidateSnapshot([]model.Card{released}); len(violations) != 0 {
		t.Fatalf("release produced invalid card: %v (%+v)", violations, released)
	}
	if released.MeasuredFreeMiB+released.MeasuredUsedMiB > released.MemoryMiB {
		t.Fatalf("used+freed exceeds capacity: %+v", released)
	}
	d.SetTime(2222)
	if err := d.SetMeasuredChecked("card-a", 8192, 0); err != nil {
		t.Fatalf("SetMeasuredChecked reset: %v", err)
	}
	reset, _ := d.Card("card-a")
	if violations := ValidateSnapshot([]model.Card{reset}); len(violations) != 0 {
		t.Fatalf("reset card invalid: %v (%+v)", violations, reset)
	}
}
