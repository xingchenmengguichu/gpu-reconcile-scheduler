package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	admission "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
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
	client    kubernetes.Interface
	admission admissionClient
	pods      podSource
	namespace string
	node      string
	card      string
	retryBase time.Duration
	retryMax  time.Duration
	now       func() time.Time
	mu        sync.Mutex
	retries   map[string]*retryState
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
func (c *Controller) ReconcileOnce(ctx context.Context) error {
	if c == nil || c.client == nil || c.admission == nil || c.pods == nil {
		return errors.New("lease-gate-controller: kube client, pod source, and admission client are required")
	}
	if strings.TrimSpace(c.card) == "" {
		return errors.New("lease-gate-controller: -card is required")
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
		eligible, request, conversionErr := eligibleGatedPod(pod)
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
	if len(candidates) == 0 {
		return errors.Join(errorsOut...)
	}
	node, err := c.resolveNode(ctx)
	if err != nil {
		for _, candidate := range candidates {
			uid := string(candidate.pod.UID)
			if !c.retryAllowed(uid, now) {
				continue
			}
			c.recordFailure(uid, now)
		}
		errorsOut = append(errorsOut, err)
		return errors.Join(errorsOut...)
	}
	for _, candidate := range candidates {
		uid := string(candidate.pod.UID)
		if !c.retryAllowed(uid, now) {
			continue
		}
		if err := c.reconcilePod(ctx, candidate, node); err != nil {
			c.recordFailure(uid, now)
			errorsOut = append(errorsOut, fmt.Errorf("pod %s/%s: %w", candidate.pod.Namespace, candidate.pod.Name, err))
			continue
		}
		c.clearRetry(uid)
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
		RequestID: createRequestID(uid, node, card),
	})
	if err != nil {
		return fmt.Errorf("reserve lease: %w", err)
	}
	if err := verifyLeaseView(reserved.Lease, "", request.id, "", node, card); err != nil {
		return fmt.Errorf("reserve lease: %w", err)
	}
	if reserved.Lease.PodUID != "" && reserved.Lease.PodUID != uid {
		return fmt.Errorf("reserve lease: lease %q is bound to pod UID %q, not %q", reserved.Lease.ID, reserved.Lease.PodUID, uid)
	}
	activated, err := c.bindAndActivate(ctx, reserved.Lease.ID, uid, request.id, node, card)
	if err != nil {
		return err
	}
	if err := c.annotatePod(ctx, pod, activated.ID, activated.CardID, activated.Node); err != nil {
		return err
	}
	return c.removeSchedulingGate(ctx, pod.Namespace, pod.Name, uid, activated.ID)
}

func (c *Controller) bindAndActivate(ctx context.Context, leaseID, podUID, podID, node, card string) (admission.LeaseView, error) {
	bound, err := c.admission.BindWithRequestID(ctx, admission.BindRequest{
		LeaseID:   leaseID,
		PodUID:    podUID,
		RequestID: transitionRequestID("bind", leaseID),
	})
	if err != nil {
		return admission.LeaseView{}, fmt.Errorf("bind lease %q: %w", leaseID, err)
	}
	if err := verifyLeaseView(bound.Lease, leaseID, podID, podUID, node, card); err != nil {
		return admission.LeaseView{}, fmt.Errorf("bind lease %q: %w", leaseID, err)
	}
	if bound.Lease.State != string(model.LeasePending) && bound.Lease.State != string(model.LeaseActive) {
		return admission.LeaseView{}, fmt.Errorf("bind lease %q: unexpected state %q", leaseID, bound.Lease.State)
	}
	activated, err := c.admission.ActivateWithRequestID(ctx, leaseID, transitionRequestID("activate", leaseID))
	if err != nil {
		return admission.LeaseView{}, fmt.Errorf("activate lease %q: %w", leaseID, err)
	}
	if err := verifyLeaseView(activated.Lease, leaseID, podID, podUID, node, card); err != nil {
		return admission.LeaseView{}, fmt.Errorf("activate lease %q: %w", leaseID, err)
	}
	if activated.Lease.State != string(model.LeaseActive) {
		return admission.LeaseView{}, fmt.Errorf("activate lease %q: state %q, want active", leaseID, activated.Lease.State)
	}
	return activated.Lease, nil
}

