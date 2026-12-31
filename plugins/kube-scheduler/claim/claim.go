// Package claim builds exact DRA ResourceClaims/Pods from a placement decision
// and preallocates the matching pending admission lease before scheduling.
package claim

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/placement"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scheduling"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/topology"
	corev1 "k8s.io/api/core/v1"
	resourceapi "k8s.io/api/resource/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

const (
	// AttributeDomain is the default ResourceSlice attribute prefix published
	// by the synthetic DRA driver.
	AttributeDomain = "gpu-reconcile.io"
	// DefaultDeviceType is the default value of the type attribute.
	DefaultDeviceType = "fake-gpu"
	// AnnotationAllocationID binds a ResourceClaim/Pod to the controller
	// allocation intent that owns the preallocated lease.
	AnnotationAllocationID = AttributeDomain + "/allocation-id"
	// AnnotationLeaseID records the preallocated admission lease ID.
	AnnotationLeaseID = AttributeDomain + "/lease-id"
	// AnnotationRequestedSlices and AnnotationRequestedMemoryMiB record the
	// exact resource request so the driver can validate partition capacity; the
	// standard DRA request carries only a device count.
	AnnotationRequestedSlices    = AttributeDomain + "/requested-slices"
	AnnotationRequestedMemoryMiB = AttributeDomain + "/requested-memory-mib"
)

// Target identifies one exact device for a ResourceClaim selector.
type Target struct {
	DriverName      string
	DeviceClassName string
	Namespace       string
	ClaimName       string
	PodName         string
	Node            string
	PoolID          string
	CardID          string
	DeviceID        string
	PartitionID     string
	// AllocationID and LeaseID identify the controller intent and pending
	// admission lease. RequestedSlices/MemoryMiB describe the workload request
	// for driver-side partition capacity validation.
	AllocationID       string
	LeaseID            string
	RequestedSlices    int
	RequestedMemoryMiB int64
	// AttributeDomain and DeviceType override the selector's attribute prefix
	// and type value for a non-synthetic DRA provider. Empty uses the
	// repository defaults.
	AttributeDomain string
	DeviceType      string
}

// ValidateTarget rejects incomplete or unsafe identities before a lease or
// claim is created.
func ValidateTarget(target Target) error {
	if err := validateDNSSubdomain("driver", target.DriverName); err != nil {
		return err
	}
	if len(target.DriverName) > resourceapi.DriverNameMaxLength {
		return fmt.Errorf("claim: driver name exceeds %d bytes", resourceapi.DriverNameMaxLength)
	}
	if err := validateDNSSubdomain("device class", target.DeviceClassName); err != nil {
		return err
	}
	if errs := validation.IsDNS1123Label(target.Namespace); len(errs) > 0 {
		return fmt.Errorf("claim: invalid namespace %q: %s", target.Namespace, strings.Join(errs, "; "))
	}
	if err := validateDNSSubdomain("claim name", target.ClaimName); err != nil {
		return err
	}
	if target.PodName != "" {
		if err := validateDNSSubdomain("pod name", target.PodName); err != nil {
			return err
		}
	}
	if target.RequestedSlices < 0 || target.RequestedMemoryMiB < 0 {
		return errors.New("claim: requested resources must be non-negative")
	}
	for name, value := range map[string]string{
		"node": target.Node, "pool": target.PoolID, "card id": target.CardID,
		"device id": target.DeviceID, "partition id": target.PartitionID,
		"allocation id": target.AllocationID, "lease id": target.LeaseID,
	} {
		if value == "" && (name == "partition id" || name == "allocation id" || name == "lease id") {
			continue
		}
		if err := validateToken(name, value); err != nil {
			return err
		}
	}
	if target.PoolID != target.Node {
		return fmt.Errorf("claim: pool %q must equal node %q for this driver", target.PoolID, target.Node)
	}
	if errs := validation.IsDNS1123Label(target.DeviceID); len(errs) > 0 {
		return fmt.Errorf("claim: invalid device id %q: %s", target.DeviceID, strings.Join(errs, "; "))
	}
	if target.AttributeDomain != "" {
		if err := validateToken("attribute domain", target.AttributeDomain); err != nil {
			return err
		}
	}
	if target.DeviceType != "" {
		if err := validateToken("device type", target.DeviceType); err != nil {
			return err
		}
	}
	return nil
}

