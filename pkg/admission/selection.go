package admission

import (
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/cardownership"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/placement"
)

// SelectionRequest is the POST /reserve-selection request body. The caller
// supplies the Pod request and the deterministic claim and allocation identity
// but never a node, card, device, or telemetry sample. Admission selects a
// feasible card and exact device with the trusted sources under its writer
// lock and returns the resulting pending lease.
type SelectionRequest struct {
	Pod          protocol.Pod `json:"pod"`
	ClaimID      string       `json:"claim_id"`
	AllocationID string       `json:"allocation_id"`
	RequestID    string       `json:"request_id,omitempty"`
	Source       string       `json:"source,omitempty"`
	// Zone optionally restricts selection to cards whose node maps to this
	// availability zone in the configured node-zone catalog. Empty keeps all
	// feasible cards eligible.
	Zone                 string `json:"zone,omitempty"`
	ScheduledStartMillis int64  `json:"scheduled_start_millis,omitempty"`
	ScheduledEndMillis   int64  `json:"scheduled_end_millis,omitempty"`
	HardEndMillis        int64  `json:"hard_end_millis,omitempty"`
}

// ReserveSelectionRequest is the alternative name for SelectionRequest used by
// callers that name the endpoint after the create kind.
type ReserveSelectionRequest = SelectionRequest

