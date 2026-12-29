package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/strictjson"
	admissionv1 "k8s.io/api/admission/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const maxAdmissionReviewBytes = 4 << 20

type jsonPatchOperation struct {
	Operation string `json:"op"`
	Path      string `json:"path"`
	Value     any    `json:"value,omitempty"`
}

// newWebhookMux serves the optional mutating admission webhook for Pod CREATE.
// It only adds the lease scheduling gate to GPU Pods that do not already carry
// it; CPU Pods, non-create operations, and DRA-claim Pods pass through
// unchanged.
func newWebhookMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/mutate", handleMutatePod)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	return mux
}

func handleMutatePod(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxAdmissionReviewBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "read admission review: "+err.Error(), http.StatusBadRequest)
		return
	}
	var review admissionv1.AdmissionReview
	if err := strictjson.Decode(body, &review); err != nil {
		http.Error(w, "decode admission review: "+err.Error(), http.StatusBadRequest)
		return
	}
	if review.Request == nil {
		http.Error(w, "admission review has no request", http.StatusBadRequest)
		return
	}
	response := mutatePodAdmission(review.Request)
	response.UID = review.Request.UID
	out := admissionv1.AdmissionReview{
		TypeMeta: metav1.TypeMeta{
			APIVersion: admissionv1.SchemeGroupVersion.String(),
			Kind:       "AdmissionReview",
		},
		Response: response,
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(out); err != nil {
		http.Error(w, "encode admission response: "+err.Error(), http.StatusInternalServerError)
	}
}

func mutatePodAdmission(request *admissionv1.AdmissionRequest) *admissionv1.AdmissionResponse {
	if request == nil {
		return denyAdmission("admission request is nil")
	}
	if request.Operation != admissionv1.Create || request.SubResource != "" {
		return allowAdmission()
	}
	if request.Kind.Kind != "Pod" && request.Resource.Resource != "pods" {
		return allowAdmission()
	}
	if len(request.Object.Raw) == 0 {
		return denyAdmission("pod object is missing")
	}
	var pod corev1.Pod
	if err := strictjson.Decode(request.Object.Raw, &pod); err != nil {
		return denyAdmission("decode pod: " + err.Error())
	}
	if hasResourceClaims(&pod) {
		return allowAdmission()
	}
	conversion, err := convertPod(&pod)
	if err != nil {
		return denyAdmission(err.Error())
	}
	if conversion.slices == 0 && conversion.memoryMiB == 0 {
		return allowAdmission()
	}
	if hasSchedulingGate(&pod) {
		return allowAdmission()
	}
	patch, err := schedulingGatePatch(&pod)
	if err != nil {
		return denyAdmission("build scheduling gate patch: " + err.Error())
	}
	patchType := admissionv1.PatchTypeJSONPatch
	return &admissionv1.AdmissionResponse{
		Allowed:   true,
		Patch:     patch,
		PatchType: &patchType,
	}
}

func schedulingGatePatch(pod *corev1.Pod) ([]byte, error) {
	var operations []jsonPatchOperation
	if len(pod.Spec.SchedulingGates) == 0 {
		operations = append(operations, jsonPatchOperation{
			Operation: "add",
			Path:      "/spec/schedulingGates",
			Value:     []map[string]string{{"name": schedulingGateName}},
		})
	} else {
		operations = append(operations, jsonPatchOperation{
			Operation: "add",
			Path:      "/spec/schedulingGates/-",
			Value:     map[string]string{"name": schedulingGateName},
		})
	}
	data, err := json.Marshal(operations)
	if err != nil {
		return nil, fmt.Errorf("marshal JSON patch: %w", err)
	}
	return data, nil
}

func allowAdmission() *admissionv1.AdmissionResponse {
	return &admissionv1.AdmissionResponse{Allowed: true}
}

func denyAdmission(message string) *admissionv1.AdmissionResponse {
	return &admissionv1.AdmissionResponse{
		Allowed: false,
		Result: &metav1.Status{
			Message: message,
			Code:    http.StatusBadRequest,
		},
	}
}