func validateDNSSubdomain(kind, value string) error {
	if errs := validation.IsDNS1123Subdomain(value); len(errs) > 0 {
		return fmt.Errorf("claim: invalid %s %q: %s", kind, value, strings.Join(errs, "; "))
	}
	return nil
}

func validateToken(kind, value string) error {
	if value == "" || len(value) > 512 {
		return fmt.Errorf("claim: %s is empty or too long", kind)
	}
	if value != strings.TrimSpace(value) {
		return fmt.Errorf("claim: %s %q has leading or trailing whitespace", kind, value)
	}
	for i := 0; i < len(value); i++ {
		if value[i] <= 0x20 || value[i] >= 0x7f {
			return fmt.Errorf("claim: %s %q contains non-printable or space characters", kind, value)
		}
	}
	return nil
}

// ExactSelector builds a CEL selector matching only the target driver, node,
// device, canonical card, and optional partition attributes published in the
// ResourceSlice.
func ExactSelector(target Target) (string, error) {
	if err := ValidateTarget(target); err != nil {
		return "", err
	}
	domain := target.AttributeDomain
	if domain == "" {
		domain = AttributeDomain
	}
	deviceType := target.DeviceType
	if deviceType == "" {
		deviceType = DefaultDeviceType
	}
	parts := []string{
		"device.driver == " + strconv.Quote(target.DriverName),
		attributeEquals(domain, "type", deviceType),
		attributeEquals(domain, "node", target.Node),
		attributeEquals(domain, "device_id", target.DeviceID),
		attributeEquals(domain, "card_id", target.CardID),
	}
	if target.PartitionID != "" {
		parts = append(parts, attributeEquals(domain, "partition_id", target.PartitionID))
	}
	return strings.Join(parts, " && "), nil
}

func attributeEquals(domain, name, value string) string {
	return "device.attributes[" + strconv.Quote(domain) + "][" + strconv.Quote(name) + "] == " + strconv.Quote(value)
}

// BuildResourceClaim builds the v1 ResourceClaim with an exact device request
// and one selector matching the target identity.
func BuildResourceClaim(target Target) (*resourceapi.ResourceClaim, error) {
	selector, err := ExactSelector(target)
	if err != nil {
		return nil, err
	}
	annotations := map[string]string{}
	if target.AllocationID != "" {
		annotations[AnnotationAllocationID] = target.AllocationID
	}
	if target.LeaseID != "" {
		annotations[AnnotationLeaseID] = target.LeaseID
	}
	if target.RequestedSlices > 0 {
		annotations[AnnotationRequestedSlices] = strconv.Itoa(target.RequestedSlices)
	}
	if target.RequestedMemoryMiB > 0 {
		annotations[AnnotationRequestedMemoryMiB] = strconv.FormatInt(target.RequestedMemoryMiB, 10)
	}
	var claimAnnotations map[string]string
	if len(annotations) > 0 {
		claimAnnotations = annotations
	}
	return &resourceapi.ResourceClaim{
		TypeMeta: metav1.TypeMeta{APIVersion: "resource.k8s.io/v1", Kind: "ResourceClaim"},
		ObjectMeta: metav1.ObjectMeta{
			Namespace:   target.Namespace,
			Name:        target.ClaimName,
			Annotations: claimAnnotations,
		},
		Spec: resourceapi.ResourceClaimSpec{
			Devices: resourceapi.DeviceClaim{
				Requests: []resourceapi.DeviceRequest{{
					Name: "gpu",
					Exactly: &resourceapi.ExactDeviceRequest{
						DeviceClassName: target.DeviceClassName,
						AllocationMode:  resourceapi.DeviceAllocationModeExactCount,
						Count:           1,
						Selectors: []resourceapi.DeviceSelector{{
							CEL: &resourceapi.CELDeviceSelector{Expression: selector},
						}},
					},
				}},
			},
		},
	}, nil
}

