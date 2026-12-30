// Package client is the Go HTTP client for the single-writer admission
// service. It sends the same JSON payloads as the API, maps non-2xx responses
// to *APIError, and exposes model-typed helpers for lease lifecycle callers
// such as the kube-scheduler framework adapter.
package client

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

const maxResponseBytes = 4 << 20

// ErrResponseTooLarge reports an admission response above the client's 4 MiB
// safety bound. The response is not decoded partially.
var ErrResponseTooLarge = errors.New("admission client: response exceeds 4 MiB limit")

// ErrInvalidResponse reports a 2xx admission response that violates the wire
// contract: malformed JSON, a missing or empty lease object, missing required
// lease fields, a negative resource/timestamp, an unexpected state, or a
// lease whose pod, card, node, or id does not match the request. Callers must
// treat this as a protocol error, never as a schedulable or rejectable result.
var ErrInvalidResponse = errors.New("admission client: invalid response")

// Config configures a Client.
type Config struct {
	// BaseURL is the admission service root, for example http://127.0.0.1:8080.
	BaseURL string
	// Token is sent as Authorization: Bearer <token> when non-empty.
	Token string
	// HTTPClient overrides the default client; it must have a sensible timeout.
	// Redirects are always disabled so bearer credentials are not forwarded.
	HTTPClient *http.Client
}

// Client talks to the admission HTTP API.
type Client struct {
	baseURL string
	token   string
	http    *http.Client
}

// APIError is a non-2xx response from the admission service.
type APIError struct {
	StatusCode int
	// Code is the optional machine-readable error kind from ErrorResponse.Code.
	// Empty means the server did not provide one (legacy response).
	Code string
	// LeaseID is the optional compacted lease identity from ErrorResponse.LeaseID
	// when Code is request_compacted.
	LeaseID string
	Message string
}

func (e *APIError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("admission client: HTTP %d", e.StatusCode)
	}
	return fmt.Sprintf("admission client: HTTP %d: %s", e.StatusCode, e.Message)
}

// IsCommitUncertain reports whether the server committed a lease mutation but
// could not confirm journal directory durability. The state is committed; a
// caller should reconcile or replay with the original request_id rather than
// rolling back or blindly retrying.
func (e *APIError) IsCommitUncertain() bool {
	return e != nil && e.Code == admission.ErrorCodeCommitUncertain
}

// IsActivationRejected reports whether the server rejected /activate under
// opt-in RequireFreshActivation because the trusted card was stale, future,
// declared-invalid, short, infeasible, or its exact device binding no longer
// matched. The pending lease is unchanged.
func (e *APIError) IsActivationRejected() bool {
	return e != nil && e.Code == admission.ErrorCodeActivationRejected
}

// IsActivationCardSourceUnavailable reports whether activation revalidation
// could not read the trusted card source. The pending lease is unchanged.
func (e *APIError) IsActivationCardSourceUnavailable() bool {
	return e != nil && e.Code == admission.ErrorCodeActivationCardSource
}

// IsActivationWindowElapsed reports whether /activate was rejected because
// the lease reached its scheduled or hard end. The pending lease is unchanged.
func (e *APIError) IsActivationWindowElapsed() bool {
	return e != nil && e.Code == admission.ErrorCodeActivationWindowElapsed
}

// IsRequestCompacted reports whether a create replay resolved to a request
// tombstone after retention compaction. LeaseID carries the removed lease
// identity when the server provided one. The journal is not mutated.
func (e *APIError) IsRequestCompacted() bool {
	return e != nil && e.Code == admission.ErrorCodeRequestCompacted
}

// IsRejection reports whether the API error is a definitive admission
// rejection that scheduling callers may surface as Unschedulable. Only 400
// (malformed/unsupported request such as an invalid form), 404 (unknown card),
// and 409 (gate, feasibility/form, capacity, conflict, or card ownership) are
// rejections. Authentication/authorization failures (401/403), rate limiting
// (429), server failures (5xx including commit_uncertain), and unavailable
// writers are operational or protocol errors, not scheduling decisions.
func (e *APIError) IsRejection() bool {
	if e == nil {
		return false
	}
	if e.Code == admission.ErrorCodeCommitUncertain || e.Code == "outcome_unknown" {
		return false
	}
	switch e.StatusCode {
	case http.StatusBadRequest, http.StatusNotFound, http.StatusConflict:
		return true
	default:
		return false
	}
}

// IsRejection reports whether err is an *APIError that represents a definitive
// admission rejection. Transport, timeout, decode, response-validation, and
// non-rejection API errors return false.
func IsRejection(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.IsRejection()
}

// IsCommitUncertain reports whether err is an *APIError with the
// commit_uncertain code.
func IsCommitUncertain(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.IsCommitUncertain()
}

// IsActivationRejected reports whether err is an *APIError with the
// activation_rejected code.
func IsActivationRejected(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.IsActivationRejected()
}

