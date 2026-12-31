package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	claimpkg "github.com/xingchenmengguichu/gpu-reconcile-scheduler/plugins/kube-scheduler/claim"
	corev1 "k8s.io/api/core/v1"
	resourceapi "k8s.io/api/resource/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type leaseAborter interface {
	AbortWithRequestID(ctx context.Context, leaseID, requestID string) (admission.LeaseResponse, error)
}

// reconcileMultiCardPod drives one enrolled Pod through selection, exact
// claim creation, identity binding, activation, Pod annotation, and gate
// removal. Every failure leaves the scheduling gate in place.
func (c *Controller) reconcileMultiCardPod(ctx context.Context, candidate gatedPod, node string) error {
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
		return c.reserveActivateMultiCardPod(ctx, pod, request, node, uid)
	}
	return c.continueMultiCardAnnotatedPod(ctx, pod, request, node, uid, leaseID, annotatedCard, annotatedNode)
}

func (c *Controller) reserveActivateMultiCardPod(ctx context.Context, pod *corev1.Pod, request podRequest, node, uid string) error {
	selected, err := c.selectMultiCardLease(ctx, pod, request, node, uid)
	if err != nil {
		return err
	}
	target, err := multiCardTarget(pod, request, selected, c.multiCard)
	if err != nil {
		return fmt.Errorf("selected lease %q: %w", selected.ID, err)
	}
	want, err := multiCardClaimForTarget(target, pod)
	if err != nil {
		return fmt.Errorf("build resource claim: %w", err)
	}
	createdClaim, err := c.ensureMultiCardClaim(ctx, pod, want)
	if err != nil {
		return errors.Join(fmt.Errorf("ensure resource claim: %w", err), c.abortMultiCardLeaseIfUnbound(ctx, selected))
	}
	claimUID := string(createdClaim.UID)
	if claimUID == "" {
		return fmt.Errorf("resource claim %s/%s has no UID to bind", want.Namespace, want.Name)
	}
	bound, err := c.bindMultiCardLease(ctx, pod, request, selected, target, claimUID)
	if err != nil {
		cleanup := c.cleanupMultiCardFailedBind(ctx, pod, selected, want, createdClaim, claimUID)
		return errors.Join(err, cleanup)
	}
	activated, err := c.activateMultiCardLease(ctx, pod, request, bound, target, claimUID)
	if err != nil {
		// The claim and Pod UID are already bound to the pending lease. A
		// bound pending lease cannot be aborted without release evidence, so
		// keep the gate and retry from the same bound lease.
		return err
	}
	updated, err := c.annotatePod(ctx, pod, activated.ID, activated.CardID, activated.Node)
	if err != nil {
		return err
	}
	expectation := multiCardGateExpectation(activated, claimUID)
	return c.removeSchedulingGateWithExpectation(ctx, updated, request, activated.ID, activated.Node, activated.CardID, expectation)
}

