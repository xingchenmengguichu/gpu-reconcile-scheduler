package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	admission "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	listers "k8s.io/client-go/listers/core/v1"
)

const (
	defaultRetryBase = time.Second
	defaultRetryMax  = 30 * time.Second

	// maxTerminalCreateReplayRetries bounds how many fresh request IDs one
	// reconcile attempt derives from live terminal create replay replies.
	// Recorded terminal leases found through admission status advance the
	// deterministic lineage without consuming this budget.
	maxTerminalCreateReplayRetries = 3

	// maxCompactedCreateReplayRetries bounds how many consecutive compacted
	// tombstones one reconcile attempt walks. Compaction removes the terminal
	// lease, so admission status cannot skip that link without one Reserve
	// probe per tombstone. The larger bound still prevents spinning on a broken
	// server while handling long histories of compacted predecessor leases.
	maxCompactedCreateReplayRetries = 32
)

// admissionClient is the subset of the admission HTTP client used by the
// lease gate controller. The controller never keeps a lease ledger; admission
// remains the single authority for reservation, binding, activation, and
// status reads.
type admissionClient interface {
	Reserve(ctx context.Context, request admission.AdmitRequest) (admission.LeaseResponse, error)
	BindWithRequestID(ctx context.Context, request admission.BindRequest) (admission.LeaseResponse, error)
	ActivateWithRequestID(ctx context.Context, leaseID, requestID string) (admission.LeaseResponse, error)
	StatusLeases(ctx context.Context) ([]model.Lease, error)
}

type podSource interface {
	ListPods(ctx context.Context) ([]*corev1.Pod, error)
}

type directPodSource struct {
	client    kubernetes.Interface
	namespace string
}

func (s directPodSource) ListPods(ctx context.Context) ([]*corev1.Pod, error) {
	list, err := s.client.CoreV1().Pods(s.namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list pods: %w", err)
	}
	out := make([]*corev1.Pod, 0, len(list.Items))
	for i := range list.Items {
		out = append(out, &list.Items[i])
	}
	return out, nil
}

type kubePodSource struct {
	lister    listers.PodLister
	namespace string
}

func (s kubePodSource) ListPods(context.Context) ([]*corev1.Pod, error) {
	var (
		pods []*corev1.Pod
		err  error
	)
	if s.namespace != "" {
		pods, err = s.lister.Pods(s.namespace).List(labels.Everything())
	} else {
		pods, err = s.lister.List(labels.Everything())
	}
	if err != nil {
		return nil, fmt.Errorf("list pods: %w", err)
	}
	return pods, nil
}

type retryState struct {
	attempts    int
	nextAttempt time.Time
}

// Controller enrolls gated GPU Pods into the active single-node loop by
// reserving, binding, and activating one admission lease and then annotating
// and ungating the Pod. Failures keep the scheduling gate in place and retry
// with bounded exponential backoff.
type Controller struct {
	client             kubernetes.Interface
	admission          admissionClient
	pods               podSource
	namespace          string
	node               string
	card               string
	retryBase          time.Duration
	retryMax           time.Duration
	unscheduledTimeout time.Duration
	now                func() time.Time
	registry           *metrics.Registry
	mu                 sync.Mutex
	retries            map[string]*retryState
	// multiCard enables the opt-in per-card DRA selection path. A nil value
	// keeps the default single-card behavior and its -card requirement.
	multiCard *multiCardOptions
}

func newController(client kubernetes.Interface, pods podSource, leaseAPI admissionClient, node, card string, retryBase, retryMax time.Duration) *Controller {
	if retryBase <= 0 {
		retryBase = defaultRetryBase
	}
	if retryMax <= 0 {
		retryMax = defaultRetryMax
	}
	if retryBase > retryMax {
		retryBase = retryMax
	}
	return &Controller{
		client:    client,
		admission: leaseAPI,
		pods:      pods,
		node:      node,
		card:      card,
		retryBase: retryBase,
		retryMax:  retryMax,
		now:       time.Now,
		registry:  metrics.New(),
		retries:   make(map[string]*retryState),
	}
}

type gatedPod struct {
	pod     *corev1.Pod
	request podRequest
}

