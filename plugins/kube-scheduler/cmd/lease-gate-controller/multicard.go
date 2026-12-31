package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/extender"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	claimpkg "github.com/xingchenmengguichu/gpu-reconcile-scheduler/plugins/kube-scheduler/claim"
	corev1 "k8s.io/api/core/v1"
	resourceapi "k8s.io/api/resource/v1"
)

const (
	// multiCardModeAnnotation marks a Pod enrolled by the multi-card DRA
	// webhook. Its value is multiCardModeValue.
	multiCardModeAnnotation = "gpu-reconcile/mode"
	multiCardModeValue      = "multicard-dra"

	// multiCardClaimReferenceName is the Pod-level ResourceClaim reference name
	// and the container resources.claims entry name injected by the webhook.
	multiCardClaimReferenceName = "gpu"

	// Claim annotations recording the exact Pod UID and enrollment mode. The
	// allocation and lease annotations are added by claim.BuildResourceClaim.
	claimAnnotationPodUID  = claimpkg.AttributeDomain + "/pod-uid"
	claimAnnotationPodName = claimpkg.AttributeDomain + "/pod-name"
	claimAnnotationMode    = claimpkg.AttributeDomain + "/mode"
)

type multiCardOptions struct {
	DriverName      string
	DeviceClassName string
	AttributeDomain string
	ClaimPrefix     string
	DeviceType      string
	Selection       selectionClient
}

func (options *multiCardOptions) claimPrefix() string {
	if options == nil || strings.TrimSpace(options.ClaimPrefix) == "" {
		return claimpkg.DefaultClaimNamePrefix
	}
	return strings.TrimSpace(options.ClaimPrefix)
}

// Deterministic claim object name and lease identities are pure functions of
// the Pod identity so restarts and retries adopt the same objects.
func multiCardClaimIDForPod(pod *corev1.Pod, claimPrefix string) string {
	if pod == nil {
		return ""
	}
	name := claimpkg.DeterministicClaimNameWithPrefix(claimPrefix, pod.Namespace, pod.Name)
	if name == "" {
		return ""
	}
	return pod.Namespace + "/" + name
}

func multiCardClaimNameForID(claimID string) (namespace, name string) {
	namespace, name, found := strings.Cut(claimID, "/")
	if !found || namespace == "" || name == "" {
		return "", ""
	}
	return namespace, name
}

func multiCardAllocationID(pod *corev1.Pod) string {
	if pod == nil {
		return ""
	}
	return multiCardAllocationIDFor(pod.Namespace, pod.Name, string(pod.UID))
}

func multiCardAllocationIDFor(namespace, name, podUID string) string {
	namespace = strings.TrimSpace(namespace)
	name = strings.TrimSpace(name)
	if podUID == "" || namespace == "" || name == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("gpu-reconcile-multicard-allocation\x00" + namespace + "\x00" + name + "\x00" + podUID))
	return "multicard-dra-" + hex.EncodeToString(sum[:16])
}

func multiCardSelectionRequestID(allocationID, claimID string) string {
	sum := sha256.Sum256([]byte("gpu-reconcile-multicard-select\x00" + allocationID + "\x00" + claimID))
	return "multicard-dra-select-" + hex.EncodeToString(sum[:16])
}

func multiCardSelectionRequestIDAfterTerminal(allocationID, claimID, terminalLeaseID string) string {
	sum := sha256.Sum256([]byte("gpu-reconcile-multicard-select-after-terminal\x00" + allocationID + "\x00" + claimID + "\x00" + terminalLeaseID))
	return "multicard-dra-select-" + hex.EncodeToString(sum[:16])
}

func multiCardBindRequestID(leaseID, claimUID, podUID string) string {
	sum := sha256.Sum256([]byte("gpu-reconcile-multicard-bind\x00" + leaseID + "\x00" + claimUID + "\x00" + podUID))
	return "multicard-dra-bind-" + hex.EncodeToString(sum[:16])
}

// hasGPUExtendedResource reports whether a Pod carries a positive competing
// extended-resource GPU request in containers, init containers, or overhead.
func hasGPUExtendedResource(pod *corev1.Pod) bool {
	if pod == nil {
		return false
	}
	for i := range pod.Spec.Containers {
		if containerHasGPUExtendedResource(pod.Spec.Containers[i]) {
			return true
		}
	}
	for i := range pod.Spec.InitContainers {
		if containerHasGPUExtendedResource(pod.Spec.InitContainers[i]) {
			return true
		}
	}
	for name, quantity := range pod.Spec.Overhead {
		if (name == resourceGPU || name == resourceGPUMemoryMiB) && quantity.Sign() > 0 {
			return true
		}
	}
	return false
}

