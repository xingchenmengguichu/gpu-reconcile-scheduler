package main

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/extender"
	claimpkg "github.com/xingchenmengguichu/gpu-reconcile-scheduler/plugins/kube-scheduler/claim"
	admissionv1 "k8s.io/api/admission/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

func multiCardWebhookConfig() webhookConfig {
	return webhookConfig{
		SchedulerName:    "gpu-reconcile-scheduler",
		EnforceScheduler: true,
		MultiCard:        true,
	}
}

func decodePatchOperations(t *testing.T, patch []byte) []jsonPatchOperation {
	t.Helper()
	var operations []jsonPatchOperation
	if err := json.Unmarshal(patch, &operations); err != nil {
		t.Fatalf("decode patch: %v", err)
	}
	return operations
}

func findPatchOperation(operations []jsonPatchOperation, path string) *jsonPatchOperation {
	for i := range operations {
		if operations[i].Path == path {
			return &operations[i]
		}
	}
	return nil
}

func operationValue[T any](t *testing.T, operation *jsonPatchOperation) T {
	t.Helper()
	data, err := json.Marshal(operation.Value)
	if err != nil {
		t.Fatal(err)
	}
	var value T
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatalf("decode operation %s value: %v", operation.Path, err)
	}
	return value
}

func TestMultiCardWebhookInjectsClaimAndRemovesExtendedGPU(t *testing.T) {
	pod := webhookPod(
		corev1.Container{
			Name: "gpu",
			Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{
					resourceGPU:          resource.MustParse("1"),
					resourceGPUMemoryMiB: resource.MustParse("1024"),
					corev1.ResourceCPU:   resource.MustParse("100m"),
				},
				Limits: corev1.ResourceList{
					resourceGPU:          resource.MustParse("1"),
					resourceGPUMemoryMiB: resource.MustParse("1024"),
				},
			},
		},
		corev1.Container{Name: "sidecar"},
	)
	pod.Annotations = map[string]string{"existing": "value"}
	_, response := postAdmissionReview(t, newWebhookMuxWithConfig(multiCardWebhookConfig()), podAdmissionReview(t, admissionv1.Create, pod))
	if response.Response == nil || !response.Response.Allowed {
		t.Fatalf("response = %+v, want allowed", response.Response)
	}
	operations := decodePatchOperations(t, response.Response.Patch)
	gatesOp := findPatchOperation(operations, "/spec/schedulingGates")
	if gatesOp == nil || gatesOp.Operation != "add" {
		t.Fatalf("operations = %+v, want scheduling gate add", operations)
	}
	gates := operationValue[[]map[string]string](t, gatesOp)
	if len(gates) != 1 || gates[0]["name"] != schedulingGateName {
		t.Fatalf("gates = %+v, want %q", gates, schedulingGateName)
	}
	schedulerOp := findPatchOperation(operations, "/spec/schedulerName")
	if schedulerOp == nil || schedulerOp.Value != "gpu-reconcile-scheduler" {
		t.Fatalf("scheduler operation = %+v", schedulerOp)
	}
	annotations := map[string]string{"existing": "value"}
	for _, key := range []string{multiCardModeAnnotation, extender.AnnotationSlices, extender.AnnotationMemoryMiB} {
		op := findPatchOperation(operations, "/metadata/annotations/"+escapeJSONPointer(key))
		if op == nil {
			t.Fatalf("missing annotation operation for %s: %+v", key, operations)
		}
		value, ok := op.Value.(string)
		if !ok {
			t.Fatalf("annotation %s value = %#v, want string", key, op.Value)
		}
		annotations[key] = value
	}
	if annotations[multiCardModeAnnotation] != multiCardModeValue ||
		annotations[extender.AnnotationSlices] != "1" || annotations[extender.AnnotationMemoryMiB] != "1024" {
		t.Fatalf("annotations = %+v", annotations)
	}
	claimName := claimpkg.DeterministicClaimName("default", "pod")
	claimsOp := findPatchOperation(operations, "/spec/resourceClaims")
	if claimsOp == nil {
		t.Fatalf("missing resourceClaims operation: %+v", operations)
	}
	podClaims := operationValue[[]corev1.PodResourceClaim](t, claimsOp)
	if len(podClaims) != 1 || podClaims[0].Name != multiCardClaimReferenceName ||
		podClaims[0].ResourceClaimName == nil || *podClaims[0].ResourceClaimName != claimName {
		t.Fatalf("pod resource claims = %+v, want claim %q", podClaims, claimName)
	}
	gpuResourcesOp := findPatchOperation(operations, "/spec/containers/0/resources")
	if gpuResourcesOp == nil {
		t.Fatalf("missing container 0 resources operation: %+v", operations)
	}
	gpuResources := operationValue[corev1.ResourceRequirements](t, gpuResourcesOp)
	if _, ok := gpuResources.Requests[resourceGPU]; ok {
		t.Fatalf("gpu request was not removed: %+v", gpuResources.Requests)
	}
	if _, ok := gpuResources.Requests[resourceGPUMemoryMiB]; ok {
		t.Fatalf("gpu memory request was not removed: %+v", gpuResources.Requests)
	}
	if _, ok := gpuResources.Limits[resourceGPU]; ok {
		t.Fatalf("gpu limit was not removed: %+v", gpuResources.Limits)
	}
	if gpuResources.Requests.Cpu().String() != "100m" {
		t.Fatalf("unrelated CPU request changed: %+v", gpuResources.Requests)
	}
	if len(gpuResources.Claims) != 1 || gpuResources.Claims[0].Name != multiCardClaimReferenceName {
		t.Fatalf("container claims = %+v, want %q", gpuResources.Claims, multiCardClaimReferenceName)
	}
	if sidecarOp := findPatchOperation(operations, "/spec/containers/1/resources"); sidecarOp != nil {
		t.Fatalf("sidecar resources unexpectedly changed: %+v", sidecarOp)
	}
}

