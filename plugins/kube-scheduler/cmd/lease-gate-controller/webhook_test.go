package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	admissionv1 "k8s.io/api/admission/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/extender"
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
