// Package partitionlayout is a pure, dependency-free planner for GPU slice
// partition layouts.
//
// The model is deliberately small: a catalog describes the slice and memory
// capacity of one GPU class plus its profiles; a layout is one card's current
// instances. It is a planner reference model, not a MIG/device-driver
// implementation: callers supply the catalog, layout, and the explicit in-use
// set, and the package never touches devices, leases, or cluster state.
//
// Validation is fail-closed. Every public entry point validates its catalog,
// layout, profile, and limits and returns no plan when an invariant fails.
package partitionlayout

import (
	"errors"
	"fmt"
	"sort"
)

// Instance lifecycle states. A planning layout may contain any of them; all
// states occupy slices and memory until the instance is gone.
const (
	StateCreating   = "creating"
	StateReady      = "ready"
	StateDestroying = "destroying"
)

// Bounded-search limits. Real cards have a handful of slices, but callers can
// supply a catalog; these caps keep malformed or hostile input from turning
// planning into an unbounded search.
const (
	// MaxComputeSlices is the largest slice count accepted in a catalog.
	MaxComputeSlices = 256
	// MaxInstancesPerCard is the largest instance count accepted in a layout.
	MaxInstancesPerCard = 256
	// MaxRepartitionCandidates is the largest eligible destroy-candidate set
	// explored by PlanRepartition. Larger layouts fail closed instead of
	// running an unbounded subset search.
	MaxRepartitionCandidates = 20
	// MaxSearchSteps caps the deterministic combination search.
	MaxSearchSteps = 1 << 20
	// MaxFitEvaluations caps the number of placement-fit evaluations a
	// PlanRepartition call may perform, including the initial no-op fit check
	// and each candidate destroy-set check. Reaching the budget fails closed
	// (ok=false) before the subset search can run away even when the raw
	// combination count is below MaxSearchSteps.
	MaxFitEvaluations = 1 << 16
)

var (
	// ErrInvalidCatalog reports a malformed catalog or profile definition.
	ErrInvalidCatalog = errors.New("partitionlayout: invalid catalog")
	// ErrInvalidLayout reports a malformed layout or instance.
	ErrInvalidLayout = errors.New("partitionlayout: invalid layout")
	// ErrUnknownProfile reports a profile name missing from the catalog.
	ErrUnknownProfile = errors.New("partitionlayout: unknown profile")
)

// Profile describes one partition profile. Slices is the contiguous slice
// count, MemoryMiB the memory reservation, Align the start-alignment modulus,
// and MaxPerGPU the per-card instance cap.
type Profile struct {
	Name      string `json:"name"`
	Slices    int    `json:"slices"`
	MemoryMiB int64  `json:"memory_mib"`
	Align     int    `json:"align"`
	MaxPerGPU int    `json:"max_per_gpu"`
}

// Catalog describes one GPU class and its profile set.
type Catalog struct {
	Name          string    `json:"name"`
	ComputeSlices int       `json:"compute_slices"`
	MemoryMiB     int64     `json:"memory_mib"`
	Profiles      []Profile `json:"profiles"`
}

// DefaultA100 returns the built-in A100 80GB-like catalog: seven compute
// slices and 81,920 MiB. Alignment is the simplified rule start % Align == 0,
// not an exact NVIDIA placement rule.
func DefaultA100() Catalog {
	return Catalog{
		Name:          "a100-80gb",
		ComputeSlices: 7,
		MemoryMiB:     81920,
		Profiles: []Profile{
			{Name: "1g.10gb", Slices: 1, MemoryMiB: 10240, Align: 1, MaxPerGPU: 7},
			{Name: "2g.20gb", Slices: 2, MemoryMiB: 20480, Align: 2, MaxPerGPU: 3},
			{Name: "3g.40gb", Slices: 3, MemoryMiB: 40960, Align: 3, MaxPerGPU: 2},
			{Name: "4g.40gb", Slices: 4, MemoryMiB: 40960, Align: 4, MaxPerGPU: 1},
			{Name: "7g.80gb", Slices: 7, MemoryMiB: 81920, Align: 7, MaxPerGPU: 1},
		},
	}
}

// Profile looks up a profile by name. The boolean is false when the profile
// is unknown or the catalog itself is invalid; the catalog invariants are
// validated before lookup, matching the fail-closed package contract.
func (c Catalog) Profile(name string) (Profile, bool) {
	if err := c.Validate(); err != nil {
		return Profile{}, false
	}
	return c.findProfile(name)
}

// findProfile scans an already validated catalog.
func (c Catalog) findProfile(name string) (Profile, bool) {
	for _, profile := range c.Profiles {
		if profile.Name == name {
			return profile, true
		}
	}
	return Profile{}, false
}

