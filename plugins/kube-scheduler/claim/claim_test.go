package claim

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/placement"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scheduling"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
	corev1 "k8s.io/api/core/v1"
	resourceapi "k8s.io/api/resource/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	dracel "k8s.io/dynamic-resource-allocation/cel"
)

func targetForTest() Target {
	return Target{
		DriverName: "dra.gpu-reconcile.io", DeviceClassName: "gpu-reconcile",
		Namespace: "default", ClaimName: "claim-1", PodName: "pod-1",
		Node: "node-a", PoolID: "node-a", CardID: "node-a/card-0",
		DeviceID: "gpu-0", PartitionID: "part-0",
	}
}

func stringAttribute(value string) resourceapi.DeviceAttribute {
	return resourceapi.DeviceAttribute{StringValue: &value}
}

func TestExactSelectorSupportsConfigurableAttributeContract(t *testing.T) {
	target := targetForTest()
	target.AttributeDomain = "gpu.example.io"
	target.DeviceType = "real-gpu"
	selector, err := ExactSelector(target)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`device.attributes["gpu.example.io"]["type"] == "real-gpu"`,
		`device.attributes["gpu.example.io"]["node"] == "node-a"`,
		`device.attributes["gpu.example.io"]["device_id"] == "gpu-0"`,
	} {
		if !strings.Contains(selector, want) {
			t.Fatalf("selector %q misses %q", selector, want)
		}
	}
}

func TestExactSelectorMatchesOnlyTarget(t *testing.T) {
	target := targetForTest()
	selector, err := ExactSelector(target)
	if err != nil {
		t.Fatal(err)
	}
	compiled := dracel.GetCompiler(dracel.Features{}).CompileCELExpression(selector, dracel.Options{})
	if compiled.Error != nil {
		t.Fatalf("selector compile error: %v\nselector: %s", compiled.Error, selector)
	}
	device := dracel.Device{
		Driver: target.DriverName,
		Attributes: map[resourceapi.QualifiedName]resourceapi.DeviceAttribute{
			"gpu-reconcile.io/type":         stringAttribute("fake-gpu"),
			"gpu-reconcile.io/node":         stringAttribute(target.Node),
			"gpu-reconcile.io/device_id":    stringAttribute(target.DeviceID),
			"gpu-reconcile.io/card_id":      stringAttribute(target.CardID),
			"gpu-reconcile.io/partition_id": stringAttribute(target.PartitionID),
		},
	}
	matches, _, err := compiled.DeviceMatches(context.Background(), device)
	if err != nil || !matches {
		t.Fatalf("target device matches=%v err=%v selector=%s", matches, err, selector)
	}
	variants := []dracel.Device{
		func() dracel.Device { d := device; d.Driver = "other.driver"; return d }(),
		func() dracel.Device {
			d := device
			d.Attributes = cloneAttributes(device.Attributes)
			d.Attributes["gpu-reconcile.io/node"] = stringAttribute("node-b")
			return d
		}(),
		func() dracel.Device {
			d := device
			d.Attributes = cloneAttributes(device.Attributes)
			d.Attributes["gpu-reconcile.io/device_id"] = stringAttribute("gpu-1")
			return d
		}(),
		func() dracel.Device {
			d := device
			d.Attributes = cloneAttributes(device.Attributes)
			d.Attributes["gpu-reconcile.io/card_id"] = stringAttribute("node-a/card-1")
			return d
		}(),
		func() dracel.Device {
			d := device
			d.Attributes = cloneAttributes(device.Attributes)
			d.Attributes["gpu-reconcile.io/partition_id"] = stringAttribute("part-1")
			return d
		}(),
	}
	for i, variant := range variants {
		matches, _, err := compiled.DeviceMatches(context.Background(), variant)
		if err != nil || matches {
			t.Fatalf("variant %d matches=%v err=%v, want false", i, matches, err)
		}
	}
}