// PodOptions configures the optional Pod created for a preallocated claim.
type PodOptions struct {
	Image       string
	Command     []string
	Tolerations []corev1.Toleration
	// ActiveDeadlineSeconds enforces the managed workload's hard end so an
	// active device is released after the reserved interval.
	ActiveDeadlineSeconds *int64
}

// BuildPod builds a single-container Pod that consumes the exact ResourceClaim.
func BuildPod(target Target, opts PodOptions) (*corev1.Pod, error) {
	if err := ValidateTarget(target); err != nil {
		return nil, err
	}
	if target.PodName == "" {
		return nil, errors.New("claim: pod name is required to build a pod")
	}
	if strings.TrimSpace(opts.Image) == "" {
		return nil, errors.New("claim: pod image is required")
	}
	claimName := target.ClaimName
	annotations := map[string]string{}
	if target.AllocationID != "" {
		annotations[AnnotationAllocationID] = target.AllocationID
	}
	if target.LeaseID != "" {
		annotations[AnnotationLeaseID] = target.LeaseID
	}
	var podAnnotations map[string]string
	if len(annotations) > 0 {
		podAnnotations = annotations
	}
	runAsNonRoot := true
	runAsUser := int64(65532)
	runAsGroup := int64(65532)
	allowPrivilegeEscalation := false
	readOnlyRootFilesystem := true
	automount := false
	pod := &corev1.Pod{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{
			Namespace:   target.Namespace,
			Name:        target.PodName,
			Annotations: podAnnotations,
		},
		Spec: corev1.PodSpec{
			RestartPolicy:                corev1.RestartPolicyNever,
			AutomountServiceAccountToken: &automount,
			SecurityContext: &corev1.PodSecurityContext{
				RunAsNonRoot: &runAsNonRoot,
				RunAsUser:    &runAsUser,
				RunAsGroup:   &runAsGroup,
				FSGroup:      &runAsGroup,
				SeccompProfile: &corev1.SeccompProfile{
					Type: corev1.SeccompProfileTypeRuntimeDefault,
				},
			},
			Tolerations:           append([]corev1.Toleration(nil), opts.Tolerations...),
			ActiveDeadlineSeconds: opts.ActiveDeadlineSeconds,
			ResourceClaims: []corev1.PodResourceClaim{{
				Name:              "gpu",
				ResourceClaimName: &claimName,
			}},
			Containers: []corev1.Container{{
				Name:    "workload",
				Image:   opts.Image,
				Command: append([]string(nil), opts.Command...),
				SecurityContext: &corev1.SecurityContext{
					AllowPrivilegeEscalation: &allowPrivilegeEscalation,
					ReadOnlyRootFilesystem:   &readOnlyRootFilesystem,
					Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
					SeccompProfile:           &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
				},
				Resources: corev1.ResourceRequirements{
					Claims: []corev1.ResourceClaim{{Name: "gpu"}},
				},
			}},
		},
	}
	return pod, nil
}

// AdmissionClient is the preallocation lease surface. The admission HTTP client
// satisfies it.
type AdmissionClient interface {
	Reserve(ctx context.Context, req admission.AdmitRequest) (admission.LeaseResponse, error)
	AbortWithRequestID(ctx context.Context, leaseID, requestID string) (admission.LeaseResponse, error)
	BindWithRequestID(ctx context.Context, req admission.BindRequest) (admission.LeaseResponse, error)
	StatusLeases(ctx context.Context) ([]model.Lease, error)
}

// ClaimClient is the namespaced ResourceClaim API surface.
type ClaimClient interface {
	Create(ctx context.Context, claim *resourceapi.ResourceClaim, opts metav1.CreateOptions) (*resourceapi.ResourceClaim, error)
	Get(ctx context.Context, name string, opts metav1.GetOptions) (*resourceapi.ResourceClaim, error)
	Delete(ctx context.Context, name string, opts metav1.DeleteOptions) error
}

