package partitionlayout

import (
	"strings"
	"testing"
)

func inst(gpu, profile string, start int) Instance {
	return Instance{
		ID:      MakeInstanceID(gpu, profile, start),
		GPU:     gpu,
		Profile: profile,
		Start:   start,
		State:   StateReady,
	}
}

func TestDefaultA100Valid(t *testing.T) {
	cat := DefaultA100()
	if err := cat.Validate(); err != nil {
		t.Fatalf("DefaultA100 invalid: %v", err)
	}
	if _, ok := cat.Profile("3g.40gb"); !ok {
		t.Fatal("3g.40gb profile missing")
	}
	if _, ok := cat.Profile("missing"); ok {
		t.Fatal("unknown profile reported present")
	}
}

func TestCatalogValidationFailClosed(t *testing.T) {
	base := DefaultA100()
	cases := map[string]func(*Catalog){
		"empty name":          func(c *Catalog) { c.Name = "" },
		"zero slices":         func(c *Catalog) { c.ComputeSlices = 0 },
		"too many slices":     func(c *Catalog) { c.ComputeSlices = MaxComputeSlices + 1 },
		"zero memory":         func(c *Catalog) { c.MemoryMiB = 0 },
		"no profiles":         func(c *Catalog) { c.Profiles = nil },
		"duplicate profile":   func(c *Catalog) { c.Profiles[1].Name = c.Profiles[0].Name },
		"empty profile name":  func(c *Catalog) { c.Profiles[0].Name = "" },
		"profile zero slices": func(c *Catalog) { c.Profiles[0].Slices = 0 },
		"profile too slices":  func(c *Catalog) { c.Profiles[0].Slices = c.ComputeSlices + 1 },
		"profile zero memory": func(c *Catalog) { c.Profiles[0].MemoryMiB = 0 },
		"profile over memory": func(c *Catalog) { c.Profiles[0].MemoryMiB = c.MemoryMiB + 1 },
		"profile zero align":  func(c *Catalog) { c.Profiles[0].Align = 0 },
		"profile high align":  func(c *Catalog) { c.Profiles[0].Align = c.ComputeSlices + 1 },
		"profile zero max":    func(c *Catalog) { c.Profiles[0].MaxPerGPU = 0 },
		"profile max exceeds slices": func(c *Catalog) {
			c.Profiles[0].MaxPerGPU = c.ComputeSlices/c.Profiles[0].Slices + 1
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			cat := base
			cat.Profiles = append([]Profile(nil), base.Profiles...)
			mutate(&cat)
			if err := cat.Validate(); err == nil || !strings.Contains(err.Error(), ErrInvalidCatalog.Error()) {
				t.Fatalf("Validate = %v, want ErrInvalidCatalog", err)
			}
			if _, ok := cat.Fits(Layout{GPU: "gpu0"}, "1g.10gb"); ok {
				t.Fatal("invalid catalog fitted a layout")
			}
		})
	}
}