func cloneAttributes(in map[resourceapi.QualifiedName]resourceapi.DeviceAttribute) map[resourceapi.QualifiedName]resourceapi.DeviceAttribute {
	out := make(map[resourceapi.QualifiedName]resourceapi.DeviceAttribute, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

func TestBuildResourceClaimAndPodExactTarget(t *testing.T) {
	target := targetForTest()
	claim, err := BuildResourceClaim(target)
	if err != nil {
		t.Fatal(err)
	}
	if claim.Namespace != "default" || claim.Name != "claim-1" || len(claim.Spec.Devices.Requests) != 1 {
		t.Fatalf("claim = %+v", claim)
	}
	req := claim.Spec.Devices.Requests[0]
	if req.Name != "gpu" || req.Exactly == nil || req.Exactly.DeviceClassName != "gpu-reconcile" ||
		req.Exactly.AllocationMode != resourceapi.DeviceAllocationModeExactCount || req.Exactly.Count != 1 ||
		len(req.Exactly.Selectors) != 1 || req.Exactly.Selectors[0].CEL == nil {
		t.Fatalf("request = %+v", req)
	}
	selector := req.Exactly.Selectors[0].CEL.Expression
	for _, want := range []string{
		`device.driver == "dra.gpu-reconcile.io"`,
		`device.attributes["gpu-reconcile.io"]["device_id"] == "gpu-0"`,
		`device.attributes["gpu-reconcile.io"]["card_id"] == "node-a/card-0"`,
		`device.attributes["gpu-reconcile.io"]["partition_id"] == "part-0"`,
		`device.attributes["gpu-reconcile.io"]["node"] == "node-a"`,
	} {
		if !strings.Contains(selector, want) {
			t.Fatalf("selector %q missing %q", selector, want)
		}
	}
	pod, err := BuildPod(target, PodOptions{Image: "dra-workload:e2e"})
	if err != nil {
		t.Fatal(err)
	}
	if pod.Namespace != "default" || pod.Name != "pod-1" || len(pod.Spec.ResourceClaims) != 1 ||
		pod.Spec.ResourceClaims[0].ResourceClaimName == nil || *pod.Spec.ResourceClaims[0].ResourceClaimName != "claim-1" {
		t.Fatalf("pod = %+v", pod)
	}
	if len(pod.Spec.Containers) != 1 || len(pod.Spec.Containers[0].Resources.Claims) != 1 {
		t.Fatalf("containers = %+v", pod.Spec.Containers)
	}
	if _, err := BuildResourceClaim(Target{}); err == nil {
		t.Fatal("empty target accepted")
	}
	bad := target
	bad.PoolID = "node-b"
	if _, err := BuildResourceClaim(bad); err == nil {
		t.Fatal("cross-node pool target accepted")
	}
}

type staticCards struct{ cards []model.Card }

func (s staticCards) Cards(int64) ([]model.Card, error) {
	return append([]model.Card(nil), s.cards...), nil
}

type recordingClaims struct {
	claims     map[string]*resourceapi.ResourceClaim
	creates    int
	onCreate   func(*resourceapi.ResourceClaim) error
	fail       error
	deleteOpts []metav1.DeleteOptions
}

func (c *recordingClaims) Create(_ context.Context, claim *resourceapi.ResourceClaim, _ metav1.CreateOptions) (*resourceapi.ResourceClaim, error) {
	c.creates++
	if c.fail != nil {
		return nil, c.fail
	}
	if c.onCreate != nil {
		if err := c.onCreate(claim); err != nil {
			return nil, err
		}
	}
	if _, exists := c.claims[claim.Name]; exists {
		return nil, apierrors.NewAlreadyExists(resourceapi.Resource("resourceclaims"), claim.Name)
	}
	copied := claim.DeepCopy()
	copied.UID = types.UID("claim-uid-" + claim.Name)
	c.claims[claim.Name] = copied
	return copied, nil
}

func (c *recordingClaims) Get(_ context.Context, name string, _ metav1.GetOptions) (*resourceapi.ResourceClaim, error) {
	claim, ok := c.claims[name]
	if !ok {
		return nil, apierrors.NewNotFound(resourceapi.Resource("resourceclaims"), name)
	}
	return claim.DeepCopy(), nil
}

func (c *recordingClaims) Delete(_ context.Context, name string, opts metav1.DeleteOptions) error {
	c.deleteOpts = append(c.deleteOpts, opts)
	if opts.Preconditions != nil && opts.Preconditions.UID != nil {
		claim, ok := c.claims[name]
		if !ok {
			return apierrors.NewNotFound(resourceapi.Resource("resourceclaims"), name)
		}
		if claim.UID != *opts.Preconditions.UID {
			return apierrors.NewConflict(resourceapi.Resource("resourceclaims"), name,
				fmt.Errorf("UID precondition %q does not match %q", *opts.Preconditions.UID, claim.UID))
		}
	}
	delete(c.claims, name)
	return nil
}

type recordingPods struct {
	pods       map[string]*corev1.Pod
	creates    int
	onCreate   func(*corev1.Pod) error
	fail       error
	deleteOpts []metav1.DeleteOptions
}

func (p *recordingPods) Create(_ context.Context, pod *corev1.Pod, _ metav1.CreateOptions) (*corev1.Pod, error) {
	p.creates++
	if p.fail != nil {
		return nil, p.fail
	}
	if p.onCreate != nil {
		if err := p.onCreate(pod); err != nil {
			return nil, err
		}
	}
	if _, exists := p.pods[pod.Name]; exists {
		return nil, apierrors.NewAlreadyExists(corev1.Resource("pods"), pod.Name)
	}
	copied := pod.DeepCopy()
	copied.UID = types.UID("pod-uid-" + pod.Name)
	p.pods[pod.Name] = copied
	return copied, nil
}

func (p *recordingPods) Get(_ context.Context, name string, _ metav1.GetOptions) (*corev1.Pod, error) {
	pod, ok := p.pods[name]
	if !ok {
		return nil, apierrors.NewNotFound(corev1.Resource("pods"), name)
	}
	return pod.DeepCopy(), nil
}

func (p *recordingPods) Delete(_ context.Context, name string, opts metav1.DeleteOptions) error {
	p.deleteOpts = append(p.deleteOpts, opts)
	if opts.Preconditions != nil && opts.Preconditions.UID != nil {
		pod, ok := p.pods[name]
		if !ok {
			return apierrors.NewNotFound(corev1.Resource("pods"), name)
		}
		if pod.UID != *opts.Preconditions.UID {
			return apierrors.NewConflict(corev1.Resource("pods"), name,
				fmt.Errorf("UID precondition %q does not match %q", *opts.Preconditions.UID, pod.UID))
		}
	}
	delete(p.pods, name)
	return nil
}

func preallocationFixture(t *testing.T) (*admissionclient.Client, map[string]*recordingClaims, map[string]*recordingPods) {
	t.Helper()
	cardA := model.Card{
		ID: "node-a/card-0", Node: "node-a", Form: model.FormWhole,
		SliceCount: 1, MemoryMiB: 4096, DeclaredFreeMiB: 4096,
		MeasuredFreeMiB: 4096, MeasuredAtMillis: 1000,
	}
	cardB := model.Card{
		ID: "node-a/card-1", Node: "node-a", Form: model.FormWhole,
		SliceCount: 1, MemoryMiB: 4096, DeclaredFreeMiB: 4096,
		MeasuredFreeMiB: 4096, MeasuredAtMillis: 1000,
	}
	store, err := lease.OpenStore(t.TempDir() + "/leases.json")
	if err != nil {
		t.Fatal(err)
	}
	handler, err := admission.NewHandler(admission.Config{
		Store: store, Gate: reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 10_000},
		Checker: feasibility.Checker{}, Cards: staticCards{cards: []model.Card{cardA, cardB}},
		Devices: admission.StaticDeviceSource{
			{PoolID: "node-a", DeviceID: "gpu-0", CardID: "node-a/card-0"},
			{PoolID: "node-a", DeviceID: "gpu-1", CardID: "node-a/card-1"},
		},
		Now: func() int64 { return 1000 },
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler.Mux())
	t.Cleanup(server.Close)
	client, err := admissionclient.New(server.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	return client, map[string]*recordingClaims{"default": {claims: map[string]*resourceapi.ResourceClaim{}}},
		map[string]*recordingPods{"default": {pods: map[string]*corev1.Pod{}}}
}

func preallocationInputs() PlacementInputs {
	return PlacementInputs{
		NowMillis: 1000,
		Gate:      reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 10_000},
		Checker:   feasibility.Checker{},
		Policy:    scheduling.Policy{Base: scoring.Scorer{Weights: scoring.Weights{Gap: 1, Packing: 1}}},
		Inventory: []model.Card{
			{
				ID: "node-a/card-0", Node: "node-a", Form: model.FormWhole,
				SliceCount: 1, MemoryMiB: 4096, DeclaredFreeMiB: 4096,
				MeasuredFreeMiB: 4096, MeasuredAtMillis: 1000,
			},
			{
				ID: "node-a/card-1", Node: "node-a", Form: model.FormWhole,
				SliceCount: 1, MemoryMiB: 4096, DeclaredFreeMiB: 4096,
				MeasuredFreeMiB: 4096, MeasuredAtMillis: 1000,
			},
		},
		Devices: []placement.Device{
			{PoolID: "node-a", DeviceID: "gpu-0", CardID: "node-a/card-0", Healthy: true},
			{PoolID: "node-a", DeviceID: "gpu-1", CardID: "node-a/card-1", Healthy: true},
		},
	}
}

func TestPreallocateReservesLeaseThenCreatesExactClaimAndPod(t *testing.T) {
	client, claimClients, podClients := preallocationFixture(t)
	claimClient := claimClients["default"]
	podClient := podClients["default"]
	ctx := context.Background()
	podObservedLease := false
	claimClient.onCreate = func(*resourceapi.ResourceClaim) error {
		leases, err := client.StatusLeases(ctx)
		if err != nil {
			return err
		}
		if len(leases) != 1 || leases[0].State != model.LeasePending || leases[0].Source != "placement" ||
			leases[0].ClaimID != "default/claim-req-1" || leases[0].DeviceID != "node-a/gpu-0" {
			return errors.New("claim created before pending lease was visible")
		}
		podObservedLease = true
		return nil
	}
	podClient.onCreate = func(*corev1.Pod) error {
		leases, err := client.StatusLeases(ctx)
		if err != nil {
			return err
		}
		if len(leases) == 1 && leases[0].State == model.LeasePending && leases[0].Source == "placement" {
			podObservedLease = true
		}
		return nil
	}
	prealloc := &Preallocator{
		Admission: client, Claims: claimClient, Pods: podClient,
		DriverName: "dra.gpu-reconcile.io", DeviceClassName: "gpu-reconcile",
	}
	req := Request{
		ID: "req-1", Namespace: "default", ClaimName: "claim-req-1", PodName: "pod-req-1",
		Pod: model.Pod{
			ID: "default/pod-req-1", PodUID: "uid-req-1", Slices: 1, MemoryMiB: 4096,
			DurationMillis: 5000, Tenant: "tenant-a",
		},
		EarliestStartMillis: 1000, DurationMillis: 5000, PodImage: "dra-workload:e2e",
	}
	inputs := preallocationInputs()
	result, err := prealloc.Preallocate(ctx, req, inputs)
	if err != nil {
		t.Fatal(err)
	}
	if result.Plan.Placement.CardID != "node-a/card-0" || result.Target.DeviceID != "gpu-0" {
		t.Fatalf("result=%+v", result)
	}
	if result.Lease.State != string(model.LeasePending) || result.Lease.Source != "placement" ||
		result.Lease.ClaimID != "default/claim-req-1" || result.Lease.DeviceID != "node-a/gpu-0" ||
		result.Lease.AllocationID != "req-1" {
		t.Fatalf("lease=%+v", result.Lease)
	}
	if result.Lease.ClaimUID != string(result.Claim.UID) || result.Lease.PodUID != string(result.Pod.UID) {
		t.Fatalf("lease identity claim=%q pod=%q, want claim=%q pod=%q", result.Lease.ClaimUID, result.Lease.PodUID, result.Claim.UID, result.Pod.UID)
	}
	if result.Claim.Annotations[AnnotationAllocationID] != "req-1" || result.Claim.Annotations[AnnotationLeaseID] != result.Lease.ID {
		t.Fatalf("claim annotations=%v lease=%s", result.Claim.Annotations, result.Lease.ID)
	}
	if result.Claim == nil || result.Claim.Name != "claim-req-1" || len(result.Claim.Spec.Devices.Requests) != 1 ||
		result.Claim.Spec.Devices.Requests[0].Exactly == nil || len(result.Claim.Spec.Devices.Requests[0].Exactly.Selectors) != 1 {
		t.Fatalf("claim=%+v", result.Claim)
	}
	selector := result.Claim.Spec.Devices.Requests[0].Exactly.Selectors[0].CEL.Expression
	if !strings.Contains(selector, `"device_id"] == "gpu-0"`) || !strings.Contains(selector, `"card_id"] == "node-a/card-0"`) {
		t.Fatalf("selector=%s", selector)
	}
	if result.Pod == nil || result.Pod.Spec.ResourceClaims[0].ResourceClaimName == nil ||
		*result.Pod.Spec.ResourceClaims[0].ResourceClaimName != "claim-req-1" {
		t.Fatalf("pod=%+v", result.Pod)
	}
	if !podObservedLease {
		t.Fatal("pod/claim was created before the pending lease was visible")
	}
	if claimClient.creates != 1 || podClient.creates != 1 {
		t.Fatalf("creates claim=%d pod=%d", claimClient.creates, podClient.creates)
	}

	// Retrying the same request is idempotent: lease replay, existing claim/pod
	// match, no duplicates.
	again, err := prealloc.Preallocate(ctx, req, inputs)
	if err != nil {
		t.Fatalf("idempotent retry: %v", err)
	}
	if !again.Replayed || again.Lease.ID != result.Lease.ID || claimClient.creates != 2 || podClient.creates != 2 {
		t.Fatalf("retry result=%+v claimCreates=%d podCreates=%d", again, claimClient.creates, podClient.creates)
	}

	// A contender for the same exact device fails at admission Reserve; no new
	// claim is created.
	contender := req
	contender.ID = "req-2"
	contender.ClaimName = "claim-req-2"
	contender.PodName = "pod-req-2"
	contender.Pod.ID = "default/pod-req-2"
	contender.Pod.PodUID = "uid-req-2"
	if _, err := prealloc.Preallocate(ctx, contender, inputs); err == nil {
		t.Fatal("contender for the same device succeeded")
	}
	if claimClient.creates != 2 || podClient.creates != 2 {
		t.Fatalf("conflict created claim/pod: claimCreates=%d podCreates=%d", claimClient.creates, podClient.creates)
	}
}

func TestPreallocateAbortsLeaseWhenClaimCreationFails(t *testing.T) {
	client, claimClients, podClients := preallocationFixture(t)
	claimClient := claimClients["default"]
	claimClient.fail = errors.New("apiserver unavailable")
	podClient := podClients["default"]
	prealloc := &Preallocator{
		Admission: client, Claims: claimClient, Pods: podClient,
		DriverName: "dra.gpu-reconcile.io", DeviceClassName: "gpu-reconcile",
	}
	req := Request{
		ID: "req-fail", Namespace: "default", ClaimName: "claim-fail", PodName: "pod-fail",
		Pod: model.Pod{
			ID: "default/pod-fail", PodUID: "uid-fail", Slices: 1, MemoryMiB: 4096,
			DurationMillis: 5000,
		},
		EarliestStartMillis: 1000, DurationMillis: 5000, PodImage: "dra-workload:e2e",
	}
	inputs := preallocationInputs()
	if _, err := prealloc.Preallocate(context.Background(), req, inputs); err == nil {
		t.Fatal("claim failure was not returned")
	}
	leases, err := client.StatusLeases(context.Background())
	if err != nil || len(leases) != 1 || leases[0].State != model.LeaseFailed {
		t.Fatalf("leases=%+v err=%v, want aborted failed lease", leases, err)
	}
	if podClient.creates != 0 {
		t.Fatalf("pod created after claim failure: %d", podClient.creates)
	}
}

type bindFailingAdmission struct {
	AdmissionClient
	onBind func(admission.BindRequest)
}

func (f *bindFailingAdmission) BindWithRequestID(_ context.Context, req admission.BindRequest) (admission.LeaseResponse, error) {
	if f.onBind != nil {
		f.onBind(req)
	}
	return admission.LeaseResponse{}, errors.New("injected bind failure")
}

func cleanupTestRequest() Request {
	return Request{
		ID: "req-1", Namespace: "default", ClaimName: "claim-req-1", PodName: "pod-req-1",
		Pod: model.Pod{
			ID: "default/pod-req-1", PodUID: "uid-req-1", Slices: 1, MemoryMiB: 4096,
			DurationMillis: 5000, Tenant: "tenant-a",
		},
		EarliestStartMillis: 1000, DurationMillis: 5000, PodImage: "dra-workload:e2e",
	}
}

func TestPreallocateTargetCleanupDeletesOwnClaimWithUIDPrecondition(t *testing.T) {
	client, claimClients, podClients := preallocationFixture(t)
	claimClient := claimClients["default"]
	podClient := podClients["default"]
	prealloc := &Preallocator{
		Admission: &bindFailingAdmission{AdmissionClient: client},
		Claims:    claimClient, Pods: podClient,
		DriverName: "dra.gpu-reconcile.io", DeviceClassName: "gpu-reconcile",
	}
	if _, err := prealloc.Preallocate(context.Background(), cleanupTestRequest(), preallocationInputs()); err == nil {
		t.Fatal("Preallocate succeeded despite injected bind failure")
	}
	if _, ok := claimClient.claims["claim-req-1"]; ok {
		t.Fatal("cleanup did not delete its own claim")
	}
	if len(claimClient.deleteOpts) != 1 {
		t.Fatalf("delete calls=%d, want 1", len(claimClient.deleteOpts))
	}
	opts := claimClient.deleteOpts[0]
	if opts.Preconditions == nil || opts.Preconditions.UID == nil ||
		*opts.Preconditions.UID != types.UID("claim-uid-claim-req-1") {
		t.Fatalf("cleanup delete options=%+v, want UID precondition claim-uid-claim-req-1", opts)
	}
	leases, err := client.StatusLeases(context.Background())
	if err != nil || len(leases) != 1 || leases[0].State != model.LeaseFailed {
		t.Fatalf("leases=%+v err=%v, want aborted failed lease", leases, err)
	}
}

func TestPreallocateTargetCleanupRefusesToDeleteReplacedClaim(t *testing.T) {
	client, claimClients, podClients := preallocationFixture(t)
	claimClient := claimClients["default"]
	podClient := podClients["default"]
	var createdUID types.UID
	binding := &bindFailingAdmission{AdmissionClient: client, onBind: func(req admission.BindRequest) {
		existing, ok := claimClient.claims["claim-req-1"]
		if !ok {
			t.Fatalf("claim missing at bind: %+v", req)
		}
		createdUID = existing.UID
		// Replace the same-name claim after creation and before cleanup Delete.
		replacement := existing.DeepCopy()
		replacement.UID = types.UID("claim-uid-replacement")
		claimClient.claims["claim-req-1"] = replacement
	}}
	prealloc := &Preallocator{
		Admission: binding, Claims: claimClient, Pods: podClient,
		DriverName: "dra.gpu-reconcile.io", DeviceClassName: "gpu-reconcile",
	}
	_, err := prealloc.Preallocate(context.Background(), cleanupTestRequest(), preallocationInputs())
	if err == nil {
		t.Fatal("Preallocate succeeded despite injected bind failure")
	}
	if !strings.Contains(err.Error(), "delete claim") {
		t.Fatalf("cleanup conflict not surfaced: %v", err)
	}
	replacement, ok := claimClient.claims["claim-req-1"]
	if !ok || replacement.UID != types.UID("claim-uid-replacement") {
		t.Fatalf("cleanup deleted or mutated the replacement claim: ok=%v claim=%+v", ok, replacement)
	}
	if createdUID == "" || len(claimClient.deleteOpts) != 1 {
		t.Fatalf("createdUID=%q deleteOpts=%+v", createdUID, claimClient.deleteOpts)
	}
	opts := claimClient.deleteOpts[0]
	if opts.Preconditions == nil || opts.Preconditions.UID == nil ||
		*opts.Preconditions.UID != createdUID {
		t.Fatalf("cleanup delete options=%+v, want UID precondition %q", opts, createdUID)
	}
}
