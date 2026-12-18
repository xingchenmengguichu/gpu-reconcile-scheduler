package partitionlayout

import "sort"

// occupiedSlots marks every slice occupied by an instance in a validated
// layout. The caller must have validated the layout first.
func occupiedSlots(cat Catalog, layout Layout) []bool {
	occupied := make([]bool, cat.ComputeSlices)
	for _, instance := range layout.Instances {
		profile, _ := cat.findProfile(instance.Profile)
		for slot := instance.Start; slot < instance.Start+profile.Slices; slot++ {
			occupied[slot] = true
		}
	}
	return occupied
}

// fitStart finds the smallest legal start for profile on a validated layout.
func fitStart(cat Catalog, layout Layout, profile Profile) (int, bool) {
	count := 0
	var usedMemory int64
	for _, instance := range layout.Instances {
		existing, ok := cat.findProfile(instance.Profile)
		if !ok {
			return 0, false
		}
		if instance.Profile == profile.Name {
			count++
		}
		if existing.MemoryMiB > cat.MemoryMiB-usedMemory {
			return 0, false
		}
		usedMemory += existing.MemoryMiB
	}
	if count >= profile.MaxPerGPU {
		return 0, false
	}
	if profile.MemoryMiB > cat.MemoryMiB-usedMemory {
		return 0, false
	}
	occupied := occupiedSlots(cat, layout)
	for start := 0; start <= cat.ComputeSlices-profile.Slices; start++ {
		if start%profile.Align != 0 {
			continue
		}
		free := true
		for slot := start; slot < start+profile.Slices; slot++ {
			if occupied[slot] {
				free = false
				break
			}
		}
		if free {
			return start, true
		}
	}
	return 0, false
}

// Fits returns the smallest legal start for a zero-destruction placement of
// profile on layout. Invalid catalogs, layouts, or unknown profiles fail
// closed with ok=false.
func (c Catalog) Fits(layout Layout, profile string) (start int, ok bool) {
	if err := c.Validate(); err != nil {
		return 0, false
	}
	p, ok := c.findProfile(profile)
	if !ok {
		return 0, false
	}
	if err := layout.Validate(c); err != nil {
		return 0, false
	}
	return fitStart(c, layout, p)
}

// placementStarts lists every legal zero-destruction start for profile on a
// validated layout, in ascending order.
func placementStarts(cat Catalog, layout Layout, profile Profile) []int {
	count := 0
	var usedMemory int64
	for _, instance := range layout.Instances {
		existing, ok := cat.findProfile(instance.Profile)
		if !ok {
			return nil
		}
		if instance.Profile == profile.Name {
			count++
		}
		if existing.MemoryMiB > cat.MemoryMiB-usedMemory {
			return nil
		}
		usedMemory += existing.MemoryMiB
	}
	if count >= profile.MaxPerGPU || profile.MemoryMiB > cat.MemoryMiB-usedMemory {
		return nil
	}
	occupied := occupiedSlots(cat, layout)
	var starts []int
	for start := 0; start <= cat.ComputeSlices-profile.Slices; start++ {
		if start%profile.Align != 0 {
			continue
		}
		free := true
		for slot := start; slot < start+profile.Slices; slot++ {
			if occupied[slot] {
				free = false
				break
			}
		}
		if free {
			starts = append(starts, start)
		}
	}
	return starts
}

// maxFreeSpanAfter returns the largest contiguous run of unoccupied slices
// after hypothetically placing profile at start. Alignment is not considered
// for the span metric; only slice occupancy is.
func maxFreeSpanAfter(cat Catalog, layout Layout, profile Profile, start int) int {
	occupied := occupiedSlots(cat, layout)
	for slot := start; slot < start+profile.Slices; slot++ {
		occupied[slot] = true
	}
	best, current := 0, 0
	for _, used := range occupied {
		if used {
			current = 0
			continue
		}
		current++
		if current > best {
			best = current
		}
	}
	return best
}

// FindPlacement chooses a card and aligned start for profile without
// destroying any instance.
//
// Among every legal (card, start) placement, it selects the one that leaves
// the largest contiguous free slice span. Ties break by GPU name ascending,
// then start ascending, so the result is deterministic for any input order.
// Invalid catalogs or layouts, duplicate GPU names, unknown profiles, and
// layouts with no legal placement fail closed with ok=false.
func FindPlacement(layouts []Layout, cat Catalog, profile string) (gpu string, start int, ok bool) {
	if err := cat.Validate(); err != nil {
		return "", 0, false
	}
	p, exists := cat.findProfile(profile)
	if !exists {
		return "", 0, false
	}
	if len(layouts) == 0 {
		return "", 0, false
	}
	seenGPUs := make(map[string]struct{}, len(layouts))
	for _, layout := range layouts {
		if err := layout.Validate(cat); err != nil {
			return "", 0, false
		}
		if _, duplicate := seenGPUs[layout.GPU]; duplicate {
			return "", 0, false
		}
		seenGPUs[layout.GPU] = struct{}{}
	}
	candidates := append([]Layout(nil), layouts...)
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].GPU < candidates[j].GPU })

	bestSpan := -1
	found := false
	for _, layout := range candidates {
		for _, candidateStart := range placementStarts(cat, layout, p) {
			span := maxFreeSpanAfter(cat, layout, p, candidateStart)
			if span > bestSpan {
				bestSpan = span
				gpu = layout.GPU
				start = candidateStart
				found = true
			}
		}
	}
	if !found {
		return "", 0, false
	}
	return gpu, start, true
}

