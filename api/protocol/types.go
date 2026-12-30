// Package protocol defines the request and response types shared by the
// HTTP extender and the kube-scheduler plugin. The types are intentionally
// small and stable.
package protocol

// Card is the wire representation of a GPU card.
type Card struct {
	ID   string `json:"id"`
	Node string `json:"node"`
	// UUID and PCIAddress are optional stable device identities. Omitempty
	// keeps legacy payloads byte-compatible when they are not set.
	UUID       string `json:"uuid,omitempty"`
	PCIAddress string `json:"pci_address,omitempty"`
	Form       string `json:"form"`
	SliceCount int    `json:"slice_count"`
	UsedSlices int    `json:"used_slices"`
	// MeasuredUsedSlices and MeasuredSliceKnown optionally carry measured
	// channel slice occupancy. Omitempty keeps legacy payloads byte-compatible
	// when the fields were not reported.
	MeasuredUsedSlices int   `json:"measured_used_slices,omitempty"`
	MeasuredSliceKnown bool  `json:"measured_slice_known,omitempty"`
	MemoryMiB          int64 `json:"memory_mib"`
	DeclaredFreeMiB    int64 `json:"declared_free_mib"`
	// DeclaredSampledAtMillis optionally timestamps the declared view in Unix
	// milliseconds. Zero or absent is the legacy state and is never synthesized
	// from MeasuredAtMillis.
	DeclaredSampledAtMillis int64 `json:"declared_sampled_at_millis,omitempty"`
	// DeclaredSource identifies the declared channel provenance: "static-capacity"
	// for an explicit fixed declaration or "allocator" for sampled allocator
	// state. Empty keeps legacy callers compatible. AllocatorID, AllocatorEpoch,
	// and AllocatorSequence are required for the allocator source.
	DeclaredSource    string `json:"declared_source,omitempty"`
	AllocatorID       string `json:"allocator_id,omitempty"`
	AllocatorEpoch    int64  `json:"allocator_epoch,omitempty"`
	AllocatorSequence int64  `json:"allocator_sequence,omitempty"`
	MeasuredFreeMiB   int64  `json:"measured_free_mib"`
	MeasuredUsedMiB   int64  `json:"measured_used_mib"`
	SensitiveUsedMiB  int64  `json:"sensitive_used_mib,omitempty"`
	MeasuredAtMillis  int64  `json:"measured_at_millis"`
	Stale             bool   `json:"stale"`
}

// Pod is the wire representation of a scheduling request.
type Pod struct {
	ID             string `json:"id"`
	PodUID         string `json:"pod_uid,omitempty"`
	Slices         int    `json:"slices"`
	MemoryMiB      int64  `json:"memory_mib"`
	DurationMillis int64  `json:"duration_millis,omitempty"`
	DeadlineMillis int64  `json:"deadline_ms"`
	Priority       int    `json:"priority,omitempty"`
	// PrioritySet distinguishes an explicit priority 0 from an omitted field.
	// The legacy payload treated both as "unspecified".
	PrioritySet bool   `json:"priority_set,omitempty"`
	Tenant      string `json:"tenant"`
	Sensitive   bool   `json:"sensitive"`
}

// FilterRequest is the extender filter payload.
type FilterRequest struct {
	Pod   Pod    `json:"pod"`
	Cards []Card `json:"cards"`
}

// FilterResponse is the extender filter result.
type FilterResponse struct {
	Cards  []string `json:"cards"`
	Reason string   `json:"reason,omitempty"`
}

// CardScore is one card's score.
type CardScore struct {
	CardID string  `json:"card_id"`
	Score  float64 `json:"score"`
}

// PrioritizeRequest is the extender prioritize payload.
type PrioritizeRequest struct {
	Pod   Pod    `json:"pod"`
	Cards []Card `json:"cards"`
}

// PrioritizeResponse is the extender prioritize result.
type PrioritizeResponse struct {
	Scores []CardScore `json:"scores"`
}

// Victim is one preemption candidate.
type Victim struct {
	LeaseID     string  `json:"lease_id,omitempty"`
	PodID       string  `json:"pod_id"`
	CardID      string  `json:"card_id"`
	Priority    int     `json:"priority"`
	RestartCost float64 `json:"restart_cost"`
	MemoryMiB   int64   `json:"memory_mib,omitempty"`
	Slices      int     `json:"slices,omitempty"`
}

// PreemptRequest is the extender preempt payload. Pod and Card are optional;
// when both are empty the service only orders the supplied victims.
type PreemptRequest struct {
	Pod     Pod      `json:"pod,omitempty"`
	Card    Card     `json:"card,omitempty"`
	Victims []Victim `json:"victims"`
}

// PreemptResponse is the extender preempt result. Order holds lease IDs for a
// full request and pod IDs for the legacy sort-only request.
type PreemptResponse struct {
	Order    []string `json:"order"`
	Feasible bool     `json:"feasible"`
	Reason   string   `json:"reason,omitempty"`
}