func containerHasGPUExtendedResource(container corev1.Container) bool {
	for _, list := range []corev1.ResourceList{container.Resources.Requests, container.Resources.Limits} {
		for _, name := range []corev1.ResourceName{resourceGPU, resourceGPUMemoryMiB} {
			if quantity, ok := list[name]; ok && quantity.Sign() > 0 {
				return true
			}
		}
	}
	return false
}

// eligibleMultiCardPod verifies the enrolled Pod shape. Unsupported shapes
// return eligible=true with an error so the scheduling gate stays in place and
// the failure is visible in reconcile results.
func eligibleMultiCardPod(pod *corev1.Pod, claimPrefix string) (bool, podRequest, error) {
	if pod == nil || pod.DeletionTimestamp != nil {
		return false, podRequest{}, nil
	}
	switch pod.Status.Phase {
	case corev1.PodSucceeded, corev1.PodFailed:
		return false, podRequest{}, nil
	}
	if !hasSchedulingGate(pod) {
		return false, podRequest{}, nil
	}
	if strings.TrimSpace(pod.Annotations[multiCardModeAnnotation]) != multiCardModeValue {
		return false, podRequest{}, nil
	}
	request, err := multiCardPodRequest(pod, claimPrefix)
	if err != nil {
		return true, podRequest{}, err
	}
	return true, request, nil
}

func multiCardPodRequest(pod *corev1.Pod, claimPrefix string) (podRequest, error) {
	if pod == nil {
		return podRequest{}, errors.New("pod is nil")
	}
	id := podIdentity(pod)
	if id == "" {
		return podRequest{}, errors.New("pod has no name or UID")
	}
	namespace := strings.TrimSpace(pod.Namespace)
	name := strings.TrimSpace(pod.Name)
	if namespace == "" || name == "" {
		return podRequest{}, fmt.Errorf("pod %q has no namespace or name", id)
	}
	claimName := claimpkg.DeterministicClaimNameWithPrefix(claimPrefix, namespace, name)
	if claimName == "" {
		return podRequest{}, fmt.Errorf("pod %q cannot derive a deterministic claim name", id)
	}
	if len(pod.Spec.ResourceClaims) != 1 {
		return podRequest{}, fmt.Errorf("multi-card pod %q has %d resource claims, want 1", id, len(pod.Spec.ResourceClaims))
	}
	claimReference := pod.Spec.ResourceClaims[0]
	if claimReference.Name != multiCardClaimReferenceName {
		return podRequest{}, fmt.Errorf("multi-card pod %q claim reference name is %q, want %q", id, claimReference.Name, multiCardClaimReferenceName)
	}
	if claimReference.ResourceClaimName == nil || *claimReference.ResourceClaimName != claimName {
		return podRequest{}, fmt.Errorf("multi-card pod %q must reference deterministic claim %q", id, claimName)
	}
	if claimReference.ResourceClaimTemplateName != nil {
		return podRequest{}, fmt.Errorf("multi-card pod %q must not use a claim template", id)
	}
	references := 0
	checkClaims := func(containers []corev1.Container) error {
		for i := range containers {
			container := &containers[i]
			if len(container.Resources.Claims) > 1 {
				return fmt.Errorf("multi-card pod %q container %q has %d claim references, want at most 1", id, container.Name, len(container.Resources.Claims))
			}
			for _, claim := range container.Resources.Claims {
				if claim.Name != multiCardClaimReferenceName || claim.Request != "" {
					return fmt.Errorf("multi-card pod %q container %q has unsupported claim reference %q", id, container.Name, claim.Name)
				}
				references++
			}
		}
		return nil
	}
	if err := checkClaims(pod.Spec.Containers); err != nil {
		return podRequest{}, err
	}
	if err := checkClaims(pod.Spec.InitContainers); err != nil {
		return podRequest{}, err
	}
	if references == 0 {
		return podRequest{}, fmt.Errorf("multi-card pod %q has no container referencing claim %q", id, multiCardClaimReferenceName)
	}
	if hasGPUExtendedResource(pod) {
		return podRequest{}, fmt.Errorf("multi-card pod %q still carries a competing extended-resource GPU request", id)
	}
	annotations := pod.Annotations
	slices, err := parseMultiCardAnnotation(id, annotations, extender.AnnotationSlices)
	if err != nil {
		return podRequest{}, err
	}
	memory, err := parseMultiCardAnnotation(id, annotations, extender.AnnotationMemoryMiB)
	if err != nil {
		return podRequest{}, err
	}
	if slices == 0 && memory == 0 {
		return podRequest{}, fmt.Errorf("multi-card pod %q has no preserved GPU request", id)
	}
	if slices > maxRequestedSlices {
		return podRequest{}, fmt.Errorf("multi-card pod %q requests more than %d slices", id, maxRequestedSlices)
	}
	sensitive := false
	if raw := strings.TrimSpace(annotations[extender.AnnotationSensitive]); raw != "" {
		value, err := strconv.ParseBool(raw)
		if err != nil {
			return podRequest{}, fmt.Errorf("multi-card pod %q has an invalid %s annotation", id, extender.AnnotationSensitive)
		}
		sensitive = value
	}
	priority := 0
	if pod.Spec.Priority != nil {
		priority = int(*pod.Spec.Priority)
	}
	return podRequest{
		id: id, slices: int(slices), memoryMiB: memory,
		priority: priority, prioritySet: pod.Spec.Priority != nil,
		tenant: strings.TrimSpace(annotations[extender.AnnotationTenant]), sensitive: sensitive,
	}, nil
}