// ReconcileOnce processes every eligible gated GPU Pod that is due for an
// attempt. Pod-level failures are joined and returned after all due Pods have
// been considered; the scheduling gate stays in place for each failed Pod.
func (c *Controller) ReconcileOnce(ctx context.Context) (err error) {
	if c == nil || c.client == nil || c.admission == nil || c.pods == nil {
		return errors.New("lease-gate-controller: kube client, pod source, and admission client are required")
	}
	defer func() {
		if c.registry == nil {
			return
		}
		outcome := "ok"
		if err != nil {
			outcome = "error"
		}
		c.registry.Add("lease_gate_controller_reconcile_total", metrics.Labels{"outcome": outcome}, 1)
	}()
	if c.multiCard == nil {
		if strings.TrimSpace(c.card) == "" {
			return errors.New("lease-gate-controller: -card is required")
		}
	} else if c.multiCard.Selection == nil {
		return errors.New("lease-gate-controller: multi-card admission selection client is required")
	}
	pods, err := c.pods.ListPods(ctx)
	if err != nil {
		return err
	}
	now := c.nowTime()
	var (
		candidates []gatedPod
		errorsOut  []error
		present    = make(map[string]struct{}, len(pods))
	)
	for _, pod := range pods {
		if pod == nil {
			continue
		}
		if c.namespace != "" && pod.Namespace != c.namespace {
			continue
		}
		uid := string(pod.UID)
		if uid != "" {
			present[uid] = struct{}{}
		}
		var (
			eligible      bool
			request       podRequest
			conversionErr error
		)
		if c.multiCard != nil {
			eligible, request, conversionErr = eligibleMultiCardPod(pod, c.multiCard.claimPrefix())
		} else {
			eligible, request, conversionErr = eligibleGatedPod(pod)
		}
		if !eligible {
			if uid != "" {
				c.clearRetry(uid)
			}
			continue
		}
		if conversionErr != nil {
			if uid == "" {
				errorsOut = append(errorsOut, fmt.Errorf("pod %s/%s: %w", pod.Namespace, pod.Name, conversionErr))
				continue
			}
			if !c.retryAllowed(uid, now) {
				continue
			}
			c.recordFailure(uid, now)
			errorsOut = append(errorsOut, fmt.Errorf("pod %s/%s: %w", pod.Namespace, pod.Name, conversionErr))
			continue
		}
		if uid == "" {
			errorsOut = append(errorsOut, fmt.Errorf("pod %s/%s has no UID", pod.Namespace, pod.Name))
			continue
		}
		candidates = append(candidates, gatedPod{pod: pod, request: request})
	}
	c.pruneRetries(present)
	if c.multiCard != nil {
		errorsOut = append(errorsOut, c.reconcileOrphanMultiCardClaims(ctx, pods, now)...)
	}
	if len(candidates) == 0 {
		if c.unscheduledTimeout > 0 {
			errorsOut = append(errorsOut, c.reconcileUnscheduledTimeouts(ctx, pods, now)...)
		}
		return errors.Join(errorsOut...)
	}
	node := ""
	if c.multiCard == nil || strings.TrimSpace(c.node) != "" {
		var resolveErr error
		node, resolveErr = c.resolveNode(ctx)
		if resolveErr != nil {
			for _, candidate := range candidates {
				uid := string(candidate.pod.UID)
				if !c.retryAllowed(uid, now) {
					continue
				}
				c.recordFailure(uid, now)
			}
			errorsOut = append(errorsOut, resolveErr)
			return errors.Join(errorsOut...)
		}
	}
	for _, candidate := range candidates {
		uid := string(candidate.pod.UID)
		if !c.retryAllowed(uid, now) {
			continue
		}
		var reconcileErr error
		if c.multiCard != nil {
			reconcileErr = c.reconcileMultiCardPod(ctx, candidate, node)
		} else {
			reconcileErr = c.reconcilePod(ctx, candidate, node)
		}
		if err := reconcileErr; err != nil {
			c.recordFailure(uid, now)
			errorsOut = append(errorsOut, fmt.Errorf("pod %s/%s: %w", candidate.pod.Namespace, candidate.pod.Name, err))
			continue
		}
		c.clearRetry(uid)
	}
	if c.unscheduledTimeout > 0 {
		errorsOut = append(errorsOut, c.reconcileUnscheduledTimeouts(ctx, pods, now)...)
	}
	return errors.Join(errorsOut...)
}

func eligibleGatedPod(pod *corev1.Pod) (bool, podRequest, error) {
	if pod == nil || pod.DeletionTimestamp != nil {
		return false, podRequest{}, nil
	}
	switch pod.Status.Phase {
	case corev1.PodSucceeded, corev1.PodFailed:
		return false, podRequest{}, nil
	}
	if !hasSchedulingGate(pod) || hasResourceClaims(pod) {
		return false, podRequest{}, nil
	}
	request, err := convertPod(pod)
	if err != nil {
		return true, podRequest{}, err
	}
	if request.slices == 0 && request.memoryMiB == 0 {
		return false, podRequest{}, nil
	}
	return true, request, nil
}

func (c *Controller) resolveNode(ctx context.Context) (string, error) {
	if strings.TrimSpace(c.node) != "" {
		return strings.TrimSpace(c.node), nil
	}
	nodes, err := c.client.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return "", fmt.Errorf("list nodes: %w", err)
	}
	if len(nodes.Items) != 1 {
		return "", fmt.Errorf("lease-gate-controller: -node is empty and the cluster has %d nodes; single-node scope requires exactly one", len(nodes.Items))
	}
	name := strings.TrimSpace(nodes.Items[0].Name)
	if name == "" {
		return "", errors.New("lease-gate-controller: discovered node has no name")
	}
	return name, nil
}

func (c *Controller) reconcilePod(ctx context.Context, candidate gatedPod, node string) error {
	pod := candidate.pod
	uid := string(pod.UID)
	request := candidate.request
	annotations := pod.Annotations
	leaseID := strings.TrimSpace(annotations[annotationLeaseID])
	annotatedCard := strings.TrimSpace(annotations[annotationLeaseCardID])
	annotatedNode := strings.TrimSpace(annotations[annotationLeaseNode])
	if leaseID == "" {
		if annotatedCard != "" || annotatedNode != "" {
			return fmt.Errorf("pod has partial lease annotations without %s", annotationLeaseID)
		}
		if err := c.reserveBindActivate(ctx, pod, request, node, uid); err != nil {
			return err
		}
		return nil
	}
	return c.continueAnnotatedPod(ctx, pod, node, uid, leaseID, annotatedCard, annotatedNode)
}

func (c *Controller) reserveBindActivate(ctx context.Context, pod *corev1.Pod, request podRequest, node, uid string) error {
	card := strings.TrimSpace(c.card)
	reserved, err := c.reserveCreateLease(ctx, pod, request, node, card, uid)
	if err != nil {
		return err
	}
	expectation := expectLeaseForPod(pod, request, node, card)
	expectation.AllowedStates = []model.LeaseState{model.LeasePending, model.LeaseActive}
	if err := verifyLeaseSnapshot(leaseSnapshotFromView(reserved.Lease), expectation); err != nil {
		return fmt.Errorf("reserve lease: %w", err)
	}
	activated, err := c.bindAndActivate(ctx, reserved.Lease.ID, pod, request, node, card)
	if err != nil {
		return err
	}
	updated, err := c.annotatePod(ctx, pod, activated.ID, activated.CardID, activated.Node)
	if err != nil {
		return err
	}
	return c.removeSchedulingGate(ctx, updated, request, activated.ID, node, card)
}

