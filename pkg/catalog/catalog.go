// Package catalog reconciles declared and measured GPU card views into one
// deterministic virtual directory snapshot.
//
// Samples are grouped by the canonical device key (cluster, node, card id).
// Within each view, the highest epoch wins; ties use sequence, then sample
// time, then a deterministic canonical tie-break. Stale, missing, identity,
// ownership, and lease differences are reported rather than hidden. The
// package is a pure deterministic model and does not read telemetry, call a
// lease authority, or mutate capacity.
package catalog

import (
	"errors"
	"fmt"
	"sort"
)

// Errors returned by Reconcile. Callers can classify fail-closed input errors
// with errors.Is.
var (
	ErrInvalidConfig  = errors.New("catalog: invalid config")
	ErrInvalidSample  = errors.New("catalog: invalid sample")
	ErrInvalidLease   = errors.New("catalog: invalid lease sample")
	ErrDuplicateLease = errors.New("catalog: duplicate lease id")
)

const (
	// FormTimeSlice, FormVGPU, and FormWhole are the supported sharing forms.
	FormTimeSlice = "timeslice"
	FormVGPU      = "vgpu"
	FormWhole     = "whole"
)

const (
	StatusOK              = "ok"
	StatusStale           = "stale"
	StatusMissingDeclared = "missing_declared"
	StatusMissingMeasured = "missing_measured"
	StatusConflict        = "conflict"
)

const (
	DifferenceConflictingSample    = "conflicting_sample"
	DifferenceUUIDMismatch         = "uuid_mismatch"
	DifferencePCIMismatch          = "pci_address_mismatch"
	DifferenceOwnerMismatch        = "owner_mismatch"
	DifferenceZoneMismatch         = "zone_mismatch"
	DifferenceDuplicateUUID        = "duplicate_uuid"
	DifferenceDuplicatePCI         = "duplicate_pci"
	DifferenceStaleDeclared        = "stale_declared"
	DifferenceStaleMeasured        = "stale_measured"
	DifferenceMissingDeclared      = "missing_declared"
	DifferenceMissingMeasured      = "missing_measured"
	DifferenceMeasuredExceedsLease = "measured_exceeds_lease"
	DifferenceLeaseExceedsMeasured = "lease_exceeds_measured"
	DifferenceOrphanLease          = "orphan_lease"
)

// Config controls freshness. NowMillis and MaxAgeMillis are required.
// DeclaredMaxAgeMillis zero uses MaxAgeMillis.
type Config struct {
	NowMillis            int64
	MaxAgeMillis         int64
	DeclaredMaxAgeMillis int64
}

// Validate checks config bounds.
func (c Config) Validate() error {
	if c.NowMillis <= 0 {
		return fmt.Errorf("%w: now_millis must be positive", ErrInvalidConfig)
	}
	if c.MaxAgeMillis <= 0 {
		return fmt.Errorf("%w: max_age_millis must be positive", ErrInvalidConfig)
	}
	if c.DeclaredMaxAgeMillis < 0 {
		return fmt.Errorf("%w: declared_max_age_millis must be >= 0", ErrInvalidConfig)
	}
	return nil
}

func (c Config) declaredMaxAgeMillis() int64 {
	if c.DeclaredMaxAgeMillis == 0 {
		return c.MaxAgeMillis
	}
	return c.DeclaredMaxAgeMillis
}

// DeclaredSample is one accounting/allocator view for a card. Owner is the
// declared device authority (for example lease or dra); an empty owner keeps
// legacy compatibility. Static marks a fixed capacity declaration that has no
// sample clock; its SampledAtMillis must be zero and its freshness does not
// expire.
type DeclaredSample struct {
	Cluster         string
	Node            string
	Zone            string
	CardID          string
	UUID            string
	PCIAddress      string
	Owner           string
	Form            string
	SliceCount      int
	MemoryMiB       int64
	FreeSlices      int
	FreeMemoryMiB   int64
	SampledAtMillis int64
	Epoch           uint64
	Sequence        uint64
	Static          bool
}