func TestMultiCardWebhookAnnotationOnlyMapsAllContainers(t *testing.T) {
	pod := webhookPod(corev1.Container{Name: "first"}, corev1.Container{Name: "second"})
	pod.Annotations = map[string]string{
		extender.AnnotationSlices:    "2",
		extender.AnnotationMemoryMiB: "512",
	}
	_, response := postAdmissionReview(t, newWebhookMuxWithConfig(multiCardWebhookConfig()), podAdmissionReview(t, admissionv1.Create, pod))
	if response.Response == nil || !response.Response.Allowed {
		t.Fatalf("response = %+v, want allowed", response.Response)
	}
	operations := decodePatchOperations(t, response.Response.Patch)
	for _, index := range []int{0, 1} {
		op := findPatchOperation(operations, "/spec/containers/"+strconv.Itoa(index)+"/resources")
		if op == nil {
			t.Fatalf("missing container %d resources operation: %+v", index, operations)
		}
		resources := operationValue[corev1.ResourceRequirements](t, op)
		if len(resources.Claims) != 1 || resources.Claims[0].Name != multiCardClaimReferenceName {
			t.Fatalf("container %d claims = %+v", index, resources.Claims)
		}
	}
	for _, key := range []string{extender.AnnotationSlices, extender.AnnotationMemoryMiB} {
		if findPatchOperation(operations, "/metadata/annotations/"+escapeJSONPointer(key)) == nil {
			t.Fatalf("missing annotation %s", key)
		}
	}
}

func TestMultiCardWebhookInitContainerAndOverhead(t *testing.T) {
	pod := webhookPod(corev1.Container{Name: "workload"})
	pod.Spec.InitContainers = []corev1.Container{{
		Name: "init-gpu",
		Resources: corev1.ResourceRequirements{
			Requests: corev1.ResourceList{resourceGPU: resource.MustParse("1")},
		},
	}}
	pod.Spec.Overhead = corev1.ResourceList{
		resourceGPU:        resource.MustParse("1"),
		corev1.ResourceCPU: resource.MustParse("50m"),
	}
	_, response := postAdmissionReview(t, newWebhookMuxWithConfig(multiCardWebhookConfig()), podAdmissionReview(t, admissionv1.Create, pod))
	if response.Response == nil || !response.Response.Allowed {
		t.Fatalf("response = %+v, want allowed", response.Response)
	}
	operations := decodePatchOperations(t, response.Response.Patch)
	initOp := findPatchOperation(operations, "/spec/initContainers/0/resources")
	if initOp == nil {
		t.Fatalf("missing init container resources operation: %+v", operations)
	}
	initResources := operationValue[corev1.ResourceRequirements](t, initOp)
	if len(initResources.Claims) != 1 || len(initResources.Requests) != 0 {
		t.Fatalf("init resources = %+v", initResources)
	}
	overheadOp := findPatchOperation(operations, "/spec/overhead")
	if overheadOp == nil || overheadOp.Operation != "add" {
		t.Fatalf("overhead operation = %+v", overheadOp)
	}
	overhead := operationValue[corev1.ResourceList](t, overheadOp)
	if _, ok := overhead[resourceGPU]; ok {
		t.Fatalf("GPU overhead was not removed: %+v", overhead)
	}
	if overhead.Cpu().String() != "50m" {
		t.Fatalf("CPU overhead changed: %+v", overhead)
	}
}