// IsActivationCardSourceUnavailable reports whether err is an *APIError with
// the activation_card_source_unavailable code.
func IsActivationCardSourceUnavailable(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.IsActivationCardSourceUnavailable()
}

// IsActivationWindowElapsed reports whether err is an *APIError with the
// activation_window_elapsed code.
func IsActivationWindowElapsed(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.IsActivationWindowElapsed()
}

// IsRequestCompacted reports whether err is an *APIError with the
// request_compacted code.
func IsRequestCompacted(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.IsRequestCompacted()
}

// New creates a client for baseURL.
func New(baseURL, token string) (*Client, error) {
	return NewWithConfig(Config{BaseURL: baseURL, Token: token})
}

// NewWithConfig creates a client from cfg.
func NewWithConfig(cfg Config) (*Client, error) {
	parsed, err := url.Parse(strings.TrimSpace(cfg.BaseURL))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" || parsed.Hostname() == "" {
		return nil, fmt.Errorf("admission client: invalid base URL %q", cfg.BaseURL)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("admission client: unsupported URL scheme %q", parsed.Scheme)
	}
	if parsed.User != nil {
		return nil, fmt.Errorf("admission client: base URL must not include user info")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, fmt.Errorf("admission client: base URL must not include a query or fragment")
	}
	parsed.Scheme = scheme
	var httpClient *http.Client
	if cfg.HTTPClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	} else {
		copied := *cfg.HTTPClient
		httpClient = &copied
	}
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &Client{
		baseURL: strings.TrimRight(parsed.String(), "/"),
		token:   cfg.Token,
		http:    httpClient,
	}, nil
}

func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("admission client: encode request: %w", err)
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return fmt.Errorf("admission client: build request: %w", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("admission client: %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	limited := io.LimitReader(resp.Body, maxResponseBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return fmt.Errorf("admission client: read response: %w", err)
	}
	if len(data) > maxResponseBytes {
		return fmt.Errorf("%w: %s %s", ErrResponseTooLarge, method, path)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		apiErr := &APIError{StatusCode: resp.StatusCode}
		var decoded admission.ErrorResponse
		if json.Unmarshal(data, &decoded) == nil && (decoded.Error != "" || decoded.Code != "" || decoded.LeaseID != "") {
			apiErr.Code = decoded.Code
			apiErr.LeaseID = decoded.LeaseID
			if decoded.Error != "" {
				apiErr.Message = decoded.Error
			} else {
				apiErr.Message = strings.TrimSpace(string(data))
			}
		} else {
			apiErr.Message = strings.TrimSpace(string(data))
		}
		return apiErr
	}
	if out == nil {
		return nil
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return fmt.Errorf("%w: %s %s returned an empty JSON response", ErrInvalidResponse, method, path)
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		return fmt.Errorf("%w: %s %s decode response: %v", ErrInvalidResponse, method, path, err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return fmt.Errorf("%w: %s %s decode response: multiple JSON values", ErrInvalidResponse, method, path)
		}
		return fmt.Errorf("%w: %s %s decode response: %v", ErrInvalidResponse, method, path, err)
	}
	return nil
}

// Admit creates an active lease. The response must carry a complete active
// lease matching the request's pod and placement; an empty or truncated 200
// response is rejected with ErrInvalidResponse. An idempotent replay that
// resolves to a terminal lease returns *admission.TerminalLeaseError so the
// caller can choose a fresh request ID.
func (c *Client) Admit(ctx context.Context, req admission.AdmitRequest) (admission.LeaseResponse, error) {
	var resp admission.LeaseResponse
	if err := c.do(ctx, http.MethodPost, "/admit", req, &resp); err != nil {
		return admission.LeaseResponse{}, err
	}
	if err := validateLeaseResponse("admit", resp, req, model.LeaseActive); err != nil {
		return admission.LeaseResponse{}, err
	}
	return resp, nil
}

// Reserve creates a pending lease. A new reservation is pending; an idempotent
// replay may return the same lease already active, so both live states are
// accepted while mismatched identities are rejected. A replayed terminal lease
// returns *admission.TerminalLeaseError; a non-replayed terminal response is
// invalid.
func (c *Client) Reserve(ctx context.Context, req admission.AdmitRequest) (admission.LeaseResponse, error) {
	var resp admission.LeaseResponse
	if err := c.do(ctx, http.MethodPost, "/reserve", req, &resp); err != nil {
		return admission.LeaseResponse{}, err
	}
	if err := validateLeaseResponse("reserve", resp, req, model.LeasePending, model.LeaseActive); err != nil {
		return admission.LeaseResponse{}, err
	}
	return resp, nil
}

// NewRequestID returns a random 128-bit lowercase hex idempotency key suitable
// for create and lifecycle transition requests.
func NewRequestID() (string, error) {
	var data [16]byte
	if _, err := rand.Read(data[:]); err != nil {
		return "", fmt.Errorf("admission client: generate request id: %w", err)
	}
	return hex.EncodeToString(data[:]), nil
}