// MeasuredSample is one measured/telemetry view for a card. Owner is the
// measured device authority; an empty owner keeps legacy compatibility.
type MeasuredSample struct {
	Cluster    string
	Node       string
	Zone       string
	CardID     string
	UUID       string
	PCIAddress string
	Owner      string
	Form       string
	SliceCount int
	MemoryMiB  int64
	FreeSlices int
	UsedSlices int
	// SliceKnown reports whether measured slice occupancy was observed. False
	// keeps legacy unknown slice accounting and prevents slice availability.
	SliceKnown      bool
	FreeMemoryMiB   int64
	UsedMemoryMiB   int64
	SampledAtMillis int64
	Epoch           uint64
	Sequence        uint64
}

// LeaseSample is one live lease occupancy projection for a card. The caller
// supplies only pending or active leases; terminal leases are not passed.
type LeaseSample struct {
	ID        string
	Cluster   string
	Node      string
	CardID    string
	Slices    int
	MemoryMiB int64
}

// Entry is one merged catalog card view.
type Entry struct {
	Cluster                  string   `json:"cluster"`
	Node                     string   `json:"node"`
	Zone                     string   `json:"zone,omitempty"`
	CardID                   string   `json:"card_id"`
	UUID                     string   `json:"uuid,omitempty"`
	PCIAddress               string   `json:"pci_address,omitempty"`
	Owner                    string   `json:"owner,omitempty"`
	Form                     string   `json:"form"`
	Status                   string   `json:"status"`
	DeclaredPresent          bool     `json:"declared_present"`
	MeasuredPresent          bool     `json:"measured_present"`
	DeclaredStale            bool     `json:"declared_stale"`
	MeasuredStale            bool     `json:"measured_stale"`
	Stale                    bool     `json:"stale"`
	DeclaredFreeMiB          int64    `json:"declared_free_mib"`
	MeasuredFreeMiB          int64    `json:"measured_free_mib"`
	MeasuredUsedMiB          int64    `json:"measured_used_mib"`
	GapMiB                   int64    `json:"gap_mib"`
	AvailableFreeMiB         int64    `json:"available_free_mib"`
	DeclaredFreeSlices       int      `json:"declared_free_slices"`
	MeasuredUsedSlices       int      `json:"measured_used_slices"`
	MeasuredSliceKnown       bool     `json:"measured_slice_known"`
	AvailableFreeSlices      int      `json:"available_free_slices"`
	LeaseSlices              int      `json:"lease_slices"`
	LeaseMemoryMiB           int64    `json:"lease_memory_mib"`
	LeaseMemoryDifferenceMiB int64    `json:"lease_memory_difference_mib"`
	LeaseSliceDifference     int      `json:"lease_slice_difference"`
	Conflicts                []string `json:"conflicts,omitempty"`
}

// Difference is one deterministic catalog gap or mismatch.
type Difference struct {
	Kind     string `json:"kind"`
	Cluster  string `json:"cluster"`
	Node     string `json:"node"`
	CardID   string `json:"card_id,omitempty"`
	LeaseID  string `json:"lease_id,omitempty"`
	Resource string `json:"resource,omitempty"`
	Catalog  int64  `json:"catalog,omitempty"`
	Lease    int64  `json:"lease,omitempty"`
}

// Summary aggregates deterministic snapshot counters.
type Summary struct {
	Total              int   `json:"total"`
	OK                 int   `json:"ok"`
	Stale              int   `json:"stale"`
	MissingDeclared    int   `json:"missing_declared"`
	MissingMeasured    int   `json:"missing_measured"`
	Conflicts          int   `json:"conflicts"`
	AvailableFreeMiB   int64 `json:"available_free_mib"`
	PositiveGapEntries int   `json:"positive_gap_entries"`
	SupersededDeclared int   `json:"superseded_declared"`
	SupersededMeasured int   `json:"superseded_measured"`
}

// Snapshot is one deterministic reconciled catalog result.
type Snapshot struct {
	GeneratedAtMillis int64        `json:"generated_at_millis"`
	Entries           []Entry      `json:"entries"`
	Differences       []Difference `json:"differences"`
	Summary           Summary      `json:"summary"`
}