// PlanRepartition finds a minimal-destruction destroy set that lets profile
// fit on layout, plus the smallest legal start after destruction.
//
// inUse is the caller-supplied protection set. Callers must pass the union of
// active leases and allocated-but-unprepared claims for the card; an in-use
// instance is never eligible for destruction. nil means no instance is
// protected. The layout is never modified.
//
// The search minimizes, in order: destroyed instance count, destroyed slice
// count, then lexicographic order of the sorted destroyed IDs. The first
// profile placement that fits after destruction is always the smallest legal
// start. If the profile already fits, the result is a no-op with a nil destroy
// list. Impossible plans, invalid input, more than MaxRepartitionCandidates
// eligible candidates, and searches exceeding MaxSearchSteps or
// MaxFitEvaluations fail closed with ok=false before unbounded work.
func PlanRepartition(layout Layout, cat Catalog, profile string, inUse func(id string) bool) (destroy []string, start int, ok bool) {
	if err := cat.Validate(); err != nil {
		return nil, 0, false
	}
	p, exists := cat.findProfile(profile)
	if !exists {
		return nil, 0, false
	}
	if err := layout.Validate(cat); err != nil {
		return nil, 0, false
	}
	var exceeded bool
	fitEvaluations := 0
	reserveFit := func() bool {
		if fitEvaluations >= MaxFitEvaluations {
			exceeded = true
			return false
		}
		fitEvaluations++
		return true
	}
	if reserveFit() {
		if fit, fits := fitStart(cat, layout, p); fits {
			return nil, fit, true
		}
	}
	if exceeded {
		return nil, 0, false
	}

	instances := sortedInstances(layout.Instances)
	candidates := make([]Instance, 0, len(instances))
	for _, instance := range instances {
		if inUse != nil && inUse(instance.ID) {
			continue
		}
		candidates = append(candidates, instance)
	}
	if len(candidates) == 0 || len(candidates) > MaxRepartitionCandidates {
		return nil, 0, false
	}

	var (
		steps      int
		bestIDs    []string
		bestSlices int
		bestStart  int
		found      bool
	)

	// fitsAfterDestroy checks placement with the chosen candidate indices
	// removed. Remaining instances keep their original deterministic order.
	// Each call consumes one fit evaluation from the deterministic budget.
	fitsAfterDestroy := func(chosen []int) (int, bool) {
		if !reserveFit() {
			return 0, false
		}
		destroyedIDs := make(map[string]struct{}, len(chosen))
		for _, index := range chosen {
			destroyedIDs[candidates[index].ID] = struct{}{}
		}
		rest := make([]Instance, 0, len(instances)-len(chosen))
		for _, instance := range instances {
			if _, drop := destroyedIDs[instance.ID]; drop {
				continue
			}
			rest = append(rest, instance)
		}
		return fitStart(cat, Layout{GPU: layout.GPU, Instances: rest}, p)
	}

	candidateSlices := make([]int, len(candidates))
	for i, instance := range candidates {
		instanceProfile, _ := cat.findProfile(instance.Profile)
		candidateSlices[i] = instanceProfile.Slices
	}

	// Generate combinations of a fixed size in lexicographic index order.
	// This makes the first feasible size minimal and visits every tie in a
	// deterministic order.
	var walk func(startIndex, level, size int, combo []int, slices int)
	walk = func(startIndex, level, size int, combo []int, slices int) {
		if exceeded {
			return
		}
		if level == size {
			steps++
			if steps > MaxSearchSteps {
				exceeded = true
				return
			}
			ids := make([]string, size)
			for i, index := range combo {
				ids[i] = candidates[index].ID
			}
			// IDs are already ascending because candidates are sorted by ID
			// and index combinations are generated in ascending index order.
			if found {
				if slices > bestSlices {
					return
				}
				if slices == bestSlices && !lessStrings(ids, bestIDs) {
					return
				}
			}
			placement, fits := fitsAfterDestroy(combo)
			if exceeded || !fits {
				return
			}
			if !found || slices < bestSlices || (slices == bestSlices && lessStrings(ids, bestIDs)) {
				found = true
				bestIDs = ids
				bestSlices = slices
				bestStart = placement
			}
			return
		}
		remaining := size - level
		for index := startIndex; index <= len(candidates)-remaining; index++ {
			combo[level] = index
			walk(index+1, level+1, size, combo, slices+candidateSlices[index])
			if exceeded {
				return
			}
		}
	}

	for size := 1; size <= len(candidates); size++ {
		found = false
		bestIDs = nil
		bestSlices = 0
		bestStart = 0
		walk(0, 0, size, make([]int, size), 0)
		if exceeded {
			return nil, 0, false
		}
		if found {
			return append([]string(nil), bestIDs...), bestStart, true
		}
	}
	return nil, 0, false
}

func lessStrings(a, b []string) bool {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return len(a) < len(b)
}