// PodClient is the namespaced Pod API surface.
type PodClient interface {
	Create(ctx context.Context, pod *corev1.Pod, opts metav1.CreateOptions) (*corev1.Pod, error)
	Get(ctx context.Context, name string, opts metav1.GetOptions) (*corev1.Pod, error)
	Delete(ctx context.Context, name string, opts metav1.DeleteOptions) error
}

// Request is one placement/preallocation request. ID is the stable workload
// identity used for deterministic names and request IDs.
type Request struct {
	ID                  string
	Namespace           string
	ClaimName           string
	PodName             string
	Pod                 model.Pod
	EarliestStartMillis int64
	DurationMillis      int64
	TopologyConstraint  topology.Constraint
	PodImage            string
	PodCommand          []string
	Tolerations         []corev1.Toleration
}

// PlacementInputs are the shared placement kernel inputs.
type PlacementInputs struct {
	NowMillis   int64
	Gate        reconcile.Gate
	Checker     feasibility.Checker
	Policy      scheduling.Policy
	Topology    *topology.Topology
	Peers       []string
	LinkWeights topology.Weights
	LinkWeight  float64
	Inventory   []model.Card
	Leases      []model.Lease
	Devices     []placement.Device
}

// Preallocator reserves a pending admission lease for an exact device and then
// creates a ResourceClaim (and optionally a Pod) with a selector for that same
// device.
type Preallocator struct {
	Admission       AdmissionClient
	Claims          ClaimClient
	Pods            PodClient
	DriverName      string
	DeviceClassName string
	AttributeDomain string
	DeviceType      string
}

// Result reports the committed lease, claim, optional pod, and placement plan.
type Result struct {
	Lease    admission.LeaseView
	Claim    *resourceapi.ResourceClaim
	Pod      *corev1.Pod
	Plan     placement.Plan
	Target   Target
	Replayed bool
}

// Preallocate computes placement, reserves a pending lease, then creates the
// exact-selector ResourceClaim (and optional Pod). Admission conflicts fail
// before any claim is created. On claim/pod creation failure the pending lease
// is aborted and created resources are cleaned up before returning.
func (p *Preallocator) Preallocate(ctx context.Context, req Request, inputs PlacementInputs) (Result, error) {
	if p == nil || p.Admission == nil || p.Claims == nil {
		return Result{}, errors.New("claim: admission and claim clients are required")
	}
	if p.DriverName == "" || p.DeviceClassName == "" {
		return Result{}, errors.New("claim: driver name and device class name are required")
	}
	if err := validateRequest(req); err != nil {
		return Result{}, err
	}
	namespace := req.Namespace
	if namespace == "" {
		namespace = "default"
	}
	claimName := req.ClaimName
	if claimName == "" {
		claimName = DefaultClaimName(req.ID)
	}
	podName := req.PodName
	if podName == "" {
		podName = claimName + "-pod"
	}
	planner := placement.Planner{
		Gate: inputs.Gate, Checker: inputs.Checker, Policy: inputs.Policy,
		Topology: inputs.Topology, Constraint: req.TopologyConstraint,
		Peers: inputs.Peers, LinkWeights: inputs.LinkWeights, LinkWeight: inputs.LinkWeight,
	}
	plan, err := planner.Decide(inputs.NowMillis, req.Pod, inputs.Inventory, inputs.Leases, inputs.Devices)
	if err != nil {
		return Result{}, fmt.Errorf("claim: placement: %w", err)
	}
	if plan.PoolID == "" || plan.DeviceID == "" {
		return Result{}, errors.New("claim: exact device placement is required (configure device inventory)")
	}
	target := Target{
		DriverName: p.DriverName, DeviceClassName: p.DeviceClassName,
		Namespace: namespace, ClaimName: claimName, PodName: podName,
		Node: plan.Placement.Node, PoolID: plan.PoolID, CardID: plan.Placement.CardID,
		DeviceID: plan.DeviceID, PartitionID: plan.PartitionID,
		AllocationID: req.ID, RequestedSlices: req.Pod.Slices, RequestedMemoryMiB: req.Pod.MemoryMiB,
		AttributeDomain: p.AttributeDomain, DeviceType: p.DeviceType,
	}
	duration := req.DurationMillis
	if duration == 0 {
		duration = req.Pod.DurationMillis
	}
	var scheduledStart, scheduledEnd int64
	if req.EarliestStartMillis > inputs.NowMillis {
		scheduledStart = req.EarliestStartMillis
		scheduledEnd = scheduledStart + duration
	}
	return p.preallocateTarget(ctx, req, target, duration, scheduledStart, scheduledEnd, inputs.NowMillis+duration, p.Pods != nil, "placement", plan)
}