// reserveCreateLease reserves one pending lease for the Pod. Admission reports
// an idempotent create replay that resolved to a terminal lease as
// *admission.TerminalLeaseError (and, defensively, a terminal lease view with a
// nil error), and a compacted terminal as a request_compacted API error that
// carries the removed lease ID. Such a replay cannot become live again, so the
// controller derives a deterministic successor request ID from the terminal
// lease ID. After the first replay the controller reads admission status and
// skips every recorded terminal lease in the same deterministic lineage, so
// long histories and compaction tombstones advance without consuming the
// bounded retry budget. Each retry derives at most
// maxTerminalCreateReplayRetries fresh request IDs from replay replies; live
// pending and active leases keep their request IDs and remain idempotent.
func (c *Controller) reserveCreateLease(ctx context.Context, pod *corev1.Pod, request podRequest, node, card, uid string) (admission.LeaseResponse, error) {
	requestID := createRequestID(uid, node, card)
	var (
		statusLoaded     bool
		statusIndex      map[string]model.Lease
		terminalRetries  int
		compactedRetries int
		recovered        bool
	)
	loadStatus := func() (map[string]model.Lease, error) {
		if statusLoaded {
			return statusIndex, nil
		}
		leases, err := c.admission.StatusLeases(ctx)
		if err != nil {
			return nil, fmt.Errorf("reserve lease: read admission leases: %w", err)
		}
		index, err := indexLineageLeases(leases)
		if err != nil {
			return nil, fmt.Errorf("reserve lease: %w", err)
		}
		statusIndex = index
		statusLoaded = true
		return statusIndex, nil
	}
	for {
		reserved, err := c.admission.Reserve(ctx, admission.AdmitRequest{
			Pod: protocol.Pod{
				ID:          request.id,
				Slices:      request.slices,
				MemoryMiB:   request.memoryMiB,
				Priority:    request.priority,
				PrioritySet: request.prioritySet,
				Tenant:      request.tenant,
				Sensitive:   request.sensitive,
			},
			Node:      node,
			CardID:    card,
			RequestID: requestID,
		})
		if err == nil {
			if isTerminalLeaseState(model.LeaseState(reserved.Lease.State)) {
				return admission.LeaseResponse{}, fmt.Errorf(
					"reserve lease: unexpected terminal lease %q in state %q without replay",
					reserved.Lease.ID, reserved.Lease.State,
				)
			}
			if recovered {
				c.countTerminalCreateReplay("recovered")
			}
			return reserved, nil
		}
		terminalLeaseID, terminalState, compacted, ok := terminalCreateReplayFromError(err)
		if !ok {
			return admission.LeaseResponse{}, fmt.Errorf("reserve lease: %w", err)
		}
		if terminalLeaseID == "" {
			if compacted {
				return admission.LeaseResponse{}, fmt.Errorf("reserve lease: compacted create replay has no lease ID: %w", err)
			}
			return admission.LeaseResponse{}, fmt.Errorf("reserve lease: terminal create replay has no lease ID: %w", err)
		}
		retryLimit := maxTerminalCreateReplayRetries
		retryCount := &terminalRetries
		if compacted {
			retryLimit = maxCompactedCreateReplayRetries
			retryCount = &compactedRetries
		}
		if *retryCount >= retryLimit {
			c.countTerminalCreateReplay("exhausted")
			if compacted {
				return admission.LeaseResponse{}, fmt.Errorf(
					"reserve lease: terminal create replay retry limit %d reached after lease %q: %w",
					retryLimit, terminalLeaseID, err,
				)
			}
			return admission.LeaseResponse{}, fmt.Errorf(
				"reserve lease: terminal create replay retry limit %d reached after lease %q in state %q: %w",
				retryLimit, terminalLeaseID, terminalState, err,
			)
		}
		nextRequestID := createRequestIDAfterTerminal(uid, node, card, terminalLeaseID)
		*retryCount++
		recovered = true
		c.countTerminalCreateReplay("retry")
		slog.Warn("terminal create replay; retrying with fresh request ID",
			"namespace", pod.Namespace,
			"pod", pod.Name,
			"pod_uid", uid,
			"lease", terminalLeaseID,
			"lease_state", terminalState,
			"compacted", compacted,
			"previous_request_id", requestID,
			"request_id", nextRequestID,
			"attempt", *retryCount,
			"retry_limit", retryLimit,
		)
		requestID = nextRequestID
		index, statusErr := loadStatus()
		if statusErr != nil {
			return admission.LeaseResponse{}, statusErr
		}
		advanced, advanceErr := advanceLineageThroughStatus(index, node, card, uid, requestID)
		if advanceErr != nil {
			return admission.LeaseResponse{}, fmt.Errorf("reserve lease: %w", advanceErr)
		}
		requestID = advanced
	}
}

// terminalCreateReplayFromError extracts the terminal lease identity from an
// admission create replay. It recognizes the HTTP API request_compacted error
// and its typed in-process equivalent; it never parses error messages.
func terminalCreateReplayFromError(err error) (leaseID string, state model.LeaseState, compacted bool, ok bool) {
	var terminalError *admission.TerminalLeaseError
	if errors.As(err, &terminalError) && terminalError != nil {
		return strings.TrimSpace(terminalError.Lease.ID), model.LeaseState(terminalError.Lease.State), false, true
	}
	var compactedError *lease.RequestCompactedError
	if errors.As(err, &compactedError) && compactedError != nil {
		return strings.TrimSpace(compactedError.LeaseID), compactedError.State, true, true
	}
	var apiError *admissionclient.APIError
	if errors.As(err, &apiError) && apiError != nil && apiError.IsRequestCompacted() {
		return strings.TrimSpace(apiError.LeaseID), "", true, true
	}
	return "", "", false, false
}

func indexLineageLeases(leases []model.Lease) (map[string]model.Lease, error) {
	index := make(map[string]model.Lease, len(leases))
	for _, record := range leases {
		if record.RequestID == "" {
			continue
		}
		if _, exists := index[record.RequestID]; exists {
			return nil, fmt.Errorf("admission returned multiple leases for request ID %q", record.RequestID)
		}
		index[record.RequestID] = record
	}
	return index, nil
}