func (c *Controller) annotatePod(ctx context.Context, pod *corev1.Pod, leaseID, card, node string) error {
	patch, err := json.Marshal(map[string]any{
		"metadata": map[string]any{
			"annotations": map[string]string{
				annotationLeaseID:     leaseID,
				annotationLeaseCardID: card,
				annotationLeaseNode:   node,
			},
		},
	})
	if err != nil {
		return fmt.Errorf("encode pod annotation patch: %w", err)
	}
	updated, err := c.client.CoreV1().Pods(pod.Namespace).Patch(ctx, pod.Name, types.MergePatchType, patch, metav1.PatchOptions{})
	if err != nil {
		return fmt.Errorf("annotate pod: %w", err)
	}
	if updated.Annotations[annotationLeaseID] != leaseID ||
		updated.Annotations[annotationLeaseCardID] != card ||
		updated.Annotations[annotationLeaseNode] != node {
		return fmt.Errorf("annotate pod: patched pod did not retain lease annotations")
	}
	return nil
}

func (c *Controller) removeSchedulingGate(ctx context.Context, namespace, name, uid, leaseID string) error {
	current, err := c.client.CoreV1().Pods(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("get pod before removing scheduling gate: %w", err)
	}
	if uid != "" && string(current.UID) != uid {
		return fmt.Errorf("pod UID changed from %q to %q", uid, string(current.UID))
	}
	if leaseID != "" && strings.TrimSpace(current.Annotations[annotationLeaseID]) != leaseID {
		return fmt.Errorf("pod lease annotation changed before scheduling gate removal")
	}
	if !hasSchedulingGate(current) {
		return nil
	}
	remaining := make([]corev1.PodSchedulingGate, 0, len(current.Spec.SchedulingGates))
	for _, gate := range current.Spec.SchedulingGates {
		if gate.Name != schedulingGateName {
			remaining = append(remaining, gate)
		}
	}
	var patch map[string]any
	if len(remaining) == 0 {
		patch = map[string]any{"spec": map[string]any{"schedulingGates": nil}}
	} else {
		patch = map[string]any{"spec": map[string]any{"schedulingGates": remaining}}
	}
	data, err := json.Marshal(patch)
	if err != nil {
		return fmt.Errorf("encode scheduling gate patch: %w", err)
	}
	if _, err := c.client.CoreV1().Pods(namespace).Patch(ctx, name, types.MergePatchType, data, metav1.PatchOptions{}); err != nil {
		return fmt.Errorf("remove scheduling gate: %w", err)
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
	podID := podIdentity(pod)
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
	if found.PodID != podID {
		return fmt.Errorf("annotated lease %q belongs to pod %q, not %q", leaseID, found.PodID, podID)
	}
	if found.Placement.Node != node || found.Placement.CardID != card {
		return fmt.Errorf("annotated lease %q is on node %q card %q, not node %q card %q", leaseID, found.Placement.Node, found.Placement.CardID, node, card)
	}
	if found.PodUID != "" && found.PodUID != uid {
		return fmt.Errorf("annotated lease %q is bound to pod UID %q, not %q", leaseID, found.PodUID, uid)
	}
	switch found.State {
	case model.LeaseActive:
		if found.PodUID != uid {
			return fmt.Errorf("active annotated lease %q has pod UID %q, not %q", leaseID, found.PodUID, uid)
		}
		return c.removeSchedulingGate(ctx, pod.Namespace, pod.Name, uid, leaseID)
	case model.LeasePending:
		if _, err := c.bindAndActivate(ctx, leaseID, uid, podID, node, card); err != nil {
			return err
		}
		return c.removeSchedulingGate(ctx, pod.Namespace, pod.Name, uid, leaseID)
	default:
		return fmt.Errorf("annotated lease %q is in terminal state %q", leaseID, found.State)
	}
}

func verifyLeaseView(view admission.LeaseView, leaseID, podID, podUID, node, card string) error {
	if strings.TrimSpace(view.ID) == "" {
		return errors.New("lease response has no lease ID")
	}
	if leaseID != "" && view.ID != leaseID {
		return fmt.Errorf("lease response ID %q does not match %q", view.ID, leaseID)
	}
	if podID != "" && view.PodID != podID {
		return fmt.Errorf("lease %q belongs to pod %q, not %q", view.ID, view.PodID, podID)
	}
	if podUID != "" && view.PodUID != podUID {
		return fmt.Errorf("lease %q is bound to pod UID %q, not %q", view.ID, view.PodUID, podUID)
	}
	if node != "" && view.Node != node {
		return fmt.Errorf("lease %q is on node %q, not %q", view.ID, view.Node, node)
	}
	if card != "" && view.CardID != card {
		return fmt.Errorf("lease %q is on card %q, not %q", view.ID, view.CardID, card)
	}
	return nil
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

func createRequestID(podUID, node, card string) string {
	sum := sha256.Sum256([]byte("lease-gate\x00" + podUID + "\x00" + node + "\x00" + card))
	return "lease-gate-" + hex.EncodeToString(sum[:16])
}

func transitionRequestID(kind, leaseID string) string {
	sum := sha256.Sum256([]byte(kind + "\x00" + leaseID))
	return kind + "-" + hex.EncodeToString(sum[:16])
}
