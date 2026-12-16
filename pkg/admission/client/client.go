// Package client is the Go HTTP client for the single-writer admission
// service. It sends the same JSON payloads as the API, maps non-2xx responses
// to *APIError, and exposes model-typed helpers for lease lifecycle callers
// such as the kube-scheduler framework adapter.
package client

import (
	"bytes"
	"context"
	"encoding/json"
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

// Config configures a Client.
type Config struct {
	// BaseURL is the admission service root, for example http://127.0.0.1:8080.
	BaseURL string
	// Token is sent as Authorization: Bearer <token> when non-empty.
	Token string
	// HTTPClient overrides the default client; it must have a sensible timeout.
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
	Message    string
}

func (e *APIError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("admission client: HTTP %d", e.StatusCode)
	}
	return fmt.Sprintf("admission client: HTTP %d: %s", e.StatusCode, e.Message)
}

// New creates a client for baseURL.
func New(baseURL, token string) (*Client, error) {
	return NewWithConfig(Config{BaseURL: baseURL, Token: token})
}

// NewWithConfig creates a client from cfg.
func NewWithConfig(cfg Config) (*Client, error) {
	parsed, err := url.Parse(strings.TrimSpace(cfg.BaseURL))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, fmt.Errorf("admission client: invalid base URL %q", cfg.BaseURL)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, fmt.Errorf("admission client: unsupported URL scheme %q", parsed.Scheme)
	}
	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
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
	limited := io.LimitReader(resp.Body, maxResponseBytes)
	data, err := io.ReadAll(limited)
	if err != nil {
		return fmt.Errorf("admission client: read response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		apiErr := &APIError{StatusCode: resp.StatusCode}
		var decoded admission.ErrorResponse
		if json.Unmarshal(data, &decoded) == nil && decoded.Error != "" {
			apiErr.Message = decoded.Error
		} else {
			apiErr.Message = strings.TrimSpace(string(data))
		}
		return apiErr
	}
	if out == nil || len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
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

// Activate moves a pending lease to active.
func (c *Client) Activate(ctx context.Context, leaseID string) (admission.LeaseResponse, error) {
	return c.transition(ctx, "/activate", leaseID)
}

// Unreserve moves a pending lease to failed.
func (c *Client) Unreserve(ctx context.Context, leaseID string) (admission.LeaseResponse, error) {
	return c.transition(ctx, "/unreserve", leaseID)
}

// Complete releases an active lease.
func (c *Client) Complete(ctx context.Context, leaseID string) (admission.LeaseResponse, error) {
	return c.transition(ctx, "/complete", leaseID)
}

// Abort moves an active or pending lease to failed.
func (c *Client) Abort(ctx context.Context, leaseID string) (admission.LeaseResponse, error) {
	return c.transition(ctx, "/abort", leaseID)
}

// Heartbeat records activity on a live lease.
func (c *Client) Heartbeat(ctx context.Context, leaseID string) (admission.LeaseResponse, error) {
	return c.transition(ctx, "/heartbeat", leaseID)
}

func (c *Client) transition(ctx context.Context, path, leaseID string) (admission.LeaseResponse, error) {
	var resp admission.LeaseResponse
	err := c.do(ctx, http.MethodPost, path, admission.LeaseIDRequest{LeaseID: leaseID}, &resp)
	return resp, err
}

// Status returns the journal position and lease views.
func (c *Client) Status(ctx context.Context) (admission.StatusResponse, error) {
	var resp admission.StatusResponse
	err := c.do(ctx, http.MethodGet, "/status", nil, &resp)
	return resp, err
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
	resp, err := c.Activate(ctx, leaseID)
	if err != nil {
		return model.Lease{}, err
	}
	return leaseFromView(resp.Lease), nil
}

// UnreserveLease releases a pending lease and returns the shared model.
func (c *Client) UnreserveLease(ctx context.Context, leaseID string) (model.Lease, error) {
	resp, err := c.Unreserve(ctx, leaseID)
	if err != nil {
		return model.Lease{}, err
	}
	return leaseFromView(resp.Lease), nil
}

// CompleteLease completes an active lease and returns the shared model.
func (c *Client) CompleteLease(ctx context.Context, leaseID string) (model.Lease, error) {
	resp, err := c.Complete(ctx, leaseID)
	if err != nil {
		return model.Lease{}, err
	}
	return leaseFromView(resp.Lease), nil
}

// AbortLease fails a live lease and returns the shared model.
func (c *Client) AbortLease(ctx context.Context, leaseID string) (model.Lease, error) {
	resp, err := c.Abort(ctx, leaseID)
	if err != nil {
		return model.Lease{}, err
	}
	return leaseFromView(resp.Lease), nil
}

// HeartbeatLease refreshes a live lease and returns the shared model.
func (c *Client) HeartbeatLease(ctx context.Context, leaseID string) (model.Lease, error) {
	resp, err := c.Heartbeat(ctx, leaseID)
	if err != nil {
		return model.Lease{}, err
	}
	return leaseFromView(resp.Lease), nil
}
