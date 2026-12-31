// Command lease-gate-controller enrolls GPU Pods carrying the scheduling gate
// gpu-reconcile/lease-bound into the single-node active lease loop. It reserves
// a pending admission lease, binds the real Pod UID, activates the lease, writes
// the lease identity annotations to the Pod, and removes the scheduling gate.
// An optional mutating admission webhook in the same binary injects the gate on
// Pod CREATE and, when -webhook-scheduler-name is set, enrolls matching GPU
// Pods into the configured closed-loop scheduler while rejecting GPU Pods that
// explicitly request another scheduler unless an exemption label matches.
//
// The command is a single-replica, single-writer controller without leader
// election or high availability. Strict GPU preemption is rejected by the
// lease-aware extender; this controller never plans preemption. Metrics and
// probes describe one process only.
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/internal/version"
	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"k8s.io/apimachinery/pkg/util/validation"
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
	return runWithOutput(args, os.Stdout)
}

func runWithOutput(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("lease-gate-controller", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	showVersion := fs.Bool("version", false, "print the build version and exit")
	admissionURL := fs.String("admission-url", "", "admission service base URL (required for controller mode)")
	tokenEnv := fs.String("admission-token-env", "ADMISSION_TOKEN", "environment variable holding the owner admission bearer token; empty means open mode")
	admissionCA := fs.String("admission-ca", "", "optional PEM CA bundle for an https admission URL")
	admissionTimeout := fs.Duration("admission-timeout", 10*time.Second, "per-request admission timeout")
	kubeconfig := fs.String("kubeconfig", "", "explicit kubeconfig path; empty uses in-cluster config (never implicit ~/.kube/config)")
	namespace := fs.String("namespace", "", "optional single namespace to watch; empty watches all namespaces")
	node := fs.String("node", "", "single node scope; empty discovers the unique cluster node and fails closed when it cannot be determined")
	card := fs.String("card", "", "single card ID scope (required for controller mode)")
	interval := fs.Duration("interval", 5*time.Second, "periodic reconcile interval; informer events also trigger a pass")
	resync := fs.Duration("resync", 30*time.Second, "pod informer resync period")
	retryBase := fs.Duration("retry-base", defaultRetryBase, "initial retry backoff for failed pod lease steps")
	retryMax := fs.Duration("retry-max", defaultRetryMax, "maximum retry backoff")
	unscheduledTimeout := fs.Duration("unscheduled-timeout", 0, "opt-in: delete an unscheduled Pod holding an active or bound-pending lease after this duration since lease activation or pod bind; 0 disables")
	once := fs.Bool("once", false, "run one reconcile pass and exit (uses a direct pod list; no informer)")
	webhookListen := fs.String("webhook-listen", "", "optional listen address for the mutating Pod admission webhook; empty disables the webhook server")
	webhookCert := fs.String("webhook-cert", "", "PEM certificate path for the webhook TLS listener")
	webhookKey := fs.String("webhook-key", "", "PEM private key path for the webhook TLS listener")
	webhookSchedulerName := fs.String("webhook-scheduler-name", "", "closed-loop schedulerName to assign to matching GPU Pods at admission; empty keeps the gate-only webhook path")
	webhookEnforceScheduler := fs.Bool("webhook-enforce-scheduler", true, "when -webhook-scheduler-name is set, deny GPU Pods that explicitly request another scheduler unless an exemption label matches; false passes them through unchanged")
	webhookExemptionLabel := fs.String("webhook-exemption-label", "", "optional key=value Pod label that exempts a matching GPU Pod from scheduler enforcement and enrollment; requires -webhook-scheduler-name")
	webhookExemptNamespaces := fs.String("webhook-exempt-namespaces", "", "optional comma-separated Pod namespaces that pass through unchanged without scheduler enforcement, enrollment, or scheduling-gate injection; requires -webhook-scheduler-name")
	metricsAddr := fs.String("metrics-addr", "", "optional listen address for /metrics, /healthz, and /readyz; single-replica process metrics only, with no leader election or high availability")
	multiCard := fs.Bool("multi-card", false, "enable the experimental multi-card DRA path: webhook claim enrollment and per-card admission selection; -card is not required in this mode")
	claimDriver := fs.String("claim-driver", "dra.gpu-reconcile.io", "DRA driver name pinned in generated ResourceClaim selectors (multi-card mode)")
	claimDeviceClass := fs.String("claim-device-class", "gpu-reconcile", "DRA DeviceClass name referenced by generated ResourceClaims (multi-card mode)")
	claimAttributeDomain := fs.String("claim-attribute-domain", "gpu-reconcile.io", "ResourceSlice attribute domain pinned in generated ResourceClaim selectors (multi-card mode)")
	claimPrefix := fs.String("claim-prefix", "gpu-reconcile", "deterministic ResourceClaim name prefix in multi-card mode (DNS label, at most 40 characters)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *showVersion {
		fmt.Fprintf(stdout, "lease-gate-controller %s\n", version.Version)
		return nil
	}
	controllerEnabled := strings.TrimSpace(*admissionURL) != ""
	webhookEnabled := strings.TrimSpace(*webhookListen) != ""
	if !controllerEnabled && !webhookEnabled {
		return errors.New("lease-gate-controller: -admission-url or -webhook-listen is required")
	}
	if webhookEnabled {
		if strings.TrimSpace(*webhookCert) == "" || strings.TrimSpace(*webhookKey) == "" {
			return errors.New("lease-gate-controller: -webhook-listen requires -webhook-cert and -webhook-key")
		}
	}
	schedulerName := strings.TrimSpace(*webhookSchedulerName)
	if schedulerName != "" && !webhookEnabled {
		return errors.New("lease-gate-controller: -webhook-scheduler-name requires -webhook-listen")
	}
	if *multiCard && webhookEnabled && schedulerName == "" {
		return errors.New("lease-gate-controller: -multi-card with -webhook-listen requires -webhook-scheduler-name")
	}
	if *multiCard {
		if strings.TrimSpace(*claimDriver) == "" || strings.TrimSpace(*claimDeviceClass) == "" || strings.TrimSpace(*claimAttributeDomain) == "" {
			return errors.New("lease-gate-controller: -claim-driver, -claim-device-class, and -claim-attribute-domain must be non-empty")
		}
		prefix := strings.TrimSpace(*claimPrefix)
		if prefix == "" || len(prefix) > 40 || len(validation.IsDNS1123Label(prefix)) > 0 {
			return errors.New("lease-gate-controller: -claim-prefix must be a DNS label of at most 40 characters")
		}
	}
	exemptionKey, exemptionValue, exemptionSet, err := parseWebhookExemptionLabel(*webhookExemptionLabel)
	if err != nil {
		return err
	}
	if exemptionSet && schedulerName == "" {
		return errors.New("lease-gate-controller: -webhook-exemption-label requires -webhook-scheduler-name")
	}
	exemptNamespaces, err := parseWebhookExemptNamespaces(*webhookExemptNamespaces)
	if err != nil {
		return err
	}
	if len(exemptNamespaces) > 0 && schedulerName == "" {
		return errors.New("lease-gate-controller: -webhook-exempt-namespaces requires -webhook-scheduler-name")
	}
	if *unscheduledTimeout < 0 {
		return errors.New("lease-gate-controller: -unscheduled-timeout must be >= 0")
	}
	if *unscheduledTimeout > 0 && (*unscheduledTimeout).Milliseconds() == 0 {
		return errors.New("lease-gate-controller: -unscheduled-timeout must be 0 or at least 1ms")
	}
	if *unscheduledTimeout > 0 && !controllerEnabled {
		return errors.New("lease-gate-controller: -unscheduled-timeout requires controller mode")
	}
	if controllerEnabled {
		if !*multiCard && strings.TrimSpace(*card) == "" {
			return errors.New("lease-gate-controller: -card is required")
		}
		if *admissionTimeout <= 0 || *interval <= 0 || *resync <= 0 || *retryBase <= 0 || *retryMax <= 0 {
			return errors.New("lease-gate-controller: durations must be > 0")
		}
		if *retryBase > *retryMax {
			return errors.New("lease-gate-controller: -retry-base must not exceed -retry-max")
		}
		if *once && webhookEnabled {
			return errors.New("lease-gate-controller: -once cannot be combined with -webhook-listen")
		}
	}
	var (
		kubeClient    kubernetes.Interface
		leaseClient   admissionClient
		multiCardOpts *multiCardOptions
	)
	if controllerEnabled {
		var err error
		token := os.Getenv(*tokenEnv)
		leaseClient, err = buildAdmissionClient(*admissionURL, token, *admissionCA, *admissionTimeout)
		if err != nil {
			return fmt.Errorf("lease-gate-controller: %w", err)
		}
		if *multiCard {
			selectionHTTP, selectionErr := buildSelectionClient(*admissionURL, token, *admissionCA, *admissionTimeout)
			if selectionErr != nil {
				return fmt.Errorf("lease-gate-controller: %w", selectionErr)
			}
			multiCardOpts = &multiCardOptions{
				DriverName: strings.TrimSpace(*claimDriver), DeviceClassName: strings.TrimSpace(*claimDeviceClass),
				AttributeDomain: strings.TrimSpace(*claimAttributeDomain), ClaimPrefix: strings.TrimSpace(*claimPrefix),
				Selection: selectionHTTP,
			}
		}
		kubeClient, err = buildKubeClient(*kubeconfig)
		if err != nil {
			return fmt.Errorf("lease-gate-controller: %w", err)
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	registry := metrics.New()
	readiness := newReadinessTracker(registry)
	if controllerEnabled && *once {
		passCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		controller := newController(kubeClient, directPodSource{client: kubeClient, namespace: *namespace}, leaseClient, *node, *card, *retryBase, *retryMax)
		controller.namespace = *namespace
		controller.unscheduledTimeout = *unscheduledTimeout
		controller.registry = registry
		controller.multiCard = multiCardOpts
		return controller.ReconcileOnce(passCtx)
	}
	webhookCfg := webhookConfig{
		SchedulerName:        schedulerName,
		EnforceScheduler:     *webhookEnforceScheduler,
		ExemptionLabelKey:    exemptionKey,
		ExemptionLabelValue:  exemptionValue,
		ExemptNamespaces:     exemptNamespaces,
		Registry:             registry,
		MultiCard:            *multiCard,
		MultiCardClaimPrefix: strings.TrimSpace(*claimPrefix),
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	errCh := make(chan error, 3)
	components := 0
	if strings.TrimSpace(*metricsAddr) != "" {
		components++
		addr := strings.TrimSpace(*metricsAddr)
		go func() {
			errCh <- serveGateMetrics(runCtx, addr, registry, readiness.isReady)
		}()
	}
	if webhookEnabled {
		components++
		listen, certFile, keyFile := *webhookListen, *webhookCert, *webhookKey
		go func() {
			errCh <- serveWebhookWithConfig(runCtx, listen, certFile, keyFile, webhookCfg)
		}()
	}
	if controllerEnabled {
		components++
		go func() {
			errCh <- runControllerLoop(runCtx, kubeClient, leaseClient, *namespace, *node, *card, *interval, *resync, *retryBase, *retryMax, *unscheduledTimeout, registry, readiness, multiCardOpts)
		}()
	} else if webhookEnabled {
		readiness.set(true)
	}
	if components == 0 {
		return nil
	}
	select {
	case <-runCtx.Done():
		return nil
	case err := <-errCh:
		cancel()
		if err != nil && !errors.Is(err, context.Canceled) {
			return err
		}
		return nil
	}
}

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
		metrics.SetLeaseGateControllerReady(t.registry, gauge)
	}
}

func (t *readinessTracker) isReady() bool {
	if t == nil {
		return false
	}
	return t.ready.Load()
}

func runControllerLoop(ctx context.Context, kubeClient kubernetes.Interface, leaseClient admissionClient, namespace, node, card string, interval, resync, retryBase, retryMax, unscheduledTimeout time.Duration, registry *metrics.Registry, readiness *readinessTracker, multiCardOpts *multiCardOptions) error {
	factory := informers.NewSharedInformerFactoryWithOptions(kubeClient, resync, informerOptions(namespace)...)
	podInformer := factory.Core().V1().Pods().Informer()
	trigger := make(chan struct{}, 1)
	if _, err := podInformer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    func(any) { notify(trigger) },
		UpdateFunc: func(any, any) { notify(trigger) },
		DeleteFunc: func(any) { notify(trigger) },
	}); err != nil {
		return fmt.Errorf("lease-gate-controller: add pod handler: %w", err)
	}
	factory.Start(ctx.Done())
	if !cache.WaitForCacheSync(ctx.Done(), podInformer.HasSynced) {
		if ctx.Err() != nil {
			return nil
		}
		return errors.New("lease-gate-controller: pod informer cache did not sync")
	}
	controller := newController(kubeClient, kubePodSource{lister: factory.Core().V1().Pods().Lister(), namespace: namespace}, leaseClient, node, card, retryBase, retryMax)
	controller.namespace = namespace
	controller.unscheduledTimeout = unscheduledTimeout
	controller.registry = registry
	controller.multiCard = multiCardOpts
	readiness.set(true)
	if err := controller.ReconcileOnce(ctx); err != nil {
		slog.Warn("lease gate reconcile failed", "error", err)
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		case <-trigger:
		}
		if err := controller.ReconcileOnce(ctx); err != nil {
			slog.Warn("lease gate reconcile failed", "error", err)
		}
	}
}