type identityKey struct {
	cluster string
	node    string
	cardID  string
}

func validToken(label, value string, required bool) error {
	if value == "" {
		if required {
			return fmt.Errorf("%w: %s is required", ErrInvalidSample, label)
		}
		return nil
	}
	if len(value) > 256 || value[0] == ' ' || value[len(value)-1] == ' ' {
		return fmt.Errorf("%w: %s %q is too long or has surrounding whitespace", ErrInvalidSample, label, value)
	}
	for _, r := range value {
		if r < 0x21 || r > 0x7e {
			return fmt.Errorf("%w: %s must contain printable non-space ASCII characters", ErrInvalidSample, label)
		}
	}
	return nil
}

func validateForm(form string) error {
	switch form {
	case FormTimeSlice, FormVGPU, FormWhole:
		return nil
	default:
		return fmt.Errorf("%w: unknown form %q", ErrInvalidSample, form)
	}
}

func validateDeclared(sample DeclaredSample) error {
	if err := validToken("cluster", sample.Cluster, true); err != nil {
		return err
	}
	if err := validToken("node", sample.Node, true); err != nil {
		return err
	}
	if err := validToken("card id", sample.CardID, true); err != nil {
		return err
	}
	for _, pair := range []struct{ label, value string }{
		{"zone", sample.Zone}, {"uuid", sample.UUID}, {"pci address", sample.PCIAddress}, {"owner", sample.Owner},
	} {
		if err := validToken(pair.label, pair.value, false); err != nil {
			return err
		}
	}
	if err := validateForm(sample.Form); err != nil {
		return err
	}
	if sample.SliceCount < 0 || sample.FreeSlices < 0 || sample.FreeSlices > sample.SliceCount ||
		sample.MemoryMiB <= 0 || sample.FreeMemoryMiB < 0 || sample.FreeMemoryMiB > sample.MemoryMiB {
		return fmt.Errorf("%w: card %s/%s/%s has invalid declared counters", ErrInvalidSample, sample.Cluster, sample.Node, sample.CardID)
	}
	if sample.SampledAtMillis < 0 {
		return fmt.Errorf("%w: card %s/%s/%s has a negative sample timestamp", ErrInvalidSample, sample.Cluster, sample.Node, sample.CardID)
	}
	if sample.Static && sample.SampledAtMillis != 0 {
		return fmt.Errorf("%w: card %s/%s/%s static declaration must not carry a sample timestamp", ErrInvalidSample, sample.Cluster, sample.Node, sample.CardID)
	}
	return nil
}

func validateMeasured(sample MeasuredSample) error {
	if err := validToken("cluster", sample.Cluster, true); err != nil {
		return err
	}
	if err := validToken("node", sample.Node, true); err != nil {
		return err
	}
	if err := validToken("card id", sample.CardID, true); err != nil {
		return err
	}
	for _, pair := range []struct{ label, value string }{
		{"zone", sample.Zone}, {"uuid", sample.UUID}, {"pci address", sample.PCIAddress}, {"owner", sample.Owner},
	} {
		if err := validToken(pair.label, pair.value, false); err != nil {
			return err
		}
	}
	if err := validateForm(sample.Form); err != nil {
		return err
	}
	if sample.SliceCount < 0 || sample.FreeSlices < 0 || sample.UsedSlices < 0 ||
		sample.FreeSlices > sample.SliceCount || sample.UsedSlices > sample.SliceCount ||
		(!sample.SliceKnown && (sample.UsedSlices != 0 || sample.FreeSlices != 0)) ||
		(sample.SliceKnown && sample.FreeSlices != sample.SliceCount-sample.UsedSlices) {
		return fmt.Errorf("%w: card %s/%s/%s has invalid measured slices", ErrInvalidSample, sample.Cluster, sample.Node, sample.CardID)
	}
	if sample.MemoryMiB <= 0 || sample.FreeMemoryMiB < 0 || sample.UsedMemoryMiB < 0 ||
		sample.FreeMemoryMiB > sample.MemoryMiB || sample.UsedMemoryMiB > sample.MemoryMiB ||
		sample.FreeMemoryMiB+sample.UsedMemoryMiB > sample.MemoryMiB {
		return fmt.Errorf("%w: card %s/%s/%s has invalid measured memory", ErrInvalidSample, sample.Cluster, sample.Node, sample.CardID)
	}
	if sample.SampledAtMillis < 0 {
		return fmt.Errorf("%w: card %s/%s/%s has a negative sample timestamp", ErrInvalidSample, sample.Cluster, sample.Node, sample.CardID)
	}
	return nil
}

