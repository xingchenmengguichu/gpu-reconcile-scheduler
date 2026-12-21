//go:build k8s

package kubescheduler

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/extender"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

const (
	resourceGPU          v1.ResourceName = "nvidia.com/gpu"
	resourceGPUMemoryMiB v1.ResourceName = "nvidia.com/gpumem"
	maxRequestedSlices   int64           = 1 << 20
)

// CardSource supplies the card-level declared and measured view for one node.
// The framework NodeInfo carries Kubernetes pod/request state, not measured GPU
// memory, so the adapter keeps this boundary explicit instead of treating a
// missing source as a CPU-only node.
type CardSource interface {
	NodeCards(nodeName string) ([]model.Card, error)
}

// ClusterCardSource is the optional full-cluster inventory capability used by
// the topology/fragmentation scoring policy. The policy's residual analysis
// needs every card in the cluster, not only the node currently being scored,
// so a CardSource that does not implement AllCards fails closed when policy
// weights are enabled. Legacy scoring never calls AllCards.
type ClusterCardSource interface {
	AllCards() ([]model.Card, error)
}

// StaticCardSource is a deterministic in-memory card source for tests and
// fixture runs. It returns a copy so callers cannot mutate the source.
type StaticCardSource map[string][]model.Card

// NodeCards implements CardSource.
func (s StaticCardSource) NodeCards(nodeName string) ([]model.Card, error) {
	cards, ok := s[nodeName]
	if !ok {
		return nil, fmt.Errorf("kubescheduler: no cards for node %q", nodeName)
	}
	copied := append([]model.Card(nil), cards...)
	if err := model.ValidateCardIdentities(copied); err != nil {
		return nil, fmt.Errorf("kubescheduler: node %q: %w", nodeName, err)
	}
	return copied, nil
}

// AllCards implements ClusterCardSource. It returns a sorted copy of every
// node's cards and validates identities across the whole collection so a
// duplicate card or UUID cannot silently corrupt full-cluster analysis.
func (s StaticCardSource) AllCards() ([]model.Card, error) {
	nodes := make([]string, 0, len(s))
	total := 0
	for node, cards := range s {
		nodes = append(nodes, node)
		total += len(cards)
	}
	sort.Strings(nodes)
	all := make([]model.Card, 0, total)
	for _, node := range nodes {
		all = append(all, s[node]...)
	}
	if len(all) == 0 {
		return nil, fmt.Errorf("kubescheduler: card source has no cards")
	}
	for _, card := range all {
		if strings.TrimSpace(card.ID) == "" {
			return nil, fmt.Errorf("kubescheduler: cluster card source has a card with no id")
		}
	}
	if err := model.ValidateCardIdentities(all); err != nil {
		return nil, fmt.Errorf("kubescheduler: cluster card source: %w", err)
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].Node != all[j].Node {
			return all[i].Node < all[j].Node
		}
		return all[i].ID < all[j].ID
	})
	return all, nil
}