// Activate moves a pending lease to active.
func (c *Client) Activate(ctx context.Context, leaseID string) (admission.LeaseResponse, error) {
	return c.transition(ctx, "/activate", leaseID, "", model.LeaseActive)
}

// ActivateWithRequestID moves a pending lease to active with an idempotency
// key. Replaying the same key against the latest transition returns the same
// lease with Replayed=true. When the server enables RequireFreshActivation, a
// stale/infeasible card returns a 409 *APIError with code activation_rejected
// and leaves the pending lease unchanged; IsActivationRejected detects it.
func (c *Client) ActivateWithRequestID(ctx context.Context, leaseID, requestID string) (admission.LeaseResponse, error) {
	return c.transition(ctx, "/activate", leaseID, requestID, model.LeaseActive)
}

// Unreserve moves a pending lease to failed.
func (c *Client) Unreserve(ctx context.Context, leaseID string) (admission.LeaseResponse, error) {
	return c.transition(ctx, "/unreserve", leaseID, "", model.LeaseFailed)
}

// UnreserveWithRequestID moves a pending lease to failed with an idempotency
// key.
func (c *Client) UnreserveWithRequestID(ctx context.Context, leaseID, requestID string) (admission.LeaseResponse, error) {
	return c.transition(ctx, "/unreserve", leaseID, requestID, model.LeaseFailed)
}

// Complete releases an active lease.
func (c *Client) Complete(ctx context.Context, leaseID string) (admission.LeaseResponse, error) {
	return c.transition(ctx, "/complete", leaseID, "", model.LeaseReleased)
}

// CompleteWithRequestID releases an active lease with an idempotency key.
func (c *Client) CompleteWithRequestID(ctx context.Context, leaseID, requestID string) (admission.LeaseResponse, error) {
	return c.transition(ctx, "/complete", leaseID, requestID, model.LeaseReleased)
}

// CompleteWithEvidence releases an active lease with structured PodGone and
// DeviceReleased evidence. It is required when the server enables
// RequireTerminalEvidence.
func (c *Client) CompleteWithEvidence(ctx context.Context, leaseID, requestID string, evidence lease.TerminalEvidence) (admission.LeaseResponse, error) {
	return c.transitionWithEvidence(ctx, "/complete", leaseID, requestID, &evidence, model.LeaseReleased)
}

// Abort moves an active or pending lease to failed.
func (c *Client) Abort(ctx context.Context, leaseID string) (admission.LeaseResponse, error) {
	return c.transition(ctx, "/abort", leaseID, "", model.LeaseFailed)
}

// AbortWithRequestID fails an active or pending lease with an idempotency key.
func (c *Client) AbortWithRequestID(ctx context.Context, leaseID, requestID string) (admission.LeaseResponse, error) {
	return c.transition(ctx, "/abort", leaseID, requestID, model.LeaseFailed)
}

// AbortWithEvidence fails an active or pending lease with structured release
// evidence. Active and bound pending leases require it when the server enables
// RequireTerminalEvidence; unbound pending leases keep their legacy behavior.
func (c *Client) AbortWithEvidence(ctx context.Context, leaseID, requestID string, evidence lease.TerminalEvidence) (admission.LeaseResponse, error) {
	return c.transitionWithEvidence(ctx, "/abort", leaseID, requestID, &evidence, model.LeaseFailed)
}

// BindWithRequestID binds immutable claim/Pod identity fields to a live
// preallocation lease. A successful no-op replay returns the current lease.
func (c *Client) BindWithRequestID(ctx context.Context, req admission.BindRequest) (admission.LeaseResponse, error) {
	var resp admission.LeaseResponse
	if err := c.do(ctx, http.MethodPost, "/bind", req, &resp); err != nil {
		return admission.LeaseResponse{}, err
	}
	if err := validateLeaseResponseForID("bind", resp, req.LeaseID, model.LeasePending, model.LeaseActive); err != nil {
		return admission.LeaseResponse{}, err
	}
	view := resp.Lease
	if req.ClaimID != "" && view.ClaimID != req.ClaimID {
		return admission.LeaseResponse{}, fmt.Errorf("%w: bind: lease %q claim %q does not match requested %q", ErrInvalidResponse, view.ID, view.ClaimID, req.ClaimID)
	}
	if req.ClaimUID != "" && view.ClaimUID != req.ClaimUID {
		return admission.LeaseResponse{}, fmt.Errorf("%w: bind: lease %q claim UID %q does not match requested %q", ErrInvalidResponse, view.ID, view.ClaimUID, req.ClaimUID)
	}
	if req.PodUID != "" && view.PodUID != req.PodUID {
		return admission.LeaseResponse{}, fmt.Errorf("%w: bind: lease %q pod UID %q does not match requested %q", ErrInvalidResponse, view.ID, view.PodUID, req.PodUID)
	}
	return resp, nil
}