func validateRequest(req Request) error {
	if req.ID == "" || req.Pod.ID == "" {
		return errors.New("claim: request id and pod id are required")
	}
	if req.Pod.Slices <= 0 || req.Pod.MemoryMiB <= 0 {
		return errors.New("claim: pod slices and memory must be positive")
	}
	duration := req.DurationMillis
	if duration == 0 {
		duration = req.Pod.DurationMillis
	}
	if duration <= 0 {
		return errors.New("claim: duration must be positive")
	}
	if req.EarliestStartMillis < 0 {
		return errors.New("claim: earliest start must be non-negative")
	}
	return nil
}

func validatePreallocatedLease(view admission.LeaseView, req admission.AdmitRequest, claimID, source string) error {
	if view.ID == "" {
		return errors.New("claim: admission returned no lease id")
	}
	if view.State != string(model.LeasePending) && view.State != string(model.LeaseActive) {
		return fmt.Errorf("claim: preallocated lease %s has unexpected state %q", view.ID, view.State)
	}
	if view.Source != source {
		return fmt.Errorf("claim: preallocated lease %s has source %q, want %s", view.ID, view.Source, source)
	}
	if view.ClaimID != claimID {
		return fmt.Errorf("claim: preallocated lease %s claim %q does not match %q", view.ID, view.ClaimID, claimID)
	}
	if req.AllocationID != "" && view.AllocationID != req.AllocationID {
		return fmt.Errorf("claim: preallocated lease %s allocation %q does not match %q", view.ID, view.AllocationID, req.AllocationID)
	}
	if view.DeviceID != req.DeviceID {
		return fmt.Errorf("claim: preallocated lease %s device %q does not match %q", view.ID, view.DeviceID, req.DeviceID)
	}
	if view.PartitionID != req.PartitionID {
		return fmt.Errorf("claim: preallocated lease %s partition %q does not match %q", view.ID, view.PartitionID, req.PartitionID)
	}
	if view.CardID != req.CardID || view.Node != req.Node {
		return fmt.Errorf("claim: preallocated lease %s placement %s/%s does not match %s/%s", view.ID, view.Node, view.CardID, req.Node, req.CardID)
	}
	return nil
}

func normalizeLeaseView(view admission.LeaseView) admission.LeaseView {
	if view.DeviceID != "" {
		if pool, device, ok := model.ParseDeviceIdentity(view.DeviceID); ok && pool == "" && view.Node != "" {
			view.DeviceID = view.Node + "/" + device
		}
	}
	return view
}

func claimsMatch(existing, want *resourceapi.ResourceClaim) bool {
	if existing == nil || want == nil {
		return false
	}
	if existing.Namespace != want.Namespace || existing.Name != want.Name {
		return false
	}
	existingReq := existing.Spec.Devices.Requests
	wantReq := want.Spec.Devices.Requests
	if len(existingReq) != 1 || len(wantReq) != 1 {
		return false
	}
	a, b := existingReq[0], wantReq[0]
	if a.Name != b.Name || a.Exactly == nil || b.Exactly == nil {
		return false
	}
	if a.Exactly.DeviceClassName != b.Exactly.DeviceClassName ||
		a.Exactly.AllocationMode != b.Exactly.AllocationMode || a.Exactly.Count != b.Exactly.Count {
		return false
	}
	if len(a.Exactly.Selectors) != 1 || len(b.Exactly.Selectors) != 1 ||
		a.Exactly.Selectors[0].CEL == nil || b.Exactly.Selectors[0].CEL == nil {
		return false
	}
	if a.Exactly.Selectors[0].CEL.Expression != b.Exactly.Selectors[0].CEL.Expression {
		return false
	}
	return wantedAnnotationsMatch(existing.Annotations, want.Annotations)
}

