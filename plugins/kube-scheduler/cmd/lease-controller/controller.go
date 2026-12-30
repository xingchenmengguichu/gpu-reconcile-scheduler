package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/leaseagent"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/listers/core/v1"
)

type leaseClient interface {
	StatusLeases(ctx context.Context) ([]model.Lease, error)
	HeartbeatLeaseWithRequestID(ctx context.Context, leaseID, requestID string) (model.Lease, error)
	CompleteLeaseWithRequestID(ctx context.Context, leaseID, requestID string) (model.Lease, error)
	AbortLeaseWithRequestID(ctx context.Context, leaseID, requestID string) (model.Lease, error)
	CompleteLeaseWithEvidence(ctx context.Context, leaseID, requestID string, evidence lease.TerminalEvidence) (model.Lease, error)
	AbortLeaseWithEvidence(ctx context.Context, leaseID, requestID string, evidence lease.TerminalEvidence) (model.Lease, error)
}

type podSource interface {
	ListPods(ctx context.Context) ([]leaseagent.PodObservation, error)
}

type kubePodSource struct {
	lister    v1.PodLister
	namespace string
}

func (s kubePodSource) ListPods(_ context.Context) ([]leaseagent.PodObservation, error) {
	var (
		pods []*corev1.Pod
		err  error
	)
	if s.namespace != "" {
		pods, err = s.lister.Pods(s.namespace).List(labels.Everything())
	} else {
		pods, err = s.lister.List(labels.Everything())
	}
	if err != nil {
		return nil, fmt.Errorf("list pods: %w", err)
	}
	out := make([]leaseagent.PodObservation, 0, len(pods))
	for _, pod := range pods {
		out = append(out, observePod(pod))
	}
	return out, nil
}

// podGetter reads one Pod directly from the Kubernetes API. The observer uses
// it to confirm candidate Pod absence instead of trusting an informer cache
// miss, and compares the returned UID with the lease-bound Pod UID.
type podGetter interface {
	GetPod(ctx context.Context, namespace, name string) (*corev1.Pod, error)
}

type kubePodGetter struct {
	client kubernetes.Interface
}

func (g kubePodGetter) GetPod(ctx context.Context, namespace, name string) (*corev1.Pod, error) {
	return g.client.CoreV1().Pods(namespace).Get(ctx, name, metav1.GetOptions{})
}

// lookupObserverPod distinguishes a missing Pod from a transient API failure.
// found is false for an explicit NotFound or a nil Pod response.
func lookupObserverPod(ctx context.Context, getter podGetter, namespace, name string) (pod *corev1.Pod, found bool, err error) {
	pod, err = getter.GetPod(ctx, namespace, name)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	if pod == nil {
		return nil, false, nil
	}
	return pod, true, nil
}

type directPodSource struct {
	client    kubernetes.Interface
	namespace string
}

func (s directPodSource) ListPods(ctx context.Context) ([]leaseagent.PodObservation, error) {
	list, err := s.client.CoreV1().Pods(s.namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list pods: %w", err)
	}
	out := make([]leaseagent.PodObservation, 0, len(list.Items))
	for i := range list.Items {
		out = append(out, observePod(&list.Items[i]))
	}
	return out, nil
}

func observePod(pod *corev1.Pod) leaseagent.PodObservation {
	if pod == nil {
		return leaseagent.PodObservation{}
	}
	obs := leaseagent.PodObservation{
		Namespace:   pod.Namespace,
		Name:        pod.Name,
		UID:         string(pod.UID),
		NodeName:    pod.Spec.NodeName,
		Phase:       leaseagent.PodPhase(pod.Status.Phase),
		Deleting:    pod.DeletionTimestamp != nil,
		LeaseID:     pod.Annotations[leaseagent.AnnotationLeaseID],
		LeaseCardID: pod.Annotations[leaseagent.AnnotationLeaseCardID],
		LeaseNode:   pod.Annotations[leaseagent.AnnotationLeaseNode],
	}
	if obs.Phase == "" {
		obs.Phase = leaseagent.PodUnknown
	}
	return obs
}

