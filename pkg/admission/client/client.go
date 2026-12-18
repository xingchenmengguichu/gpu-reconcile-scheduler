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
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

const maxResponseBytes = 4 << 20

// ErrResponseTooLarge reports an admission response above the client's 4 MiB
// safety bound. The response is not decoded partially.
var ErrResponseTooLarge = errors.New("admission client: response exceeds 4 MiB limit")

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
	Code    string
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
		if json.Unmarshal(data, &decoded) == nil && (decoded.Error != "" || decoded.Code != "") {
			apiErr.Code = decoded.Code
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
		return fmt.Errorf("admission client: %s %s returned an empty JSON response", method, path)
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		return fmt.Errorf("admission client: decode response: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return fmt.Errorf("admission client: decode response: multiple JSON values")
		}
		return fmt.Errorf("admission client: decode response: %w", err)
	}
	return nil
}

// Admit creates an active lease.
func (c *Client) Admit(ctx context.Context, req admission.AdmitRequest) (admission.LeaseResponse, error) {
	var resp admission.LeaseResponse
	err := c.do(ctx, http.MethodPost, "/admit", req, &resp)
	return resp, err
}

// Reserve creates a pending lease.
func (c *Client) Reserve(ctx context.Context, req admission.AdmitRequest) (admission.LeaseResponse, error) {
	var resp admission.LeaseResponse
	err := c.do(ctx, http.MethodPost, "/reserve", req, &resp)
	return resp, err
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
	return c.transition(ctx, "/activate", leaseID, "")
}

// ActivateWithRequestID moves a pending lease to active with an idempotency
// key. Replaying the same key against the latest transition returns the same
// lease with Replayed=true.
func (c *Client) ActivateWithRequestID(ctx context.Context, leaseID, requestID string) (admission.LeaseResponse, error) {
	return c.transition(ctx, "/activate", leaseID, requestID)
}

// Unreserve moves a pending lease to failed.
func (c *Client) Unreserve(ctx context.Context, leaseID string) (admission.LeaseResponse, error) {
	return c.transition(ctx, "/unreserve", leaseID, "")
}

// UnreserveWithRequestID moves a pending lease to failed with an idempotency
// key.
func (c *Client) UnreserveWithRequestID(ctx context.Context, leaseID, requestID string) (admission.LeaseResponse, error) {
	return c.transition(ctx, "/unreserve", leaseID, requestID)
}

// Complete releases an active lease.
func (c *Client) Complete(ctx context.Context, leaseID string) (admission.LeaseResponse, error) {
	return c.transition(ctx, "/complete", leaseID, "")
}

// CompleteWithRequestID releases an active lease with an idempotency key.
func (c *Client) CompleteWithRequestID(ctx context.Context, leaseID, requestID string) (admission.LeaseResponse, error) {
	return c.transition(ctx, "/complete", leaseID, requestID)
}

// Abort moves an active or pending lease to failed.
func (c *Client) Abort(ctx context.Context, leaseID string) (admission.LeaseResponse, error) {
	return c.transition(ctx, "/abort", leaseID, "")
}

// AbortWithRequestID fails an active or pending lease with an idempotency key.
func (c *Client) AbortWithRequestID(ctx context.Context, leaseID, requestID string) (admission.LeaseResponse, error) {
	return c.transition(ctx, "/abort", leaseID, requestID)
}

// Heartbeat records activity on a live lease.
func (c *Client) Heartbeat(ctx context.Context, leaseID string) (admission.LeaseResponse, error) {
	return c.transition(ctx, "/heartbeat", leaseID, "")
}

// HeartbeatWithRequestID records activity with an idempotency key. A replay
// returns the prior lease without extending the activity timestamp.
func (c *Client) HeartbeatWithRequestID(ctx context.Context, leaseID, requestID string) (admission.LeaseResponse, error) {
	return c.transition(ctx, "/heartbeat", leaseID, requestID)
}

func (c *Client) transition(ctx context.Context, path, leaseID, requestID string) (admission.LeaseResponse, error) {
	var resp admission.LeaseResponse
	err := c.do(ctx, http.MethodPost, path, admission.LeaseIDRequest{LeaseID: leaseID, RequestID: requestID}, &resp)
	return resp, err
}

// Status returns the journal position and lease views.
func (c *Client) Status(ctx context.Context) (admission.StatusResponse, error) {
	var resp admission.StatusResponse
	err := c.do(ctx, http.MethodGet, "/status", nil, &resp)
	return resp, err
}

// LiveLeases returns the minimized pending/active lease summaries from
// GET /live-leases, optionally filtered to an exact node. The returned leases
// carry only the fields needed for capacity hydration (identity, placement,
// state, start time, slices, and memory); ownership and terminal fields remain
// empty. A nil or malformed leases array and non-live entries are rejected so
// an incompatible server response cannot silently drop or invent capacity.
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
		if view.StartMillis < 0 || view.Slices < 0 || view.MemoryMiB < 0 {
			return nil, fmt.Errorf("admission client: live lease %q has a negative value", view.ID)
		}
		seen[view.ID] = struct{}{}
		leases = append(leases, model.Lease{
			ID:          view.ID,
			Placement:   model.Placement{Node: view.Node, CardID: view.CardID},
			State:       model.LeaseState(view.State),
			StartMillis: view.StartMillis,
			Slices:      view.Slices,
			MemoryMiB:   view.MemoryMiB,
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
		Slices:         pod.Slices,
		MemoryMiB:      pod.MemoryMiB,
		DeadlineMillis: pod.DeadlineMillis,
		Priority:       pod.Priority,
		PrioritySet:    pod.Priority != 0,
		Tenant:         pod.Tenant,
		Sensitive:      pod.Sensitive,
	}
}

func leaseFromView(view admission.LeaseView) model.Lease {
	return model.Lease{
		ID:               view.ID,
		PodID:            view.PodID,
		Placement:        model.Placement{Node: view.Node, CardID: view.CardID},
		State:            model.LeaseState(view.State),
		StartMillis:      view.StartMillis,
		EndMillis:        view.EndMillis,
		LastActiveMillis: view.LastActiveMillis,
		MemoryMiB:        view.MemoryMiB,
		Slices:           view.Slices,
		Tenant:           view.Tenant,
		Sensitive:        view.Sensitive,
		RequestID:        view.RequestID,
		Caller:           view.Caller,
	}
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
	return leaseFromView(resp.Lease), nil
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
	return leaseFromView(resp.Lease), nil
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
	return leaseFromView(resp.Lease), nil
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
	return leaseFromView(resp.Lease), nil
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
	return leaseFromView(resp.Lease), nil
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
	return leaseFromView(resp.Lease), nil
}