func parseMultiCardAnnotation(id string, annotations map[string]string, key string) (int64, error) {
	raw, ok := annotations[key]
	if !ok || strings.TrimSpace(raw) == "" {
		return 0, fmt.Errorf("multi-card pod %q is missing %s annotation", id, key)
	}
	value, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || value < 0 {
		return 0, fmt.Errorf("multi-card pod %q has an invalid %s annotation", id, key)
	}
	return value, nil
}

// multiCardTarget builds the exact-selector claim target from the selected
// lease and the Pod request. It verifies the device identity belongs to the
// lease node and rejects malformed or cross-node devices.
func multiCardTarget(pod *corev1.Pod, request podRequest, lease admission.LeaseView, options *multiCardOptions) (claimpkg.Target, error) {
	if pod == nil || options == nil {
		return claimpkg.Target{}, errors.New("multi-card target requires pod and options")
	}
	if strings.TrimSpace(options.DriverName) == "" || strings.TrimSpace(options.DeviceClassName) == "" {
		return claimpkg.Target{}, errors.New("multi-card driver name and device class name are required")
	}
	claimID := multiCardClaimIDForPod(pod, options.claimPrefix())
	if claimID == "" || lease.ClaimID != claimID {
		return claimpkg.Target{}, fmt.Errorf("lease %q claim %q does not match pod claim %q", lease.ID, lease.ClaimID, claimID)
	}
	allocationID := multiCardAllocationID(pod)
	if allocationID == "" || lease.AllocationID != allocationID {
		return claimpkg.Target{}, fmt.Errorf("lease %q allocation %q does not match pod allocation %q", lease.ID, lease.AllocationID, allocationID)
	}
	if strings.TrimSpace(lease.ID) == "" || strings.TrimSpace(lease.Node) == "" || strings.TrimSpace(lease.CardID) == "" {
		return claimpkg.Target{}, fmt.Errorf("lease %q is missing id, node, or card identity", lease.ID)
	}
	pool, device, ok := model.ParseDeviceIdentity(strings.TrimSpace(lease.DeviceID))
	if !ok || device == "" {
		return claimpkg.Target{}, fmt.Errorf("lease %q has invalid device identity %q", lease.ID, lease.DeviceID)
	}
	if pool != "" && pool != lease.Node {
		return claimpkg.Target{}, fmt.Errorf("lease %q device pool %q does not match node %q", lease.ID, pool, lease.Node)
	}
	namespace, claimName := multiCardClaimNameForID(claimID)
	if namespace != pod.Namespace || claimName == "" {
		return claimpkg.Target{}, fmt.Errorf("lease %q claim %q is outside pod namespace %q", lease.ID, claimID, pod.Namespace)
	}
	target := claimpkg.Target{
		DriverName: options.DriverName, DeviceClassName: options.DeviceClassName,
		Namespace: namespace, ClaimName: claimName, PodName: pod.Name,
		Node: lease.Node, PoolID: lease.Node, CardID: lease.CardID,
		DeviceID: device, PartitionID: lease.PartitionID,
		AllocationID: allocationID, LeaseID: lease.ID,
		RequestedSlices: request.slices, RequestedMemoryMiB: request.memoryMiB,
		AttributeDomain: options.AttributeDomain, DeviceType: options.DeviceType,
	}
	return target, nil
}