func TestMultiCardWebhookExistingGateStillInjectsClaim(t *testing.T) {
	pod := webhookPod(gpuContainer())
	pod.Spec.SchedulingGates = []corev1.PodSchedulingGate{{Name: "other.example/gate"}}
	_, response := postAdmissionReview(t, newWebhookMuxWithConfig(multiCardWebhookConfig()), podAdmissionReview(t, admissionv1.Create, pod))
	if response.Response == nil || !response.Response.Allowed {
		t.Fatalf("response = %+v, want allowed", response.Response)
	}
	operations := decodePatchOperations(t, response.Response.Patch)
	if findPatchOperation(operations, "/spec/schedulingGates/-") == nil {
		t.Fatalf("missing appended gate operation: %+v", operations)
	}
	if findPatchOperation(operations, "/spec/resourceClaims") == nil {
		t.Fatalf("missing resourceClaims operation: %+v", operations)
	}
}

func TestMultiCardWebhookPassesThroughExistingClaimsCPUAndNonCreate(t *testing.T) {
	existingClaimPod := webhookPod(gpuContainer())
	existingClaimPod.Spec.ResourceClaims = []corev1.PodResourceClaim{{Name: "gpu-claim"}}
	containerClaimPod := webhookPod(gpuContainer())
	containerClaimPod.Spec.Containers[0].Resources.Claims = []corev1.ResourceClaim{{Name: "gpu-claim"}}
	cases := []struct {
		name   string
		review func(t *testing.T) admissionv1.AdmissionReview
	}{
		{name: "existing pod resource claim", review: func(t *testing.T) admissionv1.AdmissionReview {
			return podAdmissionReview(t, admissionv1.Create, existingClaimPod)
		}},
		{name: "existing container claim", review: func(t *testing.T) admissionv1.AdmissionReview {
			return podAdmissionReview(t, admissionv1.Create, containerClaimPod)
		}},
		{name: "cpu pod", review: func(t *testing.T) admissionv1.AdmissionReview {
			return podAdmissionReview(t, admissionv1.Create, webhookPod(corev1.Container{Name: "cpu"}))
		}},
		{name: "update operation", review: func(t *testing.T) admissionv1.AdmissionReview {
			return podAdmissionReview(t, admissionv1.Update, webhookPod(gpuContainer()))
		}},
		{name: "non pod kind", review: func(t *testing.T) admissionv1.AdmissionReview {
			return admissionReviewRequest(t, admissionv1.Create, "Service", "services", []byte(`{"metadata":{"name":"svc"}}`))
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec, response := postAdmissionReview(t, newWebhookMuxWithConfig(multiCardWebhookConfig()), tc.review(t))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
			}
			if response.Response == nil || !response.Response.Allowed {
				t.Fatalf("response = %+v, want allowed", response.Response)
			}
			if len(response.Response.Patch) != 0 || response.Response.PatchType != nil {
				t.Fatalf("patch = %s type = %v, want unchanged", response.Response.Patch, response.Response.PatchType)
			}
		})
	}
}