// Heartbeat records activity on a live lease.
func (c *Client) Heartbeat(ctx context.Context, leaseID string) (admission.LeaseResponse, error) {
	return c.transition(ctx, "/heartbeat", leaseID, "", model.LeasePending, model.LeaseActive)
}

// HeartbeatWithRequestID records activity with an idempotency key. A replay
// returns the prior lease without extending the activity timestamp.
func (c *Client) HeartbeatWithRequestID(ctx context.Context, leaseID, requestID string) (admission.LeaseResponse, error) {
	return c.transition(ctx, "/heartbeat", leaseID, requestID, model.LeasePending, model.LeaseActive)
}

func (c *Client) transition(ctx context.Context, path, leaseID, requestID string, expected ...model.LeaseState) (admission.LeaseResponse, error) {
	return c.transitionWithEvidence(ctx, path, leaseID, requestID, nil, expected...)
}

func (c *Client) transitionWithEvidence(ctx context.Context, path, leaseID, requestID string, evidence *lease.TerminalEvidence, expected ...model.LeaseState) (admission.LeaseResponse, error) {
	var resp admission.LeaseResponse
	req := admission.LeaseIDRequest{LeaseID: leaseID, RequestID: requestID, TerminalEvidence: evidence}
	if err := c.do(ctx, http.MethodPost, path, req, &resp); err != nil {
		return admission.LeaseResponse{}, err
	}
	if err := validateLeaseResponseForID(path, resp, leaseID, expected...); err != nil {
		return admission.LeaseResponse{}, err
	}
	return resp, nil
}

// Status returns the journal position and lease views.
func (c *Client) Status(ctx context.Context) (admission.StatusResponse, error) {
	var resp admission.StatusResponse
	err := c.do(ctx, http.MethodGet, "/status", nil, &resp)
	return resp, err
}

// StatusLeases returns the validated full lease model from GET /status. It is
// used by lifecycle and reservation controllers that need pod/device metadata;
// /live-leases intentionally omits ownership fields while still returning the
// bound pod_uid for lease-aware matching.
func (c *Client) StatusLeases(ctx context.Context) ([]model.Lease, error) {
	resp, err := c.Status(ctx)
	if err != nil {
		return nil, err
	}
	leases := make([]model.Lease, 0, len(resp.Leases))
	for _, view := range resp.Leases {
		lease, err := leaseFromView(view)
		if err != nil {
			return nil, fmt.Errorf("admission client: GET /status: %w", err)
		}
		leases = append(leases, lease)
	}
	return leases, nil
}

// LiveLeases returns the minimized pending/active lease summaries from
// GET /live-leases, optionally filtered to an exact node. The returned leases
// carry only the fields needed for capacity hydration and Pod matching
// (identity, placement, state, start time, slices, memory, and bound pod UID);
// ownership and terminal fields remain empty. A nil or malformed leases array
// and non-live entries are rejected so an incompatible server response cannot
// silently drop or invent capacity.
func (c *Client) LiveLeases(ctx context.Context, node string) ([]model.Lease, error) {
	path := "/live-leases"
	if node != "" {
		query := url.Values{}
		query.Set("node", node)
		path += "?" + query.Encode()
	}
	var resp admission.LiveLeasesResponse
	if err := c.do(ctx, http.MethodGet, path, nil, &resp); err != nil {
		return nil, err
	}
	if resp.Leases == nil {
		return nil, fmt.Errorf("admission client: GET /live-leases returned no leases array")
	}
	leases := make([]model.Lease, 0, len(resp.Leases))
	seen := make(map[string]struct{}, len(resp.Leases))
	for _, view := range resp.Leases {
		if view.ID == "" || view.Node == "" || view.CardID == "" {
			return nil, fmt.Errorf("admission client: live lease is missing id, node, or card_id")
		}
		if _, duplicate := seen[view.ID]; duplicate {
			return nil, fmt.Errorf("admission client: live lease %q appears more than once", view.ID)
		}
		if view.State != string(model.LeasePending) && view.State != string(model.LeaseActive) {
			return nil, fmt.Errorf("admission client: live lease %q has non-live state %q", view.ID, view.State)
		}
		if view.StartMillis < 0 || view.ActivationMillis < 0 || view.Slices < 0 || view.MemoryMiB < 0 {
			return nil, fmt.Errorf("admission client: live lease %q has a negative value", view.ID)
		}
		if !validOptionalToken(view.PodUID) {
			return nil, fmt.Errorf("admission client: live lease %q has an invalid pod_uid", view.ID)
		}
		if !validOptionalToken(view.PodID) || !validOptionalToken(view.DeviceID) ||
			!validOptionalToken(view.PartitionID) || !validOptionalToken(view.ClaimUID) ||
			!validOptionalToken(view.Source) {
			return nil, fmt.Errorf("admission client: live lease %q has invalid pod/device metadata", view.ID)
		}
		if view.ActivationMillis > 0 && view.ActivationMillis < view.StartMillis {
			return nil, fmt.Errorf("admission client: live lease %q activates before it starts", view.ID)
		}
		if view.PodBoundMillis < 0 {
			return nil, fmt.Errorf("admission client: live lease %q has a negative pod_bound_millis", view.ID)
		}
		if view.PodBoundMillis > 0 {
			if view.PodUID == "" {
				return nil, fmt.Errorf("admission client: live lease %q has pod_bound_millis without pod_uid", view.ID)
			}
			if view.PodBoundMillis < view.StartMillis {
				return nil, fmt.Errorf("admission client: live lease %q pod_bound_millis precedes start", view.ID)
			}
		}
		seen[view.ID] = struct{}{}
		leases = append(leases, model.Lease{
			ID:               view.ID,
			PodID:            view.PodID,
			PodUID:           view.PodUID,
			PodBoundMillis:   view.PodBoundMillis,
			Placement:        model.Placement{Node: view.Node, CardID: view.CardID},
			State:            model.LeaseState(view.State),
			DeviceID:         view.DeviceID,
			PartitionID:      view.PartitionID,
			ClaimUID:         view.ClaimUID,
			Source:           view.Source,
			StartMillis:      view.StartMillis,
			ActivationMillis: view.ActivationMillis,
			Slices:           view.Slices,
			MemoryMiB:        view.MemoryMiB,
		})
	}
	return leases, nil
}