func TestLayoutValidationFailClosed(t *testing.T) {
	cat := DefaultA100()
	tiny := Catalog{
		Name: "tiny", ComputeSlices: 4, MemoryMiB: 20480,
		Profiles: []Profile{
			{Name: "1g", Slices: 1, MemoryMiB: 10240, Align: 1, MaxPerGPU: 4},
			{Name: "2g", Slices: 2, MemoryMiB: 20480, Align: 2, MaxPerGPU: 2},
		},
	}
	cases := []struct {
		name string
		cat  Catalog
		lay  Layout
	}{
		{"empty gpu", cat, Layout{GPU: ""}},
		{"empty id", cat, Layout{GPU: "gpu0", Instances: []Instance{{ID: "", GPU: "gpu0", Profile: "1g.10gb", State: StateReady}}}},
		{"duplicate id", cat, Layout{GPU: "gpu0", Instances: []Instance{
			inst("gpu0", "1g.10gb", 0), {ID: MakeInstanceID("gpu0", "1g.10gb", 0), GPU: "gpu0", Profile: "1g.10gb", Start: 1, State: StateReady},
		}}},
		{"wrong gpu", cat, Layout{GPU: "gpu0", Instances: []Instance{{ID: "i", GPU: "gpu1", Profile: "1g.10gb", State: StateReady}}}},
		{"unknown profile", cat, Layout{GPU: "gpu0", Instances: []Instance{{ID: "i", GPU: "gpu0", Profile: "x", State: StateReady}}}},
		{"bad state", cat, Layout{GPU: "gpu0", Instances: []Instance{{ID: "i", GPU: "gpu0", Profile: "1g.10gb", State: "gone"}}}},
		{"negative start", cat, Layout{GPU: "gpu0", Instances: []Instance{{ID: "i", GPU: "gpu0", Profile: "1g.10gb", Start: -1, State: StateReady}}}},
		{"out of range", cat, Layout{GPU: "gpu0", Instances: []Instance{{ID: "i", GPU: "gpu0", Profile: "2g.20gb", Start: 6, State: StateReady}}}},
		{"unaligned", cat, Layout{GPU: "gpu0", Instances: []Instance{{ID: "i", GPU: "gpu0", Profile: "2g.20gb", Start: 1, State: StateReady}}}},
		{"overlap", cat, Layout{GPU: "gpu0", Instances: []Instance{
			inst("gpu0", "1g.10gb", 0), {ID: "dup-slot", GPU: "gpu0", Profile: "1g.10gb", Start: 0, State: StateReady},
		}}},
		{"max per gpu", tiny, Layout{GPU: "gpu0", Instances: []Instance{
			{ID: "a", GPU: "gpu0", Profile: "2g", Start: 0, State: StateReady},
			{ID: "b", GPU: "gpu0", Profile: "2g", Start: 2, State: StateReady},
		}}},
		{"over memory", tiny, Layout{GPU: "gpu0", Instances: []Instance{
			{ID: "a", GPU: "gpu0", Profile: "1g", Start: 0, State: StateReady},
			{ID: "b", GPU: "gpu0", Profile: "1g", Start: 1, State: StateReady},
			{ID: "c", GPU: "gpu0", Profile: "1g", Start: 2, State: StateReady},
		}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.lay.Validate(tc.cat); err == nil || !strings.Contains(err.Error(), ErrInvalidLayout.Error()) {
				t.Fatalf("Validate = %v, want ErrInvalidLayout", err)
			}
			if _, ok := tc.cat.Fits(tc.lay, "1g.10gb"); ok {
				t.Fatal("invalid layout fitted")
			}
			if _, _, ok := PlanRepartition(tc.lay, tc.cat, "1g.10gb", nil); ok {
				t.Fatal("invalid layout planned")
			}
		})
	}
}

func TestTooManyInstancesRejected(t *testing.T) {
	cat := Catalog{
		Name: "many", ComputeSlices: MaxInstancesPerCard + 1, MemoryMiB: 1 << 20,
		Profiles: []Profile{{Name: "1g", Slices: 1, MemoryMiB: 1, Align: 1, MaxPerGPU: MaxInstancesPerCard + 1}},
	}
	layout := Layout{GPU: "gpu0"}
	for i := 0; i <= MaxInstancesPerCard; i++ {
		layout.Instances = append(layout.Instances, Instance{
			ID: MakeInstanceID("gpu0", "1g", i), GPU: "gpu0", Profile: "1g", Start: i, State: StateReady,
		})
	}
	if err := layout.Validate(cat); err == nil {
		t.Fatal("layout with more than MaxInstancesPerCard was accepted")
	}
}

func TestFitsAlignedAndUnalignedProfiles(t *testing.T) {
	cat := DefaultA100()
	if start, ok := cat.Fits(Layout{GPU: "gpu0"}, "2g.20gb"); !ok || start != 0 {
		t.Fatalf("empty 2g fit = (%d,%v), want (0,true)", start, ok)
	}
	l := Layout{GPU: "gpu0", Instances: []Instance{inst("gpu0", "1g.10gb", 1)}}
	if start, ok := cat.Fits(l, "2g.20gb"); !ok || start != 2 {
		t.Fatalf("aligned 2g after 1g@1 = (%d,%v), want (2,true)", start, ok)
	}
	// A profile with the same slice count but no multi-slice alignment can
	// start at slice 1 after 1g@0, whereas the aligned profile cannot.
	unalignedCatalog := Catalog{
		Name: "mixed", ComputeSlices: 7, MemoryMiB: 81920,
		Profiles: []Profile{
			{Name: "1g", Slices: 1, MemoryMiB: 1024, Align: 1, MaxPerGPU: 7},
			{Name: "3g", Slices: 4, MemoryMiB: 4096, Align: 4, MaxPerGPU: 1},
			{Name: "3g.unaligned", Slices: 3, MemoryMiB: 3072, Align: 1, MaxPerGPU: 2},
		},
	}
	withOne := Layout{GPU: "gpu0", Instances: []Instance{
		{ID: "gpu0/1g/0", GPU: "gpu0", Profile: "1g", Start: 0, State: StateReady},
	}}
	if _, ok := unalignedCatalog.Fits(withOne, "3g"); ok {
		t.Fatal("aligned 3g profile should not fit after 1g at slice 0")
	}
	if start, ok := unalignedCatalog.Fits(withOne, "3g.unaligned"); !ok || start != 1 {
		t.Fatalf("unaligned 3g fit = (%d,%v), want (1,true)", start, ok)
	}
	// Existing instances must satisfy alignment too.
	bad := Layout{GPU: "gpu0", Instances: []Instance{
		{ID: "gpu0/3g/1", GPU: "gpu0", Profile: "3g", Start: 1, State: StateReady},
	}}
	if _, ok := unalignedCatalog.Fits(bad, "1g"); ok {
		t.Fatal("layout with an unaligned existing instance fitted")
	}
}