func (h *Handler) reserveSelection(w http.ResponseWriter, r *http.Request) {
	method := "reserve-selection"
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req SelectionRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	identity := identityFrom(r)
	now := h.now()
	if status, message := h.decisionClockError(now); status != 0 {
		writeError(w, status, message)
		return
	}
	if err := validatePod(req.Pod); err != nil {
		h.rejectSelection(now, identity, req, err.Error())
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := validateRequestID(req.RequestID); err != nil {
		h.rejectSelection(now, identity, req, err.Error())
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	for _, field := range []struct{ name, value string }{
		{"claim_id", req.ClaimID}, {"allocation_id", req.AllocationID}, {"source", req.Source}, {"zone", req.Zone},
	} {
		if err := validateOptionalToken(field.name, field.value); err != nil {
			h.rejectSelection(now, identity, req, err.Error())
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	for _, required := range []struct{ name, value string }{
		{"claim_id", req.ClaimID}, {"allocation_id", req.AllocationID}, {"source", req.Source},
	} {
		if required.value == "" {
			message := required.name + " is required"
			h.rejectSelection(now, identity, req, message)
			writeError(w, http.StatusBadRequest, message)
			return
		}
	}
	// Replays must remain possible after the original scheduled window passed;
	// the strict "not in the past" check runs at commit time for new creates.
	if !lease.ValidLeaseWindow(0, req.ScheduledStartMillis, req.ScheduledEndMillis) {
		message := "invalid scheduled_start_millis/scheduled_end_millis window"
		h.rejectSelection(now, identity, req, message)
		writeError(w, http.StatusBadRequest, message)
		return
	}
	if !lease.ValidHardEnd(0, req.ScheduledStartMillis, req.ScheduledEndMillis, req.HardEndMillis) {
		message := "invalid hard_end_millis"
		h.rejectSelection(now, identity, req, message)
		writeError(w, http.StatusBadRequest, message)
		return
	}
	if identity.Name != "" && !identity.allowsTenant(req.Pod.Tenant) {
		message := fmt.Sprintf("caller %q is not allowed to admit tenant %q", identity.Name, req.Pod.Tenant)
		h.rejectSelection(now, identity, req, message)
		writeError(w, http.StatusForbidden, message)
		return
	}
	store, ok := h.store.(SelectionStore)
	if !ok {
		message := "admission: store does not support atomic selection"
		h.rejectSelection(now, identity, req, message)
		writeError(w, http.StatusServiceUnavailable, message)
		return
	}
	pod := toPod(req.Pod)
	opts := lease.SelectionOptions{
		CreateOptions: lease.CreateOptions{
			RequestID: req.RequestID, Caller: identity.Name, Admin: identity.Admin, Now: h.now,
			ClaimID: req.ClaimID, AllocationID: req.AllocationID, Source: req.Source,
			ScheduledStartMillis: req.ScheduledStartMillis, ScheduledEndMillis: req.ScheduledEndMillis,
			HardEndMillis: req.HardEndMillis,
		},
		SelectAt: func(leases []model.Lease, commitNow int64) (lease.Selection, error) {
			return h.selectPlacementAt(commitNow, pod, leases, identity, req.Zone)
		},
	}
	created, replayed, err := store.ReserveSelectionWithOptions(pod, now, opts)
	if err != nil {
		h.rejectSelection(now, identity, req, err.Error())
		h.writeLeaseError(w, method, err)
		return
	}
	if created.ID == "" {
		message := "invalid create request: lease manager returned an empty lease"
		h.rejectSelection(now, identity, req, message)
		writeError(w, http.StatusBadRequest, message)
		return
	}
	outcome := "ok"
	if replayed {
		outcome = "replay"
	}
	h.recordAudit(AuditEvent{
		AtMillis: now, Kind: method, Outcome: outcome, Method: method,
		Caller: identity.Name, RequestID: created.RequestID, PodID: created.PodID,
		CardID: created.Placement.CardID, Node: created.Placement.Node,
		LeaseID: created.ID, State: string(created.State),
	})
	writeJSON(w, http.StatusOK, LeaseResponse{Lease: toLeaseView(created), Replayed: replayed})
}

func (h *Handler) rejectSelection(now int64, identity callerIdentity, req SelectionRequest, reason string) {
	h.recordAudit(AuditEvent{
		AtMillis: now, Kind: "reject", Outcome: "error", Method: "reserve-selection",
		Caller: identity.Name, RequestID: req.RequestID, PodID: req.Pod.ID, Reason: reason,
	})
}

// selectPlacementAt selects one card and exact device inside the store writer
// lock. It reads the trusted card and device sources at the commit clock,
// enforces ownership and the per-card live-lease limit, and delegates gate,
// feasibility, exact-device availability, and deterministic scoring to
// placement.Planner.
func (h *Handler) selectPlacementAt(commitNow int64, pod model.Pod, leases []model.Lease, identity callerIdentity, zone string) (lease.Selection, error) {
	if h.cards == nil {
		return lease.Selection{}, &requestError{status: http.StatusServiceUnavailable, message: "selection: trusted card source is unavailable"}
	}
	if h.devices == nil {
		return lease.Selection{}, &requestError{status: http.StatusServiceUnavailable, message: "selection: trusted device inventory is unavailable; exact device selection requires a device source"}
	}
	cards, err := h.cards.Cards(commitNow)
	if err != nil {
		return lease.Selection{}, &requestError{status: http.StatusServiceUnavailable, message: "selection: card source: " + err.Error()}
	}
	if len(cards) == 0 {
		return lease.Selection{}, &requestError{status: http.StatusNotFound, message: "selection: no cards are available"}
	}
	bindings, err := h.devices.Devices(commitNow)
	if err != nil {
		return lease.Selection{}, &requestError{status: http.StatusServiceUnavailable, message: "selection: device inventory: " + err.Error()}
	}
	if err := ValidateDeviceBindings(bindings); err != nil {
		return lease.Selection{}, &requestError{status: http.StatusServiceUnavailable, message: "selection: " + err.Error()}
	}
	if len(bindings) == 0 {
		return lease.Selection{}, &requestError{status: http.StatusConflict, message: "selection: no exact device is published"}
	}
	candidates := make([]model.Card, 0, len(cards))
	for _, card := range cards {
		if err := validateSelectionCard(card); err != nil {
			continue
		}
		candidates = append(candidates, card)
	}
	if len(candidates) == 0 {
		return lease.Selection{}, &requestError{status: http.StatusConflict, message: "selection: the card source has no valid cards"}
	}
	if zone != "" {
		if len(h.nodeZones) == 0 {
			return lease.Selection{}, &requestError{status: http.StatusBadRequest, message: "selection: zone filtering is not configured"}
		}
		zoned := make([]model.Card, 0, len(candidates))
		for _, card := range candidates {
			if h.nodeZones[card.Node] == zone {
				zoned = append(zoned, card)
			}
		}
		if len(zoned) == 0 {
			return lease.Selection{}, &requestError{
				status:  http.StatusConflict,
				message: fmt.Sprintf("selection: no card is available in zone %q", zone),
			}
		}
		candidates = zoned
	}
	if h.ownership != nil {
		owner := cardownership.CardOwnerLease
		if identity.Owner != "" {
			owner = cardownership.CardOwner(identity.Owner)
		}
		owned := make([]model.Card, 0, len(candidates))
		for _, card := range candidates {
			if h.ownership.Check(card, owner) == nil {
				owned = append(owned, card)
			}
		}
		if len(owned) == 0 {
			return lease.Selection{}, &requestError{
				status:  http.StatusConflict,
				message: fmt.Sprintf("%s: no card is owned by %q with matching identity", ErrorCodeCardOwnership, owner),
				code:    ErrorCodeCardOwnership,
			}
		}
		candidates = owned
	}
	limit := h.maxLiveLeasesPerCard
	if limit <= 0 {
		limit = 1
	}
	free := make([]model.Card, 0, len(candidates))
	for _, card := range candidates {
		if countLiveLeasesOnCard(leases, card.ID) >= limit {
			continue
		}
		free = append(free, card)
	}
	if len(free) == 0 {
		return lease.Selection{}, &requestError{
			status:  http.StatusConflict,
			message: fmt.Sprintf("%s: every feasible card already has %d live lease(s)", ErrorCodeCardOccupied, limit),
			code:    ErrorCodeCardOccupied,
		}
	}
	placementDevices := make([]placement.Device, 0, len(bindings))
	for _, binding := range bindings {
		placementDevices = append(placementDevices, placement.Device{
			PoolID: binding.PoolID, DeviceID: binding.DeviceID, PartitionID: binding.PartitionID,
			CardID: binding.CardID, CapacitySlices: binding.Slices, CapacityMemoryMiB: binding.MemoryMiB,
			Healthy: true,
		})
	}
	gate := h.gate
	gate.NowMillis = commitNow
	planner := placement.Planner{Gate: gate, Checker: h.checker}
	plan, err := planner.Decide(commitNow, pod, free, leases, placementDevices)
	if err != nil {
		return lease.Selection{}, &requestError{status: http.StatusConflict, message: selectionFailureMessage(err, plan.Rejected)}
	}
	if plan.Placement.CardID == "" || plan.DeviceID == "" {
		return lease.Selection{}, &requestError{status: http.StatusServiceUnavailable, message: "selection: planner returned no exact device"}
	}
	card, ok := findCardByID(free, plan.Placement.CardID)
	if !ok {
		return lease.Selection{}, &requestError{status: http.StatusServiceUnavailable, message: "selection: planner returned an unknown card"}
	}
	deviceID, err := model.DeviceIdentity(plan.PoolID, plan.DeviceID)
	if err != nil {
		return lease.Selection{}, &requestError{status: http.StatusServiceUnavailable, message: "selection: " + err.Error()}
	}
	return lease.Selection{
		Placement:   plan.Placement,
		Card:        card,
		DeviceID:    deviceID,
		PartitionID: plan.PartitionID,
	}, nil
}

func findCardByID(cards []model.Card, cardID string) (model.Card, bool) {
	for _, card := range cards {
		if card.ID == cardID {
			return card, true
		}
	}
	return model.Card{}, false
}

func validateSelectionCard(card model.Card) error {
	if card.ID == "" {
		return fmt.Errorf("card has no id")
	}
	if card.Node == "" {
		return fmt.Errorf("card %q has no node", card.ID)
	}
	switch card.Form {
	case "", model.FormTimeSlice, model.FormVGPU, model.FormWhole:
	default:
		return fmt.Errorf("card %q has unknown form %q", card.ID, card.Form)
	}
	if card.SliceCount < 0 || card.MemoryMiB < 0 || card.UsedSlices < 0 || card.UsedSlices > card.SliceCount {
		return fmt.Errorf("card %q has invalid capacity or slice counts", card.ID)
	}
	if card.MeasuredUsedSlices < 0 || card.MeasuredUsedSlices > card.SliceCount ||
		(!card.MeasuredSliceKnown && card.MeasuredUsedSlices != 0) {
		return fmt.Errorf("card %q has invalid measured slice counts", card.ID)
	}
	if card.DeclaredFreeMiB < 0 || card.MeasuredFreeMiB < 0 || card.MeasuredUsedMiB < 0 ||
		card.MeasuredAtMillis < 0 || card.DeclaredSampledAtMillis < 0 {
		return fmt.Errorf("card %q has negative memory or timestamp values", card.ID)
	}
	if card.DeclaredFreeMiB > card.MemoryMiB || !model.ValidMemorySplit(card.MemoryMiB, card.MeasuredFreeMiB, card.MeasuredUsedMiB) {
		return fmt.Errorf("card %q has an inconsistent memory view", card.ID)
	}
	if card.SensitiveUsedMiB < 0 || card.SensitiveUsedMiB > card.MeasuredUsedMiB || card.SensitiveUsedMiB > card.MemoryMiB {
		return fmt.Errorf("card %q has an invalid sensitive used value", card.ID)
	}
	if err := model.ValidateCardIdentity(card); err != nil {
		return err
	}
	return model.ValidateCardDeclared(card)
}

func selectionFailureMessage(err error, rejected map[string]string) string {
	ids := make([]string, 0, len(rejected))
	for id := range rejected {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	parts := make([]string, 0, len(ids))
	for _, id := range ids {
		parts = append(parts, id+": "+rejected[id])
		if len(parts) == 4 {
			break
		}
	}
	if len(parts) == 0 {
		return "selection: " + err.Error()
	}
	return "selection: " + err.Error() + " (" + strings.Join(parts, ", ") + ")"
}