func (c *Controller) continueMultiCardAnnotatedPod(ctx context.Context, pod *corev1.Pod, request podRequest, node, uid, leaseID, annotatedCard, annotatedNode string) error {
	if annotatedCard == "" || annotatedNode == "" {
		return fmt.Errorf("lease annotation %q is missing %s or %s", leaseID, annotationLeaseCardID, annotationLeaseNode)
	}
	resolvedNode := strings.TrimSpace(node)
	if resolvedNode != "" && annotatedNode != resolvedNode {
		return fmt.Errorf("lease annotation node %q does not match resolved node %q", annotatedNode, resolvedNode)
	}
	if resolvedNode == "" {
		resolvedNode = annotatedNode
	}
	record, found, err := c.findMultiCardLease(ctx, leaseID)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("annotated lease %q was not found at admission", leaseID)
	}
	if record.Placement.Node != resolvedNode || record.Placement.CardID != annotatedCard {
		return fmt.Errorf("annotated lease %q placement %s/%s does not match annotations %s/%s",
			leaseID, record.Placement.Node, record.Placement.CardID, resolvedNode, annotatedCard)
	}
	if record.Source != "" && record.Source != multiCardSelectionSource {
		return fmt.Errorf("annotated lease %q has source %q, want %q", leaseID, record.Source, multiCardSelectionSource)
	}
	if record.State != model.LeasePending && record.State != model.LeaseActive {
		return fmt.Errorf("annotated lease %q is in terminal state %q", leaseID, record.State)
	}
	view := leaseViewFromModel(record)
	if err := verifyMultiCardLeaseView(view, pod, request); err != nil {
		return fmt.Errorf("annotated lease %q: %w", leaseID, err)
	}
	target, err := multiCardTarget(pod, request, view, c.multiCard)
	if err != nil {
		return fmt.Errorf("annotated lease %q: %w", leaseID, err)
	}
	want, err := multiCardClaimForTarget(target, pod)
	if err != nil {
		return fmt.Errorf("annotated lease %q build resource claim: %w", leaseID, err)
	}
	existingClaim, err := c.client.ResourceV1().ResourceClaims(pod.Namespace).Get(ctx, want.Name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("annotated lease %q: read resource claim %s/%s: %w", leaseID, want.Namespace, want.Name, err)
	}
	if !multiCardClaimMatches(existingClaim, want) {
		return fmt.Errorf("annotated lease %q: resource claim %s/%s does not match the lease", leaseID, want.Namespace, want.Name)
	}
	claimUID := string(existingClaim.UID)
	if claimUID == "" {
		return fmt.Errorf("annotated lease %q: resource claim %s/%s has no UID", leaseID, want.Namespace, want.Name)
	}
	if record.ClaimUID != "" && record.ClaimUID != claimUID {
		return fmt.Errorf("annotated lease %q: claim UID %q does not match %q", leaseID, record.ClaimUID, claimUID)
	}
	if record.PodUID != "" && record.PodUID != uid {
		return fmt.Errorf("annotated lease %q: pod UID %q does not match %q", leaseID, record.PodUID, uid)
	}
	switch record.State {
	case model.LeaseActive:
		if record.ClaimUID != claimUID || record.PodUID != uid {
			return fmt.Errorf("annotated active lease %q is not bound to claim %q and pod %q", leaseID, claimUID, uid)
		}
		if err := verifyMultiCardLiveLease(record, pod, request, model.LeaseActive); err != nil {
			return fmt.Errorf("annotated lease %q: %w", leaseID, err)
		}
		expectation := multiCardGateExpectation(view, claimUID)
		return c.removeSchedulingGateWithExpectation(ctx, pod, request, leaseID, record.Placement.Node, record.Placement.CardID, expectation)
	case model.LeasePending:
		bound, err := c.bindMultiCardLease(ctx, pod, request, view, target, claimUID)
		if err != nil {
			cleanup := c.cleanupMultiCardFailedBind(ctx, pod, view, want, existingClaim, claimUID)
			return errors.Join(err, cleanup)
		}
		activated, err := c.activateMultiCardLease(ctx, pod, request, bound, target, claimUID)
		if err != nil {
			return err
		}
		expectation := multiCardGateExpectation(activated, claimUID)
		return c.removeSchedulingGateWithExpectation(ctx, pod, request, activated.ID, activated.Node, activated.CardID, expectation)
	default:
		return fmt.Errorf("annotated lease %q is in terminal state %q", leaseID, record.State)
	}
}

