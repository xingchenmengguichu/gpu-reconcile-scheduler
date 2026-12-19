package extender

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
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

const (
	maxFlowTopologyBytes     = 1 << 20
	maxFlowReservationBytes  = 4 << 20
	maxFlowNotificationBytes = 4 << 20
	maxFlowCards             = 256
	maxFlowLeases            = 256
	maxFlowReservations      = 256
	maxFlowNotifications     = 100
)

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
	Truncated      flowTruncated      `json:"truncated"`
}

type flowCounts struct {
	Cards         int `json:"cards"`
	Leases        int `json:"leases"`
	ActiveLeases  int `json:"active_leases"`
	Reservations  int `json:"reservations"`
	Notifications int `json:"notifications"`
}

type flowTruncated struct {
	Cards         bool `json:"cards,omitempty"`
	Leases        bool `json:"leases,omitempty"`
	Reservations  bool `json:"reservations,omitempty"`
	Notifications bool `json:"notifications,omitempty"`
}

type flowTopology struct {
	Endpoints []topology.Endpoint `json:"endpoints"`
	Links     []topology.Link     `json:"links"`
}

type flowCard struct {
	ID               string `json:"id"`
	Node             string `json:"node"`
	Form             string `json:"form"`
	SliceCount       int    `json:"slice_count"`
	UsedSlices       int    `json:"used_slices"`
	DeclaredFreeMiB  int64  `json:"declared_free_mib"`
	MeasuredFreeMiB  int64  `json:"measured_free_mib"`
	GapMiB           int64  `json:"gap_mib"`
	MeasuredAtMillis int64  `json:"measured_at_millis,omitempty"`
	Stale            bool   `json:"stale"`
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
	LastError       string `json:"last_error,omitempty"`
}

func boundedFlowText(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if len(text) > 300 {
		text = text[:300]
	}
	return text
}

func boundedFlowError(err error) string {
	if err == nil {
		return ""
	}
	return boundedFlowText(err.Error())
}

func boundedFlowPathError(err error, path string) string {
	text := boundedFlowError(err)
	if path != "" {
		text = strings.ReplaceAll(text, path, filepath.Base(path))
		text = strings.ReplaceAll(text, filepath.ToSlash(path), filepath.Base(path))
	}
	return text
}

func flowFileFits(path string, maxBytes int64) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.Size() > maxBytes {
		return fmt.Errorf("file exceeds %d bytes", maxBytes)
	}
	return nil
}

func flowLeasePriority(state model.LeaseState) int {
	switch state {
	case model.LeaseActive:
		return 0
	case model.LeasePending:
		return 1
	case model.LeaseReleased:
		return 2
	case model.LeaseExpired:
		return 3
	case model.LeaseFailed:
		return 4
	default:
		return 5
	}
}