func TestFitsMemoryAndMaxPerGPU(t *testing.T) {
	cat := Catalog{
		Name: "bounded", ComputeSlices: 7, MemoryMiB: 20480,
		Profiles: []Profile{
			{Name: "1g", Slices: 1, MemoryMiB: 10240, Align: 1, MaxPerGPU: 7},
			{Name: "2g", Slices: 2, MemoryMiB: 20480, Align: 2, MaxPerGPU: 2},
		},
	}
	l := Layout{GPU: "gpu0", Instances: []Instance{
		{ID: "gpu0/1g/0", GPU: "gpu0", Profile: "1g", Start: 0, State: StateReady},
		{ID: "gpu0/1g/1", GPU: "gpu0", Profile: "1g", Start: 1, State: StateReady},
	}}
	if _, ok := cat.Fits(l, "1g"); ok {
		t.Fatal("memory overflow layout fitted another 1g")
	}
	empty := Layout{GPU: "gpu0"}
	if start, ok := cat.Fits(empty, "2g"); !ok || start != 0 {
		t.Fatalf("empty 2g fit = (%d,%v), want (0,true)", start, ok)
	}
}

func TestFindPlacementLargestSpan(t *testing.T) {
	cat := DefaultA100()
	layouts := []Layout{
		{GPU: "gpu1"},
		{GPU: "gpu0", Instances: []Instance{inst("gpu0", "1g.10gb", 0)}},
	}
	gpu, start, ok := FindPlacement(layouts, cat, "2g.20gb")
	if !ok || gpu != "gpu1" || start != 0 {
		t.Fatalf("FindPlacement = (%q,%d,%v), want (gpu1,0,true)", gpu, start, ok)
	}

	// Exhaustive start selection: smallest legal start leaves span 4, while
	// starting at 6 leaves the untouched 0..4 gap with span 5.
	wide := Catalog{
		Name: "wide", ComputeSlices: 12, MemoryMiB: 1 << 20,
		Profiles: []Profile{
			{Name: "1g", Slices: 1, MemoryMiB: 1024, Align: 1, MaxPerGPU: 12},
			{Name: "2g", Slices: 2, MemoryMiB: 2048, Align: 1, MaxPerGPU: 6},
		},
	}
	wideLayouts := []Layout{{
		GPU: "gpu0", Instances: []Instance{
			inst("gpu0", "1g", 5), inst("gpu0", "1g", 10), inst("gpu0", "1g", 11),
		},
	}}
	gpu, start, ok = FindPlacement(wideLayouts, wide, "2g")
	if !ok || gpu != "gpu0" || start != 6 {
		t.Fatalf("max-span start = (%q,%d,%v), want (gpu0,6,true)", gpu, start, ok)
	}
}

func TestFindPlacementDeterministicTies(t *testing.T) {
	cat := DefaultA100()
	layouts := []Layout{{GPU: "gpu-b"}, {GPU: "gpu-a"}}
	for i := 0; i < 25; i++ {
		gpu, start, ok := FindPlacement(layouts, cat, "7g.80gb")
		if !ok || gpu != "gpu-a" || start != 0 {
			t.Fatalf("run %d = (%q,%d,%v), want (gpu-a,0,true)", i, gpu, start, ok)
		}
	}
	// Input order does not affect the tie break.
	reversed := []Layout{{GPU: "gpu-a"}, {GPU: "gpu-b"}}
	gpu, start, ok := FindPlacement(reversed, cat, "7g.80gb")
	if !ok || gpu != "gpu-a" || start != 0 {
		t.Fatalf("reversed tie = (%q,%d,%v), want (gpu-a,0,true)", gpu, start, ok)
	}
}

