package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	corev1 "k8s.io/api/core/v1"
)

const (
	// multiCardSelectionPath is the admission selection-and-reservation
	// endpoint assumed by this branch. The parallel admission implementation
	// owns the final route; align this constant and the request fields during
	// integration.
	multiCardSelectionPath = "/reserve-selection"

	// multiCardSelectionSource identifies multi-card DRA selection leases.
	multiCardSelectionSource = "multicard-dra"
)

// selectionPod is the Pod identity and one-card resource request sent to the
// admission selection interface. It intentionally carries only the fields in
// the agreed selection contract; tenant and sensitivity can be added when the
// admission endpoint accepts them.
type selectionPod struct {
	ID        string `json:"id"`
	Slices    int    `json:"slices"`
	MemoryMiB int64  `json:"memory_mib"`
}

// selectionRequest is the POST /reserve-selection request body.
type selectionRequest struct {
	Pod          selectionPod `json:"pod"`
	ClaimID      string       `json:"claim_id"`
	AllocationID string       `json:"allocation_id"`
	RequestID    string       `json:"request_id"`
	Source       string       `json:"source"`
	// Zone optionally carries the Pod's topology.kubernetes.io/zone node
	// selector so admission restricts selection to cards on nodes in that zone.
	Zone string `json:"zone,omitempty"`
}

const zoneNodeSelectorKey = "topology.kubernetes.io/zone"

func podSelectionZone(pod *corev1.Pod) string {
	if pod == nil {
		return ""
	}
	return strings.TrimSpace(pod.Spec.NodeSelector[zoneNodeSelectorKey])
}

// selectionClient is the admission selection-and-reservation surface.
type selectionClient interface {
	ReserveSelection(ctx context.Context, request selectionRequest) (admission.LeaseResponse, error)
}

// selectionHTTPClient calls POST /reserve-selection on the admission service.
type selectionHTTPClient struct {
	baseURL string
	token   string
	http    *http.Client
}

func newSelectionHTTPClient(baseURL, token string, httpClient *http.Client) (*selectionHTTPClient, error) {
	parsed, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" || parsed.Hostname() == "" {
		return nil, fmt.Errorf("lease-gate-controller: invalid selection base URL %q", baseURL)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("lease-gate-controller: unsupported selection URL scheme %q", parsed.Scheme)
	}
	if parsed.User != nil {
		return nil, errors.New("lease-gate-controller: selection base URL must not include user info")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, errors.New("lease-gate-controller: selection base URL must not include a query or fragment")
	}
	parsed.Scheme = scheme
	var client *http.Client
	if httpClient == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	} else {
		copied := *httpClient
		client = &copied
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &selectionHTTPClient{
		baseURL: strings.TrimRight(parsed.String(), "/"),
		token:   token,
		http:    client,
	}, nil
}

