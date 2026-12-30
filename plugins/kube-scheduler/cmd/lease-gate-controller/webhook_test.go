package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	admissionv1 "k8s.io/api/admission/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/extender"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
)

func webhookPod(containers ...corev1.Container) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "pod", Namespace: "default"},
		Spec:       corev1.PodSpec{Containers: containers},
	}
}

func gpuContainer() corev1.Container {
	return corev1.Container{
		Name: "gpu",
		Resources: corev1.ResourceRequirements{
			Requests: corev1.ResourceList{resourceGPU: resource.MustParse("1")},
		},
	}
}

func admissionReviewRequest(t *testing.T, operation admissionv1.Operation, kind, resourceName string, raw []byte) admissionv1.AdmissionReview {
	t.Helper()
	return admissionv1.AdmissionReview{
		TypeMeta: metav1.TypeMeta{APIVersion: "admission.k8s.io/v1", Kind: "AdmissionReview"},
		Request: &admissionv1.AdmissionRequest{
			UID:       types.UID("review-uid-1"),
			Kind:      metav1.GroupVersionKind{Group: "", Version: "v1", Kind: kind},
			Resource:  metav1.GroupVersionResource{Group: "", Version: "v1", Resource: resourceName},
			Operation: operation,
			Object:    runtime.RawExtension{Raw: raw},
		},
	}
}

func podAdmissionReview(t *testing.T, operation admissionv1.Operation, pod *corev1.Pod) admissionv1.AdmissionReview {
	t.Helper()
	raw, err := json.Marshal(pod)
	if err != nil {
		t.Fatal(err)
	}
	return admissionReviewRequest(t, operation, "Pod", "pods", raw)
}

func postAdmissionReview(t *testing.T, handler http.Handler, review admissionv1.AdmissionReview) (*httptest.ResponseRecorder, admissionv1.AdmissionReview) {
	t.Helper()
	data, err := json.Marshal(review)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/mutate", bytes.NewReader(data))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	var response admissionv1.AdmissionReview
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
			t.Fatalf("decode response: %v: %s", err, rec.Body.String())
		}
	}
	return rec, response
}

func TestWebhookInjectsGateForGPUPodCreate(t *testing.T) {
	annotationPod := webhookPod(corev1.Container{Name: "workload"})
	annotationPod.Annotations = map[string]string{extender.AnnotationSlices: "1", extender.AnnotationMemoryMiB: "1024"}
	memoryPod := webhookPod(corev1.Container{
		Name: "workload",
		Resources: corev1.ResourceRequirements{
			Requests: corev1.ResourceList{resourceGPUMemoryMiB: resource.MustParse("1024")},
		},
	})
	cases := []struct {
		name string
		pod  *corev1.Pod
	}{
		{name: "gpu resource", pod: webhookPod(gpuContainer())},
		{name: "gpu memory resource", pod: memoryPod},
		{name: "gpu annotations", pod: annotationPod},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec, response := postAdmissionReview(t, newWebhookMux(), podAdmissionReview(t, admissionv1.Create, tc.pod))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
			}
			if response.Response == nil || !response.Response.Allowed {
				t.Fatalf("response = %+v, want allowed", response.Response)
			}
			if string(response.Response.UID) != "review-uid-1" {
				t.Fatalf("response UID = %q, want review-uid-1", response.Response.UID)
			}
			if response.APIVersion != "admission.k8s.io/v1" || response.Kind != "AdmissionReview" {
				t.Fatalf("response type = %s %s", response.APIVersion, response.Kind)
			}
			if response.Response.PatchType == nil || *response.Response.PatchType != admissionv1.PatchTypeJSONPatch {
				t.Fatalf("patch type = %v, want JSONPatch", response.Response.PatchType)
			}
			var operations []jsonPatchOperation
			if err := json.Unmarshal(response.Response.Patch, &operations); err != nil {
				t.Fatalf("decode patch: %v", err)
			}
			if len(operations) != 1 || operations[0].Operation != "add" || operations[0].Path != "/spec/schedulingGates" {
				t.Fatalf("patch operations = %+v, want add /spec/schedulingGates", operations)
			}
			encoded, err := json.Marshal(operations[0].Value)
			if err != nil {
				t.Fatal(err)
			}
			var gates []map[string]string
			if err := json.Unmarshal(encoded, &gates); err != nil {
				t.Fatal(err)
			}
			if len(gates) != 1 || gates[0]["name"] != schedulingGateName {
				t.Fatalf("patch gates = %+v, want %q", gates, schedulingGateName)
			}
		})
	}
}