func flowLiveWait(booking reservation.Booking, leases map[string]model.Lease, now int64) int64 {
	earliest := booking.CreatedAtMillis + booking.RequestedLeadMillis
	switch booking.State {
	case "active", "completed", "cancelled":
		if lease, ok := leases[booking.LeaseID]; ok {
			started := lease.ActivationMillis
			if started <= 0 {
				started = lease.StartMillis
			}
			if started > 0 && earliest > 0 && started >= earliest {
				return started - earliest
			}
		}
		return booking.ScheduledWaitMillis
	default:
		if earliest <= 0 {
			return booking.ScheduledWaitMillis
		}
		if now <= earliest {
			return 0
		}
		return now - earliest
	}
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
		if err := flowFileFits(cfg.TopologyFile, maxFlowTopologyBytes); err != nil {
			errs = append(errs, "topology: "+boundedFlowPathError(err, cfg.TopologyFile))
		} else if spec, err := topology.LoadSpec(cfg.TopologyFile); err != nil {
			errs = append(errs, "topology: "+boundedFlowPathError(err, cfg.TopologyFile))
		} else {
			out.Topology = &flowTopology{Endpoints: append([]topology.Endpoint(nil), spec.Endpoints...), Links: append([]topology.Link(nil), spec.Links...)}
		}
	}
	if len(cards) == 0 {
		cards = cfg.Cards
	}
	gate := h.standardGate()
	gate.NowMillis = now
	out.Counts.Cards = len(cards)
	if len(cards) > maxFlowCards {
		out.Truncated.Cards = true
	}
	for i, card := range cards {
		if i >= maxFlowCards {
			break
		}
		out.Cards = append(out.Cards, flowCard{
			ID: card.ID, Node: card.Node, Form: string(card.Form), SliceCount: card.SliceCount,
			UsedSlices: card.UsedSlices, DeclaredFreeMiB: card.DeclaredFreeMiB,
			MeasuredFreeMiB: card.MeasuredFreeMiB, GapMiB: card.GapMiB(),
			MeasuredAtMillis: card.MeasuredAtMillis,
			Stale:            cardStaleForGate(card, gate),
		})
	}
	leaseByID := make(map[string]model.Lease)
	if cfg.Leases != nil {
		leases, err := cfg.Leases.StatusLeases(flowCtx)
		if err != nil {
			errs = append(errs, "leases: "+boundedFlowError(err))
		} else {
			for _, lease := range leases {
				leaseByID[lease.ID] = lease
			}
			sort.Slice(leases, func(i, j int) bool {
				pi, pj := flowLeasePriority(leases[i].State), flowLeasePriority(leases[j].State)
				if pi != pj {
					return pi < pj
				}
				if leases[i].StartMillis != leases[j].StartMillis {
					return leases[i].StartMillis > leases[j].StartMillis
				}
				return leases[i].ID < leases[j].ID
			})
			out.Counts.Leases = len(leases)
			for _, lease := range leases {
				if lease.State == model.LeaseActive {
					out.Counts.ActiveLeases++
				}
			}
			if len(leases) > maxFlowLeases {
				out.Truncated.Leases = true
			}
			for i, lease := range leases {
				if i >= maxFlowLeases {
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
			}
		}
	}
	if cfg.ReservationFile != "" {
		if err := flowFileFits(cfg.ReservationFile, maxFlowReservationBytes); err != nil {
			errs = append(errs, "reservations: "+boundedFlowPathError(err, cfg.ReservationFile))
		} else if queue, err := reservation.NewQueue(cfg.ReservationFile); err != nil {
			errs = append(errs, "reservations: "+boundedFlowPathError(err, cfg.ReservationFile))
		} else {
			bookings := queue.Bookings()
			out.Counts.Reservations = len(bookings)
			if len(bookings) > maxFlowReservations {
				out.Truncated.Reservations = true
			}
			for i, booking := range bookings {
				if i >= maxFlowReservations {
					break
				}
				out.Reservations = append(out.Reservations, flowReservation{
					RequestID: booking.RequestID, PodID: booking.Pod.ID,
					Node: booking.Placement.Node, CardID: booking.Placement.CardID,
					DeviceID: booking.DeviceID, PartitionID: booking.PartitionID,
					StartMillis: booking.StartMillis, EndMillis: booking.EndMillis,
					WaitMillis:          flowLiveWait(booking, leaseByID, now),
					RequestedLeadMillis: booking.RequestedLeadMillis,
					ScheduledWaitMillis: booking.ScheduledWaitMillis, IdleGapMillis: booking.IdleGapMillis,
					HoldStartMillis: booking.HoldStartMillis,
					State:           booking.State, LeaseID: booking.LeaseID, Score: booking.Score,
				})
			}
		}
	}
	if cfg.NotificationFile != "" {
		if err := flowFileFits(cfg.NotificationFile, maxFlowNotificationBytes); err != nil {
			errs = append(errs, "notifications: "+boundedFlowPathError(err, cfg.NotificationFile))
		} else if outbox, err := notify.NewOutbox(cfg.NotificationFile, nil); err != nil {
			errs = append(errs, "notifications: "+boundedFlowPathError(err, cfg.NotificationFile))
		} else {
			messages := outbox.Messages()
			out.Counts.Notifications = len(messages)
			if len(messages) > maxFlowNotifications {
				out.Truncated.Notifications = true
			}
			for i, msg := range messages {
				if i >= maxFlowNotifications {
					break
				}
				out.Notifications = append(out.Notifications, flowNotification{
					ID: msg.ID, Kind: msg.Kind, State: msg.State, Attempts: msg.Attempts,
					CreatedAtMillis: msg.CreatedAtMillis, SentAtMillis: msg.SentAtMillis,
					LastError: boundedFlowText(msg.LastError),
				})
			}
		}
	}
	if len(errs) > 0 {
		out.State = "degraded"
		out.LastError = boundedFlowText(strings.Join(errs, "; "))
	}
	return out
}
