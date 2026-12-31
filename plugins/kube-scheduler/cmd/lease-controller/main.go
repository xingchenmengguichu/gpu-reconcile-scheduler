// Command lease-controller reconciles Kubernetes Pod state with admission
// leases. The owner role heartbeats live leases and cleans up legacy pending
// leases; the observer role submits complete terminal release evidence using
// the dedicated evidence_observer credential.
//
// Each role is a single-replica, single-writer process without leader election
// or high availability. Strict GPU preemption is not implemented by the closed
// loop: the lease-aware extender rejects it fail-closed. Metrics describe one
// process only.
//
// Observer release evidence is card-baseline scoped and requires every
// snapshot card to carry an explicit declared_source matching
// -device-release-source. A card with more than one live lease is ambiguous
// for a card-wide baseline and fails closed: the observer requires the lease's
// bound Pod UID confirmed gone, no competing live lease on the card, and a
// fresh release sample ordered after that confirmation. The optional
// -device-release-baseline-file supplies per-card thresholds and optional
// card identity assertions; without it the global baseline flags keep the
// single-card compatibility path.
// The active loop sets admission max-live-leases-per-card to one; per-allocation
// device release remains a separate device or allocator probe boundary.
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
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/internal/version"
	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/leaseagent"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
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
	fs := flag.NewFlagSet("lease-controller", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	showVersion := fs.Bool("version", false, "print the build version and exit")
	role := fs.String("role", "owner", "controller role: owner (status, heartbeat, legacy pending cleanup) or observer (complete terminal evidence only)")
	admissionURL := fs.String("admission-url", "", "admission service base URL (required)")
	tokenEnv := fs.String("admission-token-env", "", "environment variable holding the admission bearer token; default ADMISSION_TOKEN for owner and ADMISSION_OBSERVER_TOKEN for observer; empty after default means open mode")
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
	requireTerminalEvidence := fs.Bool("require-terminal-evidence", false, "owner role: defer evidence-bound terminal actions to the observer; observer role always requires complete terminal evidence")
	deviceReleaseSnapshot := fs.String("device-release-snapshot", "", "telemetry snapshot path for independent device-release observation (required for observer role)")
	deviceReleaseSnapshotDir := fs.String("device-release-snapshot-dir", "", "directory of per-node *.json telemetry snapshots for independent device-release observation; mutually exclusive with -device-release-snapshot")
	deviceReleaseSource := fs.String("device-release-source", "", "expected declared_source provenance for device-release snapshots: static-capacity or allocator (required for observer role)")
	deviceReleaseMaxAge := fs.Duration("device-release-max-age", 30*time.Second, "maximum telemetry snapshot age for device-release observation")
	evidenceMaxAge := fs.Duration("evidence-max-age", 30*time.Second, "maximum age of terminal evidence accepted at admission commit")
	deviceReleaseBaselineUsedMiB := fs.Int64("device-release-baseline-used-mib", 0, "measured used memory at or below which the leased card counts as released")
	deviceReleaseBaselineUsedSlices := fs.Int("device-release-baseline-used-slices", 0, "measured used slices at or below which the leased card counts as released")
	deviceReleaseBaselineFile := fs.String("device-release-baseline-file", "", "optional strict JSON per-card release baseline file; when set, each snapshot card requires an explicit entry with optional matching uuid/pci_address instead of the global baseline flags")
	leaseReadURL := fs.String("lease-read-url", "", "observer role: read-only admission base URL for GET /live-leases (required for observer role)")
	leaseReadTokenEnv := fs.String("lease-read-token-env", "ADMISSION_READ_TOKEN", "observer role: environment variable holding the read-only admission bearer token; empty means open mode")
	leaseReadCA := fs.String("lease-read-ca", "", "observer role: optional PEM CA bundle for an https lease-read URL; empty reuses -admission-ca")
	metricsAddr := fs.String("metrics-addr", "", "optional listen address for /metrics, /healthz, and /readyz")
	once := fs.Bool("once", false, "run one reconcile pass and exit (uses a direct pod list; no informer)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *showVersion {
		fmt.Fprintf(stdout, "lease-controller %s\n", version.Version)
		return nil
	}
	if *role != "owner" && *role != "observer" {
		return fmt.Errorf("lease-controller: unsupported -role %q (supported: owner, observer)", *role)
	}
	if *admissionURL == "" {
		return errors.New("lease-controller: -admission-url is required")
	}
	if *admissionTimeout <= 0 || *interval <= 0 || *resync <= 0 {
		return errors.New("lease-controller: durations must be > 0")
	}
	tokenEnvName := *tokenEnv
	if tokenEnvName == "" {
		if *role == "observer" {
			tokenEnvName = "ADMISSION_OBSERVER_TOKEN"
		} else {
			tokenEnvName = "ADMISSION_TOKEN"
		}
	}
	if *evidenceMaxAge <= 0 {
		return errors.New("lease-controller: -evidence-max-age must be > 0")
	}
	policy := leaseagent.Policy{
		HeartbeatIntervalMillis: heartbeat.Milliseconds(),
		MissingGraceMillis:      missingGrace.Milliseconds(),
		RetryBaseMillis:         retryBase.Milliseconds(),
		RetryMaxMillis:          retryMax.Milliseconds(),
		EvidenceMaxAgeMillis:    evidenceMaxAge.Milliseconds(),
		RequireTerminalEvidence: *requireTerminalEvidence,
		DeferTerminalEvidence:   *role == "owner" && *requireTerminalEvidence,
	}
	if *role == "observer" {
		policy.RequireTerminalEvidence = true
		policy.DeferTerminalEvidence = false
		if strings.TrimSpace(*deviceReleaseSnapshot) == "" && strings.TrimSpace(*deviceReleaseSnapshotDir) == "" {
			return errors.New("lease-controller: observer role requires -device-release-snapshot or -device-release-snapshot-dir")
		}
		if strings.TrimSpace(*deviceReleaseSnapshot) != "" && strings.TrimSpace(*deviceReleaseSnapshotDir) != "" {
			return errors.New("lease-controller: -device-release-snapshot and -device-release-snapshot-dir are mutually exclusive")
		}
		declaredSource := strings.TrimSpace(*deviceReleaseSource)
		if !model.KnownDeclaredSource(declaredSource) {
			return fmt.Errorf("lease-controller: observer role requires -device-release-source (static-capacity or allocator), got %q", *deviceReleaseSource)
		}
		if *deviceReleaseMaxAge <= 0 {
			return errors.New("lease-controller: -device-release-max-age must be > 0")
		}
		if *deviceReleaseBaselineUsedMiB < 0 || *deviceReleaseBaselineUsedSlices < 0 {
			return errors.New("lease-controller: device-release baselines must be >= 0")
		}
		if strings.TrimSpace(*leaseReadURL) == "" {
			return errors.New("lease-controller: observer role requires -lease-read-url")
		}
	}
	agent, err := leaseagent.New(policy)
	if err != nil {
		return fmt.Errorf("lease-controller: %w", err)
	}
	var releaseProbe deviceReleaseProbe
	if *role == "observer" {
		source := telemetrySnapshotDeviceReleaseSource{
			Path:               *deviceReleaseSnapshot,
			Dir:                *deviceReleaseSnapshotDir,
			DeclaredSource:     strings.TrimSpace(*deviceReleaseSource),
			MaxAgeMillis:       deviceReleaseMaxAge.Milliseconds(),
			BaselineFile:       *deviceReleaseBaselineFile,
			BaselineUsedMiB:    *deviceReleaseBaselineUsedMiB,
			BaselineUsedSlices: *deviceReleaseBaselineUsedSlices,
		}
		if err := source.Validate(); err != nil {
			return fmt.Errorf("lease-controller: %w", err)
		}
		releaseProbe = source
	}
	leaseClient, err := buildAdmissionClient(*admissionURL, os.Getenv(tokenEnvName), *caFile, *admissionTimeout)
	if err != nil {
		return fmt.Errorf("lease-controller: %w", err)
	}
	var liveReader liveLeaseReader
	if *role == "observer" {
		readCA := *leaseReadCA
		if readCA == "" {
			readCA = *caFile
		}
		readClient, err := buildAdmissionClient(*leaseReadURL, os.Getenv(*leaseReadTokenEnv), readCA, *admissionTimeout)
		if err != nil {
			return fmt.Errorf("lease-controller: lease read client: %w", err)
		}
		liveReader = readClient
	}
	kubeClient, err := buildKubeClient(*kubeconfig)
	if err != nil {
		return fmt.Errorf("lease-controller: %w", err)
	}
	registry := metrics.New()
	readiness := newReadinessTracker(registry)
	if *metricsAddr != "" {
		stop, err := serveMetrics(*metricsAddr, registry, readiness.isReady)
		if err != nil {
			return err
		}
		defer stop()
	}
	reconcile := func(ctx context.Context, source podSource, nowMillis int64) error {
		return reconcileOnce(ctx, source, leaseClient, agent, nowMillis, registry)
	}
	if *role == "observer" {
		observer := newObserverReconciler(leaseClient, liveReader, releaseProbe, agent, registry)
		observer.namespace = *namespace
		observer.podLookup = kubePodGetter{client: kubeClient}
		reconcile = func(ctx context.Context, source podSource, nowMillis int64) error {
			return reconcileObserverSource(ctx, source, observer, nowMillis, registry)
		}
	}
	if *once {
		readiness.set(true)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		return reconcile(ctx, directPodSource{client: kubeClient, namespace: *namespace}, time.Now().UnixMilli())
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
	readiness.set(true)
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
		if err := reconcile(ctx, source, time.Now().UnixMilli()); err != nil {
			slog.Warn("lease reconcile failed", "error", err)
		}
	}
}

func reconcileObserverSource(ctx context.Context, source podSource, observer *observerReconciler, nowMillis int64, registry *metrics.Registry) error {
	if source == nil || observer == nil {
		return errors.New("lease-controller: observer pod source and reconciler are required")
	}
	observations, err := source.ListPods(ctx)
	if err != nil {
		count(registry, "lease_controller_errors_total", metrics.Labels{"operation": "list_pods"})
		return err
	}
	return observer.Reconcile(ctx, observations, nowMillis)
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