func TestWebhookHandlesExistingSchedulingGates(t *testing.T) {
	t.Run("appends when another gate exists", func(t *testing.T) {
		pod := webhookPod(gpuContainer())
		pod.Spec.SchedulingGates = []corev1.PodSchedulingGate{{Name: "other.example/gate"}}
		_, response := postAdmissionReview(t, newWebhookMux(), podAdmissionReview(t, admissionv1.Create, pod))
		if response.Response == nil || !response.Response.Allowed || len(response.Response.Patch) == 0 {
			t.Fatalf("response = %+v, want allowed with patch", response.Response)
		}
		var operations []jsonPatchOperation
		if err := json.Unmarshal(response.Response.Patch, &operations); err != nil {
			t.Fatal(err)
		}
		if len(operations) != 1 || operations[0].Operation != "add" || operations[0].Path != "/spec/schedulingGates/-" {
			t.Fatalf("patch operations = %+v, want append to /spec/schedulingGates/-", operations)
		}
		encoded, _ := json.Marshal(operations[0].Value)
		var gate map[string]string
		if err := json.Unmarshal(encoded, &gate); err != nil {
			t.Fatal(err)
		}
		if gate["name"] != schedulingGateName {
			t.Fatalf("appended gate = %+v, want %q", gate, schedulingGateName)
		}
	})

	t.Run("no patch when gate already present", func(t *testing.T) {
		pod := webhookPod(gpuContainer())
		pod.Spec.SchedulingGates = []corev1.PodSchedulingGate{{Name: schedulingGateName}}
		_, response := postAdmissionReview(t, newWebhookMux(), podAdmissionReview(t, admissionv1.Create, pod))
		if response.Response == nil || !response.Response.Allowed {
			t.Fatalf("response = %+v, want allowed", response.Response)
		}
		if len(response.Response.Patch) != 0 || response.Response.PatchType != nil {
			t.Fatalf("response patch = %s type = %v, want no patch", response.Response.Patch, response.Response.PatchType)
		}
	})
}

func TestWebhookLeavesCPUDRANonCreateAndOtherKindsUnchanged(t *testing.T) {
	draPod := webhookPod(gpuContainer())
	draPod.Spec.ResourceClaims = []corev1.PodResourceClaim{{Name: "gpu-claim"}}
	cases := []struct {
		name   string
		review func(t *testing.T) admissionv1.AdmissionReview
	}{
		{name: "cpu pod", review: func(t *testing.T) admissionv1.AdmissionReview {
			return podAdmissionReview(t, admissionv1.Create, webhookPod(corev1.Container{Name: "cpu"}))
		}},
		{name: "dra pod", review: func(t *testing.T) admissionv1.AdmissionReview {
			return podAdmissionReview(t, admissionv1.Create, draPod)
		}},
		{name: "gpu pod update", review: func(t *testing.T) admissionv1.AdmissionReview {
			return podAdmissionReview(t, admissionv1.Update, webhookPod(gpuContainer()))
		}},
		{name: "delete operation", review: func(t *testing.T) admissionv1.AdmissionReview {
			return podAdmissionReview(t, admissionv1.Delete, webhookPod(gpuContainer()))
		}},
		{name: "non-pod kind", review: func(t *testing.T) admissionv1.AdmissionReview {
			return admissionReviewRequest(t, admissionv1.Create, "Service", "services", []byte(`{"metadata":{"name":"svc"}}`))
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec, response := postAdmissionReview(t, newWebhookMux(), tc.review(t))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
			}
			if response.Response == nil || !response.Response.Allowed {
				t.Fatalf("response = %+v, want allowed", response.Response)
			}
			if len(response.Response.Patch) != 0 || response.Response.PatchType != nil {
				t.Fatalf("patch = %s type = %v, want none", response.Response.Patch, response.Response.PatchType)
			}
		})
	}
}