func TestFindPlacementInvalidInputs(t *testing.T) {
	cat := DefaultA100()
	valid := Layout{GPU: "gpu0"}
	if _, _, ok := FindPlacement(nil, cat, "1g.10gb"); ok {
		t.Fatal("empty layouts placed")
	}
	if _, _, ok := FindPlacement([]Layout{valid}, cat, "unknown"); ok {
		t.Fatal("unknown profile placed")
	}
	if _, _, ok := FindPlacement([]Layout{valid, valid}, cat, "1g.10gb"); ok {
		t.Fatal("duplicate GPU layouts placed")
	}
	invalid := Layout{GPU: "gpu1", Instances: []Instance{
		{ID: "bad", GPU: "gpu1", Profile: "1g.10gb", Start: 0, State: "bad"},
	}}
	if _, _, ok := FindPlacement([]Layout{valid, invalid}, cat, "1g.10gb"); ok {
		t.Fatal("invalid layout among valid ones placed")
	}
	badCatalog := cat
	badCatalog.Name = ""
	if _, _, ok := FindPlacement([]Layout{valid}, badCatalog, "1g.10gb"); ok {
		t.Fatal("invalid catalog placed")
	}
}

func TestPlanRepartitionNoOp(t *testing.T) {
	cat := DefaultA100()
	layout := Layout{GPU: "gpu0", Instances: []Instance{inst("gpu0", "1g.10gb", 0)}}
	destroy, start, ok := PlanRepartition(layout, cat, "2g.20gb", func(id string) bool { return true })
	if !ok || destroy != nil || start != 2 {
		t.Fatalf("no-op plan = (%v,%d,%v), want (nil,2,true)", destroy, start, ok)
	}
}

func TestPlanRepartitionMinimumDestructionAndTies(t *testing.T) {
	cat := DefaultA100()

	// One destroy is enough; lexicographically smallest feasible ID wins.
	layout := Layout{GPU: "gpu0", Instances: []Instance{
		inst("gpu0", "1g.10gb", 0), inst("gpu0", "1g.10gb", 2),
		inst("gpu0", "1g.10gb", 4), inst("gpu0", "1g.10gb", 6),
	}}
	destroy, start, ok := PlanRepartition(layout, cat, "2g.20gb", nil)
	if !ok || len(destroy) != 1 || destroy[0] != "gpu0/1g.10gb/0" || start != 0 {
		t.Fatalf("min-destroy plan = (%v,%d,%v), want [gpu0/1g.10gb/0],0,true", destroy, start, ok)
	}

	// Same count; the one-slice victim is preferred over two-slice victims.
	layout = Layout{GPU: "gpu0", Instances: []Instance{
		inst("gpu0", "2g.20gb", 0), inst("gpu0", "2g.20gb", 2), inst("gpu0", "1g.10gb", 4),
	}}
	destroy, start, ok = PlanRepartition(layout, cat, "2g.20gb", nil)
	if !ok || len(destroy) != 1 || destroy[0] != "gpu0/1g.10gb/4" || start != 4 {
		t.Fatalf("slice tie-break = (%v,%d,%v), want [gpu0/1g.10gb/4],4,true", destroy, start, ok)
	}

	// Same count and slice count; lexicographic sorted IDs decide.
	layout = Layout{GPU: "gpu0", Instances: []Instance{
		inst("gpu0", "1g.10gb", 4), inst("gpu0", "1g.10gb", 3), inst("gpu0", "1g.10gb", 1),
	}}
	destroy, start, ok = PlanRepartition(layout, cat, "2g.20gb", nil)
	if !ok || len(destroy) != 1 || destroy[0] != "gpu0/1g.10gb/1" || start != 0 {
		t.Fatalf("ID tie-break = (%v,%d,%v), want [gpu0/1g.10gb/1],0,true", destroy, start, ok)
	}
}