func validateLease(lease LeaseSample) error {
	if err := validToken("lease id", lease.ID, true); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidLease, err)
	}
	if err := validToken("cluster", lease.Cluster, true); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidLease, err)
	}
	if err := validToken("node", lease.Node, true); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidLease, err)
	}
	if err := validToken("card id", lease.CardID, true); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidLease, err)
	}
	if lease.Slices < 0 || lease.MemoryMiB < 0 || (lease.Slices == 0 && lease.MemoryMiB == 0) {
		return fmt.Errorf("%w: lease %q has invalid resources", ErrInvalidLease, lease.ID)
	}
	return nil
}

func declaredCanonical(sample DeclaredSample) string {
	return fmt.Sprintf("%q,%q,%q,%q,%q,%q,%q,%q,%d,%d,%d,%d,%d,%d,%d,%t",
		sample.Cluster, sample.Node, sample.Zone, sample.CardID, sample.UUID, sample.PCIAddress,
		sample.Owner, sample.Form, sample.SliceCount, sample.MemoryMiB, sample.FreeSlices,
		sample.FreeMemoryMiB, sample.SampledAtMillis, sample.Epoch, sample.Sequence, sample.Static)
}

func measuredCanonical(sample MeasuredSample) string {
	known := 0
	if sample.SliceKnown {
		known = 1
	}
	return fmt.Sprintf("%q,%q,%q,%q,%q,%q,%q,%q,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d",
		sample.Cluster, sample.Node, sample.Zone, sample.CardID, sample.UUID, sample.PCIAddress,
		sample.Owner, sample.Form, sample.SliceCount, sample.MemoryMiB, sample.FreeSlices, sample.UsedSlices,
		known, sample.FreeMemoryMiB, sample.UsedMemoryMiB, sample.SampledAtMillis, sample.Epoch, sample.Sequence, 0)
}

func betterDeclared(left, right DeclaredSample) bool {
	if left.Epoch != right.Epoch {
		return left.Epoch > right.Epoch
	}
	if left.Sequence != right.Sequence {
		return left.Sequence > right.Sequence
	}
	if left.SampledAtMillis != right.SampledAtMillis {
		return left.SampledAtMillis > right.SampledAtMillis
	}
	return declaredCanonical(left) < declaredCanonical(right)
}

func betterMeasured(left, right MeasuredSample) bool {
	if left.Epoch != right.Epoch {
		return left.Epoch > right.Epoch
	}
	if left.Sequence != right.Sequence {
		return left.Sequence > right.Sequence
	}
	if left.SampledAtMillis != right.SampledAtMillis {
		return left.SampledAtMillis > right.SampledAtMillis
	}
	return measuredCanonical(left) < measuredCanonical(right)
}

