package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/strictjson"
	admissionv1 "k8s.io/api/admission/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

const maxAdmissionReviewBytes = 4 << 20

type jsonPatchOperation struct {
	Operation string `json:"op"`
	Path      string `json:"path"`
	Value     any    `json:"value,omitempty"`
}

// webhookConfig controls Pod enrollment at admission. An empty SchedulerName
// keeps the legacy gate-only path. A non-empty SchedulerName enrolls matching
// GPU Pods with the scheduling gate and the configured closed-loop scheduler,
// and denies Pods that explicitly request a different scheduler unless an
// exemption label matches. Pods in ExemptNamespaces pass through unchanged
// without scheduler enforcement, enrollment, or scheduling-gate injection.
type webhookConfig struct {
	SchedulerName       string
	EnforceScheduler    bool
	ExemptionLabelKey   string
	ExemptionLabelValue string
	ExemptNamespaces    map[string]struct{}
	Registry            *metrics.Registry
	// MultiCard enables the opt-in multi-card DRA enrollment shape: the
	// scheduler gate, configured scheduler name, deterministic ResourceClaim
	// reference, container claim mapping, and removal of competing
	// extended-resource GPU requests. Default false keeps the single-card
	// gate-only or scheduler-enrollment behavior unchanged.
	MultiCard bool
	// MultiCardClaimPrefix is the deterministic ResourceClaim name prefix for
	// multi-card enrollment. Empty uses claim.DefaultClaimNamePrefix.
	MultiCardClaimPrefix string
}

func (c webhookConfig) schedulerEnrollment() bool {
	return strings.TrimSpace(c.SchedulerName) != ""
}

func (c webhookConfig) exempts(pod *corev1.Pod) bool {
	if pod == nil || c.ExemptionLabelKey == "" {
		return false
	}
	if pod.Labels == nil {
		return false
	}
	value, ok := pod.Labels[c.ExemptionLabelKey]
	return ok && value == c.ExemptionLabelValue
}

func (c webhookConfig) namespaceExempt(namespace string) bool {
	namespace = strings.TrimSpace(namespace)
	if namespace == "" || len(c.ExemptNamespaces) == 0 {
		return false
	}
	_, ok := c.ExemptNamespaces[namespace]
	return ok
}

func parseWebhookExemptionLabel(raw string) (key, value string, set bool, err error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", false, nil
	}
	key, value, found := strings.Cut(raw, "=")
	key = strings.TrimSpace(key)
	value = strings.TrimSpace(value)
	if !found || key == "" || value == "" {
		return "", "", false, fmt.Errorf("lease-gate-controller: -webhook-exemption-label must be key=value")
	}
	return key, value, true, nil
}

func parseWebhookExemptNamespaces(raw string) (map[string]struct{}, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	namespaces := make(map[string]struct{})
	for _, entry := range strings.Split(raw, ",") {
		namespace := strings.TrimSpace(entry)
		if namespace == "" {
			return nil, fmt.Errorf("lease-gate-controller: -webhook-exempt-namespaces must be a comma-separated list of non-empty namespace names")
		}
		if problems := validation.IsDNS1123Label(namespace); len(problems) > 0 {
			return nil, fmt.Errorf("lease-gate-controller: -webhook-exempt-namespaces namespace %q is invalid: %s", namespace, strings.Join(problems, "; "))
		}
		namespaces[namespace] = struct{}{}
	}
	return namespaces, nil
}

// newWebhookMux serves the optional mutating admission webhook for Pod CREATE.
// With an empty scheduler name it only adds the lease scheduling gate to GPU
// Pods that do not already carry it; CPU Pods, non-create operations, and
// DRA-claim Pods pass through unchanged.
func newWebhookMux() *http.ServeMux {
	return newWebhookMuxWithConfig(webhookConfig{})
}

func newWebhookMuxWithConfig(config webhookConfig) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/mutate", func(w http.ResponseWriter, r *http.Request) {
		handleMutatePodWithConfig(w, r, config)
	})
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	return mux
}