func TestPlanRepartitionInUseProtection(t *testing.T) {
	cat := DefaultA100()
	layout := Layout{GPU: "gpu0", Instances: []Instance{
		inst("gpu0", "1g.10gb", 0), inst("gpu0", "1g.10gb", 1), inst("gpu0", "1g.10gb", 2),
		inst("gpu0", "1g.10gb", 3), inst("gpu0", "1g.10gb", 4), inst("gpu0", "1g.10gb", 5),
	}}
	protected := "gpu0/1g.10gb/0"
	destroy, start, ok := PlanRepartition(layout, cat, "2g.20gb", func(id string) bool { return id == protected })
	if !ok || len(destroy) != 2 || start != 2 {
		t.Fatalf("in-use plan = (%v,%d,%v), want two destroys at start 2", destroy, start, ok)
	}
	want := []string{"gpu0/1g.10gb/2", "gpu0/1g.10gb/3"}
	for i := range want {
		if destroy[i] != want[i] {
			t.Fatalf("destroy = %v, want %v", destroy, want)
		}
	}
	for _, id := range destroy {
		if id == protected {
			t.Fatalf("in-use instance %q was destroyed: %v", protected, destroy)
		}
	}

	full := Layout{GPU: "gpu0", Instances: []Instance{
		inst("gpu0", "1g.10gb", 0), inst("gpu0", "1g.10gb", 1), inst("gpu0", "1g.10gb", 2),
		inst("gpu0", "1g.10gb", 3), inst("gpu0", "1g.10gb", 4), inst("gpu0", "1g.10gb", 5),
		inst("gpu0", "1g.10gb", 6),
	}}
	if _, _, ok := PlanRepartition(full, cat, "2g.20gb", func(string) bool { return true }); ok {
		t.Fatal("plan destroyed only in-use instances")
	}
	if _, _, ok := PlanRepartition(full, cat, "7g.80gb", func(string) bool { return false }); !ok {
		t.Fatal("destroying all eligible instances should fit a 7g profile")
	} else if _, _, ok := PlanRepartition(full, cat, "7g.80gb", func(string) bool { return true }); ok {
		t.Fatal("all-in-use full card was repartitioned")
	}
}

func TestPlanRepartitionDeterministicAndNonMutating(t *testing.T) {
	cat := DefaultA100()
	orig := []Instance{
		inst("gpu0", "1g.10gb", 2), inst("gpu0", "1g.10gb", 0),
		inst("gpu0", "1g.10gb", 4), inst("gpu0", "1g.10gb", 6),
	}
	layout := Layout{GPU: "gpu0", Instances: append([]Instance(nil), orig...)}
	wantDestroy, wantStart, ok := PlanRepartition(layout, cat, "2g.20gb", nil)
	if !ok {
		t.Fatal("baseline plan failed")
	}
	for i := 0; i < 50; i++ {
		reversed := Layout{GPU: "gpu0", Instances: []Instance{orig[3], orig[2], orig[1], orig[0]}}
		destroy, start, ok := PlanRepartition(reversed, cat, "2g.20gb", nil)
		if !ok || start != wantStart || len(destroy) != len(wantDestroy) {
			t.Fatalf("run %d = (%v,%d,%v), want (%v,%d,true)", i, destroy, start, ok, wantDestroy, wantStart)
		}
		for j := range destroy {
			if destroy[j] != wantDestroy[j] {
				t.Fatalf("run %d destroy = %v, want %v", i, destroy, wantDestroy)
			}
		}
	}
	if len(layout.Instances) != len(orig) {
		t.Fatalf("layout mutated: %v", layout.Instances)
	}
	for i := range orig {
		if layout.Instances[i] != orig[i] {
			t.Fatalf("layout instance %d mutated: %+v", i, layout.Instances[i])
		}
	}
}

func TestPlanRepartitionInvalidInputsAndLimits(t *testing.T) {
	cat := DefaultA100()
	layout := Layout{GPU: "gpu0", Instances: []Instance{inst("gpu0", "1g.10gb", 0)}}
	if _, _, ok := PlanRepartition(layout, cat, "unknown", nil); ok {
		t.Fatal("unknown profile planned")
	}
	if _, _, ok := PlanRepartition(Layout{GPU: ""}, cat, "1g.10gb", nil); ok {
		t.Fatal("invalid layout planned")
	}
	badCatalog := cat
	badCatalog.MemoryMiB = 0
	if _, _, ok := PlanRepartition(layout, badCatalog, "1g.10gb", nil); ok {
		t.Fatal("invalid catalog planned")
	}

	// More eligible candidates than the bounded search accepts fails closed.
	big := Catalog{
		Name: "big", ComputeSlices: 32, MemoryMiB: 1 << 20,
		Profiles: []Profile{
			{Name: "1g", Slices: 1, MemoryMiB: 1024, Align: 1, MaxPerGPU: 32},
			{Name: "all", Slices: 32, MemoryMiB: 32768, Align: 1, MaxPerGPU: 1},
		},
	}
	bigLayout := Layout{GPU: "gpu0"}
	for i := 0; i <= MaxRepartitionCandidates; i++ {
		bigLayout.Instances = append(bigLayout.Instances, Instance{
			ID: MakeInstanceID("gpu0", "1g", i), GPU: "gpu0", Profile: "1g", Start: i, State: StateReady,
		})
	}
	if _, _, ok := PlanRepartition(bigLayout, big, "all", nil); ok {
		t.Fatal("search above MaxRepartitionCandidates did not fail closed")
	}
}