func TestWebhookDeniesInvalidRequests(t *testing.T) {
	t.Run("fractional gpu request", func(t *testing.T) {
		pod := webhookPod(corev1.Container{
			Name: "gpu",
			Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{resourceGPU: resource.MustParse("1500m")},
			},
		})
		rec, response := postAdmissionReview(t, newWebhookMux(), podAdmissionReview(t, admissionv1.Create, pod))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}
		if response.Response == nil || response.Response.Allowed {
			t.Fatalf("response = %+v, want denied", response.Response)
		}
		if response.Response.Result == nil || !strings.Contains(response.Response.Result.Message, "integer") {
			t.Fatalf("result = %+v, want integer quantity error", response.Response.Result)
		}
	})

	t.Run("malformed pod object", func(t *testing.T) {
		review := admissionReviewRequest(t, admissionv1.Create, "Pod", "pods", []byte(`[]`))
		rec, response := postAdmissionReview(t, newWebhookMux(), review)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}
		if response.Response == nil || response.Response.Allowed {
			t.Fatalf("response = %+v, want denied", response.Response)
		}
	})

	t.Run("missing request", func(t *testing.T) {
		rec, _ := postAdmissionReview(t, newWebhookMux(), admissionv1.AdmissionReview{
			TypeMeta: metav1.TypeMeta{APIVersion: "admission.k8s.io/v1", Kind: "AdmissionReview"},
		})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})

	t.Run("malformed review body", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/mutate", strings.NewReader("{"))
		rec := httptest.NewRecorder()
		newWebhookMux().ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})

	t.Run("wrong method", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/mutate", nil)
		rec := httptest.NewRecorder()
		newWebhookMux().ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("status = %d, want 405", rec.Code)
		}
	})
}

func TestWebhookEmptyObjectIsDenied(t *testing.T) {
	review := admissionReviewRequest(t, admissionv1.Create, "Pod", "pods", nil)
	_, response := postAdmissionReview(t, newWebhookMux(), review)
	if response.Response == nil || response.Response.Allowed {
		t.Fatalf("response = %+v, want denied", response.Response)
	}
}

