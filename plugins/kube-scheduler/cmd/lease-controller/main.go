// Command lease-controller reconciles Kubernetes Pod state with admission
// leases. It heartbeats live leases for Running pods and completes or aborts
// them when pods succeed, fail, are deleting, or disappear past a grace window.
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/leaseagent"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/cache"
	"k8s.io/client-go/tools/clientcmd"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("lease-controller", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	admissionURL := fs.String("admission-url", "", "admission service base URL (required)")
	tokenEnv := fs.String("admission-token-env", "ADMISSION_TOKEN", "environment variable holding the admission bearer token; empty means open mode")
	caFile := fs.String("admission-ca", "", "optional PEM CA bundle for an https admission URL")
	admissionTimeout := fs.Duration("admission-timeout", 10*time.Second, "per-request admission timeout")
	kubeconfig := fs.String("kubeconfig", "", "explicit kubeconfig path; empty uses in-cluster config (never implicit ~/.kube/config)")
	namespace := fs.String("namespace", "", "optional single namespace to watch; empty watches all namespaces")
	interval := fs.Duration("interval", 5*time.Second, "periodic reconcile interval; informer events also trigger a pass")
	resync := fs.Duration("resync", 30*time.Second, "pod informer resync period")
	heartbeat := fs.Duration("heartbeat-interval", time.Duration(leaseagent.DefaultHeartbeatIntervalMillis)*time.Millisecond, "minimum heartbeat interval per lease")
	missingGrace := fs.Duration("missing-grace", time.Duration(leaseagent.DefaultMissingGraceMillis)*time.Millisecond, "grace before aborting a lease whose pod UID is missing")
	retryBase := fs.Duration("retry-base", time.Duration(leaseagent.DefaultRetryBaseMillis)*time.Millisecond, "initial retry backoff for failed lease actions")
	retryMax := fs.Duration("retry-max", time.Duration(leaseagent.DefaultRetryMaxMillis)*time.Millisecond, "maximum retry backoff")
	requireTerminalEvidence := fs.Bool("require-terminal-evidence", false, "send PodGone/DeviceReleased evidence when completing active leases")
	deviceReleaseObserver := fs.String("device-release-observer", "", "explicit strict-evidence scope; currently only pod-only is supported (device-bound leases are left to DRA driver unprepare), required with -require-terminal-evidence")
	metricsAddr := fs.String("metrics-addr", "", "optional listen address for /metrics and /healthz")
	once := fs.Bool("once", false, "run one reconcile pass and exit (uses a direct pod list; no informer)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *admissionURL == "" {
		return errors.New("lease-controller: -admission-url is required")
	}
	if *admissionTimeout <= 0 || *interval <= 0 || *resync <= 0 {
		return errors.New("lease-controller: durations must be > 0")
	}
	if *requireTerminalEvidence && *deviceReleaseObserver != "pod-only" {
		return errors.New("lease-controller: -require-terminal-evidence requires -device-release-observer=pod-only; device-bound leases are owned by DRA driver unprepare and cannot be completed by this controller without an independent observer")
	}
	if *deviceReleaseObserver != "" && *deviceReleaseObserver != "pod-only" {
		return fmt.Errorf("lease-controller: unsupported -device-release-observer %q (supported: pod-only)", *deviceReleaseObserver)
	}
	policy := leaseagent.Policy{
		HeartbeatIntervalMillis: heartbeat.Milliseconds(),
		MissingGraceMillis:      missingGrace.Milliseconds(),
		RetryBaseMillis:         retryBase.Milliseconds(),
		RetryMaxMillis:          retryMax.Milliseconds(),
		RequireTerminalEvidence: *requireTerminalEvidence,
	}
	agent, err := leaseagent.New(policy)
	if err != nil {
		return fmt.Errorf("lease-controller: %w", err)
	}
	leaseClient, err := buildAdmissionClient(*admissionURL, os.Getenv(*tokenEnv), *caFile, *admissionTimeout)
	if err != nil {
		return fmt.Errorf("lease-controller: %w", err)
	}
	kubeClient, err := buildKubeClient(*kubeconfig)
	if err != nil {
		return fmt.Errorf("lease-controller: %w", err)
	}
	registry := metrics.New()
	if *metricsAddr != "" {
		stop, err := serveMetrics(*metricsAddr, registry)
		if err != nil {
			return err
		}
		defer stop()
	}
	if *once {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		return reconcileOnce(ctx, directPodSource{client: kubeClient, namespace: *namespace}, leaseClient, agent, time.Now().UnixMilli(), registry)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	factory := informers.NewSharedInformerFactoryWithOptions(kubeClient, *resync, informerOptions(*namespace)...)
	podInformer := factory.Core().V1().Pods().Informer()
	trigger := make(chan struct{}, 1)
	if _, err := podInformer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    func(any) { notify(trigger) },
		UpdateFunc: func(any, any) { notify(trigger) },
		DeleteFunc: func(any) { notify(trigger) },
	}); err != nil {
		return fmt.Errorf("lease-controller: add pod handler: %w", err)
	}
	factory.Start(ctx.Done())
	if !cache.WaitForCacheSync(ctx.Done(), podInformer.HasSynced) {
		return errors.New("lease-controller: pod informer cache did not sync")
	}
	source := kubePodSource{lister: factory.Core().V1().Pods().Lister(), namespace: *namespace}
	ticker := time.NewTicker(*interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		case <-trigger:
		}
		if err := reconcileOnce(ctx, source, leaseClient, agent, time.Now().UnixMilli(), registry); err != nil {
			slog.Warn("lease reconcile failed", "error", err)
		}
	}
}

func notify(ch chan<- struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

func buildAdmissionClient(rawURL, token, caFile string, timeout time.Duration) (*admissionclient.Client, error) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if caFile != "" {
		pem, err := os.ReadFile(caFile)
		if err != nil {
			return nil, fmt.Errorf("read -admission-ca: %w", err)
		}
		roots, err := x509.SystemCertPool()
		if err != nil || roots == nil {
			roots = x509.NewCertPool()
		}
		if !roots.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("-admission-ca %s contains no certificates", caFile)
		}
		transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	}
	httpClient := &http.Client{Timeout: timeout, Transport: transport}
	return admissionclient.NewWithConfig(admissionclient.Config{BaseURL: rawURL, Token: token, HTTPClient: httpClient})
}

func buildKubeClient(kubeconfig string) (kubernetes.Interface, error) {
	var (
		cfg *rest.Config
		err error
	)
	if kubeconfig != "" {
		cfg, err = clientcmd.BuildConfigFromFlags("", kubeconfig)
	} else {
		cfg, err = rest.InClusterConfig()
	}
	if err != nil {
		return nil, fmt.Errorf("build Kubernetes config: %w", err)
	}
	return kubernetes.NewForConfig(cfg)
}

func informerOptions(namespace string) []informers.SharedInformerOption {
	if namespace == "" {
		return nil
	}
	return []informers.SharedInformerOption{informers.WithNamespace(namespace)}
}