func (c *Controller) selectMultiCardLease(ctx context.Context, pod *corev1.Pod, request podRequest, node, uid string) (admission.LeaseView, error) {
	claimID := multiCardClaimIDForPod(pod, c.multiCard.claimPrefix())
	allocationID := multiCardAllocationID(pod)
	if claimID == "" || allocationID == "" {
		return admission.LeaseView{}, errors.New("pod has no deterministic claim or allocation identity")
	}
	requestID := multiCardSelectionRequestID(allocationID, claimID)
	terminalRetries := 0
	compactedRetries := 0
	for {
		selection := selectionRequest{
			Pod:     selectionPod{ID: request.id, Slices: request.slices, MemoryMiB: request.memoryMiB},
			ClaimID: claimID, AllocationID: allocationID, RequestID: requestID, Source: multiCardSelectionSource,
			Zone: podSelectionZone(pod),
		}
		response, err := c.multiCard.Selection.ReserveSelection(ctx, selection)
		if err == nil {
			err = validateSelectionResponse(response, selection)
		}
		if err == nil {
			view := response.Lease
			if strings.TrimSpace(view.Node) == "" {
				return admission.LeaseView{}, fmt.Errorf("selected lease %q has no node", view.ID)
			}
			if strings.TrimSpace(node) != "" && view.Node != strings.TrimSpace(node) {
				return admission.LeaseView{}, fmt.Errorf("selected lease %q is on node %q, not %q", view.ID, view.Node, node)
			}
			if view.PodUID != "" && view.PodUID != uid {
				return admission.LeaseView{}, fmt.Errorf("selected lease %q belongs to pod UID %q, not %q", view.ID, view.PodUID, uid)
			}
			if model.LeaseState(view.State) == model.LeaseActive && view.PodUID != uid {
				return admission.LeaseView{}, fmt.Errorf("active selected lease %q is not bound to pod UID %q", view.ID, uid)
			}
			return view, nil
		}
		terminalLeaseID, terminalState, compacted, ok := terminalCreateReplayFromError(err)
		if !ok {
			return admission.LeaseView{}, fmt.Errorf("reserve selection: %w", err)
		}
		if terminalLeaseID == "" {
			return admission.LeaseView{}, fmt.Errorf("reserve selection terminal replay has no lease ID: %w", err)
		}
		retryLimit := maxTerminalCreateReplayRetries
		retryCount := &terminalRetries
		if compacted {
			retryLimit = maxCompactedCreateReplayRetries
			retryCount = &compactedRetries
		}
		if *retryCount >= retryLimit {
			return admission.LeaseView{}, fmt.Errorf("reserve selection terminal replay retry limit %d reached after lease %q: %w", retryLimit, terminalLeaseID, err)
		}
		nextRequestID := multiCardSelectionRequestIDAfterTerminal(allocationID, claimID, terminalLeaseID)
		*retryCount++
		slog.Warn("multi-card selection terminal replay; retrying with fresh request ID",
			"namespace", pod.Namespace, "pod", pod.Name, "pod_uid", uid,
			"lease", terminalLeaseID, "lease_state", terminalState, "compacted", compacted,
			"request_id", nextRequestID, "attempt", *retryCount)
		requestID = nextRequestID
	}
}

func (c *Controller) ensureMultiCardClaim(ctx context.Context, pod *corev1.Pod, want *resourceapi.ResourceClaim) (*resourceapi.ResourceClaim, error) {
	claims := c.client.ResourceV1().ResourceClaims(pod.Namespace)
	created, err := claims.Create(ctx, want, metav1.CreateOptions{})
	if err == nil {
		if created == nil {
			created = want
		}
		if created.UID == "" {
			fetched, getErr := claims.Get(ctx, want.Name, metav1.GetOptions{})
			if getErr != nil {
				return nil, fmt.Errorf("read created claim %s/%s: %w", want.Namespace, want.Name, getErr)
			}
			created = fetched
		}
		if created.UID == "" {
			return nil, fmt.Errorf("resource claim %s/%s has no UID", want.Namespace, want.Name)
		}
		return created, nil
	}
	if !apierrors.IsAlreadyExists(err) {
		return nil, fmt.Errorf("create resource claim %s/%s: %w", want.Namespace, want.Name, err)
	}
	existing, getErr := claims.Get(ctx, want.Name, metav1.GetOptions{})
	if getErr != nil {
		return nil, fmt.Errorf("read existing resource claim %s/%s: %w", want.Namespace, want.Name, getErr)
	}
	if !multiCardClaimMatches(existing, want) {
		return nil, fmt.Errorf("existing resource claim %s/%s does not match allocation %q", want.Namespace, want.Name, want.Annotations[claimpkg.AnnotationAllocationID])
	}
	if existing.UID == "" {
		return nil, fmt.Errorf("existing resource claim %s/%s has no UID", want.Namespace, want.Name)
	}
	return existing, nil
}