func multiCardClaimForTarget(target claimpkg.Target, pod *corev1.Pod) (*resourceapi.ResourceClaim, error) {
	want, err := claimpkg.BuildResourceClaim(target)
	if err != nil {
		return nil, err
	}
	if want.Annotations == nil {
		want.Annotations = map[string]string{}
	}
	if pod != nil {
		want.Annotations[claimAnnotationPodUID] = string(pod.UID)
		want.Annotations[claimAnnotationPodName] = pod.Name
	}
	want.Annotations[claimAnnotationMode] = multiCardModeValue
	return want, nil
}

// multiCardClaimMatches verifies an existing claim belongs to the same exact
// selector, allocation, lease, Pod UID, and mode before adopting or deleting it.
func multiCardClaimMatches(existing, want *resourceapi.ResourceClaim) bool {
	if existing == nil || want == nil {
		return false
	}
	if !claimpkg.ResourceClaimMatches(existing, want) {
		return false
	}
	return existing.Annotations[claimAnnotationPodUID] == want.Annotations[claimAnnotationPodUID] &&
		existing.Annotations[claimAnnotationPodName] == want.Annotations[claimAnnotationPodName] &&
		existing.Annotations[claimAnnotationMode] == want.Annotations[claimAnnotationMode]
}

func multiCardExpectationForLease(pod *corev1.Pod, request podRequest, lease admission.LeaseView) leaseExpectation {
	expectation := expectLeaseForPod(pod, request, lease.Node, lease.CardID)
	expectation.LeaseID = lease.ID
	expectation.ClaimID = lease.ClaimID
	expectation.AllocationID = lease.AllocationID
	expectation.DeviceID = lease.DeviceID
	expectation.PartitionID = lease.PartitionID
	expectation.Source = lease.Source
	return expectation
}

func verifyMultiCardLeaseView(view admission.LeaseView, pod *corev1.Pod, request podRequest) error {
	if strings.TrimSpace(view.ID) == "" || strings.TrimSpace(view.Node) == "" ||
		strings.TrimSpace(view.CardID) == "" || strings.TrimSpace(view.DeviceID) == "" {
		return fmt.Errorf("multi-card lease %q is missing id, node, card_id, or device_id", view.ID)
	}
	expectation := multiCardExpectationForLease(pod, request, view)
	expectation.AllowedStates = []model.LeaseState{model.LeasePending, model.LeaseActive}
	expectation.MatchPartition = true
	expectation.ClaimUID = view.ClaimUID
	if model.LeaseState(view.State) == model.LeaseActive {
		expectation.RequireClaimUID = true
	}
	return verifyLeaseSnapshot(leaseSnapshotFromView(view), expectation)
}

// verifyMultiCardLiveLease checks the admission status view of a multi-card
// lease, including exact claim, allocation, device, and Pod identities.
func verifyMultiCardLiveLease(record model.Lease, pod *corev1.Pod, request podRequest, expectedState model.LeaseState) error {
	snapshot := leaseSnapshotFromLease(record)
	expectation := expectLeaseForPod(pod, request, record.Placement.Node, record.Placement.CardID)
	expectation.LeaseID = record.ID
	expectation.ClaimID = record.ClaimID
	expectation.AllocationID = record.AllocationID
	expectation.DeviceID = record.DeviceID
	expectation.PartitionID = record.PartitionID
	expectation.MatchPartition = true
	expectation.Source = record.Source
	if record.Source != "" && record.Source != multiCardSelectionSource {
		return fmt.Errorf("lease %q has source %q, not %q", record.ID, record.Source, multiCardSelectionSource)
	}
	expectation.RequirePodUID = true
	expectation.RequireClaimUID = true
	if expectedState != "" {
		expectation.AllowedStates = []model.LeaseState{expectedState}
	}
	return verifyLeaseSnapshot(snapshot, expectation)
}
