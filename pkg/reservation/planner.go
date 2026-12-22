// Package reservation plans future GPU start windows from reconciliation,
// feasibility, scoring, topology constraints, live leases, and locked
// commitments. A plan is an estimate until a caller creates a pending lease in
// the hold window; it does not reserve capacity by itself.
package reservation

import (
	"errors"
	"fmt"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/placement"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scheduling"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/topology"
)

var (
	ErrInvalidRequest = errors.New("reservation: invalid request")
	ErrNoCapacity     = errors.New("reservation: no capacity within the search horizon")
)

// Toleration is a transport-neutral Pod toleration copied into the workload
// spec created by the cluster runtime. The controller converts it to the
// Kubernetes type at the API boundary.
type Toleration struct {
	Key      string `json:"key,omitempty"`
	Operator string `json:"operator,omitempty"`
	Value    string `json:"value,omitempty"`
	Effect   string `json:"effect,omitempty"`
}

// Request is one queued reservation request. DurationMillis must be positive.
// Contact is optional user-supplied notification data and is never logged by
// this package.
type Request struct {
	ID                  string
	Pod                 model.Pod
	EarliestStartMillis int64
	DurationMillis      int64
	Contact             string
	TopologyConstraint  topology.Constraint
	// Workload execution fields used when the controller creates a managed
	// ResourceClaim and Pod at hold/start time. ClaimName/PodName optionally
	// bind a user-created Pod to the preallocated claim.
	Namespace   string
	ClaimName   string
	PodName     string
	PodImage    string
	PodCommand  []string
	Tolerations []Toleration
}

// Commitment is already locked occupancy not represented by a live lease (for
// example a held future window). Interval is half-open [StartMillis, EndMillis).
type Commitment struct {
	ID          string
	CardID      string
	DeviceID    string
	PartitionID string
	StartMillis int64
	EndMillis   int64
	Slices      int
	MemoryMiB   int64
}

// Booking is the earliest feasible planned window for a request. StartMillis and
// EndMillis form the half-open execution window [StartMillis, EndMillis);
// HoldStartMillis begins the capacity hold. State is "planned"; a controller
// changes it to "held" or "active" after creating a pending/active lease.
// WaitMillis is the scheduling wait beyond any requested lead time;
// RequestedLeadMillis and ScheduledWaitMillis are kept separately.
type Booking struct {
	RequestID           string
	Pod                 model.Pod
	Placement           model.Placement
	PoolID              string
	DeviceID            string
	PartitionID         string
	StartMillis         int64
	EndMillis           int64
	WaitMillis          int64
	RequestedLeadMillis int64
	ScheduledWaitMillis int64
	IdleGapMillis       int64
	HoldStartMillis     int64
	Score               float64
	State               string
	LeaseID             string
	Contact             string
	CreatedAtMillis     int64
	// Bound workload identity populated by the runtime controller.
	Namespace   string
	PodImage    string
	PodCommand  []string
	Tolerations []Toleration
	ClaimName   string
	ClaimUID    string
	PodName     string
	PodUID      string
}

// Options configures one planner pass. Policy, when set, is the shared
// placement policy (including optional topology link weights); otherwise the
// base Scorer is wrapped into a legacy-compatible policy.
type Options struct {
	NowMillis           int64
	HoldBeforeMillis    int64
	SearchHorizonMillis int64
	Gate                reconcile.Gate
	Checker             feasibility.Checker
	Scorer              scoring.Scorer
	Policy              *scheduling.Policy
	Topology            *topology.Topology
	TopologyPeers       []string
	LinkWeights         topology.Weights
	LinkWeight          float64
	Inventory           []model.Card
	Leases              []model.Lease
	Commitments         []Commitment
	Devices             []placement.Device
	DisableBackfill     bool
	// RespectHoldIntervals requires each planned window to fit across the full
	// hold and execution interval. Default false preserves legacy planning.
	RespectHoldIntervals bool
	// StrictHardEnd keeps active leases blocking past HardEndMillis until
	// terminal evidence. Default false preserves the legacy projection.
	StrictHardEnd bool
}