func (c *Controller) bindMultiCardLease(ctx context.Context, pod *corev1.Pod, request podRequest, selected admission.LeaseView, target claimpkg.Target, claimUID string) (admission.LeaseView, error) {
	uid := string(pod.UID)
	bound, err := c.admission.BindWithRequestID(ctx, admission.BindRequest{
		LeaseID:   selected.ID,
		ClaimID:   selected.ClaimID,
		ClaimUID:  claimUID,
		PodUID:    uid,
		RequestID: multiCardBindRequestID(selected.ID, claimUID, uid),
	})
	if err != nil {
		return admission.LeaseView{}, fmt.Errorf("bind lease %q: %w", selected.ID, err)
	}
	if err := verifyMultiCardBoundLease(bound.Lease, pod, request, target, claimUID, model.LeasePending, model.LeaseActive); err != nil {
		return admission.LeaseView{}, fmt.Errorf("bind lease %q: %w", selected.ID, err)
	}
	return bound.Lease, nil
}

func (c *Controller) activateMultiCardLease(ctx context.Context, pod *corev1.Pod, request podRequest, bound admission.LeaseView, target claimpkg.Target, claimUID string) (admission.LeaseView, error) {
	if model.LeaseState(bound.State) == model.LeaseActive {
		return bound, nil
	}
	activated, err := c.admission.ActivateWithRequestID(ctx, bound.ID, transitionRequestID("activate", bound.ID))
	if err != nil {
		record, found, statusErr := c.findMultiCardLease(ctx, bound.ID)
		if statusErr == nil && found && record.State == model.LeaseActive {
			if verifyErr := verifyMultiCardLiveLease(record, pod, request, model.LeaseActive); verifyErr == nil {
				return leaseViewFromModel(record), nil
			}
		}
		return admission.LeaseView{}, fmt.Errorf("activate lease %q: %w", bound.ID, err)
	}
	if err := verifyMultiCardBoundLease(activated.Lease, pod, request, target, claimUID, model.LeaseActive); err != nil {
		return admission.LeaseView{}, fmt.Errorf("activate lease %q: %w", bound.ID, err)
	}
	return activated.Lease, nil
}

func verifyMultiCardBoundLease(view admission.LeaseView, pod *corev1.Pod, request podRequest, target claimpkg.Target, claimUID string, allowed ...model.LeaseState) error {
	if err := verifyMultiCardLeaseView(view, pod, request); err != nil {
		return err
	}
	if view.Node != target.Node || view.CardID != target.CardID {
		return fmt.Errorf("lease %q is on %s/%s, not %s/%s", view.ID, view.Node, view.CardID, target.Node, target.CardID)
	}
	if view.ClaimID != target.Namespace+"/"+target.ClaimName {
		return fmt.Errorf("lease %q has claim %q, not %s/%s", view.ID, view.ClaimID, target.Namespace, target.ClaimName)
	}
	if view.AllocationID != target.AllocationID {
		return fmt.Errorf("lease %q has allocation %q, not %q", view.ID, view.AllocationID, target.AllocationID)
	}
	if view.ClaimUID != claimUID {
		return fmt.Errorf("lease %q has claim UID %q, not %q", view.ID, view.ClaimUID, claimUID)
	}
	if view.PodUID != string(pod.UID) {
		return fmt.Errorf("lease %q has pod UID %q, not %q", view.ID, view.PodUID, pod.UID)
	}
	wantDevice := canonicalLeaseDeviceID(target.Node, target.Node+"/"+target.DeviceID)
	gotDevice := canonicalLeaseDeviceID(view.Node, view.DeviceID)
	if gotDevice != wantDevice {
		return fmt.Errorf("lease %q has device %q, not %q", view.ID, view.DeviceID, wantDevice)
	}
	if view.PartitionID != target.PartitionID {
		return fmt.Errorf("lease %q has partition %q, not %q", view.ID, view.PartitionID, target.PartitionID)
	}
	if view.Source != "" && view.Source != multiCardSelectionSource {
		return fmt.Errorf("lease %q has source %q, not %q", view.ID, view.Source, multiCardSelectionSource)
	}
	state := model.LeaseState(view.State)
	if len(allowed) > 0 {
		matched := false
		for _, candidate := range allowed {
			if state == candidate {
				matched = true
				break
			}
		}
		if !matched {
			return fmt.Errorf("lease %q has state %q, want %v", view.ID, view.State, allowed)
		}
	}
	return nil
}