// Ready checks /readyz.
func (c *Client) Ready(ctx context.Context) error {
	return c.do(ctx, http.MethodGet, "/readyz", nil, nil)
}

func protocolPod(pod model.Pod) protocol.Pod {
	return protocol.Pod{
		ID:             pod.ID,
		PodUID:         pod.PodUID,
		Slices:         pod.Slices,
		MemoryMiB:      pod.MemoryMiB,
		DurationMillis: pod.DurationMillis,
		DeadlineMillis: pod.DeadlineMillis,
		Priority:       pod.Priority,
		PrioritySet:    pod.Priority != 0,
		Tenant:         pod.Tenant,
		Sensitive:      pod.Sensitive,
	}
}

func validLeaseState(state model.LeaseState) bool {
	switch state {
	case model.LeasePending, model.LeaseActive, model.LeaseReleased, model.LeaseExpired, model.LeaseFailed:
		return true
	default:
		return false
	}
}

func isTerminalLeaseState(state model.LeaseState) bool {
	switch state {
	case model.LeaseReleased, model.LeaseExpired, model.LeaseFailed:
		return true
	default:
		return false
	}
}

// validateLeaseView enforces the structural wire contract for a decoded
// LeaseView. JSON decoding with DisallowUnknownFields alone accepts {} and
// partially filled objects, so every required identity and non-negative
// resource/timestamp field is checked explicitly.
func validateLeaseView(op string, view admission.LeaseView) error {
	if strings.TrimSpace(view.ID) == "" {
		return fmt.Errorf("%w: %s: lease id is empty", ErrInvalidResponse, op)
	}
	if strings.TrimSpace(view.PodID) == "" {
		return fmt.Errorf("%w: %s: lease %q has no pod_id", ErrInvalidResponse, op, view.ID)
	}
	if strings.TrimSpace(view.CardID) == "" {
		return fmt.Errorf("%w: %s: lease %q has no card_id", ErrInvalidResponse, op, view.ID)
	}
	if strings.TrimSpace(view.Node) == "" {
		return fmt.Errorf("%w: %s: lease %q has no node", ErrInvalidResponse, op, view.ID)
	}
	state := model.LeaseState(view.State)
	if !validLeaseState(state) {
		return fmt.Errorf("%w: %s: lease %q has invalid state %q", ErrInvalidResponse, op, view.ID, view.State)
	}
	if view.StartMillis < 0 || view.ActivationMillis < 0 || view.EndMillis < 0 || view.LastActiveMillis < 0 {
		return fmt.Errorf("%w: %s: lease %q has a negative timestamp", ErrInvalidResponse, op, view.ID)
	}
	if view.PodBoundMillis < 0 {
		return fmt.Errorf("%w: %s: lease %q has a negative pod_bound_millis", ErrInvalidResponse, op, view.ID)
	}
	if view.PodBoundMillis > 0 {
		if view.PodUID == "" {
			return fmt.Errorf("%w: %s: lease %q has pod_bound_millis without pod_uid", ErrInvalidResponse, op, view.ID)
		}
		if view.PodBoundMillis < view.StartMillis {
			return fmt.Errorf("%w: %s: lease %q pod_bound_millis precedes start", ErrInvalidResponse, op, view.ID)
		}
		if view.EndMillis > 0 && view.PodBoundMillis > view.EndMillis {
			return fmt.Errorf("%w: %s: lease %q pod_bound_millis follows terminal end", ErrInvalidResponse, op, view.ID)
		}
	}
	if view.ActivationMillis > 0 && view.ActivationMillis < view.StartMillis {
		return fmt.Errorf("%w: %s: lease %q activates before it starts", ErrInvalidResponse, op, view.ID)
	}
	if view.EndMillis > 0 && view.EndMillis < view.StartMillis {
		return fmt.Errorf("%w: %s: lease %q ends before it starts", ErrInvalidResponse, op, view.ID)
	}
	if view.ActivationMillis > 0 && view.EndMillis > 0 && view.ActivationMillis > view.EndMillis {
		return fmt.Errorf("%w: %s: lease %q activates after it ends", ErrInvalidResponse, op, view.ID)
	}
	if view.MemoryMiB < 0 || view.Slices < 0 || view.DurationMillis < 0 ||
		view.ScheduledStartMillis < 0 || view.ScheduledEndMillis < 0 || view.HardEndMillis < 0 {
		return fmt.Errorf("%w: %s: lease %q has a negative resource value", ErrInvalidResponse, op, view.ID)
	}
	if view.ScheduledEndMillis > 0 && (view.ScheduledEndMillis < view.ScheduledStartMillis || view.ScheduledStartMillis < view.StartMillis) {
		return fmt.Errorf("%w: %s: lease %q has an invalid scheduled window", ErrInvalidResponse, op, view.ID)
	}
	if view.HardEndMillis > 0 && (view.HardEndMillis < view.StartMillis ||
		(view.ScheduledStartMillis > 0 && view.HardEndMillis < view.ScheduledStartMillis) ||
		(view.ScheduledEndMillis > 0 && view.HardEndMillis < view.ScheduledEndMillis)) {
		return fmt.Errorf("%w: %s: lease %q has an invalid hard end", ErrInvalidResponse, op, view.ID)
	}
	if !validOptionalToken(view.PodUID) || !validOptionalToken(view.DeviceID) || !validOptionalToken(view.PartitionID) ||
		!validOptionalToken(view.ClaimID) || !validOptionalToken(view.AllocationID) || !validOptionalToken(view.ClaimUID) ||
		!validOptionalToken(view.Source) {
		return fmt.Errorf("%w: %s: lease %q has invalid pod/device metadata", ErrInvalidResponse, op, view.ID)
	}
	if view.ClaimUID != "" && view.ClaimID == "" {
		return fmt.Errorf("%w: %s: lease %q has claim UID without claim id", ErrInvalidResponse, op, view.ID)
	}
	return nil
}

