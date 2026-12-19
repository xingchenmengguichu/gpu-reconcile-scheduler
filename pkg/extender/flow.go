package extender

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/notify"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reservation"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/topology"
)

// FlowLeaseReader is the read-only lease snapshot source used by the console.
// pkg/admission/client.Client.StatusLeases satisfies it.
type FlowLeaseReader interface {
	StatusLeases(ctx context.Context) ([]model.Lease, error)
}

// FlowConfig wires optional read-only scheduling-flow sources into the console.
// A nil FlowConfig leaves the overview unchanged. Sources are read with a short
// timeout and errors are rendered as degraded status; they never block config.
type FlowConfig struct {
	Leases           FlowLeaseReader
	ReservationFile  string
	NotificationFile string
	TopologyFile     string
	Timeout          time.Duration
	// Cards optionally provides a read-only card inventory when no extender
	// telemetry snapshot is configured (used by isolated flow tests).
	Cards []model.Card
}

type flowOverview struct {
	State          string             `json:"state"`
	LastError      string             `json:"last_error,omitempty"`
	UpdatedAtMilli int64              `json:"updated_at_millis"`
	Topology       *flowTopology      `json:"topology,omitempty"`
	Cards          []flowCard         `json:"cards,omitempty"`
	Leases         []flowLease        `json:"leases,omitempty"`
	Reservations   []flowReservation  `json:"reservations,omitempty"`
	Notifications  []flowNotification `json:"notifications,omitempty"`
	Counts         flowCounts         `json:"counts"`
}

type flowCounts struct {
	Cards         int `json:"cards"`
	Leases        int `json:"leases"`
	ActiveLeases  int `json:"active_leases"`
	Reservations  int `json:"reservations"`
	Notifications int `json:"notifications"`
}

type flowTopology struct {
	Endpoints []topology.Endpoint `json:"endpoints"`
	Links     []topology.Link     `json:"links"`
}

type flowCard struct {
	ID              string `json:"id"`
	Node            string `json:"node"`
	Form            string `json:"form"`
	SliceCount      int    `json:"slice_count"`
	UsedSlices      int    `json:"used_slices"`
	DeclaredFreeMiB int64  `json:"declared_free_mib"`
	MeasuredFreeMiB int64  `json:"measured_free_mib"`
	GapMiB          int64  `json:"gap_mib"`
	Stale           bool   `json:"stale"`
}

type flowLease struct {
	ID          string `json:"id"`
	PodID       string `json:"pod_id,omitempty"`
	PodUID      string `json:"pod_uid,omitempty"`
	Node        string `json:"node"`
	CardID      string `json:"card_id"`
	DeviceID    string `json:"device_id,omitempty"`
	PartitionID string `json:"partition_id,omitempty"`
	Source      string `json:"source,omitempty"`
	State       string `json:"state"`
	Start       int64  `json:"start_millis"`
	Activation  int64  `json:"activation_millis,omitempty"`
	End         int64  `json:"end_millis,omitempty"`
	// ScheduledStartMillis and ScheduledEndMillis are the requested reservation
	// window for leases created by the reservation controller.
	ScheduledStartMillis int64 `json:"scheduled_start_millis,omitempty"`
	ScheduledEndMillis   int64 `json:"scheduled_end_millis,omitempty"`
	Slices               int   `json:"slices"`
	MemoryMiB            int64 `json:"memory_mib"`
}

type flowReservation struct {
	RequestID           string  `json:"request_id"`
	PodID               string  `json:"pod_id"`
	Node                string  `json:"node,omitempty"`
	CardID              string  `json:"card_id,omitempty"`
	DeviceID            string  `json:"device_id,omitempty"`
	PartitionID         string  `json:"partition_id,omitempty"`
	StartMillis         int64   `json:"start_millis"`
	EndMillis           int64   `json:"end_millis"`
	WaitMillis          int64   `json:"wait_millis"`
	RequestedLeadMillis int64   `json:"requested_lead_millis"`
	ScheduledWaitMillis int64   `json:"scheduled_wait_millis"`
	IdleGapMillis       int64   `json:"idle_gap_millis"`
	HoldStartMillis     int64   `json:"hold_start_millis"`
	State               string  `json:"state"`
	LeaseID             string  `json:"lease_id,omitempty"`
	Score               float64 `json:"score"`
}

type flowNotification struct {
	ID              string `json:"id"`
	Kind            string `json:"kind"`
	State           string `json:"state"`
	Attempts        int    `json:"attempts,omitempty"`
	CreatedAtMillis int64  `json:"created_at_millis,omitempty"`
	SentAtMillis    int64  `json:"sent_at_millis,omitempty"`
}