func multiCardGateExpectation(lease admission.LeaseView, claimUID string) leaseExpectation {
	expectation := leaseExpectation{
		ClaimID:         lease.ClaimID,
		ClaimUID:        claimUID,
		AllocationID:    lease.AllocationID,
		DeviceID:        lease.DeviceID,
		PartitionID:     lease.PartitionID,
		MatchPartition:  true,
		RequireClaimUID: true,
	}
	if lease.Source != "" {
		expectation.Source = lease.Source
		expectation.MatchSource = true
	}
	return expectation
}

func (c *Controller) findMultiCardLease(ctx context.Context, leaseID string) (model.Lease, bool, error) {
	leases, err := c.admission.StatusLeases(ctx)
	if err != nil {
		return model.Lease{}, false, fmt.Errorf("read admission leases: %w", err)
	}
	var found *model.Lease
	for i := range leases {
		if leases[i].ID != leaseID {
			continue
		}
		if found != nil {
			return model.Lease{}, false, fmt.Errorf("admission returned lease %q more than once", leaseID)
		}
		found = &leases[i]
	}
	if found == nil {
		return model.Lease{}, false, nil
	}
	return *found, true, nil
}

func leaseViewFromModel(record model.Lease) admission.LeaseView {
	return admission.LeaseView{
		ID:               record.ID,
		PodID:            record.PodID,
		PodUID:           record.PodUID,
		PodBoundMillis:   record.PodBoundMillis,
		CardID:           record.Placement.CardID,
		Node:             record.Placement.Node,
		DeviceID:         record.DeviceID,
		PartitionID:      record.PartitionID,
		ClaimID:          record.ClaimID,
		AllocationID:     record.AllocationID,
		ClaimUID:         record.ClaimUID,
		Source:           record.Source,
		State:            string(record.State),
		StartMillis:      record.StartMillis,
		ActivationMillis: record.ActivationMillis,
		EndMillis:        record.EndMillis,
		LastActiveMillis: record.LastActiveMillis,
		MemoryMiB:        record.MemoryMiB,
		Slices:           record.Slices,
		Tenant:           record.Tenant,
		Sensitive:        record.Sensitive,
		RequestID:        record.RequestID,
	}
}

func (c *Controller) abortMultiCardLeaseIfUnbound(ctx context.Context, selected admission.LeaseView) error {
	if selected.ID == "" || selected.ClaimUID != "" || selected.PodUID != "" {
		return nil
	}
	record, found, err := c.findMultiCardLease(ctx, selected.ID)
	if err != nil {
		return err
	}
	if !found {
		return nil
	}
	if record.State != model.LeasePending || record.ClaimUID != "" || record.PodUID != "" {
		return nil
	}
	return c.abortMultiCardLeaseByID(ctx, record.ID)
}

func (c *Controller) abortMultiCardLeaseByID(ctx context.Context, leaseID string) error {
	aborter, ok := c.admission.(leaseAborter)
	if !ok {
		return fmt.Errorf("admission client does not support aborting pending lease %q", leaseID)
	}
	if _, err := aborter.AbortWithRequestID(ctx, leaseID, transitionRequestID("abort", leaseID)); err != nil {
		return fmt.Errorf("abort pending lease %q: %w", leaseID, err)
	}
	return nil
}