func notify(trigger chan<- struct{}) {
	select {
	case trigger <- struct{}{}:
	default:
	}
}

func serveWebhook(ctx context.Context, addr, certFile, keyFile string) error {
	return serveWebhookWithConfig(ctx, addr, certFile, keyFile, webhookConfig{})
}

func serveWebhookWithConfig(ctx context.Context, addr, certFile, keyFile string, config webhookConfig) error {
	_, errCh, err := startWebhookWithConfig(ctx, addr, certFile, keyFile, config)
	if err != nil {
		return err
	}
	return <-errCh
}

func startWebhook(ctx context.Context, addr, certFile, keyFile string) (net.Addr, <-chan error, error) {
	return startWebhookWithConfig(ctx, addr, certFile, keyFile, webhookConfig{})
}

func startWebhookWithConfig(ctx context.Context, addr, certFile, keyFile string, config webhookConfig) (net.Addr, <-chan error, error) {
	certificate, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, nil, fmt.Errorf("lease-gate-controller: load webhook TLS certificate: %w", err)
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, nil, fmt.Errorf("lease-gate-controller: listen %s: %w", addr, err)
	}
	errCh := make(chan error, 1)
	go func() {
		errCh <- serveWebhookListener(ctx, listener, certificate, config)
	}()
	return listener.Addr(), errCh, nil
}