func TestMultiCardWebhookDeniesUnrepresentableShapes(t *testing.T) {
	limitOnly := webhookPod(corev1.Container{
		Name: "gpu",
		Resources: corev1.ResourceRequirements{
			Limits: corev1.ResourceList{resourceGPU: resource.MustParse("1")},
		},
	})
	fractional := webhookPod(corev1.Container{
		Name: "gpu",
		Resources: corev1.ResourceRequirements{
			Requests: corev1.ResourceList{resourceGPU: resource.MustParse("1500m")},
		},
	})
	invalidAnnotation := webhookPod(gpuContainer())
	invalidAnnotation.Annotations = map[string]string{extender.AnnotationSlices: "-1"}
	missingNamespace := webhookPod(gpuContainer())
	missingNamespace.Namespace = ""
	cases := []struct {
		name   string
		config webhookConfig
		pod    *corev1.Pod
		want   string
	}{
		{name: "gpu limit without request", config: multiCardWebhookConfig(), pod: limitOnly, want: "positive GPU request"},
		{name: "fractional gpu request", config: multiCardWebhookConfig(), pod: fractional, want: "integer"},
		{name: "invalid slices annotation", config: multiCardWebhookConfig(), pod: invalidAnnotation, want: "invalid"},
		{name: "missing namespace", config: multiCardWebhookConfig(), pod: missingNamespace, want: "missing namespace or name"},
		{name: "missing scheduler name", config: webhookConfig{MultiCard: true}, pod: webhookPod(gpuContainer()), want: "scheduler name"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, response := postAdmissionReview(t, newWebhookMuxWithConfig(tc.config), podAdmissionReview(t, admissionv1.Create, tc.pod))
			if response.Response == nil || response.Response.Allowed {
				t.Fatalf("response = %+v, want denied", response.Response)
			}
			if response.Response.Result == nil || !strings.Contains(response.Response.Result.Message, tc.want) {
				t.Fatalf("denial message = %+v, want substring %q", response.Response.Result, tc.want)
			}
		})
	}
}

func TestMultiCardWebhookExemptAndEnforceFalsePassThrough(t *testing.T) {
	exemptPod := webhookPod(gpuContainer())
	exemptPod.Labels = map[string]string{"gpu-reconcile/scheduler-exempt": "true"}
	otherScheduler := webhookPod(gpuContainer())
	otherScheduler.Spec.SchedulerName = "custom-scheduler"
	exemptNamespacePod := webhookPod(gpuContainer())
	exemptNamespacePod.Namespace = "kube-system"
	cases := []struct {
		name   string
		config webhookConfig
		pod    *corev1.Pod
	}{
		{name: "exemption label", config: webhookConfig{
			SchedulerName: "gpu-reconcile-scheduler", EnforceScheduler: true, MultiCard: true,
			ExemptionLabelKey: "gpu-reconcile/scheduler-exempt", ExemptionLabelValue: "true",
		}, pod: exemptPod},
		{name: "enforce false other scheduler", config: webhookConfig{
			SchedulerName: "gpu-reconcile-scheduler", EnforceScheduler: false, MultiCard: true,
		}, pod: otherScheduler},
		{name: "exempt namespace", config: webhookConfig{
			SchedulerName: "gpu-reconcile-scheduler", EnforceScheduler: true, MultiCard: true,
			ExemptNamespaces: map[string]struct{}{"kube-system": {}},
		}, pod: exemptNamespacePod},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, response := postAdmissionReview(t, newWebhookMuxWithConfig(tc.config), podAdmissionReview(t, admissionv1.Create, tc.pod))
			if response.Response == nil || !response.Response.Allowed {
				t.Fatalf("response = %+v, want allowed", response.Response)
			}
			if len(response.Response.Patch) != 0 || response.Response.PatchType != nil {
				t.Fatalf("patch = %s type = %v, want unchanged", response.Response.Patch, response.Response.PatchType)
			}
		})
	}
}

func TestMultiCardWebhookEnforcesOtherScheduler(t *testing.T) {
	pod := webhookPod(gpuContainer())
	pod.Spec.SchedulerName = "custom-scheduler"
	_, response := postAdmissionReview(t, newWebhookMuxWithConfig(multiCardWebhookConfig()), podAdmissionReview(t, admissionv1.Create, pod))
	if response.Response == nil || response.Response.Allowed {
		t.Fatalf("response = %+v, want denied", response.Response)
	}
}