// isTerminalEvidenceRequired reports whether admission refused a pending
// lease abort because the lease already carries a committed device or claim
// identity. The active contract requires an evidence observer for that path,
// so the gate controller cannot release it on its own.
func isTerminalEvidenceRequired(err error) bool {
	var apiError *admissionclient.APIError
	return errors.As(err, &apiError) && apiError.Code == admission.ErrorCodeTerminalEvidenceRequired
}

// cleanupMultiCardFailedBind re-reads admission after a bind failure. When no
// identity was bound to the pending lease, it deletes the own unallocated claim
// with its observed UID precondition and aborts the pending lease. A partially
// or fully bound lease fails closed and keeps the claim for inspection.
func (c *Controller) cleanupMultiCardFailedBind(ctx context.Context, pod *corev1.Pod, selected admission.LeaseView, want *resourceapi.ResourceClaim, claim *resourceapi.ResourceClaim, claimUID string) error {
	record, found, err := c.findMultiCardLease(ctx, selected.ID)
	if err != nil {
		return fmt.Errorf("bind cleanup: %w", err)
	}
	if found && record.State != model.LeasePending && record.State != model.LeaseActive {
		if cleanupErr := c.deleteMultiCardClaim(ctx, want, claimUID); cleanupErr != nil {
			return fmt.Errorf("bind cleanup: %w", cleanupErr)
		}
		return nil
	}
	if !found || (record.ClaimUID == "" && record.PodUID == "") {
		if cleanupErr := c.deleteMultiCardClaim(ctx, want, claimUID); cleanupErr != nil {
			return fmt.Errorf("bind cleanup: %w", cleanupErr)
		}
		if !found {
			return nil
		}
		if abortErr := c.abortMultiCardLeaseByID(ctx, record.ID); abortErr != nil {
			return fmt.Errorf("bind cleanup: %w", abortErr)
		}
		return nil
	}
	return nil
}

func (c *Controller) deleteMultiCardClaim(ctx context.Context, want *resourceapi.ResourceClaim, claimUID string) error {
	if claimUID == "" {
		return errors.New("claim has no UID; refusing delete without a UID precondition")
	}
	claims := c.client.ResourceV1().ResourceClaims(want.Namespace)
	existing, err := claims.Get(ctx, want.Name, metav1.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("read claim %s/%s before cleanup: %w", want.Namespace, want.Name, err)
	}
	if string(existing.UID) != claimUID {
		return fmt.Errorf("claim %s/%s UID changed from %q to %q", want.Namespace, want.Name, claimUID, existing.UID)
	}
	if existing.Status.Allocation != nil {
		return fmt.Errorf("claim %s/%s is already allocated; refusing delete", want.Namespace, want.Name)
	}
	if !multiCardClaimMatches(existing, want) {
		return fmt.Errorf("claim %s/%s no longer matches the allocation", want.Namespace, want.Name)
	}
	uid := existing.UID
	if err := claims.Delete(ctx, want.Name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid}}); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("delete claim %s/%s: %w", want.Namespace, want.Name, err)
	}
	return nil
}