// Plan delegates to the shared placement time-window kernel and maps its
// result back to reservation records. Keeping one kernel prevents immediate
// scheduling and reservation from drifting on gate, margin, scoring, topology,
// or device identity rules.
func Plan(requests []Request, opts Options) ([]Booking, []error) {
	policy := scheduling.Policy{Base: opts.Scorer}
	if opts.Policy != nil {
		policy = *opts.Policy
	}
	winRequests := make([]placement.WindowRequest, 0, len(requests))
	contacts := make(map[string]string, len(requests))
	workloads := make(map[string]Request, len(requests))
	for _, req := range requests {
		winRequests = append(winRequests, placement.WindowRequest{
			ID: req.ID, Pod: req.Pod, EarliestStartMillis: req.EarliestStartMillis,
			DurationMillis: req.DurationMillis, Constraint: req.TopologyConstraint,
		})
		contacts[req.ID] = req.Contact
		workloads[req.ID] = req
	}
	winCommitments := make([]placement.WindowCommitment, 0, len(opts.Commitments))
	for _, c := range opts.Commitments {
		winCommitments = append(winCommitments, placement.WindowCommitment{
			ID: c.ID, CardID: c.CardID, DeviceID: c.DeviceID, PartitionID: c.PartitionID,
			StartMillis: c.StartMillis, EndMillis: c.EndMillis, Slices: c.Slices, MemoryMiB: c.MemoryMiB,
		})
	}
	winBookings, winErrs := placement.PlanWindows(winRequests, placement.WindowOptions{
		NowMillis: opts.NowMillis, HoldBeforeMillis: opts.HoldBeforeMillis,
		SearchHorizonMillis: opts.SearchHorizonMillis,
		Gate:                opts.Gate, Checker: opts.Checker, Policy: policy,
		Topology: opts.Topology, Peers: opts.TopologyPeers,
		LinkWeights: opts.LinkWeights, LinkWeight: opts.LinkWeight,
		Inventory: opts.Inventory, Leases: opts.Leases, Commitments: winCommitments, Devices: opts.Devices,
		DisableBackfill:      opts.DisableBackfill,
		RespectHoldIntervals: opts.RespectHoldIntervals,
		StrictHardEnd:        opts.StrictHardEnd,
	})
	bookings := make([]Booking, 0, len(winBookings))
	for _, b := range winBookings {
		workload := workloads[b.RequestID]
		bookings = append(bookings, Booking{
			RequestID: b.RequestID, Pod: b.Pod, Placement: b.Placement,
			PoolID: b.PoolID, DeviceID: b.DeviceID, PartitionID: b.PartitionID,
			StartMillis: b.StartMillis, EndMillis: b.EndMillis,
			WaitMillis: b.WaitMillis, RequestedLeadMillis: b.RequestedLeadMillis,
			ScheduledWaitMillis: b.ScheduledWaitMillis, IdleGapMillis: b.IdleGapMillis,
			HoldStartMillis: b.HoldStartMillis, Score: b.Score,
			State: "planned", Contact: contacts[b.RequestID], CreatedAtMillis: opts.NowMillis,
			Namespace: workload.Namespace, ClaimName: workload.ClaimName, PodName: workload.PodName,
			PodImage:    workload.PodImage,
			PodCommand:  append([]string(nil), workload.PodCommand...),
			Tolerations: append([]Toleration(nil), workload.Tolerations...),
		})
	}
	errs := make([]error, 0, len(winErrs))
	for _, err := range winErrs {
		if errors.Is(err, placement.ErrInvalidWindow) {
			errs = append(errs, fmt.Errorf("%w: %v", ErrInvalidRequest, err))
		} else if errors.Is(err, placement.ErrNoWindow) {
			errs = append(errs, fmt.Errorf("%w: %v", ErrNoCapacity, err))
		} else {
			errs = append(errs, err)
		}
	}
	return bookings, errs
}
