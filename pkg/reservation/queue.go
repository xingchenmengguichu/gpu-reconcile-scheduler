package reservation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/filelock"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/fsutil"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// EventKind describes a reservation lifecycle change for notification and
// operator feedback. Reason is a bounded machine-readable string and must not
// contain contact data or credentials.
type EventKind string

const (
	EventPlanned   EventKind = "reservation_planned"
	EventChanged   EventKind = "reservation_changed"
	EventHoldOK    EventKind = "reservation_hold_succeeded"
	EventHoldFail  EventKind = "reservation_hold_failed"
	EventCancelled EventKind = "reservation_cancelled"
	EventCompleted EventKind = "reservation_completed"
	EventRejected  EventKind = "reservation_rejected"
)

// Event is emitted by Queue.Replan/HoldDue/Cancel.
type Event struct {
	Kind      EventKind
	RequestID string
	Booking   Booking
	AtMillis  int64
	Reason    string
}

// LeaseClient is the admission reserve surface used to turn a due plan into a
// pending lease.
type LeaseClient interface {
	Reserve(ctx context.Context, req admission.AdmitRequest) (admission.LeaseResponse, error)
}

// LeaseReleaser is the admission unreserve surface used to cancel a held
// reservation without leaking its pending lease.
type LeaseReleaser interface {
	UnreserveWithRequestID(ctx context.Context, leaseID, requestID string) (admission.LeaseResponse, error)
}

// HoldOutcome is the identity committed by a hold acquirer. The default
// acquirer only creates an admission lease; a DRA runtime also creates and
// binds the exact ResourceClaim and returns its names/UIDs.
type HoldOutcome struct {
	LeaseID    string
	LeaseState string
	ClaimName  string
	ClaimUID   string
	PodName    string
}

// HoldAcquirer acquires the locked capacity for one due booking. It must be
// idempotent by booking identity because the controller retries after crashes.
type HoldAcquirer func(context.Context, Booking) (HoldOutcome, error)

// Queue stores reservation requests and current bookings in an optional local
// JSON file. It is single-host state, not a multi-replica queue.
type Queue struct {
	mu       sync.Mutex
	path     string
	requests []Request
	bookings map[string]Booking
	order    []string
}

type queueFile struct {
	Requests []Request `json:"requests"`
	Bookings []Booking `json:"bookings"`
}

// NewQueue loads path when it exists. Unknown JSON fields are rejected so a
// typo cannot silently drop reservations.
func NewQueue(path string) (*Queue, error) {
	q := &Queue{path: path, bookings: make(map[string]Booking)}
	if path == "" {
		return q, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return q, nil
		}
		return nil, fmt.Errorf("reservation: read queue: %w", err)
	}
	var file queueFile
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&file); err != nil {
		return nil, fmt.Errorf("reservation: decode queue: %w", err)
	}
	seen := make(map[string]struct{}, len(file.Requests))
	for _, req := range file.Requests {
		if req.ID == "" {
			return nil, errors.New("reservation: queue has a request without id")
		}
		if _, duplicate := seen[req.ID]; duplicate {
			return nil, fmt.Errorf("reservation: duplicate request %q", req.ID)
		}
		seen[req.ID] = struct{}{}
		q.requests = append(q.requests, req)
	}
	for _, booking := range file.Bookings {
		if booking.RequestID == "" {
			return nil, errors.New("reservation: queue has a booking without request id")
		}
		q.bookings[booking.RequestID] = booking
		q.order = append(q.order, booking.RequestID)
	}
	return q, nil
}

// AddRequest appends a new request and persists the queue.
func (q *Queue) AddRequest(req Request) error {
	if req.ID == "" || req.Pod.ID == "" {
		return fmt.Errorf("%w: request and pod ids are required", ErrInvalidRequest)
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, existing := range q.requests {
		if existing.ID == req.ID {
			return fmt.Errorf("%w: duplicate request %q", ErrInvalidRequest, req.ID)
		}
	}
	if existing, ok := q.bookings[req.ID]; ok && existing.RequestID != "" {
		return fmt.Errorf("%w: duplicate request %q", ErrInvalidRequest, req.ID)
	}
	q.requests = append(q.requests, req)
	if err := q.saveLocked(); err != nil {
		q.requests = q.requests[:len(q.requests)-1]
		return err
	}
	return nil
}

// Requests returns a copy of queued requests.
func (q *Queue) Requests() []Request {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]Request(nil), q.requests...)
}