func TestWebhookDecodeRejectsDuplicateKeysAndUnknownFields(t *testing.T) {
	podObject := `{"metadata":{"name":"pod"},"spec":{"containers":[{"name":"gpu","resources":{"requests":{"nvidia.com/gpu":"1"}}}]}}`
	validRequest := `"request":{"uid":"review-uid-1","kind":{"version":"v1","kind":"Pod"},"resource":{"version":"v1","resource":"pods"},"operation":"CREATE","object":` + podObject + `}`
	cases := []struct {
		name string
		body string
	}{
		{
			name: "duplicate top-level key",
			body: `{"apiVersion":"admission.k8s.io/v1","kind":"AdmissionReview","kind":"AdmissionReview",` + validRequest + `}`,
		},
		{
			name: "unknown top-level field",
			body: `{"apiVersion":"admission.k8s.io/v1","kind":"AdmissionReview","unexpected":true,` + validRequest + `}`,
		},
		{
			name: "duplicate request key",
			body: `{"apiVersion":"admission.k8s.io/v1","kind":"AdmissionReview","request":{"uid":"review-uid-1","uid":"review-uid-2"}}`,
		},
		{
			name: "unknown request field",
			body: `{"apiVersion":"admission.k8s.io/v1","kind":"AdmissionReview","request":{"uid":"review-uid-1","unexpected":true}}`,
		},
		{
			name: "duplicate key inside pod object",
			body: `{"apiVersion":"admission.k8s.io/v1","kind":"AdmissionReview","request":{"uid":"review-uid-1","kind":{"version":"v1","kind":"Pod"},"resource":{"version":"v1","resource":"pods"},"operation":"CREATE","object":{"metadata":{"name":"pod","name":"pod2"}}}}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/mutate", strings.NewReader(tc.body))
			rec := httptest.NewRecorder()
			newWebhookMux().ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, body = %s, want 400", rec.Code, rec.Body.String())
			}
		})
	}

	t.Run("unknown pod field is denied", func(t *testing.T) {
		body := `{"apiVersion":"admission.k8s.io/v1","kind":"AdmissionReview","request":{"uid":"review-uid-1","kind":{"version":"v1","kind":"Pod"},"resource":{"version":"v1","resource":"pods"},"operation":"CREATE","object":{"metadata":{"name":"pod"},"unexpected":true}}}`
		req := httptest.NewRequest(http.MethodPost, "/mutate", strings.NewReader(body))
		rec := httptest.NewRecorder()
		newWebhookMux().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s, want 200 admission denial", rec.Code, rec.Body.String())
		}
		var response admissionv1.AdmissionReview
		if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		if response.Response == nil || response.Response.Allowed {
			t.Fatalf("response = %+v, want denied", response.Response)
		}
	})
}

func decodedPatchOperations(t *testing.T, response *admissionv1.AdmissionResponse) []jsonPatchOperation {
	t.Helper()
	if response == nil {
		t.Fatal("admission response is nil")
	}
	if response.PatchType == nil || *response.PatchType != admissionv1.PatchTypeJSONPatch {
		t.Fatalf("patch type = %v, want JSONPatch", response.PatchType)
	}
	var operations []jsonPatchOperation
	if err := json.Unmarshal(response.Patch, &operations); err != nil {
		t.Fatalf("decode patch %s: %v", response.Patch, err)
	}
	return operations
}

func schedulerEnrollmentConfig() webhookConfig {
	return webhookConfig{
		SchedulerName:    "gpu-reconcile-scheduler",
		EnforceScheduler: true,
	}
}

func TestWebhookSchedulerEnrollmentDefaults(t *testing.T) {
	config := schedulerEnrollmentConfig()
	cases := []struct {
		name       string
		pod        *corev1.Pod
		wantPatch  []string
		wantValues map[string]string
	}{
		{
			name:       "empty scheduler gets gate and configured scheduler",
			pod:        webhookPod(gpuContainer()),
			wantPatch:  []string{"/spec/schedulingGates", "/spec/schedulerName"},
			wantValues: map[string]string{"/spec/schedulerName": "gpu-reconcile-scheduler"},
		},
		{
			name: "default scheduler gets gate and configured scheduler",
			pod: func() *corev1.Pod {
				pod := webhookPod(gpuContainer())
				pod.Spec.SchedulerName = corev1.DefaultSchedulerName
				return pod
			}(),
			wantPatch:  []string{"/spec/schedulingGates", "/spec/schedulerName"},
			wantValues: map[string]string{"/spec/schedulerName": "gpu-reconcile-scheduler"},
		},
		{
			name: "already gated empty scheduler gets scheduler only",
			pod: func() *corev1.Pod {
				pod := webhookPod(gpuContainer())
				pod.Spec.SchedulingGates = []corev1.PodSchedulingGate{{Name: schedulingGateName}}
				return pod
			}(),
			wantPatch:  []string{"/spec/schedulerName"},
			wantValues: map[string]string{"/spec/schedulerName": "gpu-reconcile-scheduler"},
		},
		{
			name: "already gated default scheduler gets scheduler only",
			pod: func() *corev1.Pod {
				pod := webhookPod(gpuContainer())
				pod.Spec.SchedulerName = corev1.DefaultSchedulerName
				pod.Spec.SchedulingGates = []corev1.PodSchedulingGate{{Name: schedulingGateName}}
				return pod
			}(),
			wantPatch:  []string{"/spec/schedulerName"},
			wantValues: map[string]string{"/spec/schedulerName": "gpu-reconcile-scheduler"},
		},
		{
			name: "configured scheduler without gate gets gate only",
			pod: func() *corev1.Pod {
				pod := webhookPod(gpuContainer())
				pod.Spec.SchedulerName = "gpu-reconcile-scheduler"
				return pod
			}(),
			wantPatch: []string{"/spec/schedulingGates"},
		},
		{
			name: "already enrolled pod gets no patch",
			pod: func() *corev1.Pod {
				pod := webhookPod(gpuContainer())
				pod.Spec.SchedulerName = "gpu-reconcile-scheduler"
				pod.Spec.SchedulingGates = []corev1.PodSchedulingGate{{Name: schedulingGateName}}
				return pod
			}(),
		},
		{
			name: "other existing gate appends lease gate and sets scheduler",
			pod: func() *corev1.Pod {
				pod := webhookPod(gpuContainer())
				pod.Spec.SchedulingGates = []corev1.PodSchedulingGate{{Name: "other.example/gate"}}
				return pod
			}(),
			wantPatch:  []string{"/spec/schedulingGates/-", "/spec/schedulerName"},
			wantValues: map[string]string{"/spec/schedulerName": "gpu-reconcile-scheduler"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec, response := postAdmissionReview(t, newWebhookMuxWithConfig(config), podAdmissionReview(t, admissionv1.Create, tc.pod))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
			}
			if response.Response == nil || !response.Response.Allowed {
				t.Fatalf("response = %+v, want allowed", response.Response)
			}
			if len(tc.wantPatch) == 0 {
				if len(response.Response.Patch) != 0 || response.Response.PatchType != nil {
					t.Fatalf("patch = %s type = %v, want none", response.Response.Patch, response.Response.PatchType)
				}
				return
			}
			operations := decodedPatchOperations(t, response.Response)
			if len(operations) != len(tc.wantPatch) {
				t.Fatalf("operations = %+v, want paths %v", operations, tc.wantPatch)
			}
			byPath := make(map[string]jsonPatchOperation, len(operations))
			for _, operation := range operations {
				byPath[operation.Path] = operation
			}
			for _, path := range tc.wantPatch {
				operation, ok := byPath[path]
				if !ok {
					t.Fatalf("patch missing %q: %+v", path, operations)
				}
				if value, ok := tc.wantValues[path]; ok && operation.Value != value {
					t.Fatalf("patch %q value = %v, want %q", path, operation.Value, value)
				}
			}
		})
	}
}

func TestWebhookSchedulerEnrollmentDeniesExplicitOtherScheduler(t *testing.T) {
	config := schedulerEnrollmentConfig()
	for _, schedulerName := range []string{"other-scheduler", "custom-scheduler"} {
		t.Run(schedulerName, func(t *testing.T) {
			pod := webhookPod(gpuContainer())
			pod.Spec.SchedulerName = schedulerName
			rec, response := postAdmissionReview(t, newWebhookMuxWithConfig(config), podAdmissionReview(t, admissionv1.Create, pod))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
			}
			if response.Response == nil || response.Response.Allowed {
				t.Fatalf("response = %+v, want denied", response.Response)
			}
			if response.Response.Result == nil || !strings.Contains(response.Response.Result.Message, "closed-loop scheduler") {
				t.Fatalf("result = %+v, want scheduler denial message", response.Response.Result)
			}
		})
	}

	t.Run("already gated wrong scheduler is denied", func(t *testing.T) {
		pod := webhookPod(gpuContainer())
		pod.Spec.SchedulerName = "other-scheduler"
		pod.Spec.SchedulingGates = []corev1.PodSchedulingGate{{Name: schedulingGateName}}
		_, response := postAdmissionReview(t, newWebhookMuxWithConfig(config), podAdmissionReview(t, admissionv1.Create, pod))
		if response.Response == nil || response.Response.Allowed {
			t.Fatalf("response = %+v, want denied", response.Response)
		}
	})
}

func TestWebhookSchedulerExemptionAndEnforcementSemantics(t *testing.T) {
	config := schedulerEnrollmentConfig()
	config.ExemptionLabelKey = "gpu-reconcile/scheduler-exempt"
	config.ExemptionLabelValue = "true"

	t.Run("matching exemption allows explicit other scheduler unchanged", func(t *testing.T) {
		pod := webhookPod(gpuContainer())
		pod.Spec.SchedulerName = "other-scheduler"
		pod.Labels = map[string]string{"gpu-reconcile/scheduler-exempt": "true"}
		_, response := postAdmissionReview(t, newWebhookMuxWithConfig(config), podAdmissionReview(t, admissionv1.Create, pod))
		if response.Response == nil || !response.Response.Allowed {
			t.Fatalf("response = %+v, want allowed", response.Response)
		}
		if len(response.Response.Patch) != 0 || response.Response.PatchType != nil {
			t.Fatalf("exempt pod patch = %s type = %v, want none", response.Response.Patch, response.Response.PatchType)
		}
	})

	t.Run("matching exemption skips enrollment for empty scheduler", func(t *testing.T) {
		pod := webhookPod(gpuContainer())
		pod.Labels = map[string]string{"gpu-reconcile/scheduler-exempt": "true"}
		_, response := postAdmissionReview(t, newWebhookMuxWithConfig(config), podAdmissionReview(t, admissionv1.Create, pod))
		if response.Response == nil || !response.Response.Allowed || len(response.Response.Patch) != 0 {
			t.Fatalf("response = %+v, want allowed without patch", response.Response)
		}
	})

	t.Run("wrong exemption value still denies", func(t *testing.T) {
		pod := webhookPod(gpuContainer())
		pod.Spec.SchedulerName = "other-scheduler"
		pod.Labels = map[string]string{"gpu-reconcile/scheduler-exempt": "false"}
		_, response := postAdmissionReview(t, newWebhookMuxWithConfig(config), podAdmissionReview(t, admissionv1.Create, pod))
		if response.Response == nil || response.Response.Allowed {
			t.Fatalf("response = %+v, want denied", response.Response)
		}
	})

	t.Run("enforcement disabled passes explicit other scheduler unchanged", func(t *testing.T) {
		disabled := config
		disabled.EnforceScheduler = false
		pod := webhookPod(gpuContainer())
		pod.Spec.SchedulerName = "other-scheduler"
		_, response := postAdmissionReview(t, newWebhookMuxWithConfig(disabled), podAdmissionReview(t, admissionv1.Create, pod))
		if response.Response == nil || !response.Response.Allowed || len(response.Response.Patch) != 0 {
			t.Fatalf("response = %+v, want allowed without patch", response.Response)
		}
	})
}

func TestParseWebhookExemptNamespaces(t *testing.T) {
	namespaces, err := parseWebhookExemptNamespaces(" kube-system, monitoring ,kube-system ")
	if err != nil {
		t.Fatalf("parseWebhookExemptNamespaces: %v", err)
	}
	if len(namespaces) != 2 {
		t.Fatalf("parsed exempt namespaces = %v, want kube-system and monitoring", namespaces)
	}
	for _, want := range []string{"kube-system", "monitoring"} {
		if _, ok := namespaces[want]; !ok {
			t.Fatalf("parsed exempt namespaces = %v, missing %q", namespaces, want)
		}
	}
	if empty, err := parseWebhookExemptNamespaces("   "); err != nil || len(empty) != 0 {
		t.Fatalf("parse empty exempt namespaces = %v err=%v, want none", empty, err)
	}
	for _, invalid := range []string{"kube-system,", "kube-system,,monitoring", "Bad_Namespace", "UPPER"} {
		if _, err := parseWebhookExemptNamespaces(invalid); err == nil {
			t.Fatalf("parseWebhookExemptNamespaces(%q) accepted invalid namespaces", invalid)
		}
	}
}

func TestWebhookNamespaceExemptionsSkipEnforcementAndEnrollment(t *testing.T) {
	config := schedulerEnrollmentConfig()
	config.ExemptNamespaces = map[string]struct{}{"kube-system": {}, "monitoring": {}}

	t.Run("exempt namespace explicit other scheduler passes unchanged", func(t *testing.T) {
		pod := webhookPod(gpuContainer())
		pod.Namespace = "kube-system"
		pod.Spec.SchedulerName = "other-scheduler"
		_, response := postAdmissionReview(t, newWebhookMuxWithConfig(config), podAdmissionReview(t, admissionv1.Create, pod))
		if response.Response == nil || !response.Response.Allowed {
			t.Fatalf("response = %+v, want allowed", response.Response)
		}
		if len(response.Response.Patch) != 0 || response.Response.PatchType != nil {
			t.Fatalf("exempt namespace patch = %s type = %v, want none", response.Response.Patch, response.Response.PatchType)
		}
	})

	t.Run("exempt namespace default scheduler skips enrollment", func(t *testing.T) {
		pod := webhookPod(gpuContainer())
		pod.Namespace = "monitoring"
		_, response := postAdmissionReview(t, newWebhookMuxWithConfig(config), podAdmissionReview(t, admissionv1.Create, pod))
		if response.Response == nil || !response.Response.Allowed || len(response.Response.Patch) != 0 {
			t.Fatalf("response = %+v, want allowed without patch", response.Response)
		}
	})

	t.Run("non-exempt namespace default scheduler enrolls", func(t *testing.T) {
		pod := webhookPod(gpuContainer())
		_, response := postAdmissionReview(t, newWebhookMuxWithConfig(config), podAdmissionReview(t, admissionv1.Create, pod))
		if response.Response == nil || !response.Response.Allowed {
			t.Fatalf("response = %+v, want allowed", response.Response)
		}
		operations := decodedPatchOperations(t, response.Response)
		if len(operations) != 2 {
			t.Fatalf("operations = %+v, want gate and scheduler patch", operations)
		}
	})

	t.Run("non-exempt namespace explicit other scheduler still denied", func(t *testing.T) {
		pod := webhookPod(gpuContainer())
		pod.Namespace = "default"
		pod.Spec.SchedulerName = "other-scheduler"
		_, response := postAdmissionReview(t, newWebhookMuxWithConfig(config), podAdmissionReview(t, admissionv1.Create, pod))
		if response.Response == nil || response.Response.Allowed {
			t.Fatalf("response = %+v, want denied", response.Response)
		}
	})

	t.Run("label exemption behavior unchanged alongside namespace exemptions", func(t *testing.T) {
		withLabel := config
		withLabel.ExemptionLabelKey = "gpu-reconcile/scheduler-exempt"
		withLabel.ExemptionLabelValue = "true"
		pod := webhookPod(gpuContainer())
		pod.Namespace = "default"
		pod.Spec.SchedulerName = "other-scheduler"
		pod.Labels = map[string]string{"gpu-reconcile/scheduler-exempt": "true"}
		_, response := postAdmissionReview(t, newWebhookMuxWithConfig(withLabel), podAdmissionReview(t, admissionv1.Create, pod))
		if response.Response == nil || !response.Response.Allowed || len(response.Response.Patch) != 0 {
			t.Fatalf("response = %+v, want label-exempt allowed without patch", response.Response)
		}
	})

	t.Run("gate-only path skips exempt namespace", func(t *testing.T) {
		gateOnly := webhookConfig{ExemptNamespaces: map[string]struct{}{"kube-system": {}}}
		pod := webhookPod(gpuContainer())
		pod.Namespace = "kube-system"
		_, response := postAdmissionReview(t, newWebhookMuxWithConfig(gateOnly), podAdmissionReview(t, admissionv1.Create, pod))
		if response.Response == nil || !response.Response.Allowed || len(response.Response.Patch) != 0 {
			t.Fatalf("gate-only exempt namespace response = %+v, want allowed without patch", response.Response)
		}
	})
}

func TestWebhookSchedulerBehaviorsLeaveCPUDRANonCreateAndGateOnlyUnchanged(t *testing.T) {
	config := schedulerEnrollmentConfig()
	draPod := webhookPod(gpuContainer())
	draPod.Spec.SchedulerName = "other-scheduler"
	draPod.Spec.ResourceClaims = []corev1.PodResourceClaim{{Name: "gpu-claim"}}
	cases := []struct {
		name   string
		config webhookConfig
		review func(t *testing.T) admissionv1.AdmissionReview
	}{
		{name: "cpu pod wrong scheduler", config: config, review: func(t *testing.T) admissionv1.AdmissionReview {
			pod := webhookPod(corev1.Container{Name: "cpu"})
			pod.Spec.SchedulerName = "other-scheduler"
			return podAdmissionReview(t, admissionv1.Create, pod)
		}},
		{name: "dra pod wrong scheduler", config: config, review: func(t *testing.T) admissionv1.AdmissionReview {
			return podAdmissionReview(t, admissionv1.Create, draPod)
		}},
		{name: "update wrong scheduler", config: config, review: func(t *testing.T) admissionv1.AdmissionReview {
			pod := webhookPod(gpuContainer())
			pod.Spec.SchedulerName = "other-scheduler"
			return podAdmissionReview(t, admissionv1.Update, pod)
		}},
		{name: "gate only path ignores explicit scheduler", config: webhookConfig{}, review: func(t *testing.T) admissionv1.AdmissionReview {
			pod := webhookPod(gpuContainer())
			pod.Spec.SchedulerName = "other-scheduler"
			return podAdmissionReview(t, admissionv1.Create, pod)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec, response := postAdmissionReview(t, newWebhookMuxWithConfig(tc.config), tc.review(t))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
			}
			if response.Response == nil || !response.Response.Allowed {
				t.Fatalf("response = %+v, want allowed", response.Response)
			}
			if tc.name == "gate only path ignores explicit scheduler" {
				operations := decodedPatchOperations(t, response.Response)
				if len(operations) != 1 || operations[0].Path != "/spec/schedulingGates" {
					t.Fatalf("gate-only patch = %+v, want only /spec/schedulingGates", operations)
				}
				return
			}
			if len(response.Response.Patch) != 0 || response.Response.PatchType != nil {
				t.Fatalf("patch = %s type = %v, want none", response.Response.Patch, response.Response.PatchType)
			}
		})
	}
}

func TestWebhookRequestMetricRecordsAllowedAndDenied(t *testing.T) {
	registry := metrics.New()
	config := schedulerEnrollmentConfig()
	config.Registry = registry
	handler := newWebhookMuxWithConfig(config)
	allowed := webhookPod(gpuContainer())
	if _, response := postAdmissionReview(t, handler, podAdmissionReview(t, admissionv1.Create, allowed)); response.Response == nil || !response.Response.Allowed {
		t.Fatalf("allowed response = %+v", response.Response)
	}
	denied := webhookPod(gpuContainer())
	denied.Spec.SchedulerName = "other-scheduler"
	if _, response := postAdmissionReview(t, handler, podAdmissionReview(t, admissionv1.Create, denied)); response.Response == nil || response.Response.Allowed {
		t.Fatalf("denied response = %+v", response.Response)
	}
	var out strings.Builder
	if err := registry.WritePrometheus(&out); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, want := range []string{
		`lease_gate_controller_webhook_requests_total{outcome="allowed"} 1`,
		`lease_gate_controller_webhook_requests_total{outcome="denied"} 1`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("metrics missing %q:\n%s", want, text)
		}
	}
}

func TestServeWebhookTLSIntegrationCallsMutate(t *testing.T) {
	certFile, keyFile, certificatePEM := writeWebhookTLSFiles(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	addr, errCh, err := startWebhook(ctx, "127.0.0.1:0", certFile, keyFile)
	if err != nil {
		t.Fatalf("startWebhook: %v", err)
	}
	review := podAdmissionReview(t, admissionv1.Create, webhookPod(gpuContainer()))
	payload, err := json.Marshal(review)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(certificatePEM) {
		t.Fatal("failed to append temporary certificate")
	}
	client := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
		},
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+addr.String()+"/mutate", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("HTTPS /mutate: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("HTTPS /mutate status = %d", response.StatusCode)
	}
	var decoded admissionv1.AdmissionReview
	if err := json.NewDecoder(response.Body).Decode(&decoded); err != nil {
		t.Fatalf("decode /mutate response: %v", err)
	}
	if decoded.Response == nil || !decoded.Response.Allowed ||
		len(decoded.Response.Patch) == 0 || decoded.Response.PatchType == nil ||
		*decoded.Response.PatchType != admissionv1.PatchTypeJSONPatch {
		t.Fatalf("decoded /mutate response = %+v, want allowed JSON patch", decoded.Response)
	}
	if string(decoded.Response.UID) != "review-uid-1" {
		t.Fatalf("response UID = %q, want review-uid-1", decoded.Response.UID)
	}
	cancel()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("serveWebhook shutdown: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serveWebhook did not stop after context cancellation")
	}
}

func writeWebhookTLSFiles(t *testing.T) (string, string, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	template := x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "webhook-test"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:              []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certificatePEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	dir := t.TempDir()
	certFile := filepath.Join(dir, "tls.crt")
	keyFile := filepath.Join(dir, "tls.key")
	if err := os.WriteFile(certFile, certificatePEM, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, keyPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	return certFile, keyFile, certificatePEM
}