func validOptionalToken(value string) bool {
	if len(value) > 1024 {
		return false
	}
	for _, r := range value {
		if r < 0x21 || r > 0x7e {
			return false
		}
	}
	return true
}

func expectedLeaseState(state model.LeaseState, expected []model.LeaseState) bool {
	if len(expected) == 0 {
		return true
	}
	for _, candidate := range expected {
		if state == candidate {
			return true
		}
	}
	return false
}

// validateLeaseResponse validates a decoded LeaseResponse against the
// structural contract, the expected lifecycle state set, and the create
// request's pod/placement identity.
func validateLeaseResponse(op string, resp admission.LeaseResponse, req admission.AdmitRequest, expected ...model.LeaseState) error {
	if err := validateLeaseView(op, resp.Lease); err != nil {
		return err
	}
	view := resp.Lease
	state := model.LeaseState(view.State)
	terminalReplay := resp.Replayed && isTerminalLeaseState(state)
	if !expectedLeaseState(state, expected) && !terminalReplay {
		return fmt.Errorf("%w: %s: lease %q has state %q, want %v", ErrInvalidResponse, op, view.ID, view.State, expected)
	}
	if req.Pod.ID != "" && view.PodID != req.Pod.ID {
		return fmt.Errorf("%w: %s: lease %q belongs to pod %q, not requested %q", ErrInvalidResponse, op, view.ID, view.PodID, req.Pod.ID)
	}
	if req.Pod.PodUID != "" && view.PodUID != req.Pod.PodUID {
		return fmt.Errorf("%w: %s: lease %q belongs to pod UID %q, not requested %q", ErrInvalidResponse, op, view.ID, view.PodUID, req.Pod.PodUID)
	}
	if req.Pod.DurationMillis != 0 && view.DurationMillis != req.Pod.DurationMillis {
		return fmt.Errorf("%w: %s: lease %q duration %d does not match requested %d", ErrInvalidResponse, op, view.ID, view.DurationMillis, req.Pod.DurationMillis)
	}
	expectedDevice := req.DeviceID
	if expectedDevice != "" {
		if pool, device, ok := model.ParseDeviceIdentity(expectedDevice); ok && pool == "" {
			node := req.Node
			if node == "" {
				node = req.Card.Node
			}
			if node != "" {
				expectedDevice = node + "/" + device
			}
		}
	}
	if expectedDevice != "" && view.DeviceID != expectedDevice {
		return fmt.Errorf("%w: %s: lease %q device %q does not match requested %q", ErrInvalidResponse, op, view.ID, view.DeviceID, expectedDevice)
	}
	if req.PartitionID != "" && view.PartitionID != req.PartitionID {
		return fmt.Errorf("%w: %s: lease %q partition %q does not match requested %q", ErrInvalidResponse, op, view.ID, view.PartitionID, req.PartitionID)
	}
	if req.ClaimID != "" && view.ClaimID != req.ClaimID {
		return fmt.Errorf("%w: %s: lease %q claim %q does not match requested %q", ErrInvalidResponse, op, view.ID, view.ClaimID, req.ClaimID)
	}
	if req.AllocationID != "" && view.AllocationID != req.AllocationID {
		return fmt.Errorf("%w: %s: lease %q allocation %q does not match requested %q", ErrInvalidResponse, op, view.ID, view.AllocationID, req.AllocationID)
	}
	if req.ClaimUID != "" && view.ClaimUID != req.ClaimUID {
		return fmt.Errorf("%w: %s: lease %q claim UID %q does not match requested %q", ErrInvalidResponse, op, view.ID, view.ClaimUID, req.ClaimUID)
	}
	if req.Source != "" && view.Source != req.Source {
		return fmt.Errorf("%w: %s: lease %q source %q does not match requested %q", ErrInvalidResponse, op, view.ID, view.Source, req.Source)
	}
	if req.ScheduledStartMillis != view.ScheduledStartMillis || req.ScheduledEndMillis != view.ScheduledEndMillis ||
		req.HardEndMillis != view.HardEndMillis {
		return fmt.Errorf("%w: %s: lease %q window does not match requested", ErrInvalidResponse, op, view.ID)
	}
	node, cardID := req.Node, req.CardID
	if node == "" {
		node = req.Card.Node
	}
	if cardID == "" {
		cardID = req.Card.ID
	}
	if node != "" && view.Node != node {
		return fmt.Errorf("%w: %s: lease %q is on node %q, not requested %q", ErrInvalidResponse, op, view.ID, view.Node, node)
	}
	if cardID != "" && view.CardID != cardID {
		return fmt.Errorf("%w: %s: lease %q is on card %q, not requested %q", ErrInvalidResponse, op, view.ID, view.CardID, cardID)
	}
	if view.Slices != req.Pod.Slices || view.MemoryMiB != req.Pod.MemoryMiB {
		return fmt.Errorf("%w: %s: lease %q resources %d slices/%d MiB do not match requested %d/%d", ErrInvalidResponse, op, view.ID, view.Slices, view.MemoryMiB, req.Pod.Slices, req.Pod.MemoryMiB)
	}
	if terminalReplay && !expectedLeaseState(state, expected) {
		return &admission.TerminalLeaseError{Lease: view}
	}
	return nil
}