func TestDefaultA100ProfileCapacityConsistency(t *testing.T) {
	cat := DefaultA100()
	if err := cat.Validate(); err != nil {
		t.Fatalf("DefaultA100 invalid: %v", err)
	}
	for _, profile := range cat.Profiles {
		if profile.MaxPerGPU > cat.ComputeSlices/profile.Slices {
			t.Fatalf("profile %q max_per_gpu %d * slices %d exceeds compute_slices %d",
				profile.Name, profile.MaxPerGPU, profile.Slices, cat.ComputeSlices)
		}
		if profile.MaxPerGPU*profile.Slices > cat.ComputeSlices {
			t.Fatalf("profile %q capacity overflow", profile.Name)
		}
	}
	p3, ok := cat.Profile("3g.40gb")
	if !ok {
		t.Fatal("3g.40gb missing")
	}
	if p3.Slices != 3 || p3.Align != 3 || p3.MaxPerGPU != 2 {
		t.Fatalf("3g.40gb = %+v, want slices 3 align 3 max_per_gpu 2", p3)
	}
	p4, ok := cat.Profile("4g.40gb")
	if !ok || p4.Slices != 4 {
		t.Fatalf("4g.40gb = (%+v, %v), want slices 4", p4, ok)
	}
}

func TestCatalogProfileRejectsInvalidCatalog(t *testing.T) {
	bad := DefaultA100()
	bad.MemoryMiB = 0
	if _, ok := bad.Profile("1g.10gb"); ok {
		t.Fatal("invalid catalog lookup returned a profile")
	}
	unknownPolicy := DefaultA100()
	unknownPolicy.Profiles[0].MaxPerGPU = unknownPolicy.ComputeSlices + 1
	if _, ok := unknownPolicy.Profile("1g.10gb"); ok {
		t.Fatal("catalog violating max_per_gpu capacity returned a profile")
	}
}

func TestPlanRepartitionFitEvaluationBudget(t *testing.T) {
	build := func(n int) (Catalog, Layout) {
		cat := Catalog{
			Name: "budget", ComputeSlices: n, MemoryMiB: 1 << 20,
			Profiles: []Profile{
				{Name: "1g", Slices: 1, MemoryMiB: 1024, Align: 1, MaxPerGPU: n},
				{Name: "full", Slices: n, MemoryMiB: int64(n) * 1024, Align: 1, MaxPerGPU: 1},
			},
		}
		layout := Layout{GPU: "gpu0"}
		for i := 0; i < n; i++ {
			layout.Instances = append(layout.Instances, Instance{
				ID: MakeInstanceID("gpu0", "1g", i), GPU: "gpu0", Profile: "1g", Start: i, State: StateReady,
			})
		}
		return cat, layout
	}
	// 16 candidates requiring all 16 destroyed needs exactly
	// 1 + sum(C(16,1..15)) + 1 = MaxFitEvaluations fit evaluations.
	cat16, layout16 := build(16)
	destroy, start, ok := PlanRepartition(layout16, cat16, "full", nil)
	if !ok || start != 0 || len(destroy) != 16 {
		t.Fatalf("16-candidate boundary plan = (%v, %d, %v), want all 16 destroyed", destroy, start, ok)
	}
	// 17 candidates needing all 17 exceeds the deterministic budget and must
	// fail closed before enumerating the full 2^17 subset space.
	cat17, layout17 := build(17)
	if destroy, start, ok := PlanRepartition(layout17, cat17, "full", nil); ok {
		t.Fatalf("17-candidate over-budget plan = (%v, %d), want fail closed", destroy, start)
	}
}