// Bookings returns bookings sorted by planned start then request id.
func (q *Queue) Bookings() []Booking {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make([]Booking, 0, len(q.bookings))
	for _, booking := range q.bookings {
		out = append(out, booking)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].StartMillis != out[j].StartMillis {
			return out[i].StartMillis < out[j].StartMillis
		}
		return out[i].RequestID < out[j].RequestID
	})
	return out
}

// Replan recomputes estimates for requests without a held/active/terminal
// booking; terminal history is preserved for operator feedback. Held/active
// bookings without a matching live lease are passed as locked commitments,
// while those whose lease is already present in opts.Leases are skipped so
// live occupancy is not counted twice.
func (q *Queue) Replan(opts Options) ([]Booking, []Event) {
	bookings, events, _ := q.ReplanSafe(opts)
	return bookings, events
}

// ReplanSafe is Replan with persistence errors returned to the caller. The
// in-memory booking map is updated before saving, so a save failure returns an
// error while the process keeps the new plan until the queue is reloaded.
func (q *Queue) ReplanSafe(opts Options) ([]Booking, []Event, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	heldCommitments := make([]Commitment, 0, len(q.bookings))
	for _, booking := range q.bookings {
		if booking.State == "held" || booking.State == "active" {
			if bookingHasLiveLease(booking, opts.Leases) {
				continue
			}
			commitmentStart := booking.HoldStartMillis
			if commitmentStart <= 0 || commitmentStart > booking.StartMillis {
				commitmentStart = booking.StartMillis
			}
			heldCommitments = append(heldCommitments, Commitment{
				ID: "held:" + booking.RequestID, CardID: booking.Placement.CardID,
				DeviceID: booking.DeviceID, PartitionID: booking.PartitionID,
				StartMillis: commitmentStart, EndMillis: booking.EndMillis,
				Slices: booking.Pod.Slices, MemoryMiB: booking.Pod.MemoryMiB,
			})
		}
	}
	planOpts := opts
	planOpts.Commitments = append(planOpts.Commitments, heldCommitments...)
	pendingRequests := make([]Request, 0, len(q.requests))
	for _, req := range q.requests {
		booking, exists := q.bookings[req.ID]
		if exists && booking.State != "planned" {
			continue
		}
		pendingRequests = append(pendingRequests, req)
	}
	bookings, planErrs := Plan(pendingRequests, planOpts)
	next := make(map[string]Booking, len(bookings)+len(q.bookings))
	for id, booking := range q.bookings {
		// Preserve terminal history for operator feedback; Replan only
		// recomputes planned bookings.
		if booking.State != "planned" {
			next[id] = booking
		}
	}
	events := make([]Event, 0)
	for _, booking := range bookings {
		if _, held := next[booking.RequestID]; held {
			continue
		}
		old, existed := q.bookings[booking.RequestID]
		if !existed {
			events = append(events, Event{Kind: EventPlanned, RequestID: booking.RequestID, Booking: booking, AtMillis: opts.NowMillis})
		} else if old.StartMillis != booking.StartMillis || old.EndMillis != booking.EndMillis ||
			old.Placement != booking.Placement || old.DeviceID != booking.DeviceID || old.PartitionID != booking.PartitionID {
			events = append(events, Event{Kind: EventChanged, RequestID: booking.RequestID, Booking: booking, AtMillis: opts.NowMillis, Reason: "replanned"})
		}
		next[booking.RequestID] = booking
	}
	for _, err := range planErrs {
		id := failedRequestID(err)
		if id == "" {
			continue
		}
		old, existed := q.bookings[id]
		if existed {
			delete(next, id)
		} else {
			old = Booking{RequestID: id}
		}
		events = append(events, Event{Kind: EventRejected, RequestID: id, Booking: old, AtMillis: opts.NowMillis, Reason: boundedReason(err)})
	}
	q.bookings = next
	q.order = make([]string, 0, len(next))
	for id := range next {
		q.order = append(q.order, id)
	}
	sort.Strings(q.order)
	if err := q.saveLocked(); err != nil {
		return nil, events, err
	}
	return q.bookingsListLocked(), events, nil
}