func validateLeaseResponseForID(op string, resp admission.LeaseResponse, leaseID string, expected ...model.LeaseState) error {
	if err := validateLeaseView(op, resp.Lease); err != nil {
		return err
	}
	view := resp.Lease
	if leaseID != "" && view.ID != leaseID {
		return fmt.Errorf("%w: %s: response lease %q does not match requested lease %q", ErrInvalidResponse, op, view.ID, leaseID)
	}
	if !expectedLeaseState(model.LeaseState(view.State), expected) {
		return fmt.Errorf("%w: %s: lease %q has state %q, want %v", ErrInvalidResponse, op, view.ID, view.State, expected)
	}
	return nil
}

func leaseFromView(view admission.LeaseView) (model.Lease, error) {
	if err := validateLeaseView("lease", view); err != nil {
		return model.Lease{}, err
	}
	return model.Lease{
		ID:                   view.ID,
		PodID:                view.PodID,
		PodUID:               view.PodUID,
		PodBoundMillis:       view.PodBoundMillis,
		Placement:            model.Placement{Node: view.Node, CardID: view.CardID},
		State:                model.LeaseState(view.State),
		DeviceID:             view.DeviceID,
		PartitionID:          view.PartitionID,
		ClaimID:              view.ClaimID,
		AllocationID:         view.AllocationID,
		ClaimUID:             view.ClaimUID,
		HardEndMillis:        view.HardEndMillis,
		Source:               view.Source,
		ScheduledStartMillis: view.ScheduledStartMillis,
		ScheduledEndMillis:   view.ScheduledEndMillis,
		DurationMillis:       view.DurationMillis,
		StartMillis:          view.StartMillis,
		ActivationMillis:     view.ActivationMillis,
		EndMillis:            view.EndMillis,
		LastActiveMillis:     view.LastActiveMillis,
		MemoryMiB:            view.MemoryMiB,
		Slices:               view.Slices,
		Tenant:               view.Tenant,
		Sensitive:            view.Sensitive,
		RequestID:            view.RequestID,
		Caller:               view.Caller,
	}, nil
}