// hasResourceClaims reports whether the pod requests a device through DRA
// claims. Such pods are unmanaged by the lease adapter (every hook passes them
// through), and fromKubePod still refuses to convert one into a lease pod so a
// claim can never be mistaken for a CPU-only workload.
func hasResourceClaims(pod *v1.Pod) bool {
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

// fromKubePod converts the subset of v1.Pod the adapter consumes into the
// shared model.Pod. It mirrors the standard extender contract: GPU slices and
// GPU memory come from requests (init containers use the Kubernetes max rule),
// and the gpu-reconcile/* annotations override them.
func fromKubePod(pod *v1.Pod) (model.Pod, error) {
	if pod == nil {
		return model.Pod{}, fmt.Errorf("kubescheduler: pod is nil")
	}
	id := strings.TrimSpace(pod.Name)
	if namespace := strings.TrimSpace(pod.Namespace); namespace != "" && id != "" {
		id = namespace + "/" + id
	}
	if id == "" {
		id = strings.TrimSpace(string(pod.UID))
	}
	if id == "" {
		return model.Pod{}, fmt.Errorf("kubescheduler: pod has no name or uid")
	}
	if hasResourceClaims(pod) {
		return model.Pod{}, fmt.Errorf("kubescheduler: pod %q uses DRA resource claims; the adapter does not resolve claims", id)
	}
	slices, err := podResource(pod, resourceGPU)
	if err != nil {
		return model.Pod{}, err
	}
	memory, err := podResource(pod, resourceGPUMemoryMiB)
	if err != nil {
		return model.Pod{}, err
	}
	annotations := pod.Annotations
	if raw := strings.TrimSpace(annotations[extender.AnnotationSlices]); raw != "" {
		value, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || value < 0 {
			return model.Pod{}, fmt.Errorf("kubescheduler: pod %q has an invalid %s annotation", id, extender.AnnotationSlices)
		}
		if value < slices {
			return model.Pod{}, fmt.Errorf("kubescheduler: pod %q %s annotation %d is below the requested %d", id, extender.AnnotationSlices, value, slices)
		}
		slices = value
	}
	if raw := strings.TrimSpace(annotations[extender.AnnotationMemoryMiB]); raw != "" {
		value, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || value < 0 {
			return model.Pod{}, fmt.Errorf("kubescheduler: pod %q has an invalid %s annotation", id, extender.AnnotationMemoryMiB)
		}
		if value < memory {
			return model.Pod{}, fmt.Errorf("kubescheduler: pod %q %s annotation %d is below the requested %d", id, extender.AnnotationMemoryMiB, value, memory)
		}
		memory = value
	}
	if slices > maxRequestedSlices {
		return model.Pod{}, fmt.Errorf("kubescheduler: pod %q requests more than %d slices", id, maxRequestedSlices)
	}
	sensitive := false
	if raw := strings.TrimSpace(annotations[extender.AnnotationSensitive]); raw != "" {
		value, err := strconv.ParseBool(raw)
		if err != nil {
			return model.Pod{}, fmt.Errorf("kubescheduler: pod %q has an invalid %s annotation", id, extender.AnnotationSensitive)
		}
		sensitive = value
	}
	priority := 0
	if pod.Spec.Priority != nil {
		priority = int(*pod.Spec.Priority)
	}
	return model.Pod{
		ID:        id,
		PodUID:    strings.TrimSpace(string(pod.UID)),
		Slices:    int(slices),
		MemoryMiB: memory,
		Priority:  priority,
		Tenant:    strings.TrimSpace(annotations[extender.AnnotationTenant]),
		Sensitive: sensitive,
	}, nil
}

func podResource(pod *v1.Pod, name v1.ResourceName) (int64, error) {
	sum := int64(0)
	for i := range pod.Spec.Containers {
		value, err := containerResource(pod, &pod.Spec.Containers[i], name)
		if err != nil {
			return 0, err
		}
		if value > math.MaxInt64-sum {
			return 0, fmt.Errorf("kubescheduler: pod %q %s overflows", pod.Name, name)
		}
		sum += value
	}
	// Restartable init containers (sidecars) run alongside the application
	// containers, so they add to the base request. A regular init container's
	// startup peak includes the application containers, every sidecar (started
	// before or after it) that remains running, and the sidecars declared before
	// it. Kubernetes computes max(app + all sidecars, init_i + sidecars_before_i).
	maxInit := int64(0)
	sidecarsBefore := int64(0)
	for i := range pod.Spec.InitContainers {
		container := &pod.Spec.InitContainers[i]
		value, err := containerResource(pod, container, name)
		if err != nil {
			return 0, err
		}
		if restartsAlways(container) {
			if value > math.MaxInt64-sum {
				return 0, fmt.Errorf("kubescheduler: pod %q %s overflows", pod.Name, name)
			}
			sum += value
			if value > math.MaxInt64-sidecarsBefore {
				return 0, fmt.Errorf("kubescheduler: pod %q %s overflows", pod.Name, name)
			}
			sidecarsBefore += value
			continue
		}
		if value > math.MaxInt64-sidecarsBefore {
			return 0, fmt.Errorf("kubescheduler: pod %q %s overflows", pod.Name, name)
		}
		if peak := value + sidecarsBefore; peak > maxInit {
			maxInit = peak
		}
	}
	if maxInit > sum {
		sum = maxInit
	}
	if quantity, ok := pod.Spec.Overhead[name]; ok {
		value, err := quantityResource(pod.Name, name, quantity)
		if err != nil {
			return 0, err
		}
		if value > math.MaxInt64-sum {
			return 0, fmt.Errorf("kubescheduler: pod %q %s overflows", pod.Name, name)
		}
		sum += value
	}
	return sum, nil
}

func restartsAlways(container *v1.Container) bool {
	return container.RestartPolicy != nil && *container.RestartPolicy == v1.ContainerRestartPolicyAlways
}

func containerResource(pod *v1.Pod, container *v1.Container, name v1.ResourceName) (int64, error) {
	if container.Resources.Requests == nil {
		return 0, nil
	}
	quantity, ok := container.Resources.Requests[name]
	if !ok {
		return 0, nil
	}
	return quantityResource(pod.Name, name, quantity)
}

func quantityResource(podName string, name v1.ResourceName, quantity resource.Quantity) (int64, error) {
	text := quantity.String()
	value, err := extender.ParseIntegerQuantity(text)
	if err != nil {
		return 0, fmt.Errorf("kubescheduler: pod %q %s value %q: %w", podName, name, text, err)
	}
	return value, nil
}