// Reconcile merges declared and measured samples and compares live leases. The
// result is deterministic: entries are sorted by cluster, node, and card id,
// and differences are sorted by their identity fields and kind. Older samples
// for the same key are superseded; conflicting equal-order samples are
// reported and make the entry fail closed with zero available capacity.
func Reconcile(config Config, declared []DeclaredSample, measured []MeasuredSample, leases []LeaseSample) (Snapshot, error) {
	if err := config.Validate(); err != nil {
		return Snapshot{}, err
	}
	declaredByKey := make(map[identityKey]DeclaredSample, len(declared))
	declaredConflict := make(map[identityKey]bool)
	supersededDeclared := 0
	for _, sample := range declared {
		if err := validateDeclared(sample); err != nil {
			return Snapshot{}, err
		}
		key := identityKey{sample.Cluster, sample.Node, sample.CardID}
		current, exists := declaredByKey[key]
		if !exists {
			declaredByKey[key] = sample
			continue
		}
		if betterDeclared(sample, current) {
			if sameRankDeclared(sample, current) && declaredCanonical(sample) != declaredCanonical(current) {
				declaredConflict[key] = true
			}
			declaredByKey[key] = sample
			supersededDeclared++
		} else {
			supersededDeclared++
			if sameRankDeclared(sample, current) && declaredCanonical(sample) != declaredCanonical(current) {
				declaredConflict[key] = true
			}
		}
	}
	measuredByKey := make(map[identityKey]MeasuredSample, len(measured))
	measuredConflict := make(map[identityKey]bool)
	supersededMeasured := 0
	for _, sample := range measured {
		if err := validateMeasured(sample); err != nil {
			return Snapshot{}, err
		}
		key := identityKey{sample.Cluster, sample.Node, sample.CardID}
		current, exists := measuredByKey[key]
		if !exists {
			measuredByKey[key] = sample
			continue
		}
		if betterMeasured(sample, current) {
			if sameRankMeasured(sample, current) && measuredCanonical(sample) != measuredCanonical(current) {
				measuredConflict[key] = true
			}
			measuredByKey[key] = sample
			supersededMeasured++
		} else {
			supersededMeasured++
			if sameRankMeasured(sample, current) && measuredCanonical(sample) != measuredCanonical(current) {
				measuredConflict[key] = true
			}
		}
	}
	leaseByKey := make(map[identityKey]int64, len(leases))
	leaseSlicesByKey := make(map[identityKey]int, len(leases))
	seenLeaseIDs := make(map[string]struct{}, len(leases))
	leasesSorted := append([]LeaseSample(nil), leases...)
	sort.Slice(leasesSorted, func(i, j int) bool { return leasesSorted[i].ID < leasesSorted[j].ID })
	for _, lease := range leasesSorted {
		if err := validateLease(lease); err != nil {
			return Snapshot{}, err
		}
		if _, duplicate := seenLeaseIDs[lease.ID]; duplicate {
			return Snapshot{}, fmt.Errorf("%w: %q", ErrDuplicateLease, lease.ID)
		}
		seenLeaseIDs[lease.ID] = struct{}{}
		key := identityKey{lease.Cluster, lease.Node, lease.CardID}
		leaseByKey[key] += lease.MemoryMiB
		leaseSlicesByKey[key] += lease.Slices
	}

	keySet := make(map[identityKey]struct{}, len(declaredByKey)+len(measuredByKey))
	for key := range declaredByKey {
		keySet[key] = struct{}{}
	}
	for key := range measuredByKey {
		keySet[key] = struct{}{}
	}
	keys := make([]identityKey, 0, len(keySet))
	for key := range keySet {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].cluster != keys[j].cluster {
			return keys[i].cluster < keys[j].cluster
		}
		if keys[i].node != keys[j].node {
			return keys[i].node < keys[j].node
		}
		return keys[i].cardID < keys[j].cardID
	})

	differences := make([]Difference, 0)
	entries := make([]Entry, 0, len(keys))
	uuidKeys := make(map[string]map[identityKey]struct{})
	pciKeys := make(map[string]map[identityKey]struct{})
	addIdentityKey := func(groups map[string]map[identityKey]struct{}, value string, key identityKey) {
		if value == "" {
			return
		}
		if groups[value] == nil {
			groups[value] = make(map[identityKey]struct{})
		}
		groups[value][key] = struct{}{}
	}
	for _, key := range keys {
		declaredSample, hasDeclared := declaredByKey[key]
		measuredSample, hasMeasured := measuredByKey[key]
		entry := Entry{
			Cluster: key.cluster, Node: key.node, CardID: key.cardID,
			DeclaredPresent: hasDeclared, MeasuredPresent: hasMeasured,
		}
		if hasDeclared {
			entry.Zone = declaredSample.Zone
			entry.UUID = declaredSample.UUID
			entry.PCIAddress = declaredSample.PCIAddress
			entry.Owner = declaredSample.Owner
			entry.Form = declaredSample.Form
			entry.DeclaredFreeMiB = declaredSample.FreeMemoryMiB
			entry.DeclaredFreeSlices = declaredSample.FreeSlices
			entry.DeclaredStale = !declaredSample.Static && !fresh(declaredSample.SampledAtMillis, config.NowMillis, config.declaredMaxAgeMillis())
		}
		if hasMeasured {
			if entry.Zone == "" {
				entry.Zone = measuredSample.Zone
			}
			if entry.UUID == "" {
				entry.UUID = measuredSample.UUID
			}
			if entry.PCIAddress == "" {
				entry.PCIAddress = measuredSample.PCIAddress
			}
			if entry.Owner == "" {
				entry.Owner = measuredSample.Owner
			}
			if entry.Form == "" {
				entry.Form = measuredSample.Form
			}
			entry.MeasuredFreeMiB = measuredSample.FreeMemoryMiB
			entry.MeasuredUsedMiB = measuredSample.UsedMemoryMiB
			entry.MeasuredUsedSlices = measuredSample.UsedSlices
			entry.MeasuredSliceKnown = measuredSample.SliceKnown
			entry.MeasuredStale = !fresh(measuredSample.SampledAtMillis, config.NowMillis, config.MaxAgeMillis)
		}
		entry.Stale = entry.DeclaredStale || entry.MeasuredStale
		conflicts := make(map[string]struct{})
		if declaredConflict[key] || measuredConflict[key] {
			conflicts[DifferenceConflictingSample] = struct{}{}
		}
		if hasDeclared && hasMeasured {
			if declaredSample.UUID != "" && measuredSample.UUID != "" && declaredSample.UUID != measuredSample.UUID {
				conflicts[DifferenceUUIDMismatch] = struct{}{}
			}
			if declaredSample.PCIAddress != "" && measuredSample.PCIAddress != "" && declaredSample.PCIAddress != measuredSample.PCIAddress {
				conflicts[DifferencePCIMismatch] = struct{}{}
			}
			if declaredSample.Owner != "" && measuredSample.Owner != "" && declaredSample.Owner != measuredSample.Owner {
				conflicts[DifferenceOwnerMismatch] = struct{}{}
			}
			if declaredSample.Zone != "" && measuredSample.Zone != "" && declaredSample.Zone != measuredSample.Zone {
				conflicts[DifferenceZoneMismatch] = struct{}{}
			}
			entry.GapMiB = declaredSample.FreeMemoryMiB - measuredSample.FreeMemoryMiB
		}
		// Index identity values from both views so a declared/measured
		// mismatch cannot hide a duplicate shared with another entry.
		if hasDeclared {
			addIdentityKey(uuidKeys, declaredSample.UUID, key)
			if declaredSample.PCIAddress != "" {
				addIdentityKey(pciKeys, key.cluster+"\x00"+key.node+"\x00"+declaredSample.PCIAddress, key)
			}
		}
		if hasMeasured {
			addIdentityKey(uuidKeys, measuredSample.UUID, key)
			if measuredSample.PCIAddress != "" {
				addIdentityKey(pciKeys, key.cluster+"\x00"+key.node+"\x00"+measuredSample.PCIAddress, key)
			}
		}
		entry.LeaseMemoryMiB = leaseByKey[key]
		entry.LeaseSlices = leaseSlicesByKey[key]
		if hasMeasured {
			entry.LeaseMemoryDifferenceMiB = measuredSample.UsedMemoryMiB - entry.LeaseMemoryMiB
			if measuredSample.SliceKnown {
				entry.LeaseSliceDifference = measuredSample.UsedSlices - entry.LeaseSlices
			}
		}
		entry.Conflicts = sortedSet(conflicts)
		entries = append(entries, entry)
	}

	// Apply cross-entry identity uniqueness conflicts and derive differences.
	entryByKey := make(map[identityKey]*Entry, len(entries))
	for i := range entries {
		entry := &entries[i]
		key := identityKey{entry.Cluster, entry.Node, entry.CardID}
		entryByKey[key] = entry
	}
	applyDuplicateConflicts := func(groups map[string]map[identityKey]struct{}, kind string) {
		for _, keysForID := range groups {
			if len(keysForID) < 2 {
				continue
			}
			for key := range keysForID {
				entry := entryByKey[key]
				entry.Conflicts = append(entry.Conflicts, kind)
				entry.Conflicts = sortedSetSlice(entry.Conflicts)
			}
		}
	}
	applyDuplicateConflicts(uuidKeys, DifferenceDuplicateUUID)
	applyDuplicateConflicts(pciKeys, DifferenceDuplicatePCI)

	for i := range entries {
		entry := &entries[i]
		key := identityKey{entry.Cluster, entry.Node, entry.CardID}
		declaredSample, hasDeclared := declaredByKey[key]
		measuredSample, hasMeasured := measuredByKey[key]
		for _, conflict := range entry.Conflicts {
			differences = append(differences, Difference{
				Kind: conflict, Cluster: entry.Cluster, Node: entry.Node, CardID: entry.CardID,
			})
		}
		if !hasDeclared {
			differences = append(differences, Difference{Kind: DifferenceMissingDeclared, Cluster: entry.Cluster, Node: entry.Node, CardID: entry.CardID})
		}
		if !hasMeasured {
			differences = append(differences, Difference{Kind: DifferenceMissingMeasured, Cluster: entry.Cluster, Node: entry.Node, CardID: entry.CardID})
		}
		if hasDeclared && entry.DeclaredStale {
			differences = append(differences, Difference{Kind: DifferenceStaleDeclared, Cluster: entry.Cluster, Node: entry.Node, CardID: entry.CardID})
		}
		if hasMeasured && entry.MeasuredStale {
			differences = append(differences, Difference{Kind: DifferenceStaleMeasured, Cluster: entry.Cluster, Node: entry.Node, CardID: entry.CardID})
		}
		switch {
		case len(entry.Conflicts) > 0:
			entry.Status = StatusConflict
		case entry.Stale:
			entry.Status = StatusStale
		case !hasDeclared:
			entry.Status = StatusMissingDeclared
		case !hasMeasured:
			entry.Status = StatusMissingMeasured
		default:
			entry.Status = StatusOK
		}
		if entry.Status == StatusOK {
			entry.AvailableFreeMiB = minInt64(declaredSample.FreeMemoryMiB, measuredSample.FreeMemoryMiB)
			if entry.AvailableFreeMiB < 0 {
				entry.AvailableFreeMiB = 0
			}
			if measuredSample.SliceKnown && measuredSample.SliceCount > 0 {
				entry.AvailableFreeSlices = minInt(declaredSample.FreeSlices, measuredSample.FreeSlices)
				if entry.AvailableFreeSlices < 0 {
					entry.AvailableFreeSlices = 0
				}
			}
		}
		// Lease differences compare the live lease projection with measured
		// occupancy whenever a measured view exists; a declared-only card has
		// no measured occupancy to compare.
		if hasMeasured {
			if entry.LeaseMemoryMiB != 0 || entry.MeasuredUsedMiB != 0 {
				if entry.MeasuredUsedMiB > entry.LeaseMemoryMiB {
					differences = append(differences, Difference{
						Kind: DifferenceMeasuredExceedsLease, Cluster: entry.Cluster, Node: entry.Node, CardID: entry.CardID,
						Resource: "memory_mib", Catalog: entry.MeasuredUsedMiB, Lease: entry.LeaseMemoryMiB,
					})
				} else if entry.MeasuredUsedMiB < entry.LeaseMemoryMiB {
					differences = append(differences, Difference{
						Kind: DifferenceLeaseExceedsMeasured, Cluster: entry.Cluster, Node: entry.Node, CardID: entry.CardID,
						Resource: "memory_mib", Catalog: entry.MeasuredUsedMiB, Lease: entry.LeaseMemoryMiB,
					})
				}
			}
			if measuredSample.SliceKnown && (entry.LeaseSlices != 0 || entry.MeasuredUsedSlices != 0) {
				if entry.MeasuredUsedSlices > entry.LeaseSlices {
					differences = append(differences, Difference{
						Kind: DifferenceMeasuredExceedsLease, Cluster: entry.Cluster, Node: entry.Node, CardID: entry.CardID,
						Resource: "slices", Catalog: int64(entry.MeasuredUsedSlices), Lease: int64(entry.LeaseSlices),
					})
				} else if entry.MeasuredUsedSlices < entry.LeaseSlices {
					differences = append(differences, Difference{
						Kind: DifferenceLeaseExceedsMeasured, Cluster: entry.Cluster, Node: entry.Node, CardID: entry.CardID,
						Resource: "slices", Catalog: int64(entry.MeasuredUsedSlices), Lease: int64(entry.LeaseSlices),
					})
				}
			}
		}
	}
	for _, lease := range leasesSorted {
		key := identityKey{lease.Cluster, lease.Node, lease.CardID}
		if _, ok := entryByKey[key]; ok {
			continue
		}
		if lease.MemoryMiB > 0 {
			differences = append(differences, Difference{
				Kind: DifferenceOrphanLease, Cluster: lease.Cluster, Node: lease.Node, CardID: lease.CardID,
				LeaseID: lease.ID, Resource: "memory_mib", Lease: lease.MemoryMiB,
			})
		}
		if lease.Slices > 0 {
			differences = append(differences, Difference{
				Kind: DifferenceOrphanLease, Cluster: lease.Cluster, Node: lease.Node, CardID: lease.CardID,
				LeaseID: lease.ID, Resource: "slices", Lease: int64(lease.Slices),
			})
		}
	}
	sort.Slice(differences, func(i, j int) bool {
		left, right := differences[i], differences[j]
		if left.Cluster != right.Cluster {
			return left.Cluster < right.Cluster
		}
		if left.Node != right.Node {
			return left.Node < right.Node
		}
		if left.CardID != right.CardID {
			return left.CardID < right.CardID
		}
		if left.Kind != right.Kind {
			return left.Kind < right.Kind
		}
		if left.Resource != right.Resource {
			return left.Resource < right.Resource
		}
		return left.LeaseID < right.LeaseID
	})
	summary := Summary{
		Total: len(entries), SupersededDeclared: supersededDeclared, SupersededMeasured: supersededMeasured,
	}
	for _, entry := range entries {
		switch entry.Status {
		case StatusOK:
			summary.OK++
		case StatusStale:
			summary.Stale++
		case StatusMissingDeclared:
			summary.MissingDeclared++
		case StatusMissingMeasured:
			summary.MissingMeasured++
		case StatusConflict:
			summary.Conflicts++
		}
		summary.AvailableFreeMiB += entry.AvailableFreeMiB
		if entry.GapMiB > 0 {
			summary.PositiveGapEntries++
		}
	}
	return Snapshot{GeneratedAtMillis: config.NowMillis, Entries: entries, Differences: differences, Summary: summary}, nil
}

func fresh(sampledAt, now, maxAge int64) bool {
	if sampledAt <= 0 || now <= 0 || sampledAt > now || maxAge <= 0 {
		return false
	}
	return now-sampledAt <= maxAge
}

func sameRankDeclared(left, right DeclaredSample) bool {
	return left.Epoch == right.Epoch && left.Sequence == right.Sequence && left.SampledAtMillis == right.SampledAtMillis
}

func sameRankMeasured(left, right MeasuredSample) bool {
	return left.Epoch == right.Epoch && left.Sequence == right.Sequence && left.SampledAtMillis == right.SampledAtMillis
}

func sortedSet(values map[string]struct{}) []string {
	out := make([]string, 0, len(values))
	for value := range values {
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

func sortedSetSlice(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		seen[value] = struct{}{}
	}
	return sortedSet(seen)
}

func minInt64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