// Validate checks every catalog invariant and bounds.
func (c Catalog) Validate() error {
	if c.Name == "" {
		return fmt.Errorf("%w: name is empty", ErrInvalidCatalog)
	}
	if c.ComputeSlices <= 0 || c.ComputeSlices > MaxComputeSlices {
		return fmt.Errorf("%w: compute_slices %d is outside 1..%d", ErrInvalidCatalog, c.ComputeSlices, MaxComputeSlices)
	}
	if c.MemoryMiB <= 0 {
		return fmt.Errorf("%w: memory_mib must be positive", ErrInvalidCatalog)
	}
	if len(c.Profiles) == 0 {
		return fmt.Errorf("%w: profiles is empty", ErrInvalidCatalog)
	}
	if len(c.Profiles) > MaxComputeSlices {
		return fmt.Errorf("%w: too many profiles", ErrInvalidCatalog)
	}
	seen := make(map[string]struct{}, len(c.Profiles))
	for _, p := range c.Profiles {
		if p.Name == "" {
			return fmt.Errorf("%w: profile name is empty", ErrInvalidCatalog)
		}
		if _, duplicate := seen[p.Name]; duplicate {
			return fmt.Errorf("%w: duplicate profile %q", ErrInvalidCatalog, p.Name)
		}
		seen[p.Name] = struct{}{}
		if p.Slices <= 0 || p.Slices > c.ComputeSlices {
			return fmt.Errorf("%w: profile %q slices %d is outside 1..%d", ErrInvalidCatalog, p.Name, p.Slices, c.ComputeSlices)
		}
		if p.MemoryMiB <= 0 || p.MemoryMiB > c.MemoryMiB {
			return fmt.Errorf("%w: profile %q memory_mib %d is outside 1..%d", ErrInvalidCatalog, p.Name, p.MemoryMiB, c.MemoryMiB)
		}
		if p.Align <= 0 || p.Align > c.ComputeSlices {
			return fmt.Errorf("%w: profile %q align %d is outside 1..%d", ErrInvalidCatalog, p.Name, p.Align, c.ComputeSlices)
		}
		if p.MaxPerGPU <= 0 || p.MaxPerGPU > MaxInstancesPerCard {
			return fmt.Errorf("%w: profile %q max_per_gpu %d is outside 1..%d", ErrInvalidCatalog, p.Name, p.MaxPerGPU, MaxInstancesPerCard)
		}
		// At least some instance count up to MaxPerGPU must be placeable in
		// the slice count. Use division to avoid overflow.
		if p.MaxPerGPU > c.ComputeSlices/p.Slices {
			return fmt.Errorf("%w: profile %q max_per_gpu %d times slices %d exceeds compute_slices %d", ErrInvalidCatalog, p.Name, p.MaxPerGPU, p.Slices, c.ComputeSlices)
		}
	}
	return nil
}

// Instance is one partition instance on a card.
type Instance struct {
	ID      string `json:"id"`
	GPU     string `json:"gpu"`
	Profile string `json:"profile"`
	Start   int    `json:"start"`
	State   string `json:"state"`
}

// Layout is the set of instances on one card.
type Layout struct {
	GPU       string     `json:"gpu"`
	Instances []Instance `json:"instances"`
}

// MakeInstanceID builds the deterministic GPU/profile/start instance ID.
func MakeInstanceID(gpu, profile string, start int) string {
	return fmt.Sprintf("%s/%s/%d", gpu, profile, start)
}

// Validate checks layout invariants against cat: valid profile names, aligned
// non-overlapping ranges inside the card, unique IDs, valid states, per-profile
// count limits, and total memory within card capacity.
func (l Layout) Validate(cat Catalog) error {
	if err := cat.Validate(); err != nil {
		return err
	}
	if l.GPU == "" {
		return fmt.Errorf("%w: gpu is empty", ErrInvalidLayout)
	}
	if len(l.Instances) > MaxInstancesPerCard {
		return fmt.Errorf("%w: too many instances (%d > %d)", ErrInvalidLayout, len(l.Instances), MaxInstancesPerCard)
	}
	occupied := make([]bool, cat.ComputeSlices)
	seenIDs := make(map[string]struct{}, len(l.Instances))
	counts := make(map[string]int, len(cat.Profiles))
	var usedMemory int64
	for _, instance := range l.Instances {
		if instance.ID == "" {
			return fmt.Errorf("%w: instance id is empty", ErrInvalidLayout)
		}
		if _, duplicate := seenIDs[instance.ID]; duplicate {
			return fmt.Errorf("%w: duplicate instance id %q", ErrInvalidLayout, instance.ID)
		}
		seenIDs[instance.ID] = struct{}{}
		if instance.GPU != l.GPU {
			return fmt.Errorf("%w: instance %q gpu %q does not match layout gpu %q", ErrInvalidLayout, instance.ID, instance.GPU, l.GPU)
		}
		profile, ok := cat.findProfile(instance.Profile)
		if !ok {
			return fmt.Errorf("%w: instance %q uses unknown profile %q", ErrInvalidLayout, instance.ID, instance.Profile)
		}
		switch instance.State {
		case StateCreating, StateReady, StateDestroying:
		default:
			return fmt.Errorf("%w: instance %q has invalid state %q", ErrInvalidLayout, instance.ID, instance.State)
		}
		if instance.Start < 0 || instance.Start > cat.ComputeSlices-profile.Slices {
			return fmt.Errorf("%w: instance %q range [%d,%d) is outside 0..%d", ErrInvalidLayout, instance.ID, instance.Start, instance.Start+profile.Slices, cat.ComputeSlices)
		}
		if instance.Start%profile.Align != 0 {
			return fmt.Errorf("%w: instance %q start %d is not aligned to %d", ErrInvalidLayout, instance.ID, instance.Start, profile.Align)
		}
		for slot := instance.Start; slot < instance.Start+profile.Slices; slot++ {
			if occupied[slot] {
				return fmt.Errorf("%w: instance %q overlaps at slice %d", ErrInvalidLayout, instance.ID, slot)
			}
			occupied[slot] = true
		}
		counts[instance.Profile]++
		if counts[instance.Profile] > profile.MaxPerGPU {
			return fmt.Errorf("%w: profile %q exceeds max_per_gpu %d", ErrInvalidLayout, instance.Profile, profile.MaxPerGPU)
		}
		if profile.MemoryMiB > cat.MemoryMiB-usedMemory {
			return fmt.Errorf("%w: instances exceed card memory %d MiB", ErrInvalidLayout, cat.MemoryMiB)
		}
		usedMemory += profile.MemoryMiB
	}
	return nil
}

func sortedInstances(in []Instance) []Instance {
	out := append([]Instance(nil), in...)
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
