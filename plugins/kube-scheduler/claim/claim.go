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

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/placement"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scheduling"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/topology"
	corev1 "k8s.io/api/core/v1"
	resourceapi "k8s.io/api/resource/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

const (
	// AttributeDomain is the ResourceSlice attribute prefix published by the
	// DRA driver.
	AttributeDomain = "gpu-reconcile.io"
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
	for name, value := range map[string]string{
		"node": target.Node, "pool": target.PoolID, "card id": target.CardID,
		"device id": target.DeviceID, "partition id": target.PartitionID,
	} {
		if value == "" && (name == "partition id") {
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
	return nil
}

func validateDNSLabel(kind, value string) error {
	if errs := validation.IsDNS1123Label(value); len(errs) > 0 {
		return fmt.Errorf("claim: invalid %s %q: %s", kind, value, strings.Join(errs, "; "))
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
	parts := []string{
		"device.driver == " + strconv.Quote(target.DriverName),
		attributeEquals("type", "fake-gpu"),
		attributeEquals("node", target.Node),
		attributeEquals("device-id", target.DeviceID),
		attributeEquals("card-id", target.CardID),
	}
	if target.PartitionID != "" {
		parts = append(parts, attributeEquals("partition-id", target.PartitionID))
	}
	return strings.Join(parts, " && "), nil
}

func attributeEquals(name, value string) string {
	return "device.attributes[" + strconv.Quote(AttributeDomain) + "][" + strconv.Quote(name) + "] == " + strconv.Quote(value)
}

// BuildResourceClaim builds the v1 ResourceClaim with an exact device request
// and one selector matching the target identity.
func BuildResourceClaim(target Target) (*resourceapi.ResourceClaim, error) {
	selector, err := ExactSelector(target)
	if err != nil {
		return nil, err
	}
	return &resourceapi.ResourceClaim{
		TypeMeta: metav1.TypeMeta{APIVersion: "resource.k8s.io/v1", Kind: "ResourceClaim"},
		ObjectMeta: metav1.ObjectMeta{
			Namespace: target.Namespace,
			Name:      target.ClaimName,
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
	pod := &corev1.Pod{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{
			Namespace: target.Namespace,
			Name:      target.PodName,
		},
		Spec: corev1.PodSpec{
			RestartPolicy: corev1.RestartPolicyNever,
			Tolerations:   append([]corev1.Toleration(nil), opts.Tolerations...),
			ResourceClaims: []corev1.PodResourceClaim{{
				Name:              "gpu",
				ResourceClaimName: &claimName,
			}},
			Containers: []corev1.Container{{
				Name:    "workload",
				Image:   opts.Image,
				Command: append([]string(nil), opts.Command...),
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
	}
	claim, err := BuildResourceClaim(target)
	if err != nil {
		return Result{}, err
	}
	var pod *corev1.Pod
	if p.Pods != nil {
		pod, err = BuildPod(target, PodOptions{Image: req.PodImage, Command: req.PodCommand, Tolerations: req.Tolerations})
		if err != nil {
			return Result{}, err
		}
	}
	claimID := namespace + "/" + claimName
	duration := req.DurationMillis
	if duration == 0 {
		duration = req.Pod.DurationMillis
	}
	podForLease := req.Pod
	podForLease.DurationMillis = duration
	admitReq := admission.AdmitRequest{
		Pod: protocol.Pod{
			ID: podForLease.ID, PodUID: podForLease.PodUID, Slices: podForLease.Slices,
			MemoryMiB: podForLease.MemoryMiB, DurationMillis: duration,
			DeadlineMillis: podForLease.DeadlineMillis, Priority: podForLease.Priority,
			Tenant: podForLease.Tenant, Sensitive: podForLease.Sensitive,
		},
		Node: target.Node, CardID: target.CardID,
		DeviceID: target.PoolID + "/" + target.DeviceID, PartitionID: target.PartitionID,
		ClaimID: claimID, Source: "placement",
		RequestID: placementRequestID("placement-reserve", req.ID, claimID, target),
	}
	if req.EarliestStartMillis > inputs.NowMillis {
		admitReq.ScheduledStartMillis = req.EarliestStartMillis
		admitReq.ScheduledEndMillis = req.EarliestStartMillis + duration
	}
	resp, err := p.Admission.Reserve(ctx, admitReq)
	if err != nil {
		return Result{}, fmt.Errorf("claim: reserve preallocated lease: %w", err)
	}
	resp.Lease = normalizeLeaseView(resp.Lease)
	if err := validatePreallocatedLease(resp.Lease, admitReq, claimID); err != nil {
		return Result{}, err
	}
	abortLease := func() error {
		if resp.Lease.ID == "" {
			return nil
		}
		_, abortErr := p.Admission.AbortWithRequestID(ctx, resp.Lease.ID, placementRequestID("placement-abort", req.ID, claimID, target))
		return abortErr
	}
	createdClaim, err := p.Claims.Create(ctx, claim, metav1.CreateOptions{})
	if err != nil {
		if apierrors.IsAlreadyExists(err) {
			existing, getErr := p.Claims.Get(ctx, claimName, metav1.GetOptions{})
			if getErr != nil {
				return Result{}, fmt.Errorf("claim: read existing claim %s: %w", claimID, getErr)
			}
			if !claimsMatch(existing, claim) {
				return Result{}, fmt.Errorf("claim: existing claim %s does not match the preallocated selector", claimID)
			}
			createdClaim = existing
		} else {
			if cleanupErr := abortLease(); cleanupErr != nil {
				return Result{}, fmt.Errorf("claim: create ResourceClaim %s: %w (abort lease: %v)", claimID, err, cleanupErr)
			}
			return Result{}, fmt.Errorf("claim: create ResourceClaim %s: %w", claimID, err)
		}
	}
	if createdClaim == nil {
		createdClaim = claim
	}
	var createdPod *corev1.Pod
	if pod != nil {
		createdPod, err = p.Pods.Create(ctx, pod, metav1.CreateOptions{})
		if err != nil {
			if apierrors.IsAlreadyExists(err) {
				existing, getErr := p.Pods.Get(ctx, podName, metav1.GetOptions{})
				if getErr != nil || !podsMatch(existing, pod) {
					return Result{}, fmt.Errorf("claim: existing pod %s/%s does not match preallocation", namespace, podName)
				}
				createdPod = existing
			} else {
				var cleanupErrs []string
				if deleteErr := p.Claims.Delete(ctx, claimName, metav1.DeleteOptions{}); deleteErr != nil && !apierrors.IsNotFound(deleteErr) {
					cleanupErrs = append(cleanupErrs, "delete claim: "+deleteErr.Error())
				}
				if abortErr := abortLease(); abortErr != nil {
					cleanupErrs = append(cleanupErrs, "abort lease: "+abortErr.Error())
				}
				if len(cleanupErrs) > 0 {
					return Result{}, fmt.Errorf("claim: create Pod %s/%s: %w (cleanup: %s)", namespace, podName, err, strings.Join(cleanupErrs, "; "))
				}
				return Result{}, fmt.Errorf("claim: create Pod %s/%s: %w", namespace, podName, err)
			}
		}
		if createdPod == nil {
			createdPod = pod
		}
	}
	return Result{
		Lease: resp.Lease, Claim: createdClaim, Pod: createdPod, Plan: plan,
		Target: target, Replayed: resp.Replayed,
	}, nil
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

func validatePreallocatedLease(view admission.LeaseView, req admission.AdmitRequest, claimID string) error {
	if view.ID == "" {
		return errors.New("claim: admission returned no lease id")
	}
	if view.State != string(model.LeasePending) && view.State != string(model.LeaseActive) {
		return fmt.Errorf("claim: preallocated lease %s has unexpected state %q", view.ID, view.State)
	}
	if view.Source != "placement" {
		return fmt.Errorf("claim: preallocated lease %s has source %q, want placement", view.ID, view.Source)
	}
	if view.ClaimID != claimID {
		return fmt.Errorf("claim: preallocated lease %s claim %q does not match %q", view.ID, view.ClaimID, claimID)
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
	return a.Exactly.Selectors[0].CEL.Expression == b.Exactly.Selectors[0].CEL.Expression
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
	return *a.ResourceClaimName == *b.ResourceClaimName
}

// DefaultClaimName derives a deterministic DNS-subdomain claim name from a
// request ID.
func DefaultClaimName(requestID string) string {
	sum := sha256.Sum256([]byte(requestID))
	return "gpu-" + hex.EncodeToString(sum[:6])
}

func placementRequestID(prefix, requestID, claimID string, target Target) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{
		prefix, requestID, claimID, target.Node, target.PoolID, target.CardID,
		target.DeviceID, target.PartitionID,
	}, "\x00")))
	return prefix + "-" + hex.EncodeToString(sum[:12])
}