func (c *selectionHTTPClient) ReserveSelection(ctx context.Context, request selectionRequest) (admission.LeaseResponse, error) {
	if c == nil || c.http == nil {
		return admission.LeaseResponse{}, errors.New("lease-gate-controller: selection client is not configured")
	}
	data, err := json.Marshal(request)
	if err != nil {
		return admission.LeaseResponse{}, fmt.Errorf("selection: encode request: %w", err)
	}
	httpRequest, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+multiCardSelectionPath, bytes.NewReader(data))
	if err != nil {
		return admission.LeaseResponse{}, fmt.Errorf("selection: build request: %w", err)
	}
	httpRequest.Header.Set("Content-Type", "application/json")
	if c.token != "" {
		httpRequest.Header.Set("Authorization", "Bearer "+c.token)
	}
	response, err := c.http.Do(httpRequest)
	if err != nil {
		return admission.LeaseResponse{}, fmt.Errorf("selection: %s %s: %w", http.MethodPost, multiCardSelectionPath, err)
	}
	defer response.Body.Close()
	limited := io.LimitReader(response.Body, maxSelectionResponseBytes+1)
	body, err := io.ReadAll(limited)
	if err != nil {
		return admission.LeaseResponse{}, fmt.Errorf("selection: read response: %w", err)
	}
	if len(body) > maxSelectionResponseBytes {
		return admission.LeaseResponse{}, fmt.Errorf("selection: response exceeds %d bytes", maxSelectionResponseBytes)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		apiError := &admissionclient.APIError{StatusCode: response.StatusCode}
		var decoded admission.ErrorResponse
		if json.Unmarshal(body, &decoded) == nil && (decoded.Error != "" || decoded.Code != "" || decoded.LeaseID != "") {
			apiError.Code = decoded.Code
			apiError.LeaseID = decoded.LeaseID
			if decoded.Error != "" {
				apiError.Message = decoded.Error
			} else {
				apiError.Message = strings.TrimSpace(string(body))
			}
		} else {
			apiError.Message = strings.TrimSpace(string(body))
		}
		return admission.LeaseResponse{}, apiError
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return admission.LeaseResponse{}, fmt.Errorf("%w: selection returned an empty JSON response", admissionclient.ErrInvalidResponse)
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	var decoded admission.LeaseResponse
	if err := decoder.Decode(&decoded); err != nil {
		return admission.LeaseResponse{}, fmt.Errorf("%w: selection decode response: %v", admissionclient.ErrInvalidResponse, err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return admission.LeaseResponse{}, fmt.Errorf("%w: selection decode response: trailing data", admissionclient.ErrInvalidResponse)
	}
	if err := validateSelectionResponse(decoded, request); err != nil {
		return admission.LeaseResponse{}, err
	}
	return decoded, nil
}

const maxSelectionResponseBytes = 4 << 20

// validateSelectionResponse enforces the selection response contract: one
// lease matching the requested Pod, claim, allocation, request resources, and
// a live state (or a replayed terminal lease reported to the caller).
func validateSelectionResponse(response admission.LeaseResponse, request selectionRequest) error {
	view := response.Lease
	if strings.TrimSpace(view.ID) == "" {
		return fmt.Errorf("%w: selection: lease id is empty", admissionclient.ErrInvalidResponse)
	}
	if view.PodID != request.Pod.ID {
		return fmt.Errorf("%w: selection: lease %q belongs to pod %q, not %q", admissionclient.ErrInvalidResponse, view.ID, view.PodID, request.Pod.ID)
	}
	if strings.TrimSpace(view.Node) == "" || strings.TrimSpace(view.CardID) == "" || strings.TrimSpace(view.DeviceID) == "" {
		return fmt.Errorf("%w: selection: lease %q is missing node, card_id, or device_id", admissionclient.ErrInvalidResponse, view.ID)
	}
	if view.ClaimID != request.ClaimID {
		return fmt.Errorf("%w: selection: lease %q claim %q does not match %q", admissionclient.ErrInvalidResponse, view.ID, view.ClaimID, request.ClaimID)
	}
	if view.AllocationID != request.AllocationID {
		return fmt.Errorf("%w: selection: lease %q allocation %q does not match %q", admissionclient.ErrInvalidResponse, view.ID, view.AllocationID, request.AllocationID)
	}
	if view.Source != "" && view.Source != request.Source {
		return fmt.Errorf("%w: selection: lease %q source %q does not match %q", admissionclient.ErrInvalidResponse, view.ID, view.Source, request.Source)
	}
	if view.Slices != request.Pod.Slices || view.MemoryMiB != request.Pod.MemoryMiB {
		return fmt.Errorf("%w: selection: lease %q resources %d/%d do not match requested %d/%d",
			admissionclient.ErrInvalidResponse, view.ID, view.Slices, view.MemoryMiB, request.Pod.Slices, request.Pod.MemoryMiB)
	}
	if view.StartMillis < 0 || view.ActivationMillis < 0 || view.EndMillis < 0 || view.LastActiveMillis < 0 || view.PodBoundMillis < 0 {
		return fmt.Errorf("%w: selection: lease %q has a negative timestamp", admissionclient.ErrInvalidResponse, view.ID)
	}
	state := model.LeaseState(view.State)
	switch state {
	case model.LeasePending:
	case model.LeaseActive:
		if view.PodUID == "" || view.ClaimUID == "" {
			return fmt.Errorf("%w: selection: active lease %q is missing bound pod or claim UID", admissionclient.ErrInvalidResponse, view.ID)
		}
	case model.LeaseReleased, model.LeaseExpired, model.LeaseFailed:
		if response.Replayed {
			return &admission.TerminalLeaseError{Lease: view}
		}
		return fmt.Errorf("%w: selection: lease %q has terminal state %q without replay", admissionclient.ErrInvalidResponse, view.ID, view.State)
	default:
		return fmt.Errorf("%w: selection: lease %q has invalid state %q", admissionclient.ErrInvalidResponse, view.ID, view.State)
	}
	if view.PodBoundMillis > 0 && view.PodUID == "" {
		return fmt.Errorf("%w: selection: lease %q has pod_bound_millis without pod_uid", admissionclient.ErrInvalidResponse, view.ID)
	}
	return nil
}