// HoldDue creates a pending admission lease for every planned booking whose
// hold window has started. Admission is authoritative: a failed hold leaves
// the booking planned and emits EventHoldFail so the caller can replan and
// notify. Held/active/terminal bookings are skipped.
func (q *Queue) HoldDue(ctx context.Context, nowMillis int64, client LeaseClient) []Event {
	events, _ := q.HoldDueSafe(ctx, nowMillis, client)
	return events
}

// HoldDueSafe is HoldDue with persistence errors returned to the caller.
func (q *Queue) HoldDueSafe(ctx context.Context, nowMillis int64, client LeaseClient) ([]Event, error) {
	if client == nil {
		return nil, nil
	}
	return q.HoldDueWith(ctx, nowMillis, func(ctx context.Context, booking Booking) (HoldOutcome, error) {
		resp, err := client.Reserve(ctx, holdAdmitRequest(booking))
		if err != nil {
			return HoldOutcome{}, err
		}
		return HoldOutcome{LeaseID: resp.Lease.ID, LeaseState: resp.Lease.State}, nil
	})
}

// HoldDueWith creates pending capacity for every due planned booking
// (HoldStartMillis <= nowMillis) using an injected acquirer. Each due booking
// is attempted even if an earlier hold fails; a failed hold emits EventHoldFail
// and leaves the booking planned, while an accepted pending/active lease ID
// records the held/active state and any claim/Pod identities in one save. A
// DRA runtime uses it to reserve the lease, create the exact ResourceClaim, and
// bind the claim UID as one persisted transition.
func (q *Queue) HoldDueWith(ctx context.Context, nowMillis int64, acquire HoldAcquirer) ([]Event, error) {
	if acquire == nil {
		return nil, nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	ids := append([]string(nil), q.order...)
	sort.Strings(ids)
	events := make([]Event, 0)
	for _, id := range ids {
		booking, ok := q.bookings[id]
		if !ok || booking.State != "planned" || booking.HoldStartMillis > nowMillis {
			continue
		}
		outcome, err := acquire(ctx, booking)
		if err != nil {
			events = append(events, Event{Kind: EventHoldFail, RequestID: booking.RequestID, Booking: booking, AtMillis: nowMillis, Reason: boundedReason(err)})
			continue
		}
		if outcome.LeaseID == "" ||
			(outcome.LeaseState != string(model.LeasePending) && outcome.LeaseState != string(model.LeaseActive)) {
			events = append(events, Event{Kind: EventHoldFail, RequestID: booking.RequestID, Booking: booking, AtMillis: nowMillis, Reason: "invalid_lease_response"})
			continue
		}
		booking.State = "held"
		if outcome.LeaseState == string(model.LeaseActive) {
			booking.State = "active"
		}
		booking.LeaseID = outcome.LeaseID
		if outcome.ClaimName != "" {
			booking.ClaimName = outcome.ClaimName
		}
		if outcome.ClaimUID != "" {
			booking.ClaimUID = outcome.ClaimUID
		}
		if outcome.PodName != "" {
			booking.PodName = outcome.PodName
		}
		q.bookings[id] = booking
		events = append(events, Event{Kind: EventHoldOK, RequestID: booking.RequestID, Booking: booking, AtMillis: nowMillis})
	}
	if len(events) > 0 {
		if err := q.saveLocked(); err != nil {
			return events, err
		}
	}
	return events, nil
}

func holdAdmitRequest(booking Booking) admission.AdmitRequest {
	deviceID := booking.DeviceID
	if booking.PoolID != "" && booking.DeviceID != "" {
		deviceID = booking.PoolID + "/" + booking.DeviceID
	}
	return admission.AdmitRequest{
		Pod: protocol.Pod{
			ID: booking.Pod.ID, PodUID: booking.Pod.PodUID, Slices: booking.Pod.Slices,
			MemoryMiB: booking.Pod.MemoryMiB, DurationMillis: booking.EndMillis - booking.StartMillis,
			DeadlineMillis: booking.Pod.DeadlineMillis, Priority: booking.Pod.Priority,
			Tenant: booking.Pod.Tenant, Sensitive: booking.Pod.Sensitive,
		},
		Node: booking.Placement.Node, CardID: booking.Placement.CardID,
		DeviceID: deviceID, PartitionID: booking.PartitionID, Source: "reservation",
		ClaimID: reservationClaimID(booking), AllocationID: booking.RequestID,
		ScheduledStartMillis: booking.StartMillis, ScheduledEndMillis: booking.EndMillis,
		RequestID: holdRequestID(booking.RequestID, booking.StartMillis),
	}
}

func reservationClaimID(booking Booking) string {
	namespace := booking.Namespace
	if namespace == "" {
		namespace = "default"
	}
	claimName := booking.ClaimName
	if claimName == "" {
		claimName = DefaultReservationClaimName(booking.RequestID)
	}
	return namespace + "/" + claimName
}

// DefaultReservationClaimName derives the deterministic ResourceClaim name for
// a reservation request.
func DefaultReservationClaimName(requestID string) string {
	sum := sha256.Sum256([]byte("reservation-claim:" + requestID))
	return "gpu-res-" + hex.EncodeToString(sum[:6])
}

// AdoptLease reconnects a planned booking to a live admission lease created
// before a controller crash. It is only valid when the lease carries the same
// allocation/request identity; the caller should then bind or adopt the
// deterministic claim and Pod through the runtime.
func (q *Queue) AdoptLease(requestID string, lease model.Lease) (bool, error) {
	if requestID == "" || lease.ID == "" {
		return false, fmt.Errorf("reservation: adopt requires request and lease id")
	}
	if lease.AllocationID != "" && lease.AllocationID != requestID {
		return false, fmt.Errorf("reservation: lease %s allocation %q does not match request %q", lease.ID, lease.AllocationID, requestID)
	}
	if lease.State != model.LeasePending && lease.State != model.LeaseActive {
		return false, fmt.Errorf("reservation: lease %s is %s, not live", lease.ID, lease.State)
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	booking, ok := q.bookings[requestID]
	if !ok {
		var request *Request
		for i := range q.requests {
			if q.requests[i].ID == requestID {
				request = &q.requests[i]
				break
			}
		}
		if request == nil {
			return false, nil
		}
		start, end := lease.ScheduledStartMillis, lease.ScheduledEndMillis
		if start <= 0 {
			start = lease.StartMillis
		}
		if end <= 0 {
			end = start + request.Pod.DurationMillis
		}
		booking = Booking{
			RequestID: requestID, Pod: request.Pod,
			Placement:   model.Placement{Node: lease.Placement.Node, CardID: lease.Placement.CardID},
			StartMillis: start, EndMillis: end, HoldStartMillis: lease.StartMillis,
			CreatedAtMillis: lease.StartMillis, Contact: request.Contact,
			Namespace: request.Namespace, ClaimName: request.ClaimName, PodName: request.PodName,
			PodImage:    request.PodImage,
			PodCommand:  append([]string(nil), request.PodCommand...),
			Tolerations: append([]Toleration(nil), request.Tolerations...),
		}
		if start > 0 && request.EarliestStartMillis > 0 {
			booking.RequestedLeadMillis = max(start-request.EarliestStartMillis, 0)
			booking.ScheduledWaitMillis = booking.RequestedLeadMillis
		}
	}
	if booking.LeaseID != "" && booking.LeaseID != lease.ID {
		return false, fmt.Errorf("reservation: booking %q already references lease %s", requestID, booking.LeaseID)
	}
	if booking.State == "completed" || booking.State == "cancelled" || booking.State == "failed" {
		return false, fmt.Errorf("reservation: booking %q is terminal (%s)", requestID, booking.State)
	}
	changed := false
	if booking.LeaseID != lease.ID {
		booking.LeaseID = lease.ID
		changed = true
	}
	if booking.PoolID == "" || booking.DeviceID == "" {
		if pool, device, parsed := model.ParseDeviceIdentity(lease.DeviceID); parsed && pool != "" && device != "" {
			booking.PoolID = pool
			booking.DeviceID = device
			changed = true
		}
	}
	if lease.PartitionID != "" && booking.PartitionID == "" {
		booking.PartitionID = lease.PartitionID
		changed = true
	}
	if lease.ClaimID != "" {
		namespace, claimName := splitClaimID(lease.ClaimID)
		if namespace != "" && booking.Namespace == "" {
			booking.Namespace = namespace
			changed = true
		}
		if claimName != "" && booking.ClaimName != claimName {
			booking.ClaimName = claimName
			changed = true
		}
	}
	if booking.ClaimName == "" {
		booking.ClaimName = DefaultReservationClaimName(requestID)
		changed = true
	}
	if booking.PodName == "" {
		booking.PodName = booking.ClaimName + "-pod"
		changed = true
	}
	if lease.ClaimUID != "" && booking.ClaimUID != lease.ClaimUID {
		booking.ClaimUID = lease.ClaimUID
		changed = true
	}
	if lease.PodUID != "" && booking.PodUID != lease.PodUID {
		booking.PodUID = lease.PodUID
		changed = true
	}
	targetState := "held"
	if lease.State == model.LeaseActive {
		targetState = "active"
	}
	if booking.State != targetState {
		booking.State = targetState
		changed = true
	}
	if !changed {
		return false, nil
	}
	q.bookings[requestID] = booking
	if err := q.saveLocked(); err != nil {
		return false, err
	}
	return true, nil
}

func splitClaimID(claimID string) (namespace, name string) {
	parts := strings.SplitN(claimID, "/", 2)
	if len(parts) != 2 {
		return "", claimID
	}
	return parts[0], parts[1]
}

// RecordHoldOutcome persists the lease/claim identities returned by a hold
// acquirer. It is idempotent and used by crash recovery to finish a binding
// that was interrupted before the queue save.
func (q *Queue) RecordHoldOutcome(requestID string, outcome HoldOutcome) (bool, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	booking, ok := q.bookings[requestID]
	if !ok {
		return false, nil
	}
	if booking.State == "completed" || booking.State == "cancelled" || booking.State == "failed" {
		return false, nil
	}
	changed := false
	if outcome.LeaseID != "" && booking.LeaseID != outcome.LeaseID {
		if booking.LeaseID != "" {
			return false, fmt.Errorf("reservation: booking %q already references lease %s", requestID, booking.LeaseID)
		}
		booking.LeaseID = outcome.LeaseID
		changed = true
	}
	if outcome.ClaimName != "" && booking.ClaimName != outcome.ClaimName {
		if booking.ClaimName != "" {
			return false, fmt.Errorf("reservation: booking %q already references claim %s", requestID, booking.ClaimName)
		}
		booking.ClaimName = outcome.ClaimName
		changed = true
	}
	if outcome.ClaimUID != "" && booking.ClaimUID != outcome.ClaimUID {
		if booking.ClaimUID != "" {
			return false, fmt.Errorf("reservation: booking %q already references claim UID %s", requestID, booking.ClaimUID)
		}
		booking.ClaimUID = outcome.ClaimUID
		changed = true
	}
	if outcome.PodName != "" && booking.PodName != outcome.PodName {
		if booking.PodName != "" {
			return false, fmt.Errorf("reservation: booking %q already references pod %s", requestID, booking.PodName)
		}
		booking.PodName = outcome.PodName
		changed = true
	}
	target := booking.State
	if booking.State == "planned" {
		target = "held"
		if outcome.LeaseState == string(model.LeaseActive) {
			target = "active"
		}
	}
	if target != booking.State {
		booking.State = target
		changed = true
	}
	if !changed {
		return false, nil
	}
	q.bookings[requestID] = booking
	if err := q.saveLocked(); err != nil {
		return false, err
	}
	return true, nil
}

// ResetToPlanned clears runtime bindings after a safe pre-activation cleanup
// and returns the booking to planning. It clears LeaseID, ClaimName, ClaimUID,
// PodName, and PodUID but not terminal bookings. The caller must already have
// removed the Pod/claim and unreserved any pending lease; this method cannot
// verify that no live resource remains.
func (q *Queue) ResetToPlanned(requestID string) (bool, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	booking, ok := q.bookings[requestID]
	if !ok || booking.State == "completed" || booking.State == "cancelled" || booking.State == "failed" {
		return false, nil
	}
	booking.State = "planned"
	booking.LeaseID = ""
	booking.ClaimName = ""
	booking.ClaimUID = ""
	booking.PodName = ""
	booking.PodUID = ""
	q.bookings[requestID] = booking
	if err := q.saveLocked(); err != nil {
		return false, err
	}
	return true, nil
}

// UpdatePodBinding records the UID of a Pod created at the scheduled start.
func (q *Queue) UpdatePodBinding(requestID, podUID string) (bool, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	booking, ok := q.bookings[requestID]
	if !ok {
		return false, nil
	}
	if booking.PodUID == podUID {
		return false, nil
	}
	booking.PodUID = podUID
	q.bookings[requestID] = booking
	if err := q.saveLocked(); err != nil {
		return false, err
	}
	return true, nil
}

// HoldDueAndReplan runs HoldDue and, when any hold fails, immediately replans
// the remaining planned bookings with replanOpts so a conflict or stale
// capacity snapshot is reflected without waiting for the next controller tick.
// Hold failures and the resulting replan events are returned together.
func (q *Queue) HoldDueAndReplan(ctx context.Context, nowMillis int64, client LeaseClient, replanOpts Options) ([]Event, error) {
	events, err := q.HoldDueSafe(ctx, nowMillis, client)
	if err != nil {
		return events, err
	}
	failed := false
	for _, event := range events {
		if event.Kind == EventHoldFail {
			failed = true
			break
		}
	}
	if !failed {
		return events, nil
	}
	if replanOpts.NowMillis < nowMillis {
		replanOpts.NowMillis = nowMillis
	}
	_, replanEvents, err := q.ReplanSafe(replanOpts)
	return append(events, replanEvents...), err
}

// SetState updates the lifecycle label of an existing booking (for example
// "active" or "completed" after the admission lease transition is confirmed).
func (q *Queue) SetState(requestID, state string) bool {
	ok, _ := q.SetStateSafe(requestID, state)
	return ok
}

// SetStateSafe is SetState with persistence errors returned to the caller.
// Setting state to "completed" or "cancelled" also removes the request from
// the pending request list.
func (q *Queue) SetStateSafe(requestID, state string) (bool, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	booking, ok := q.bookings[requestID]
	if !ok || state == "" {
		return false, nil
	}
	booking.State = state
	q.bookings[requestID] = booking
	if state == "completed" || state == "cancelled" {
		for i, req := range q.requests {
			if req.ID == requestID {
				q.requests = append(q.requests[:i], q.requests[i+1:]...)
				break
			}
		}
	}
	if err := q.saveLocked(); err != nil {
		return false, err
	}
	return true, nil
}

// Cancel marks a booking canceled and removes pending requests from the queue.
// It refuses an active booking but does not unreserve a held lease and ignores
// persistence errors; callers that must release capacity or observe save
// failures should use CancelAndRelease.
func (q *Queue) Cancel(requestID string, nowMillis int64) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	booking, ok := q.bookings[requestID]
	if !ok || booking.State == "active" {
		return false
	}
	booking.State = "cancelled"
	q.bookings[requestID] = booking
	for i, req := range q.requests {
		if req.ID == requestID {
			q.requests = append(q.requests[:i], q.requests[i+1:]...)
			break
		}
	}
	_ = q.saveLocked()
	return true
}

// CancelAndRelease cancels a planned or held booking, unreserving its pending
// admission lease when one was held. A held lease is unreserved with a
// deterministic request ID before re-locking and rechecking the booking, so a
// concurrent active/terminal transition is not clobbered. If unreserve fails,
// the booking is left unchanged and the error returned. Active bookings must
// complete through the lifecycle path; nowMillis only timestamps the event.
func (q *Queue) CancelAndRelease(ctx context.Context, requestID string, nowMillis int64, client LeaseReleaser) (bool, []Event, error) {
	q.mu.Lock()
	booking, ok := q.bookings[requestID]
	if !ok || booking.State == "active" || booking.State == "cancelled" || booking.State == "completed" {
		q.mu.Unlock()
		return false, nil, nil
	}
	leaseID := booking.LeaseID
	state := booking.State
	q.mu.Unlock()
	if state == "held" && leaseID != "" && client != nil {
		reqID := "reservation-cancel-" + shortHash(requestID+"\x00"+leaseID)
		if _, err := client.UnreserveWithRequestID(ctx, leaseID, reqID); err != nil {
			return false, nil, fmt.Errorf("reservation: unreserve %s: %w", leaseID, err)
		}
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	booking, ok = q.bookings[requestID]
	if !ok || booking.State == "active" || booking.State == "cancelled" || booking.State == "completed" || booking.LeaseID != leaseID {
		return false, nil, nil
	}
	booking.State = "cancelled"
	q.bookings[requestID] = booking
	for i, req := range q.requests {
		if req.ID == requestID {
			q.requests = append(q.requests[:i], q.requests[i+1:]...)
			break
		}
	}
	if err := q.saveLocked(); err != nil {
		return false, nil, err
	}
	return true, []Event{{Kind: EventCancelled, RequestID: requestID, Booking: booking, AtMillis: nowMillis}}, nil
}

func shortHash(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:8])
}