// ReservePod reserves a pending lease and returns the shared lease model. It
// implements the adapter-facing lifecycle interface.
func (c *Client) ReservePod(ctx context.Context, pod model.Pod, node, cardID, requestID string) (model.Lease, error) {
	resp, err := c.Reserve(ctx, admission.AdmitRequest{
		Pod: protocolPod(pod), Node: node, CardID: cardID, RequestID: requestID,
	})
	if err != nil {
		return model.Lease{}, err
	}
	return leaseFromView(resp.Lease)
}

// ActivateLease activates a pending lease and returns the shared model.
func (c *Client) ActivateLease(ctx context.Context, leaseID string) (model.Lease, error) {
	return c.ActivateLeaseWithRequestID(ctx, leaseID, "")
}

// ActivateLeaseWithRequestID activates a pending lease with an idempotency key.
func (c *Client) ActivateLeaseWithRequestID(ctx context.Context, leaseID, requestID string) (model.Lease, error) {
	resp, err := c.ActivateWithRequestID(ctx, leaseID, requestID)
	if err != nil {
		return model.Lease{}, err
	}
	return leaseFromView(resp.Lease)
}

// UnreserveLease releases a pending lease and returns the shared model.
func (c *Client) UnreserveLease(ctx context.Context, leaseID string) (model.Lease, error) {
	return c.UnreserveLeaseWithRequestID(ctx, leaseID, "")
}

// UnreserveLeaseWithRequestID releases a pending lease with an idempotency key.
func (c *Client) UnreserveLeaseWithRequestID(ctx context.Context, leaseID, requestID string) (model.Lease, error) {
	resp, err := c.UnreserveWithRequestID(ctx, leaseID, requestID)
	if err != nil {
		return model.Lease{}, err
	}
	return leaseFromView(resp.Lease)
}

// CompleteLease completes an active lease and returns the shared model.
func (c *Client) CompleteLease(ctx context.Context, leaseID string) (model.Lease, error) {
	return c.CompleteLeaseWithRequestID(ctx, leaseID, "")
}

// CompleteLeaseWithRequestID completes an active lease with an idempotency key.
func (c *Client) CompleteLeaseWithRequestID(ctx context.Context, leaseID, requestID string) (model.Lease, error) {
	resp, err := c.CompleteWithRequestID(ctx, leaseID, requestID)
	if err != nil {
		return model.Lease{}, err
	}
	return leaseFromView(resp.Lease)
}

// CompleteLeaseWithEvidence completes an active lease with structured release
// evidence and returns the shared model.
func (c *Client) CompleteLeaseWithEvidence(ctx context.Context, leaseID, requestID string, evidence lease.TerminalEvidence) (model.Lease, error) {
	resp, err := c.CompleteWithEvidence(ctx, leaseID, requestID, evidence)
	if err != nil {
		return model.Lease{}, err
	}
	return leaseFromView(resp.Lease)
}

// AbortLease fails a live lease and returns the shared model.
func (c *Client) AbortLease(ctx context.Context, leaseID string) (model.Lease, error) {
	return c.AbortLeaseWithRequestID(ctx, leaseID, "")
}

// AbortLeaseWithRequestID fails a live lease with an idempotency key.
func (c *Client) AbortLeaseWithRequestID(ctx context.Context, leaseID, requestID string) (model.Lease, error) {
	resp, err := c.AbortWithRequestID(ctx, leaseID, requestID)
	if err != nil {
		return model.Lease{}, err
	}
	return leaseFromView(resp.Lease)
}

// AbortLeaseWithEvidence fails a live lease with structured release evidence.
func (c *Client) AbortLeaseWithEvidence(ctx context.Context, leaseID, requestID string, evidence lease.TerminalEvidence) (model.Lease, error) {
	resp, err := c.AbortWithEvidence(ctx, leaseID, requestID, evidence)
	if err != nil {
		return model.Lease{}, err
	}
	return leaseFromView(resp.Lease)
}

// HeartbeatLease refreshes a live lease and returns the shared model.
func (c *Client) HeartbeatLease(ctx context.Context, leaseID string) (model.Lease, error) {
	return c.HeartbeatLeaseWithRequestID(ctx, leaseID, "")
}

// HeartbeatLeaseWithRequestID refreshes a live lease with an idempotency key.
func (c *Client) HeartbeatLeaseWithRequestID(ctx context.Context, leaseID, requestID string) (model.Lease, error) {
	resp, err := c.HeartbeatWithRequestID(ctx, leaseID, requestID)
	if err != nil {
		return model.Lease{}, err
	}
	return leaseFromView(resp.Lease)
}
