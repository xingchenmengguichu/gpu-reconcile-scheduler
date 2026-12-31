package main

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/extender"
	claimpkg "github.com/xingchenmengguichu/gpu-reconcile-scheduler/plugins/kube-scheduler/claim"
	corev1 "k8s.io/api/core/v1"
)

// multiCardEnrollmentPatch builds the JSON Patch operations that enroll a GPU
// Pod into the multi-card DRA loop:
//
//   - add gpu-reconcile/lease-bound when absent;
//   - set the configured closed-loop scheduler name;
//   - record the mode and the preserved slices/MiB request in annotations;
//   - reference one deterministic ResourceClaim and map the consuming
//     containers to it;
//   - remove competing nvidia.com/gpu and nvidia.com/gpumem extended-resource
//     requests so the Pod is not scheduled by two device paths at once.
//
// Containers that requested GPU resources receive the claim mapping. An
// annotation-only request has no per-container signal, so every container in
// the Pod receives the mapping; all of them share the single exact device.
func multiCardEnrollmentPatch(pod *corev1.Pod, schedulerName, claimPrefix string, request podRequest) ([]byte, error) {
	if pod == nil {
		return nil, fmt.Errorf("pod is nil")
	}
	if strings.TrimSpace(schedulerName) == "" {
		return nil, fmt.Errorf("multi-card enrollment requires a scheduler name")
	}
	namespace := strings.TrimSpace(pod.Namespace)
	name := strings.TrimSpace(pod.Name)
	if namespace == "" || name == "" {
		return nil, fmt.Errorf("pod is missing namespace or name")
	}
	claimName := claimpkg.DeterministicClaimNameWithPrefix(claimPrefix, namespace, name)
	if claimName == "" {
		return nil, fmt.Errorf("pod %q cannot derive a deterministic claim name", podIdentity(pod))
	}
	if len(pod.Spec.ResourceClaims) > 0 || hasContainerClaimReferences(pod) {
		return nil, fmt.Errorf("pod %q already declares resource claims", podIdentity(pod))
	}
	regularTargets := make([]int, 0, len(pod.Spec.Containers))
	initTargets := make([]int, 0, len(pod.Spec.InitContainers))
	explicitTargets := false
	for i := range pod.Spec.Containers {
		if containerHasGPUExtendedResource(pod.Spec.Containers[i]) {
			regularTargets = append(regularTargets, i)
			explicitTargets = true
		}
	}
	for i := range pod.Spec.InitContainers {
		if containerHasGPUExtendedResource(pod.Spec.InitContainers[i]) {
			initTargets = append(initTargets, i)
			explicitTargets = true
		}
	}
	if !explicitTargets {
		if len(pod.Spec.Containers) == 0 && len(pod.Spec.InitContainers) == 0 {
			return nil, fmt.Errorf("pod %q has no containers for the GPU claim", podIdentity(pod))
		}
		for i := range pod.Spec.Containers {
			regularTargets = append(regularTargets, i)
		}
		for i := range pod.Spec.InitContainers {
			initTargets = append(initTargets, i)
		}
	}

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
	if pod.Spec.SchedulerName != schedulerName {
		operations = append(operations, jsonPatchOperation{
			Operation: "add",
			Path:      "/spec/schedulerName",
			Value:     schedulerName,
		})
	}
	annotationValues := []struct {
		key   string
		value string
	}{
		{multiCardModeAnnotation, multiCardModeValue},
		{extender.AnnotationSlices, strconv.Itoa(request.slices)},
		{extender.AnnotationMemoryMiB, strconv.FormatInt(request.memoryMiB, 10)},
	}
	if len(pod.Annotations) == 0 {
		values := make(map[string]string, len(annotationValues))
		for _, item := range annotationValues {
			values[item.key] = item.value
		}
		operations = append(operations, jsonPatchOperation{
			Operation: "add",
			Path:      "/metadata/annotations",
			Value:     values,
		})
	} else {
		for _, item := range annotationValues {
			operations = append(operations, jsonPatchOperation{
				Operation: "add",
				Path:      "/metadata/annotations/" + escapeJSONPointer(item.key),
				Value:     item.value,
			})
		}
	}
	operations = append(operations, jsonPatchOperation{
		Operation: "add",
		Path:      "/spec/resourceClaims",
		Value: []map[string]string{{
			"name":              multiCardClaimReferenceName,
			"resourceClaimName": claimName,
		}},
	})
	for _, index := range regularTargets {
		operations = append(operations, jsonPatchOperation{
			Operation: "add",
			Path:      fmt.Sprintf("/spec/containers/%d/resources", index),
			Value:     multiCardContainerResources(pod.Spec.Containers[index].Resources),
		})
	}
	for _, index := range initTargets {
		operations = append(operations, jsonPatchOperation{
			Operation: "add",
			Path:      fmt.Sprintf("/spec/initContainers/%d/resources", index),
			Value:     multiCardContainerResources(pod.Spec.InitContainers[index].Resources),
		})
	}
	if plan, changed := multiCardOverhead(pod.Spec.Overhead); changed {
		if len(plan) == 0 {
			operations = append(operations, jsonPatchOperation{
				Operation: "remove",
				Path:      "/spec/overhead",
			})
		} else {
			operations = append(operations, jsonPatchOperation{
				Operation: "add",
				Path:      "/spec/overhead",
				Value:     plan,
			})
		}
	}
	if len(operations) == 0 {
		return nil, nil
	}
	data, err := json.Marshal(operations)
	if err != nil {
		return nil, fmt.Errorf("marshal multi-card JSON patch: %w", err)
	}
	return data, nil
}

func hasContainerClaimReferences(pod *corev1.Pod) bool {
	for i := range pod.Spec.Containers {
		if len(pod.Spec.Containers[i].Resources.Claims) > 0 {
			return true
		}
	}
	for i := range pod.Spec.InitContainers {
		if len(pod.Spec.InitContainers[i].Resources.Claims) > 0 {
			return true
		}
	}
	return false
}

func multiCardContainerResources(resources corev1.ResourceRequirements) corev1.ResourceRequirements {
	cleaned := *resources.DeepCopy()
	delete(cleaned.Requests, resourceGPU)
	delete(cleaned.Requests, resourceGPUMemoryMiB)
	delete(cleaned.Limits, resourceGPU)
	delete(cleaned.Limits, resourceGPUMemoryMiB)
	if len(cleaned.Requests) == 0 {
		cleaned.Requests = nil
	}
	if len(cleaned.Limits) == 0 {
		cleaned.Limits = nil
	}
	cleaned.Claims = []corev1.ResourceClaim{{Name: multiCardClaimReferenceName}}
	return cleaned
}

func multiCardOverhead(overhead corev1.ResourceList) (corev1.ResourceList, bool) {
	if len(overhead) == 0 {
		return nil, false
	}
	changed := false
	remaining := make(corev1.ResourceList, len(overhead))
	for name, quantity := range overhead {
		if name == resourceGPU || name == resourceGPUMemoryMiB {
			changed = true
			continue
		}
		remaining[name] = quantity
	}
	if !changed {
		return nil, false
	}
	return remaining, true
}