func wantedAnnotationsMatch(existing, want map[string]string) bool {
	for _, key := range []string{
		AnnotationAllocationID, AnnotationLeaseID,
		AnnotationRequestedSlices, AnnotationRequestedMemoryMiB,
	} {
		if existing[key] != want[key] {
			return false
		}
	}
	return true
}

func podsMatch(existing, want *corev1.Pod) bool {
	if existing == nil || want == nil {
		return false
	}
	if existing.Namespace != want.Namespace || existing.Name != want.Name {
		return false
	}
	if len(existing.Spec.ResourceClaims) != 1 || len(want.Spec.ResourceClaims) != 1 {
		return false
	}
	a, b := existing.Spec.ResourceClaims[0], want.Spec.ResourceClaims[0]
	if a.Name != b.Name || a.ResourceClaimName == nil || b.ResourceClaimName == nil {
		return false
	}
	if *a.ResourceClaimName != *b.ResourceClaimName {
		return false
	}
	// A user-created Pod may reference the preallocated claim. It must carry
	// the allocation-id annotation, while the lease-id annotation is optional
	// on the Pod (the claim carries the authoritative binding).
	if existing.Annotations[AnnotationAllocationID] != want.Annotations[AnnotationAllocationID] {
		return false
	}
	if existingLease := existing.Annotations[AnnotationLeaseID]; existingLease != "" &&
		want.Annotations[AnnotationLeaseID] != "" && existingLease != want.Annotations[AnnotationLeaseID] {
		return false
	}
	return true
}

// DefaultClaimName derives a deterministic DNS-subdomain claim name from a
// request ID.
func DefaultClaimName(requestID string) string {
	sum := sha256.Sum256([]byte(requestID))
	return "gpu-" + hex.EncodeToString(sum[:6])
}

// DefaultClaimNamePrefix is the default prefix for deterministic multi-card
// ResourceClaim names.
const DefaultClaimNamePrefix = "gpu-reconcile"

// DeterministicClaimName derives the multi-card ResourceClaim name for a Pod
// namespace and name using DefaultClaimNamePrefix.
func DeterministicClaimName(namespace, podName string) string {
	return DeterministicClaimNameWithPrefix(DefaultClaimNamePrefix, namespace, podName)
}

// DeterministicClaimNameWithPrefix derives the multi-card ResourceClaim name
// for a Pod namespace and name. The result is a DNS-1123 label (prefix plus a
// truncated SHA-256), so it is stable across Pod recreations and independent of
// fields that are unavailable at admission time. An empty prefix uses the
// default.
func DeterministicClaimNameWithPrefix(prefix, namespace, podName string) string {
	if namespace == "" || podName == "" {
		return ""
	}
	prefix = strings.TrimSpace(prefix)
	if prefix == "" {
		prefix = DefaultClaimNamePrefix
	}
	sum := sha256.Sum256([]byte("gpu-reconcile-multicard-claim\x00" + namespace + "\x00" + podName))
	return prefix + "-" + hex.EncodeToString(sum[:12])
}

// ResourceClaimMatches reports whether an existing ResourceClaim matches the
// expected exact-selector claim template, including the allocation, lease,
// and requested-resource annotations.
func ResourceClaimMatches(existing, want *resourceapi.ResourceClaim) bool {
	return claimsMatch(existing, want)
}

func placementRequestID(prefix, requestID, claimID string, target Target) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{
		prefix, requestID, claimID, target.Node, target.PoolID, target.CardID,
		target.DeviceID, target.PartitionID,
	}, "\x00")))
	return prefix + "-" + hex.EncodeToString(sum[:12])
}

// identityRequestID includes the actual Kubernetes object UID so a bind retry
// cannot replay an operation for a recreated object with the same name.
func identityRequestID(prefix, requestID, claimID, objectUID string, target Target) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{
		prefix, requestID, claimID, objectUID, target.Node, target.PoolID, target.CardID,
		target.DeviceID, target.PartitionID,
	}, "\x00")))
	return prefix + "-" + hex.EncodeToString(sum[:12])
}