func (q *Queue) bookingsListLocked() []Booking {
	out := make([]Booking, 0, len(q.bookings))
	for _, booking := range q.bookings {
		out = append(out, booking)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].StartMillis != out[j].StartMillis {
			return out[i].StartMillis < out[j].StartMillis
		}
		return out[i].RequestID < out[j].RequestID
	})
	return out
}

// saveLocked persists requests and bookings under q.mu using a temp file,
// fsync, rename, and directory fsync. Callers mutate q state before saving, so
// an error does not roll back the in-memory booking map.
func (q *Queue) saveLocked() error {
	if q.path == "" {
		return nil
	}
	file := queueFile{Requests: append([]Request(nil), q.requests...), Bookings: q.bookingsListLocked()}
	data, err := json.Marshal(file)
	if err != nil {
		return fmt.Errorf("reservation: encode queue: %w", err)
	}
	dir := filepath.Dir(q.path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("reservation: create queue dir: %w", err)
	}
	lock, err := filelock.Acquire(q.path + ".lock")
	if err != nil {
		return fmt.Errorf("reservation: lock queue: %w", err)
	}
	defer func() { _ = lock.Release() }()
	temp, err := os.CreateTemp(dir, "reservation-*.json.tmp")
	if err != nil {
		return fmt.Errorf("reservation: create queue temp: %w", err)
	}
	name := temp.Name()
	cleanup := func() {
		_ = temp.Close()
		_ = os.Remove(name)
	}
	if err := temp.Chmod(0o600); err != nil {
		cleanup()
		return fmt.Errorf("reservation: chmod queue temp: %w", err)
	}
	if _, err := temp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("reservation: write queue temp: %w", err)
	}
	if err := temp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("reservation: sync queue temp: %w", err)
	}
	if err := temp.Close(); err != nil {
		cleanup()
		return fmt.Errorf("reservation: close queue temp: %w", err)
	}
	if err := os.Rename(name, q.path); err != nil {
		cleanup()
		return fmt.Errorf("reservation: replace queue: %w", err)
	}
	if err := fsutil.SyncDir(dir); err != nil {
		return fmt.Errorf("reservation: sync queue directory: %w", err)
	}
	return nil
}