func reconcileOnce(ctx context.Context, pods podSource, client leaseClient, agent *leaseagent.Agent, nowMillis int64, registry *metrics.Registry) error {
	if pods == nil || client == nil || agent == nil {
		return errors.New("lease-controller: pod source, lease client, and agent are required")
	}
	observations, err := pods.ListPods(ctx)
	if err != nil {
		count(registry, "lease_controller_errors_total", metrics.Labels{"operation": "list_pods"})
		return err
	}
	leases, err := client.StatusLeases(ctx)
	if err != nil {
		count(registry, "lease_controller_errors_total", metrics.Labels{"operation": "status_leases"})
		return err
	}
	actions := agent.Plan(nowMillis, leases, observations)
	count(registry, "lease_controller_reconcile_total", metrics.Labels{"outcome": "ok"})
	for _, action := range actions {
		if action.BlockedReason != "" {
			// Strict evidence is missing. Keep the pending action fail-closed
			// without mutating admission and expose the blocked reason.
			slog.Warn("lease action blocked awaiting evidence", "action", action.Kind, "lease", action.LeaseID, "reason", action.Reason, "blocked_reason", action.BlockedReason)
			count(registry, "lease_controller_evidence_blocked_total", metrics.Labels{
				"action": string(action.Kind), "reason": action.BlockedReason,
			})
			count(registry, "lease_controller_actions_total", metrics.Labels{
				"action": string(action.Kind), "outcome": "blocked",
			})
			continue
		}
		actionCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := executeAction(actionCtx, client, action)
		cancel()
		outcome := "ok"
		if err != nil {
			outcome = "error"
			slog.Warn("lease action failed", "action", action.Kind, "lease", action.LeaseID, "reason", action.Reason, "error", err)
		}
		count(registry, "lease_controller_actions_total", metrics.Labels{"action": string(action.Kind), "outcome": outcome})
		agent.Resolve(nowMillis, action, err)
	}
	return nil
}

func executeAction(ctx context.Context, client leaseClient, action leaseagent.Action) error {
	switch action.Kind {
	case leaseagent.ActionHeartbeat:
		_, err := client.HeartbeatLeaseWithRequestID(ctx, action.LeaseID, action.RequestID)
		return err
	case leaseagent.ActionComplete:
		if action.Evidence != nil {
			_, err := client.CompleteLeaseWithEvidence(ctx, action.LeaseID, action.RequestID, *action.Evidence)
			return err
		}
		_, err := client.CompleteLeaseWithRequestID(ctx, action.LeaseID, action.RequestID)
		return err
	case leaseagent.ActionAbort:
		if action.Evidence != nil {
			_, err := client.AbortLeaseWithEvidence(ctx, action.LeaseID, action.RequestID, *action.Evidence)
			return err
		}
		_, err := client.AbortLeaseWithRequestID(ctx, action.LeaseID, action.RequestID)
		return err
	default:
		return fmt.Errorf("lease-controller: unknown action %q", action.Kind)
	}
}

func count(registry *metrics.Registry, name string, labels metrics.Labels) {
	if registry != nil {
		registry.Add(name, labels, 1)
	}
}

// readinessTracker reports whether startup work such as the Pod informer cache
// sync has completed and mirrors that state in lease_controller_ready.
type readinessTracker struct {
	ready    atomic.Bool
	registry *metrics.Registry
}

func newReadinessTracker(registry *metrics.Registry) *readinessTracker {
	tracker := &readinessTracker{registry: registry}
	tracker.set(false)
	return tracker
}

func (t *readinessTracker) set(value bool) {
	if t == nil {
		return
	}
	t.ready.Store(value)
	if t.registry != nil {
		gauge := 0.0
		if value {
			gauge = 1
		}
		metrics.SetLeaseControllerReady(t.registry, gauge)
	}
}

func (t *readinessTracker) isReady() bool {
	if t == nil {
		return false
	}
	return t.ready.Load()
}

func newMetricsMux(registry *metrics.Registry, ready func() bool) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/metrics", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		if registry != nil {
			_ = registry.WritePrometheus(w)
		}
	})
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) {
		if ready != nil && !ready() {
			http.Error(w, "not ready", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	return mux
}

func serveMetrics(addr string, registry *metrics.Registry, ready func() bool) (func(), error) {
	server := &http.Server{Addr: addr, Handler: newMetricsMux(registry, ready), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("lease-controller: listen %s: %w", addr, err)
	}
	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Warn("metrics server stopped", "error", err)
		}
	}()
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = server.Shutdown(ctx)
	}, nil
}
