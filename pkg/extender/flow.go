package extender

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/notify"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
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
	maxFlowErrorBytes        = 300
	// defaultFlowTimeout applies when FlowConfig.Timeout is zero. Every flow
	// read is clamped to maxFlowTimeout so the admin response keeps
	// flowResponseMargin below adminWriteTimeout to send headers and errors.
	defaultFlowTimeout = 2 * time.Second
	flowResponseMargin = 5 * time.Second
	maxFlowTimeout     = adminWriteTimeout - flowResponseMargin
)

const (
	flowFreshnessTelemetry = iota
	flowFreshnessTopology
	flowFreshnessLeases
	flowFreshnessReservations
	flowFreshnessNotifications
)

type flowSourceFreshness struct {
	Source          string `json:"source"`
	State           string `json:"state"`
	UpdatedAtMillis int64  `json:"updated_at_millis"`
}

type flowOverview struct {
	State           string                `json:"state"`
	LastError       string                `json:"last_error,omitempty"`
	UpdatedAtMilli  int64                 `json:"updated_at_millis"`
	SourceFreshness []flowSourceFreshness `json:"source_freshness"`
	Topology        *flowTopology         `json:"topology,omitempty"`
	Cards           []flowCard            `json:"cards,omitempty"`
	Leases          []flowLease           `json:"leases,omitempty"`
	Reservations    []flowReservation     `json:"reservations,omitempty"`
	Notifications   []flowNotification    `json:"notifications,omitempty"`
	Counts          flowCounts            `json:"counts"`
	Truncated       flowTruncated         `json:"truncated"`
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
	ID           string `json:"id"`
	PodID        string `json:"pod_id,omitempty"`
	PodUID       string `json:"pod_uid,omitempty"`
	Node         string `json:"node"`
	CardID       string `json:"card_id"`
	DeviceID     string `json:"device_id,omitempty"`
	PartitionID  string `json:"partition_id,omitempty"`
	ClaimID      string `json:"claim_id,omitempty"`
	AllocationID string `json:"allocation_id,omitempty"`
	ClaimUID     string `json:"claim_uid,omitempty"`
	Source       string `json:"source,omitempty"`
	State        string `json:"state"`
	Start        int64  `json:"start_millis"`
	Activation   int64  `json:"activation_millis,omitempty"`
	End          int64  `json:"end_millis,omitempty"`
	// ScheduledStartMillis/ScheduledEndMillis and HardEndMillis carry the
	// planned window and enforceable end for operator feedback.
	ScheduledStartMillis int64 `json:"scheduled_start_millis,omitempty"`
	ScheduledEndMillis   int64 `json:"scheduled_end_millis,omitempty"`
	HardEndMillis        int64 `json:"hard_end_millis,omitempty"`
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
	ClaimName           string  `json:"claim_name,omitempty"`
	ClaimUID            string  `json:"claim_uid,omitempty"`
	PodName             string  `json:"pod_name,omitempty"`
	PodUID              string  `json:"pod_uid,omitempty"`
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

var (
	flowWindowsPathPattern = regexp.MustCompile(`(?i)\b[a-z]:[\\/][^\s"'<>|]+`)
	flowUNCPathPattern     = regexp.MustCompile(`\\\\[^\s"'<>|]+`)
	flowUnixPathPattern    = regexp.MustCompile(`(^|[\s("'=:])/[^/\s"'<>|,;)]` + `[^\s"'<>|,;)]*`)
)

func boundedFlowText(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if len(text) <= maxFlowErrorBytes {
		return text
	}
	cut := 0
	for i, r := range text {
		size := utf8.RuneLen(r)
		if size < 0 {
			size = 1
		}
		if i+size > maxFlowErrorBytes {
			break
		}
		cut = i + size
	}
	return strings.TrimSpace(text[:cut])
}

// flowPathBase keeps only the final path element so error text stays useful
// without exposing host directory names.
func flowPathBase(raw string) string {
	trimmed := strings.TrimSpace(raw)
	for len(trimmed) > 0 {
		last := trimmed[len(trimmed)-1]
		if strings.ContainsRune(".,;:)]}", rune(last)) {
			trimmed = trimmed[:len(trimmed)-1]
			continue
		}
		break
	}
	if trimmed == "" {
		return "path"
	}
	normalized := strings.ReplaceAll(trimmed, `\`, "/")
	base := path.Base(normalized)
	if base == "" || base == "." || base == "/" {
		return "path"
	}
	return base
}

// redactFlowPaths replaces known paths and any absolute path tokens with their
// basename before the caller truncates the text. Redacting first prevents a
// long path from being cut in the middle and leaking its prefix.
func redactFlowPaths(text string, paths ...string) string {
	for _, raw := range paths {
		if raw == "" {
			continue
		}
		base := flowPathBase(raw)
		for _, variant := range []string{raw, filepath.ToSlash(raw), filepath.Clean(raw), filepath.ToSlash(filepath.Clean(raw))} {
			if variant == "" || variant == "." || variant == string(filepath.Separator) {
				continue
			}
			text = strings.ReplaceAll(text, variant, base)
		}
	}
	text = flowWindowsPathPattern.ReplaceAllStringFunc(text, flowPathBase)
	text = flowUNCPathPattern.ReplaceAllStringFunc(text, flowPathBase)
	text = flowUnixPathPattern.ReplaceAllStringFunc(text, func(match string) string {
		if match == "" {
			return match
		}
		if match[0] == '/' {
			return flowPathBase(match)
		}
		return match[:1] + flowPathBase(match[1:])
	})
	return text
}

func boundedFlowError(err error) string {
	if err == nil {
		return ""
	}
	return boundedFlowText(redactFlowPaths(err.Error()))
}

func boundedFlowPathError(err error, filePath string) string {
	if err == nil {
		return ""
	}
	return boundedFlowText(redactFlowPaths(err.Error(), filePath))
}

func flowFileFreshness(filePath string) int64 {
	if filePath == "" {
		return 0
	}
	info, err := os.Stat(filePath)
	if err != nil {
		return 0
	}
	return info.ModTime().UnixMilli()
}

func flowFileFits(filePath string, maxBytes int64) error {
	info, err := os.Stat(filePath)
	if err != nil {
		return err
	}
	if info.Size() > maxBytes {
		return fmt.Errorf("file exceeds %d bytes", maxBytes)
	}
	return nil
}

func flowLeaseFreshness(lease model.Lease) int64 {
	var newest int64
	for _, value := range []int64{lease.LastActiveMillis, lease.PodBoundMillis, lease.ActivationMillis, lease.StartMillis} {
		if value > newest {
			newest = value
		}
	}
	return newest
}

// flowCardStale reports source staleness even when the gate is disabled for
// admission. A disabled gate must not make old telemetry look fresh in the
// operator view.
func flowCardStale(card model.Card, gate reconcile.Gate) bool {
	if card.Stale {
		return true
	}
	if gate.NowMillis > 0 && card.MeasuredAtMillis > gate.NowMillis {
		return true
	}
	if gate.MaxAgeMillis > 0 {
		if card.MeasuredAtMillis <= 0 || gate.NowMillis-card.MeasuredAtMillis > gate.MaxAgeMillis {
			return true
		}
	}
	if gate.DeclaredMaxAgeMillis > 0 && card.DeclaredSource != model.DeclaredSourceStaticCapacity {
		if card.DeclaredSampledAtMillis <= 0 || gate.NowMillis <= 0 ||
			card.DeclaredSampledAtMillis > gate.NowMillis ||
			gate.NowMillis-card.DeclaredSampledAtMillis > gate.DeclaredMaxAgeMillis {
			return true
		}
	}
	return false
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
		timeout = defaultFlowTimeout
	}
	if timeout > maxFlowTimeout {
		timeout = maxFlowTimeout
	}
	flowCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out := &flowOverview{State: "ok"}
	errs := make([]string, 0)
	sourceMillis := int64(0)
	noteSource := func(at int64) {
		if at > sourceMillis {
			sourceMillis = at
		}
	}
	freshness := []flowSourceFreshness{
		{Source: "telemetry", State: "disabled"},
		{Source: "topology", State: "disabled"},
		{Source: "leases", State: "disabled"},
		{Source: "reservations", State: "disabled"},
		{Source: "notifications", State: "disabled"},
	}
	setFreshness := func(index int, state string, at int64) {
		freshness[index].State = state
		freshness[index].UpdatedAtMillis = at
		noteSource(at)
	}
	if cfg.TopologyFile != "" {
		topologyAt := flowFileFreshness(cfg.TopologyFile)
		if err := flowFileFits(cfg.TopologyFile, maxFlowTopologyBytes); err != nil {
			errs = append(errs, "topology: "+boundedFlowPathError(err, cfg.TopologyFile))
			setFreshness(flowFreshnessTopology, "error", topologyAt)
		} else if spec, err := topology.LoadSpec(cfg.TopologyFile); err != nil {
			errs = append(errs, "topology: "+boundedFlowPathError(err, cfg.TopologyFile))
			setFreshness(flowFreshnessTopology, "error", topologyAt)
		} else {
			out.Topology = &flowTopology{Endpoints: append([]topology.Endpoint(nil), spec.Endpoints...), Links: append([]topology.Link(nil), spec.Links...)}
			setFreshness(flowFreshnessTopology, "ok", topologyAt)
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
	var telemetryAt int64
	for i, card := range cards {
		if i >= maxFlowCards {
			break
		}
		if card.MeasuredAtMillis > telemetryAt {
			telemetryAt = card.MeasuredAtMillis
		}
		out.Cards = append(out.Cards, flowCard{
			ID: card.ID, Node: card.Node, Form: string(card.Form), SliceCount: card.SliceCount,
			UsedSlices: card.UsedSlices, DeclaredFreeMiB: card.DeclaredFreeMiB,
			MeasuredFreeMiB: card.MeasuredFreeMiB, GapMiB: card.GapMiB(),
			MeasuredAtMillis: card.MeasuredAtMillis,
			Stale:            flowCardStale(card, gate),
		})
	}
	if len(cards) > 0 {
		setFreshness(flowFreshnessTelemetry, "ok", telemetryAt)
	}
	leaseByID := make(map[string]model.Lease)
	if cfg.Leases != nil {
		leases, err := cfg.Leases.StatusLeases(flowCtx)
		if err != nil {
			errs = append(errs, "leases: "+boundedFlowError(err))
			setFreshness(flowFreshnessLeases, "error", 0)
		} else {
			var leaseAt int64
			for _, lease := range leases {
				leaseByID[lease.ID] = lease
				if at := flowLeaseFreshness(lease); at > leaseAt {
					leaseAt = at
				}
			}
			setFreshness(flowFreshnessLeases, "ok", leaseAt)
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
					DeviceID: lease.DeviceID, PartitionID: lease.PartitionID, ClaimID: lease.ClaimID,
					AllocationID: lease.AllocationID, ClaimUID: lease.ClaimUID, Source: lease.Source, State: string(lease.State),
					Start: lease.StartMillis, Activation: lease.ActivationMillis, End: lease.EndMillis,
					ScheduledStartMillis: lease.ScheduledStartMillis, ScheduledEndMillis: lease.ScheduledEndMillis,
					HardEndMillis: lease.HardEndMillis, Slices: lease.Slices, MemoryMiB: lease.MemoryMiB,
				})
			}
		}
	}
	if cfg.ReservationFile != "" {
		reservationAt := flowFileFreshness(cfg.ReservationFile)
		if err := flowFileFits(cfg.ReservationFile, maxFlowReservationBytes); err != nil {
			errs = append(errs, "reservations: "+boundedFlowPathError(err, cfg.ReservationFile))
			setFreshness(flowFreshnessReservations, "error", reservationAt)
		} else if queue, err := reservation.NewQueue(cfg.ReservationFile); err != nil {
			errs = append(errs, "reservations: "+boundedFlowPathError(err, cfg.ReservationFile))
			setFreshness(flowFreshnessReservations, "error", reservationAt)
		} else {
			bookings := queue.Bookings()
			sort.SliceStable(bookings, func(i, j int) bool {
				gi, ti := flowReservationSortKey(bookings[i], now)
				gj, tj := flowReservationSortKey(bookings[j], now)
				if gi != gj {
					return gi < gj
				}
				if ti != tj {
					if gi == 2 {
						return ti > tj
					}
					return ti < tj
				}
				return bookings[i].RequestID < bookings[j].RequestID
			})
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
					State:           booking.State, LeaseID: booking.LeaseID,
					ClaimName: booking.ClaimName, ClaimUID: booking.ClaimUID,
					PodName: booking.PodName, PodUID: booking.PodUID, Score: booking.Score,
				})
			}
			setFreshness(flowFreshnessReservations, "ok", reservationAt)
		}
	}
	if cfg.NotificationFile != "" {
		notificationAt := flowFileFreshness(cfg.NotificationFile)
		if err := flowFileFits(cfg.NotificationFile, maxFlowNotificationBytes); err != nil {
			errs = append(errs, "notifications: "+boundedFlowPathError(err, cfg.NotificationFile))
			setFreshness(flowFreshnessNotifications, "error", notificationAt)
		} else if outbox, err := notify.NewOutbox(cfg.NotificationFile, nil); err != nil {
			errs = append(errs, "notifications: "+boundedFlowPathError(err, cfg.NotificationFile))
			setFreshness(flowFreshnessNotifications, "error", notificationAt)
		} else {
			messages := outbox.Messages()
			sort.SliceStable(messages, func(i, j int) bool {
				if messages[i].CreatedAtMillis != messages[j].CreatedAtMillis {
					return messages[i].CreatedAtMillis > messages[j].CreatedAtMillis
				}
				return messages[i].ID > messages[j].ID
			})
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
					LastError: boundedFlowText(redactFlowPaths(msg.LastError)),
				})
			}
			setFreshness(flowFreshnessNotifications, "ok", notificationAt)
		}
	}
	if len(errs) > 0 {
		out.State = "degraded"
		out.LastError = boundedFlowText(strings.Join(errs, "; "))
	}
	out.SourceFreshness = freshness
	// UpdatedAtMilli is the newest source modification/telemetry timestamp,
	// never the request time. A stale controller therefore appears stale even
	// while the console keeps polling.
	out.UpdatedAtMilli = sourceMillis
	return out
}

func flowReservationSortKey(booking reservation.Booking, now int64) (group int, time int64) {
	switch booking.State {
	case "active", "held":
		return 0, booking.StartMillis
	case "planned":
		return 1, booking.StartMillis
	default:
		return 2, booking.StartMillis
	}
}
