package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/extender"
)

const (
	schedulingGateName = "gpu-reconcile/lease-bound"

	annotationLeaseID     = "gpu-reconcile/lease-id"
	annotationLeaseCardID = "gpu-reconcile/lease-card-id"
	annotationLeaseNode   = "gpu-reconcile/lease-node"

	resourceGPU          corev1.ResourceName = "nvidia.com/gpu"
	resourceGPUMemoryMiB corev1.ResourceName = "nvidia.com/gpumem"
	maxRequestedSlices   int64               = 1 << 20
)

// podRequest is the subset of a Kubernetes Pod the lease controller forwards
// to admission. It mirrors the standard extender contract: GPU slices and GPU
// memory come from requests with the Kubernetes init-container rules, and the
// gpu-reconcile annotations may raise but never lower them.
type podRequest struct {
	id          string
	slices      int
	memoryMiB   int64
	priority    int
	prioritySet bool
	tenant      string
	sensitive   bool
}

func hasResourceClaims(pod *corev1.Pod) bool {
	if pod == nil {
		return false
	}
	if len(pod.Spec.ResourceClaims) > 0 {
		return true
	}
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

func podIdentity(pod *corev1.Pod) string {
	if pod == nil {
		return ""
	}
	name := strings.TrimSpace(pod.Name)
	if namespace := strings.TrimSpace(pod.Namespace); namespace != "" && name != "" {
		return namespace + "/" + name
	}
	if name != "" {
		return name
	}
	return strings.TrimSpace(string(pod.UID))
}

func hasSchedulingGate(pod *corev1.Pod) bool {
	if pod == nil {
		return false
	}
	for _, gate := range pod.Spec.SchedulingGates {
		if gate.Name == schedulingGateName {
			return true
		}
	}
	return false
}

func convertPod(pod *corev1.Pod) (podRequest, error) {
	if pod == nil {
		return podRequest{}, fmt.Errorf("pod is nil")
	}
	id := podIdentity(pod)
	if id == "" {
		return podRequest{}, fmt.Errorf("pod has no name or UID")
	}
	if hasResourceClaims(pod) {
		return podRequest{}, fmt.Errorf("pod %q uses DRA resource claims", id)
	}
	slices, err := podResource(pod, resourceGPU)
	if err != nil {
		return podRequest{}, err
	}
	memory, err := podResource(pod, resourceGPUMemoryMiB)
	if err != nil {
		return podRequest{}, err
	}
	annotations := pod.Annotations
	if raw := strings.TrimSpace(annotations[extender.AnnotationSlices]); raw != "" {
		value, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || value < 0 {
			return podRequest{}, fmt.Errorf("pod %q has an invalid %s annotation", id, extender.AnnotationSlices)
		}
		if value < slices {
			return podRequest{}, fmt.Errorf("pod %q %s annotation %d is below the requested %d", id, extender.AnnotationSlices, value, slices)
		}
		slices = value
	}
	if raw := strings.TrimSpace(annotations[extender.AnnotationMemoryMiB]); raw != "" {
		value, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || value < 0 {
			return podRequest{}, fmt.Errorf("pod %q has an invalid %s annotation", id, extender.AnnotationMemoryMiB)
		}
		if value < memory {
			return podRequest{}, fmt.Errorf("pod %q %s annotation %d is below the requested %d", id, extender.AnnotationMemoryMiB, value, memory)
		}
		memory = value
	}
	if slices > maxRequestedSlices {
		return podRequest{}, fmt.Errorf("pod %q requests more than %d slices", id, maxRequestedSlices)
	}
	sensitive := false
	if raw := strings.TrimSpace(annotations[extender.AnnotationSensitive]); raw != "" {
		value, err := strconv.ParseBool(raw)
		if err != nil {
			return podRequest{}, fmt.Errorf("pod %q has an invalid %s annotation", id, extender.AnnotationSensitive)
		}
		sensitive = value
	}
	priority := 0
	if pod.Spec.Priority != nil {
		priority = int(*pod.Spec.Priority)
	}
	return podRequest{
		id:          id,
		slices:      int(slices),
		memoryMiB:   memory,
		priority:    priority,
		prioritySet: pod.Spec.Priority != nil,
		tenant:      strings.TrimSpace(annotations[extender.AnnotationTenant]),
		sensitive:   sensitive,
	}, nil
}

func podResource(pod *corev1.Pod, name corev1.ResourceName) (int64, error) {
	sum := int64(0)
	for i := range pod.Spec.Containers {
		value, err := containerResource(pod, &pod.Spec.Containers[i], name)
		if err != nil {
			return 0, err
		}
		if value > math.MaxInt64-sum {
			return 0, fmt.Errorf("pod %q %s overflows", pod.Name, name)
		}
		sum += value
	}
	maxInit := int64(0)
	sidecarsBefore := int64(0)
	for i := range pod.Spec.InitContainers {
		container := &pod.Spec.InitContainers[i]
		value, err := containerResource(pod, container, name)
		if err != nil {
			return 0, err
		}
		if container.RestartPolicy != nil && *container.RestartPolicy == corev1.ContainerRestartPolicyAlways {
			if value > math.MaxInt64-sum {
				return 0, fmt.Errorf("pod %q %s overflows", pod.Name, name)
			}
			sum += value
			if value > math.MaxInt64-sidecarsBefore {
				return 0, fmt.Errorf("pod %q %s overflows", pod.Name, name)
			}
			sidecarsBefore += value
			continue
		}
		if value > math.MaxInt64-sidecarsBefore {
			return 0, fmt.Errorf("pod %q %s overflows", pod.Name, name)
		}
		if peak := value + sidecarsBefore; peak > maxInit {
			maxInit = peak
		}
	}
	if maxInit > sum {
		sum = maxInit
	}
	if quantity, ok := pod.Spec.Overhead[name]; ok {
		value, err := integerQuantity(pod.Name, string(name), quantity)
		if err != nil {
			return 0, err
		}
		if value > math.MaxInt64-sum {
			return 0, fmt.Errorf("pod %q %s overflows", pod.Name, name)
		}
		sum += value
	}
	return sum, nil
}

func containerResource(pod *corev1.Pod, container *corev1.Container, name corev1.ResourceName) (int64, error) {
	if container == nil || container.Resources.Requests == nil {
		return 0, nil
	}
	quantity, ok := container.Resources.Requests[name]
	if !ok {
		return 0, nil
	}
	return integerQuantity(pod.Name, string(name), quantity)
}

func integerQuantity(podName, resourceName string, quantity resource.Quantity) (int64, error) {
	if quantity.Sign() < 0 {
		return 0, fmt.Errorf("pod %q %s is negative", podName, resourceName)
	}
	value, err := extender.ParseIntegerQuantity(quantity.String())
	if err != nil {
		return 0, fmt.Errorf("pod %q %s: %w", podName, resourceName, err)
	}
	return value, nil
}