// reconcileOrphanMultiCardClaims cleans up an unallocated claim created for a
// Pod that no longer exists (or whose UID was replaced), using the observed
// claim UID as the delete precondition. Allocated claims and active leases are
// left for the evidence path.
func (c *Controller) reconcileOrphanMultiCardClaims(ctx context.Context, pods []*corev1.Pod, _ time.Time) []error {
	claimList, err := c.client.ResourceV1().ResourceClaims(c.namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return []error{fmt.Errorf("list resource claims: %w", err)}
	}
	if len(claimList.Items) == 0 {
		return nil
	}
	live := make(map[string]string)
	for _, pod := range pods {
		if pod == nil {
			continue
		}
		if c.namespace != "" && pod.Namespace != c.namespace {
			continue
		}
		claimName := claimpkg.DeterministicClaimNameWithPrefix(c.multiCard.claimPrefix(), pod.Namespace, pod.Name)
		if claimName == "" || pod.UID == "" {
			continue
		}
		live[pod.Namespace+"/"+claimName] = string(pod.UID)
	}
	var (
		errorsOut   []error
		leases      []model.Lease
		leasesErr   error
		leasesReady bool
	)
	loadLeases := func() ([]model.Lease, error) {
		if leasesReady {
			return leases, leasesErr
		}
		leasesReady = true
		leases, leasesErr = c.admission.StatusLeases(ctx)
		return leases, leasesErr
	}
	for i := range claimList.Items {
		claim := &claimList.Items[i]
		annotations := claim.Annotations
		if strings.TrimSpace(annotations[claimAnnotationMode]) != multiCardModeValue {
			continue
		}
		podName := strings.TrimSpace(annotations[claimAnnotationPodName])
		podUID := strings.TrimSpace(annotations[claimAnnotationPodUID])
		allocationID := strings.TrimSpace(annotations[claimpkg.AnnotationAllocationID])
		leaseID := strings.TrimSpace(annotations[claimpkg.AnnotationLeaseID])
		if podName == "" || podUID == "" || allocationID == "" || leaseID == "" {
			continue
		}
		if claimpkg.DeterministicClaimNameWithPrefix(c.multiCard.claimPrefix(), claim.Namespace, podName) != claim.Name {
			continue
		}
		if multiCardAllocationIDFor(claim.Namespace, podName, podUID) != allocationID {
			continue
		}
		if live[claim.Namespace+"/"+claim.Name] == podUID {
			continue
		}
		if claim.Status.Allocation != nil {
			errorsOut = append(errorsOut, fmt.Errorf("orphan claim %s/%s is allocated; leaving it for the evidence path", claim.Namespace, claim.Name))
			continue
		}
		if claim.UID == "" {
			errorsOut = append(errorsOut, fmt.Errorf("orphan claim %s/%s has no UID; refusing delete without a UID precondition", claim.Namespace, claim.Name))
			continue
		}
		uid := claim.UID
		if err := c.client.ResourceV1().ResourceClaims(claim.Namespace).Delete(ctx, claim.Name, metav1.DeleteOptions{
			Preconditions: &metav1.Preconditions{UID: &uid},
		}); err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}
			errorsOut = append(errorsOut, fmt.Errorf("delete orphan claim %s/%s: %w", claim.Namespace, claim.Name, err))
			continue
		}
		leaseList, err := loadLeases()
		if err != nil {
			errorsOut = append(errorsOut, fmt.Errorf("read admission leases for orphan claim %s/%s: %w", claim.Namespace, claim.Name, err))
			continue
		}
		var found *model.Lease
		for j := range leaseList {
			if leaseList[j].ID != leaseID {
				continue
			}
			if found != nil {
				errorsOut = append(errorsOut, fmt.Errorf("orphan claim %s/%s lease %q appears more than once", claim.Namespace, claim.Name, leaseID))
				found = nil
				break
			}
			found = &leaseList[j]
		}
		if found == nil {
			continue
		}
		switch found.State {
		case model.LeasePending:
			if found.ClaimUID == "" && found.PodUID == "" {
				if err := c.abortMultiCardLeaseByID(ctx, found.ID); err != nil {
					if isTerminalEvidenceRequired(err) {
						slog.Warn("orphan multi-card claim deleted; pending lease left for the evidence path",
							"namespace", claim.Namespace, "claim", claim.Name, "lease", found.ID, "error", err)
					} else {
						errorsOut = append(errorsOut, fmt.Errorf("orphan claim %s/%s: %w", claim.Namespace, claim.Name, err))
					}
				}
			} else {
				slog.Warn("orphan multi-card claim deleted; bound pending lease left for the evidence path",
					"namespace", claim.Namespace, "claim", claim.Name, "lease", found.ID)
			}
		}
	}
	return errorsOut
}