func serveWebhookListener(ctx context.Context, listener net.Listener, certificate tls.Certificate, config webhookConfig) error {
	tlsConfig := &tls.Config{
		Certificates: []tls.Certificate{certificate},
		MinVersion:   tls.VersionTLS12,
	}
	server := &http.Server{
		Handler:           newWebhookMuxWithConfig(config),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
	}()
	err := server.Serve(tls.NewListener(listener, tlsConfig))
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("lease-gate-controller: webhook server: %w", err)
	}
	return nil
}

func newGateMetricsMux(registry *metrics.Registry, ready func() bool) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/metrics", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		if registry != nil {
			_ = registry.WritePrometheus(w)
		}
	})
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) {
		if ready != nil && !ready() {
			http.Error(w, "not ready", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	return mux
}

func serveGateMetrics(ctx context.Context, addr string, registry *metrics.Registry, ready func() bool) error {
	_, errCh, err := startGateMetrics(ctx, addr, registry, ready)
	if err != nil {
		return err
	}
	return <-errCh
}

func startGateMetrics(ctx context.Context, addr string, registry *metrics.Registry, ready func() bool) (net.Addr, <-chan error, error) {
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, nil, fmt.Errorf("lease-gate-controller: listen %s: %w", addr, err)
	}
	server := &http.Server{
		Handler:           newGateMetricsMux(registry, ready),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
	}()
	go func() {
		err := server.Serve(listener)
		if errors.Is(err, http.ErrServerClosed) {
			errCh <- nil
			return
		}
		if err != nil {
			errCh <- fmt.Errorf("lease-gate-controller: metrics server: %w", err)
			return
		}
		errCh <- nil
	}()
	return listener.Addr(), errCh, nil
}

func buildAdmissionHTTPClient(caFile string, timeout time.Duration) (*http.Client, error) {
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
	return &http.Client{Timeout: timeout, Transport: transport}, nil
}

func buildAdmissionClient(rawURL, token, caFile string, timeout time.Duration) (*admissionclient.Client, error) {
	httpClient, err := buildAdmissionHTTPClient(caFile, timeout)
	if err != nil {
		return nil, err
	}
	return admissionclient.NewWithConfig(admissionclient.Config{BaseURL: rawURL, Token: token, HTTPClient: httpClient})
}

func buildSelectionClient(rawURL, token, caFile string, timeout time.Duration) (*selectionHTTPClient, error) {
	httpClient, err := buildAdmissionHTTPClient(caFile, timeout)
	if err != nil {
		return nil, err
	}
	return newSelectionHTTPClient(rawURL, token, httpClient)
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