// advanceLineageThroughStatus follows the deterministic create lineage from
// startRequestID through terminal leases recorded on admission. It stops at the
// first live lease request ID or the first request ID with no recorded lease,
// which is either a fresh successor or a compacted tombstone probed by Reserve.
func advanceLineageThroughStatus(index map[string]model.Lease, node, card, uid, startRequestID string) (string, error) {
	current := startRequestID
	visited := make(map[string]struct{})
	for {
		if _, seen := visited[current]; seen {
			return "", fmt.Errorf("terminal create replay lineage repeats request ID %q", current)
		}
		visited[current] = struct{}{}
		record, found := index[current]
		if !found {
			return current, nil
		}
		switch record.State {
		case model.LeasePending, model.LeaseActive:
			return current, nil
		case model.LeaseReleased, model.LeaseExpired, model.LeaseFailed:
			if strings.TrimSpace(record.ID) == "" {
				return "", fmt.Errorf("recorded terminal lease for request ID %q has no lease ID", current)
			}
			current = createRequestIDAfterTerminal(uid, node, card, record.ID)
		default:
			return "", fmt.Errorf("recorded lease %q has invalid state %q", record.ID, record.State)
		}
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

func (c *Controller) countTerminalCreateReplay(outcome string) {
	if c.registry == nil {
		return
	}
	c.registry.Add("lease_gate_controller_terminal_create_replays_total", metrics.Labels{"outcome": outcome}, 1)
}

func (c *Controller) bindAndActivate(ctx context.Context, leaseID string, pod *corev1.Pod, request podRequest, node, card string) (admission.LeaseView, error) {
	bound, err := c.admission.BindWithRequestID(ctx, admission.BindRequest{
		LeaseID:   leaseID,
		PodUID:    string(pod.UID),
		RequestID: transitionRequestID("bind", leaseID),
	})
	if err != nil {
		return admission.LeaseView{}, fmt.Errorf("bind lease %q: %w", leaseID, err)
	}
	expectation := expectLeaseForPod(pod, request, node, card)
	expectation.LeaseID = leaseID
	expectation.RequirePodUID = true
	expectation.AllowedStates = []model.LeaseState{model.LeasePending, model.LeaseActive}
	if err := verifyLeaseSnapshot(leaseSnapshotFromView(bound.Lease), expectation); err != nil {
		return admission.LeaseView{}, fmt.Errorf("bind lease %q: %w", leaseID, err)
	}
	if model.LeaseState(bound.Lease.State) == model.LeaseActive {
		return bound.Lease, nil
	}
	activated, err := c.admission.ActivateWithRequestID(ctx, leaseID, transitionRequestID("activate", leaseID))
	if err != nil {
		return admission.LeaseView{}, fmt.Errorf("activate lease %q: %w", leaseID, err)
	}
	expectation.AllowedStates = []model.LeaseState{model.LeaseActive}
	if err := verifyLeaseSnapshot(leaseSnapshotFromView(activated.Lease), expectation); err != nil {
		return admission.LeaseView{}, fmt.Errorf("activate lease %q: %w", leaseID, err)
	}
	return activated.Lease, nil
}

func (c *Controller) annotatePod(ctx context.Context, pod *corev1.Pod, leaseID, card, node string) (*corev1.Pod, error) {
	if err := requirePodPreconditions(pod); err != nil {
		return nil, fmt.Errorf("annotate pod: %w", err)
	}
	operations := []jsonPatchOperation{
		{Operation: "test", Path: "/metadata/uid", Value: string(pod.UID)},
		{Operation: "test", Path: "/metadata/resourceVersion", Value: pod.ResourceVersion},
	}
	if len(pod.Annotations) == 0 {
		operations = append(operations, jsonPatchOperation{
			Operation: "add",
			Path:      "/metadata/annotations",
			Value: map[string]string{
				annotationLeaseID:     leaseID,
				annotationLeaseCardID: card,
				annotationLeaseNode:   node,
			},
		})
	} else {
		for _, item := range []struct {
			key   string
			value string
		}{
			{annotationLeaseID, leaseID},
			{annotationLeaseCardID, card},
			{annotationLeaseNode, node},
		} {
			operations = append(operations, jsonPatchOperation{
				Operation: "add",
				Path:      "/metadata/annotations/" + escapeJSONPointer(item.key),
				Value:     item.value,
			})
		}
	}
	patch, err := json.Marshal(operations)
	if err != nil {
		return nil, fmt.Errorf("encode pod annotation patch: %w", err)
	}
	updated, err := c.client.CoreV1().Pods(pod.Namespace).Patch(ctx, pod.Name, types.JSONPatchType, patch, metav1.PatchOptions{})
	if err != nil {
		return nil, fmt.Errorf("annotate pod: %w", err)
	}
	if updated.Annotations[annotationLeaseID] != leaseID ||
		updated.Annotations[annotationLeaseCardID] != card ||
		updated.Annotations[annotationLeaseNode] != node {
		return nil, fmt.Errorf("annotate pod: patched pod did not retain lease annotations")
	}
	if string(updated.UID) != string(pod.UID) {
		return nil, fmt.Errorf("annotate pod: pod UID changed from %q to %q", string(pod.UID), string(updated.UID))
	}
	return updated, nil
}

func (c *Controller) removeSchedulingGate(ctx context.Context, pod *corev1.Pod, request podRequest, leaseID, node, card string) error {
	return c.removeSchedulingGateWithExpectation(ctx, pod, request, leaseID, node, card, leaseExpectation{})
}

func (c *Controller) removeSchedulingGateWithExpectation(ctx context.Context, pod *corev1.Pod, request podRequest, leaseID, node, card string, extra leaseExpectation) error {
	if pod == nil {
		return errors.New("remove scheduling gate: pod is nil")
	}
	if err := requirePodPreconditions(pod); err != nil {
		return fmt.Errorf("remove scheduling gate: %w", err)
	}
	if leaseID != "" && strings.TrimSpace(pod.Annotations[annotationLeaseID]) != leaseID {
		return fmt.Errorf("pod lease annotation changed before scheduling gate removal")
	}
	if strings.TrimSpace(pod.Annotations[annotationLeaseCardID]) != card ||
		strings.TrimSpace(pod.Annotations[annotationLeaseNode]) != node {
		return fmt.Errorf("pod lease annotations do not match before scheduling gate removal")
	}
	if err := c.verifyLiveLeaseForPodExpectation(ctx, pod, request, leaseID, node, card, model.LeaseActive, extra); err != nil {
		return fmt.Errorf("remove scheduling gate: %w", err)
	}
	if !hasSchedulingGate(pod) {
		return nil
	}
	remaining := make([]corev1.PodSchedulingGate, 0, len(pod.Spec.SchedulingGates))
	for _, gate := range pod.Spec.SchedulingGates {
		if gate.Name != schedulingGateName {
			remaining = append(remaining, gate)
		}
	}
	operations := []jsonPatchOperation{
		{Operation: "test", Path: "/metadata/uid", Value: string(pod.UID)},
		{Operation: "test", Path: "/metadata/resourceVersion", Value: pod.ResourceVersion},
		{Operation: "replace", Path: "/spec/schedulingGates", Value: remaining},
	}
	patch, err := json.Marshal(operations)
	if err != nil {
		return fmt.Errorf("encode scheduling gate patch: %w", err)
	}
	updated, err := c.client.CoreV1().Pods(pod.Namespace).Patch(ctx, pod.Name, types.JSONPatchType, patch, metav1.PatchOptions{})
	if err != nil {
		return fmt.Errorf("remove scheduling gate: %w", err)
	}
	if hasSchedulingGate(updated) {
		return errors.New("remove scheduling gate: patched pod still has the scheduling gate")
	}
	return nil
}

func (c *Controller) continueAnnotatedPod(ctx context.Context, pod *corev1.Pod, node, uid, leaseID, annotatedCard, annotatedNode string) error {
	card := strings.TrimSpace(c.card)
	if annotatedCard == "" || annotatedNode == "" {
		return fmt.Errorf("lease annotation %q is missing %s or %s", leaseID, annotationLeaseCardID, annotationLeaseNode)
	}
	if annotatedCard != card {
		return fmt.Errorf("lease annotation card %q does not match configured card %q", annotatedCard, card)
	}
	if annotatedNode != node {
		return fmt.Errorf("lease annotation node %q does not match configured node %q", annotatedNode, node)
	}
	request, err := convertPod(pod)
	if err != nil {
		return err
	}
	leases, err := c.admission.StatusLeases(ctx)
	if err != nil {
		return fmt.Errorf("read admission leases: %w", err)
	}
	var found *model.Lease
	for i := range leases {
		if leases[i].ID != leaseID {
			continue
		}
		if found != nil {
			return fmt.Errorf("admission returned lease %q more than once", leaseID)
		}
		found = &leases[i]
	}
	if found == nil {
		return fmt.Errorf("annotated lease %q was not found at admission", leaseID)
	}
	expectation := expectLeaseForPod(pod, request, node, card)
	expectation.LeaseID = leaseID
	expectation.AllowedStates = []model.LeaseState{model.LeasePending, model.LeaseActive}
	if err := verifyLeaseSnapshot(leaseSnapshotFromLease(*found), expectation); err != nil {
		return fmt.Errorf("annotated lease %q: %w", leaseID, err)
	}
	switch found.State {
	case model.LeaseActive:
		return c.removeSchedulingGate(ctx, pod, request, leaseID, node, card)
	case model.LeasePending:
		if _, err := c.bindAndActivate(ctx, leaseID, pod, request, node, card); err != nil {
			return err
		}
		return c.removeSchedulingGate(ctx, pod, request, leaseID, node, card)
	default:
		return fmt.Errorf("annotated lease %q is in terminal state %q", leaseID, found.State)
	}
}

type leaseSnapshot struct {
	ID           string
	PodID        string
	PodUID       string
	Node         string
	CardID       string
	State        model.LeaseState
	Slices       int
	MemoryMiB    int64
	ClaimID      string
	ClaimUID     string
	AllocationID string
	DeviceID     string
	PartitionID  string
	Source       string
}

func leaseSnapshotFromView(view admission.LeaseView) leaseSnapshot {
	return leaseSnapshot{
		ID:           view.ID,
		PodID:        view.PodID,
		PodUID:       view.PodUID,
		Node:         view.Node,
		CardID:       view.CardID,
		State:        model.LeaseState(view.State),
		Slices:       view.Slices,
		MemoryMiB:    view.MemoryMiB,
		ClaimID:      view.ClaimID,
		ClaimUID:     view.ClaimUID,
		AllocationID: view.AllocationID,
		DeviceID:     view.DeviceID,
		PartitionID:  view.PartitionID,
		Source:       view.Source,
	}
}

func leaseSnapshotFromLease(record model.Lease) leaseSnapshot {
	return leaseSnapshot{
		ID:           record.ID,
		PodID:        record.PodID,
		PodUID:       record.PodUID,
		Node:         record.Placement.Node,
		CardID:       record.Placement.CardID,
		State:        record.State,
		Slices:       record.Slices,
		MemoryMiB:    record.MemoryMiB,
		ClaimID:      record.ClaimID,
		ClaimUID:     record.ClaimUID,
		AllocationID: record.AllocationID,
		DeviceID:     record.DeviceID,
		PartitionID:  record.PartitionID,
		Source:       record.Source,
	}
}

type leaseExpectation struct {
	LeaseID         string
	PodID           string
	PodUID          string
	Node            string
	CardID          string
	Slices          int
	MemoryMiB       int64
	AllowedStates   []model.LeaseState
	RequirePodUID   bool
	ClaimID         string
	ClaimUID        string
	AllocationID    string
	DeviceID        string
	PartitionID     string
	MatchPartition  bool
	Source          string
	MatchSource     bool
	RequireClaimUID bool
}

func expectLeaseForPod(pod *corev1.Pod, request podRequest, node, card string) leaseExpectation {
	expectation := leaseExpectation{
		PodID:     podIdentity(pod),
		Node:      node,
		CardID:    card,
		Slices:    request.slices,
		MemoryMiB: request.memoryMiB,
	}
	if pod != nil {
		expectation.PodUID = string(pod.UID)
	}
	return expectation
}

func verifyLeaseSnapshot(snapshot leaseSnapshot, expectation leaseExpectation) error {
	if strings.TrimSpace(snapshot.ID) == "" {
		return errors.New("lease response has no lease ID")
	}
	if expectation.LeaseID != "" && snapshot.ID != expectation.LeaseID {
		return fmt.Errorf("lease %q does not match %q", snapshot.ID, expectation.LeaseID)
	}
	if expectation.PodID != "" && snapshot.PodID != expectation.PodID {
		return fmt.Errorf("lease %q belongs to pod %q, not %q", snapshot.ID, snapshot.PodID, expectation.PodID)
	}
	if expectation.PodUID != "" {
		requiresMatch := expectation.RequirePodUID || snapshot.State == model.LeaseActive
		if snapshot.PodUID != "" && snapshot.PodUID != expectation.PodUID {
			return fmt.Errorf("lease %q is bound to pod UID %q, not %q", snapshot.ID, snapshot.PodUID, expectation.PodUID)
		}
		if requiresMatch && snapshot.PodUID != expectation.PodUID {
			return fmt.Errorf("lease %q is not bound to pod UID %q", snapshot.ID, expectation.PodUID)
		}
	}
	if expectation.Node != "" && snapshot.Node != expectation.Node {
		return fmt.Errorf("lease %q is on node %q, not %q", snapshot.ID, snapshot.Node, expectation.Node)
	}
	if expectation.CardID != "" && snapshot.CardID != expectation.CardID {
		return fmt.Errorf("lease %q is on card %q, not %q", snapshot.ID, snapshot.CardID, expectation.CardID)
	}
	if snapshot.Slices != expectation.Slices {
		return fmt.Errorf("lease %q has %d slices, pod requests %d", snapshot.ID, snapshot.Slices, expectation.Slices)
	}
	if snapshot.MemoryMiB != expectation.MemoryMiB {
		return fmt.Errorf("lease %q has %d MiB, pod requests %d MiB", snapshot.ID, snapshot.MemoryMiB, expectation.MemoryMiB)
	}
	if expectation.ClaimID != "" && snapshot.ClaimID != expectation.ClaimID {
		return fmt.Errorf("lease %q has claim %q, not %q", snapshot.ID, snapshot.ClaimID, expectation.ClaimID)
	}
	if expectation.ClaimUID != "" && snapshot.ClaimUID != expectation.ClaimUID {
		return fmt.Errorf("lease %q has claim UID %q, not %q", snapshot.ID, snapshot.ClaimUID, expectation.ClaimUID)
	}
	if expectation.RequireClaimUID && snapshot.ClaimUID == "" {
		return fmt.Errorf("lease %q is not bound to a claim UID", snapshot.ID)
	}
	if expectation.AllocationID != "" && snapshot.AllocationID != expectation.AllocationID {
		return fmt.Errorf("lease %q has allocation %q, not %q", snapshot.ID, snapshot.AllocationID, expectation.AllocationID)
	}
	if expectation.DeviceID != "" {
		wantDevice := canonicalLeaseDeviceID(expectation.Node, expectation.DeviceID)
		gotDevice := canonicalLeaseDeviceID(snapshot.Node, snapshot.DeviceID)
		if gotDevice != wantDevice {
			return fmt.Errorf("lease %q has device %q, not %q", snapshot.ID, snapshot.DeviceID, expectation.DeviceID)
		}
	}
	if (expectation.MatchPartition || expectation.PartitionID != "") && snapshot.PartitionID != expectation.PartitionID {
		return fmt.Errorf("lease %q has partition %q, not %q", snapshot.ID, snapshot.PartitionID, expectation.PartitionID)
	}
	if (expectation.MatchSource || expectation.Source != "") && snapshot.Source != expectation.Source {
		return fmt.Errorf("lease %q has source %q, not %q", snapshot.ID, snapshot.Source, expectation.Source)
	}
	if len(expectation.AllowedStates) > 0 {
		allowed := false
		for _, state := range expectation.AllowedStates {
			if snapshot.State == state {
				allowed = true
				break
			}
		}
		if !allowed {
			return fmt.Errorf("lease %q has state %q, want %v", snapshot.ID, snapshot.State, expectation.AllowedStates)
		}
	}
	return nil
}

func canonicalLeaseDeviceID(node, device string) string {
	if device == "" {
		return ""
	}
	pool, deviceID, ok := model.ParseDeviceIdentity(device)
	if !ok {
		return device
	}
	if pool == "" {
		if node == "" {
			return deviceID
		}
		return node + "/" + deviceID
	}
	return pool + "/" + deviceID
}

func (c *Controller) verifyLiveLeaseForPodExpectation(ctx context.Context, pod *corev1.Pod, request podRequest, leaseID, node, card string, expectedState model.LeaseState, extra leaseExpectation) error {
	leases, err := c.admission.StatusLeases(ctx)
	if err != nil {
		return fmt.Errorf("read admission leases: %w", err)
	}
	var found *model.Lease
	for i := range leases {
		if leaseID != "" && leases[i].ID != leaseID {
			continue
		}
		if leaseID != "" && leases[i].ID == leaseID {
			if found != nil {
				return fmt.Errorf("admission returned lease %q more than once", leaseID)
			}
			found = &leases[i]
			continue
		}
		if leaseID == "" && leases[i].State == model.LeaseActive &&
			leases[i].PodUID == string(pod.UID) && leases[i].PodID == podIdentity(pod) {
			if found != nil {
				return fmt.Errorf("multiple active leases match pod %q", podIdentity(pod))
			}
			found = &leases[i]
		}
	}
	if found == nil {
		if leaseID != "" {
			return fmt.Errorf("annotated lease %q was not found at admission", leaseID)
		}
		return fmt.Errorf("no active lease found for pod %q", podIdentity(pod))
	}
	expectation := expectLeaseForPod(pod, request, node, card)
	expectation.LeaseID = found.ID
	expectation.RequirePodUID = true
	if expectedState != "" {
		expectation.AllowedStates = []model.LeaseState{expectedState}
	}
	expectation.ClaimID = extra.ClaimID
	expectation.ClaimUID = extra.ClaimUID
	expectation.AllocationID = extra.AllocationID
	expectation.DeviceID = extra.DeviceID
	expectation.PartitionID = extra.PartitionID
	expectation.MatchPartition = extra.MatchPartition
	expectation.Source = extra.Source
	expectation.MatchSource = extra.MatchSource
	expectation.RequireClaimUID = extra.RequireClaimUID
	return verifyLeaseSnapshot(leaseSnapshotFromLease(*found), expectation)
}

// unscheduledTimeoutOriginMillis selects the start of the unscheduled timeout
// window. Activation time wins when present. A bound-pending lease with no
// activation time uses PodBoundMillis from StatusLeases, so time spent waiting
// between reservation and binding does not consume the timeout; legacy leases
// without either timestamp fall back to the reservation start.
func unscheduledTimeoutOriginMillis(record model.Lease) int64 {
	if record.ActivationMillis > 0 {
		return record.ActivationMillis
	}
	if record.PodBoundMillis > 0 {
		return record.PodBoundMillis
	}
	return record.StartMillis
}

func requirePodPreconditions(pod *corev1.Pod) error {
	if pod == nil {
		return errors.New("pod is nil")
	}
	if strings.TrimSpace(string(pod.UID)) == "" {
		return errors.New("pod has no UID for patch precondition")
	}
	if strings.TrimSpace(pod.ResourceVersion) == "" {
		return errors.New("pod has no resourceVersion for patch precondition")
	}
	return nil
}

func escapeJSONPointer(value string) string {
	value = strings.ReplaceAll(value, "~", "~0")
	return strings.ReplaceAll(value, "/", "~1")
}

func (c *Controller) reconcileUnscheduledTimeouts(ctx context.Context, pods []*corev1.Pod, now time.Time) []error {
	if c.unscheduledTimeout <= 0 {
		return nil
	}
	var candidates []*corev1.Pod
	for _, pod := range pods {
		if pod == nil || pod.DeletionTimestamp != nil {
			continue
		}
		if c.namespace != "" && pod.Namespace != c.namespace {
			continue
		}
		if strings.TrimSpace(pod.Spec.NodeName) != "" {
			continue
		}
		switch pod.Status.Phase {
		case corev1.PodSucceeded, corev1.PodFailed:
			continue
		}
		uid := string(pod.UID)
		if uid == "" {
			continue
		}
		candidates = append(candidates, pod)
	}
	if len(candidates) == 0 {
		return nil
	}
	fixedNode := ""
	if c.multiCard == nil || strings.TrimSpace(c.node) != "" {
		resolved, resolveErr := c.resolveNode(ctx)
		if resolveErr != nil {
			return []error{resolveErr}
		}
		fixedNode = resolved
	}
	leases, err := c.admission.StatusLeases(ctx)
	if err != nil {
		return []error{fmt.Errorf("read admission leases for unscheduled timeout: %w", err)}
	}
	card := strings.TrimSpace(c.card)
	nowMillis := now.UnixMilli()
	var errorsOut []error
	for _, pod := range candidates {
		uid := string(pod.UID)
		if !c.retryAllowed(uid, now) {
			continue
		}
		annotatedLeaseID := strings.TrimSpace(pod.Annotations[annotationLeaseID])
		annotatedCard := strings.TrimSpace(pod.Annotations[annotationLeaseCardID])
		annotatedNode := strings.TrimSpace(pod.Annotations[annotationLeaseNode])
		if annotatedLeaseID == "" && (annotatedCard != "" || annotatedNode != "") {
			errorsOut = append(errorsOut, fmt.Errorf("pod %s/%s: unscheduled timeout refused: partial lease annotations", pod.Namespace, pod.Name))
			continue
		}
		expectedCard := card
		if c.multiCard != nil {
			if annotatedLeaseID != "" {
				if annotatedCard == "" || annotatedNode == "" || (fixedNode != "" && annotatedNode != fixedNode) {
					errorsOut = append(errorsOut, fmt.Errorf("pod %s/%s: unscheduled timeout refused: stale lease annotations", pod.Namespace, pod.Name))
					continue
				}
				expectedCard = annotatedCard
			} else {
				expectedCard = ""
			}
		} else if annotatedLeaseID != "" && (annotatedCard != card || annotatedNode != fixedNode) {
			errorsOut = append(errorsOut, fmt.Errorf("pod %s/%s: unscheduled timeout refused: stale lease annotations", pod.Namespace, pod.Name))
			continue
		}
		request, err := convertPod(pod)
		if err != nil {
			errorsOut = append(errorsOut, fmt.Errorf("pod %s/%s: unscheduled timeout: %w", pod.Namespace, pod.Name, err))
			continue
		}
		var found *model.Lease
		for i := range leases {
			lease := leases[i]
			if annotatedLeaseID != "" {
				if lease.ID != annotatedLeaseID {
					continue
				}
			} else {
				if lease.PodUID != uid || lease.PodID != podIdentity(pod) {
					continue
				}
				if lease.State != model.LeaseActive && lease.State != model.LeasePending {
					continue
				}
			}
			if found != nil {
				errorsOut = append(errorsOut, fmt.Errorf("pod %s/%s: unscheduled timeout found multiple matching leases", pod.Namespace, pod.Name))
				found = nil
				break
			}
			found = &leases[i]
		}
		if found == nil || (found.State != model.LeaseActive && found.State != model.LeasePending) {
			continue
		}
		effectiveNode := fixedNode
		if c.multiCard != nil {
			if strings.TrimSpace(found.Placement.Node) == "" {
				errorsOut = append(errorsOut, fmt.Errorf("pod %s/%s: unscheduled timeout refused: lease %q has no node", pod.Namespace, pod.Name, found.ID))
				continue
			}
			if effectiveNode != "" && found.Placement.Node != effectiveNode {
				errorsOut = append(errorsOut, fmt.Errorf("pod %s/%s: unscheduled timeout refused: lease %q node %q does not match %q", pod.Namespace, pod.Name, found.ID, found.Placement.Node, effectiveNode))
				continue
			}
			effectiveNode = found.Placement.Node
		}
		expectation := expectLeaseForPod(pod, request, effectiveNode, expectedCard)
		expectation.LeaseID = found.ID
		expectation.RequirePodUID = true
		expectation.AllowedStates = []model.LeaseState{model.LeaseActive, model.LeasePending}
		if c.multiCard != nil {
			expectation.ClaimID = found.ClaimID
			expectation.AllocationID = found.AllocationID
			expectation.DeviceID = found.DeviceID
			expectation.PartitionID = found.PartitionID
			expectation.MatchPartition = true
			expectation.Source = found.Source
			expectation.RequireClaimUID = true
		}
		if err := verifyLeaseSnapshot(leaseSnapshotFromLease(*found), expectation); err != nil {
			errorsOut = append(errorsOut, fmt.Errorf("pod %s/%s: unscheduled timeout refused: %w", pod.Namespace, pod.Name, err))
			continue
		}
		activatedAt := unscheduledTimeoutOriginMillis(*found)
		if activatedAt <= 0 || nowMillis < activatedAt || nowMillis-activatedAt < c.unscheduledTimeout.Milliseconds() {
			continue
		}
		if strings.TrimSpace(pod.ResourceVersion) == "" {
			errorsOut = append(errorsOut, fmt.Errorf("pod %s/%s: unscheduled timeout refused: pod has no resourceVersion", pod.Namespace, pod.Name))
			continue
		}
		preconditions := &metav1.Preconditions{
			UID:             &pod.UID,
			ResourceVersion: &pod.ResourceVersion,
		}
		if err := c.client.CoreV1().Pods(pod.Namespace).Delete(ctx, pod.Name, metav1.DeleteOptions{Preconditions: preconditions}); err != nil {
			c.recordFailure(uid, now)
			errorsOut = append(errorsOut, fmt.Errorf("pod %s/%s: unscheduled timeout delete: %w", pod.Namespace, pod.Name, err))
			continue
		}
		if c.registry != nil {
			c.registry.Add("lease_gate_controller_unscheduled_timeout_total", metrics.Labels{
				"lease_state": string(found.State),
			}, 1)
		}
		slog.Warn("unscheduled pod reaped after lease timeout",
			"namespace", pod.Namespace,
			"pod", pod.Name,
			"pod_uid", uid,
			"lease", found.ID,
			"lease_state", string(found.State),
			"reason", "unscheduled_timeout",
		)
		c.clearRetry(uid)
	}
	return errorsOut
}

func (c *Controller) nowTime() time.Time {
	if c.now == nil {
		return time.Now()
	}
	return c.now()
}

func (c *Controller) retryAllowed(uid string, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	state, ok := c.retries[uid]
	if !ok {
		return true
	}
	return !now.Before(state.nextAttempt)
}

func (c *Controller) recordFailure(uid string, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	state, ok := c.retries[uid]
	if !ok {
		state = &retryState{}
		c.retries[uid] = state
	}
	state.attempts++
	backoff := c.retryBase
	for i := 1; i < state.attempts && backoff < c.retryMax; i++ {
		if backoff > c.retryMax/2 {
			backoff = c.retryMax
			break
		}
		backoff *= 2
	}
	if backoff > c.retryMax {
		backoff = c.retryMax
	}
	state.nextAttempt = now.Add(backoff)
}

func (c *Controller) clearRetry(uid string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.retries, uid)
}

func (c *Controller) pruneRetries(present map[string]struct{}) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for uid := range c.retries {
		if _, ok := present[uid]; !ok {
			delete(c.retries, uid)
		}
	}
}

// createRequestIDAfterTerminal derives the next create request ID from the
// terminal lease returned for the previous request ID. The successor is a pure
// function of the Pod identity and the terminal lease ID. A crash between a
// fresh reserve and Pod annotation is therefore safe to replay: after restart
// the original request ID resolves to the same terminal lease, derives the
// same successor, and either replays the still-live lease or creates the next
// one once. No process-local counter or Pod annotation is required, and the
// successor can never duplicate a live pending or active lease.
func createRequestIDAfterTerminal(podUID, node, card, terminalLeaseID string) string {
	sum := sha256.Sum256([]byte("lease-gate-retry\x00" + podUID + "\x00" + node + "\x00" + card + "\x00" + terminalLeaseID))
	return "lease-gate-" + hex.EncodeToString(sum[:16])
}

func createRequestID(podUID, node, card string) string {
	sum := sha256.Sum256([]byte("lease-gate\x00" + podUID + "\x00" + node + "\x00" + card))
	return "lease-gate-" + hex.EncodeToString(sum[:16])
}

func transitionRequestID(kind, leaseID string) string {
	sum := sha256.Sum256([]byte(kind + "\x00" + leaseID))
	return kind + "-" + hex.EncodeToString(sum[:16])
}