func boundedFlowError(err error) string {
	if err == nil {
		return ""
	}
	text := strings.Join(strings.Fields(err.Error()), " ")
	if len(text) > 300 {
		text = text[:300]
	}
	return text
}

func (h *Handler) flowOverview(ctx context.Context, cards []model.Card, now int64) *flowOverview {
	if h == nil || h.flow == nil {
		return nil
	}
	cfg := h.flow
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	flowCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out := &flowOverview{State: "ok", UpdatedAtMilli: now}
	errs := make([]string, 0)
	if cfg.TopologyFile != "" {
		spec, err := topology.LoadSpec(cfg.TopologyFile)
		if err != nil {
			errs = append(errs, "topology: "+boundedFlowError(err))
		} else {
			out.Topology = &flowTopology{Endpoints: append([]topology.Endpoint(nil), spec.Endpoints...), Links: append([]topology.Link(nil), spec.Links...)}
		}
	}
	if len(cards) == 0 {
		cards = cfg.Cards
	}
	for _, card := range cards {
		if len(out.Cards) >= 256 {
			break
		}
		out.Cards = append(out.Cards, flowCard{
			ID: card.ID, Node: card.Node, Form: string(card.Form), SliceCount: card.SliceCount,
			UsedSlices: card.UsedSlices, DeclaredFreeMiB: card.DeclaredFreeMiB,
			MeasuredFreeMiB: card.MeasuredFreeMiB, GapMiB: card.GapMiB(), Stale: card.Stale,
		})
	}
	if cfg.Leases != nil {
		leases, err := cfg.Leases.StatusLeases(flowCtx)
		if err != nil {
			errs = append(errs, "leases: "+boundedFlowError(err))
		} else {
			sort.Slice(leases, func(i, j int) bool { return leases[i].ID < leases[j].ID })
			for _, lease := range leases {
				if len(out.Leases) >= 256 {
					break
				}
				out.Leases = append(out.Leases, flowLease{
					ID: lease.ID, PodID: lease.PodID, PodUID: lease.PodUID,
					Node: lease.Placement.Node, CardID: lease.Placement.CardID,
					DeviceID: lease.DeviceID, PartitionID: lease.PartitionID, Source: lease.Source, State: string(lease.State),
					Start: lease.StartMillis, Activation: lease.ActivationMillis, End: lease.EndMillis,
					ScheduledStartMillis: lease.ScheduledStartMillis, ScheduledEndMillis: lease.ScheduledEndMillis,
					Slices: lease.Slices, MemoryMiB: lease.MemoryMiB,
				})
				if lease.State == model.LeaseActive {
					out.Counts.ActiveLeases++
				}
			}
		}
	}
	if cfg.ReservationFile != "" {
		queue, err := reservation.NewQueue(cfg.ReservationFile)
		if err != nil {
			errs = append(errs, "reservations: "+boundedFlowError(err))
		} else {
			for _, booking := range queue.Bookings() {
				if len(out.Reservations) >= 256 {
					break
				}
				out.Reservations = append(out.Reservations, flowReservation{
					RequestID: booking.RequestID, PodID: booking.Pod.ID,
					Node: booking.Placement.Node, CardID: booking.Placement.CardID,
					DeviceID: booking.DeviceID, PartitionID: booking.PartitionID,
					StartMillis: booking.StartMillis, EndMillis: booking.EndMillis,
					WaitMillis: booking.WaitMillis, RequestedLeadMillis: booking.RequestedLeadMillis,
					ScheduledWaitMillis: booking.ScheduledWaitMillis, IdleGapMillis: booking.IdleGapMillis,
					HoldStartMillis: booking.HoldStartMillis,
					State:           booking.State, LeaseID: booking.LeaseID, Score: booking.Score,
				})
			}
		}
	}
	if cfg.NotificationFile != "" {
		outbox, err := notify.NewOutbox(cfg.NotificationFile, nil)
		if err != nil {
			errs = append(errs, "notifications: "+boundedFlowError(err))
		} else {
			for _, msg := range outbox.Messages() {
				if len(out.Notifications) >= 100 {
					break
				}
				out.Notifications = append(out.Notifications, flowNotification{
					ID: msg.ID, Kind: msg.Kind, State: msg.State, Attempts: msg.Attempts,
					CreatedAtMillis: msg.CreatedAtMillis, SentAtMillis: msg.SentAtMillis,
				})
			}
		}
	}
	out.Counts.Cards = len(out.Cards)
	out.Counts.Leases = len(out.Leases)
	out.Counts.Reservations = len(out.Reservations)
	out.Counts.Notifications = len(out.Notifications)
	if len(errs) > 0 {
		out.State = "degraded"
		out.LastError = boundedFlowError(fmt.Errorf("%s", strings.Join(errs, "; ")))
	}
	return out
}