// bookingHasLiveLease reports whether a booking still has a pending or active
// admission lease, either by exact lease ID or by PodUID/placement/device. It
// lets Replan avoid passing a live booking as a second commitment alongside
// opts.Leases.
func bookingHasLiveLease(booking Booking, leases []model.Lease) bool {
	deviceID := booking.DeviceID
	if booking.PoolID != "" && booking.DeviceID != "" {
		deviceID = booking.PoolID + "/" + booking.DeviceID
	}
	for _, l := range leases {
		if l.State != model.LeasePending && l.State != model.LeaseActive {
			continue
		}
		if booking.LeaseID != "" && l.ID == booking.LeaseID {
			return true
		}
		if booking.Pod.PodUID != "" && l.PodUID == booking.Pod.PodUID &&
			l.Placement.CardID == booking.Placement.CardID &&
			(l.DeviceID == deviceID || (booking.DeviceID != "" && l.DeviceID == booking.DeviceID)) {
			return true
		}
	}
	return false
}

func failedRequestID(err error) string {
	if err == nil {
		return ""
	}
	text := err.Error()
	const prefix = `reservation "`
	start := strings.Index(text, prefix)
	if start < 0 {
		return ""
	}
	rest := text[start+len(prefix):]
	end := strings.IndexByte(rest, '"')
	if end < 0 {
		return ""
	}
	return rest[:end]
}

func holdRequestID(requestID string, startMillis int64) string {
	sum := sha256.Sum256([]byte(requestID + "\x00" + fmt.Sprintf("%d", startMillis)))
	return "reservation-hold-" + hex.EncodeToString(sum[:16])
}

func boundedReason(err error) string {
	if err == nil {
		return ""
	}
	text := err.Error()
	if len(text) > 200 {
		text = text[:200]
	}
	return text
}