func handleMutatePodWithConfig(w http.ResponseWriter, r *http.Request, config webhookConfig) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxAdmissionReviewBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		recordWebhookRequest(config, "invalid")
		http.Error(w, "read admission review: "+err.Error(), http.StatusBadRequest)
		return
	}
	var review admissionv1.AdmissionReview
	if err := strictjson.Decode(body, &review); err != nil {
		recordWebhookRequest(config, "invalid")
		http.Error(w, "decode admission review: "+err.Error(), http.StatusBadRequest)
		return
	}
	if review.Request == nil {
		recordWebhookRequest(config, "invalid")
		http.Error(w, "admission review has no request", http.StatusBadRequest)
		return
	}
	response := mutatePodAdmissionWithConfig(review.Request, config)
	response.UID = review.Request.UID
	outcome := "denied"
	if response.Allowed {
		outcome = "allowed"
	}
	recordWebhookRequest(config, outcome)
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

func recordWebhookRequest(config webhookConfig, outcome string) {
	if config.Registry != nil {
		config.Registry.Add("lease_gate_controller_webhook_requests_total", metrics.Labels{"outcome": outcome}, 1)
	}
}

func mutatePodAdmissionWithConfig(request *admissionv1.AdmissionRequest, config webhookConfig) *admissionv1.AdmissionResponse {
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
	if config.namespaceExempt(pod.Namespace) {
		return allowAdmission()
	}
	if hasResourceClaims(&pod) {
		return allowAdmission()
	}
	conversion, err := convertPod(&pod)
	if err != nil {
		return denyAdmission(err.Error())
	}
	if conversion.slices == 0 && conversion.memoryMiB == 0 {
		if config.MultiCard && hasGPUExtendedResource(&pod) {
			return denyAdmission("multi-card DRA enrollment requires a positive GPU request")
		}
		return allowAdmission()
	}
	if config.MultiCard && !config.schedulerEnrollment() {
		return denyAdmission("multi-card DRA enrollment requires a configured scheduler name")
	}
	if !config.schedulerEnrollment() {
		if hasSchedulingGate(&pod) {
			return allowAdmission()
		}
		patch, err := schedulingGatePatch(&pod)
		if err != nil {
			return denyAdmission("build scheduling gate patch: " + err.Error())
		}
		return patchAdmission(patch)
	}
	if config.exempts(&pod) {
		return allowAdmission()
	}
	schedulerName := strings.TrimSpace(pod.Spec.SchedulerName)
	configured := strings.TrimSpace(config.SchedulerName)
	if schedulerName != "" && schedulerName != corev1.DefaultSchedulerName && schedulerName != configured {
		if config.EnforceScheduler {
			return denyAdmission(fmt.Sprintf(
				"pod %q requests scheduler %q; the closed-loop scheduler %q is required unless an exemption label applies",
				podIdentity(&pod), schedulerName, configured))
		}
		// Explicit opt-out without enforcement: keep the Pod on its requested
		// scheduler and do not enroll it into the closed loop.
		return allowAdmission()
	}
	if config.MultiCard {
		patch, err := multiCardEnrollmentPatch(&pod, configured, config.MultiCardClaimPrefix, conversion)
		if err != nil {
			return denyAdmission("build multi-card enrollment patch: " + err.Error())
		}
		if len(patch) == 0 {
			return allowAdmission()
		}
		return patchAdmission(patch)
	}
	patch, err := enrollmentPatch(&pod, configured)
	if err != nil {
		return denyAdmission("build enrollment patch: " + err.Error())
	}
	if len(patch) == 0 {
		return allowAdmission()
	}
	return patchAdmission(patch)
}

func patchAdmission(patch []byte) *admissionv1.AdmissionResponse {
	if len(patch) == 0 {
		return allowAdmission()
	}
	patchType := admissionv1.PatchTypeJSONPatch
	return &admissionv1.AdmissionResponse{
		Allowed:   true,
		Patch:     patch,
		PatchType: &patchType,
	}
}

func schedulingGatePatch(pod *corev1.Pod) ([]byte, error) {
	return enrollmentPatch(pod, "")
}

func enrollmentPatch(pod *corev1.Pod, schedulerName string) ([]byte, error) {
	var operations []jsonPatchOperation
	if !hasSchedulingGate(pod) {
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
	}
	if schedulerName != "" && pod.Spec.SchedulerName != schedulerName {
		operations = append(operations, jsonPatchOperation{
			Operation: "add",
			Path:      "/spec/schedulerName",
			Value:     schedulerName,
		})
	}
	if len(operations) == 0 {
		return nil, nil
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
