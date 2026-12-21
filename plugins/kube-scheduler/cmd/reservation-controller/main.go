// Command reservation-controller owns the single-host reservation queue
// lifecycle: it reloads card telemetry, replans requests, creates pending
// admission leases in hold windows, activates due leases, sends pre-start
// reminders through an idempotent outbox, and synchronizes terminal leases
// back into the queue.
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/dra"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/notify"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/placement"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/topology"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/plugins/kube-scheduler/claim"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("reservation-controller", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	admissionURL := fs.String("admission-url", "", "admission service base URL (required)")
	tokenEnv := fs.String("admission-token-env", "ADMISSION_TOKEN", "environment variable holding the admission bearer token; empty means open mode")
	caFile := fs.String("admission-ca", "", "optional PEM CA bundle for an https admission URL")
	admissionTimeout := fs.Duration("admission-timeout", 10*time.Second, "per-request admission timeout")
	queueFile := fs.String("queue-file", "", "reservation queue JSON file (required; single-writer)")
	notificationsFile := fs.String("notifications-file", "", "notification outbox JSON file (required; single-writer)")
	snapshotPath := fs.String("telemetry-snapshot", "", "card telemetry snapshot JSON reloaded on each pass (required)")
	topologyFile := fs.String("topology-file", "", "optional topology JSON file for constraints/ranking")
	deviceMapFile := fs.String("device-map", "", "optional strict DRA device mapping file supplying exact device/partition candidates")
	marginMiB := fs.Int64("margin-mib", 512, "reconciliation margin in MiB")
	maxAge := fs.Duration("max-age", 10*time.Second, "maximum telemetry sample age; zero disables the age check")
	interferenceWeight := fs.Float64("interference-weight", 1, "scoring interference weight")
	gapWeight := fs.Float64("gap-weight", 1, "scoring gap weight")
	packingWeight := fs.Float64("packing-weight", 0.5, "scoring packing weight")
	holdBefore := fs.Duration("hold-before", 5*time.Minute, "create a pending lease this long before the scheduled start")
	holdSafePlanning := fs.Bool("hold-safe-planning", false, "validate the full hold and execution interval before planning a booking")
	strictHardEnd := fs.Bool("strict-hard-end", false, "keep active leases blocking past hard end and stop active managed Pods at hard end while waiting for terminal evidence")
	reminderLead := fs.Duration("reminder-lead", 10*time.Minute, "send the pre-start reminder this long before start; must exceed -hold-before")
	searchHorizon := fs.Duration("search-horizon", 24*time.Hour, "how far ahead the planner may search")
	interval := fs.Duration("interval", 5*time.Second, "reconcile interval")
	podStartTimeout := fs.Duration("pod-start-timeout", 2*time.Minute, "how long a managed Pod may stay missing or unscheduled before its pending hold is released and replanned")
	keepTerminal := fs.Int("keep-terminal", 500, "number of terminal outbox messages retained after pruning")
	requeueFailed := fs.Bool("requeue-failed", false, "requeue all failed outbox notifications and exit (requires -notifications-file)")
	metricsAddr := fs.String("metrics-addr", "", "optional listen address for /metrics, /healthz, and authenticated control endpoints")
	metricsTLSCert := fs.String("metrics-tls-cert", "", "optional PEM certificate path enabling HTTPS on the metrics/control listener")
	metricsTLSKey := fs.String("metrics-tls-key", "", "optional PEM private key path enabling HTTPS on the metrics/control listener")
	controlTokenEnv := fs.String("control-token-env", "RESERVATION_CONTROL_TOKEN", "environment variable holding the bearer token for /v1/submit and /v1/cancel; empty disables the control endpoints")
	once := fs.Bool("once", false, "run one reconcile pass and exit")
	smtpAddr := fs.String("smtp-addr", "", "SMTP server address; empty keeps notifications in dry-run mode")
	smtpHost := fs.String("smtp-host", "", "SMTP TLS server name; empty derives from -smtp-addr")
	smtpFrom := fs.String("smtp-from", "", "SMTP From address; required when -smtp-addr is set")
	smtpRequireTLS := fs.Bool("smtp-require-tls", true, "require STARTTLS on the SMTP connection")
	smtpCA := fs.String("smtp-ca", "", "optional PEM CA bundle for SMTP STARTTLS")
	smtpUserEnv := fs.String("smtp-username-env", "SMTP_USERNAME", "environment variable holding the SMTP username")
	smtpPassEnv := fs.String("smtp-password-env", "SMTP_PASSWORD", "environment variable holding the SMTP password")
	smtpPassFile := fs.String("smtp-password-file", "", "optional secret file holding the SMTP password; takes precedence over the password environment variable")
	smtpTimeout := fs.Duration("smtp-timeout", 10*time.Second, "SMTP dial/IO timeout")
	createWorkloads := fs.Bool("create-workloads", false, "create exact ResourceClaims at hold and Pods at start through the Kubernetes API")
	driverName := fs.String("driver-name", "dra.gpu-reconcile.io", "DRA driver name used in exact selectors")
	deviceClass := fs.String("device-class", "gpu-reconcile", "DeviceClass name used in ResourceClaims")
	attributeDomain := fs.String("attribute-domain", "gpu-reconcile.io", "ResourceSlice attribute domain used by exact selectors")
	deviceType := fs.String("device-type", "fake-gpu", "ResourceSlice type attribute value used by exact selectors")
	kubeconfig := fs.String("kubeconfig", "", "explicit kubeconfig path when -create-workloads is enabled; empty uses in-cluster config")
	workloadNamespace := fs.String("workload-namespace", "default", "namespace for controller-managed ResourceClaims and Pods")
	allowedPodImages := fs.String("allowed-pod-images", "", "comma-separated allowlist of workload container images accepted from submit requests; empty allows any image (local/demo only)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *requeueFailed {
		if *notificationsFile == "" {
			return errors.New("reservation-controller: -requeue-failed requires -notifications-file")
		}
		locks, lockErr := acquireWriterLocks(*notificationsFile)
		if lockErr != nil {
			return fmt.Errorf("reservation-controller: %w", lockErr)
		}
		defer releaseLocks(locks)
		outbox, err := notify.NewOutbox(*notificationsFile, nil)
		if err != nil {
			return fmt.Errorf("reservation-controller: %w", err)
		}
		count, err := outbox.RequeueFailed()
		if err != nil {
			return fmt.Errorf("reservation-controller: requeue failed notifications: %w", err)
		}
		fmt.Fprintf(os.Stdout, "requeued %d failed notification(s)\n", count)
		return nil
	}
	if *admissionURL == "" {
		return errors.New("reservation-controller: -admission-url is required")
	}
	if *queueFile == "" || *notificationsFile == "" || *snapshotPath == "" {
		return errors.New("reservation-controller: -queue-file, -notifications-file, and -telemetry-snapshot are required")
	}
	if *queueFile == *notificationsFile {
		return errors.New("reservation-controller: -queue-file and -notifications-file must differ")
	}
	if *admissionTimeout <= 0 || *interval <= 0 || *smtpTimeout <= 0 {
		return errors.New("reservation-controller: timeouts and interval must be > 0")
	}
	if *podStartTimeout < 0 {
		return errors.New("reservation-controller: -pod-start-timeout must be >= 0")
	}
	if (*metricsTLSCert == "") != (*metricsTLSKey == "") {
		return errors.New("reservation-controller: -metrics-tls-cert and -metrics-tls-key must be set together")
	}
	if *marginMiB < 0 || *maxAge < 0 {
		return errors.New("reservation-controller: -margin-mib and -max-age must be >= 0")
	}
	if *holdBefore <= 0 || *reminderLead <= 0 || *searchHorizon <= 0 {
		return errors.New("reservation-controller: -hold-before, -reminder-lead, and -search-horizon must be > 0")
	}
	if holdBefore.Milliseconds() <= 0 || reminderLead.Milliseconds() <= 0 || searchHorizon.Milliseconds() <= 0 {
		return errors.New("reservation-controller: durations must be at least 1ms")
	}
	if *reminderLead <= *holdBefore {
		return errors.New("reservation-controller: -reminder-lead must be greater than -hold-before so reminders precede the hold window")
	}
	if *keepTerminal < 0 {
		return errors.New("reservation-controller: -keep-terminal must be >= 0")
	}
	if *createWorkloads {
		if *deviceMapFile == "" {
			return errors.New("reservation-controller: -create-workloads requires -device-map for exact device targets")
		}
		if *driverName == "" || *deviceClass == "" {
			return errors.New("reservation-controller: -driver-name and -device-class must be non-empty with -create-workloads")
		}
		if *workloadNamespace == "" {
			return errors.New("reservation-controller: -workload-namespace must be non-empty with -create-workloads")
		}
	}
	weights := scoring.Weights{Interference: *interferenceWeight, Gap: *gapWeight, Packing: *packingWeight}
	if !validWeights(weights) {
		return errors.New("reservation-controller: scoring weights must be finite, >= 0, and sum to > 0")
	}
	var topo *topology.Topology
	if *topologyFile != "" {
		spec, err := topology.LoadSpec(*topologyFile)
		if err != nil {
			return fmt.Errorf("reservation-controller: topology file: %w", err)
		}
		loaded, err := topology.New(spec)
		if err != nil {
			return fmt.Errorf("reservation-controller: topology file: %w", err)
		}
		topo = loaded
	}
	var devices []placement.Device
	if *deviceMapFile != "" {
		set, err := dra.LoadCardMappings(*deviceMapFile)
		if err != nil {
			return fmt.Errorf("reservation-controller: device map: %w", err)
		}
		for _, mapping := range set.Mappings() {
			devices = append(devices, placement.Device{
				PoolID: mapping.Pool, DeviceID: mapping.Device, PartitionID: mapping.PartitionID,
				CardID: mapping.CardID, CapacitySlices: mapping.SliceCount, CapacityMemoryMiB: mapping.MemoryMiB,
				Healthy: true,
			})
		}
	}
	sender, err := notify.BuildSMTPSender(notify.SMTPOptions{
		Addr: *smtpAddr, Host: *smtpHost, From: *smtpFrom,
		RequireTLS: *smtpRequireTLS, CAFile: *smtpCA,
		UsernameEnv: *smtpUserEnv, PasswordEnv: *smtpPassEnv,
		PasswordFile: *smtpPassFile, Timeout: *smtpTimeout,
	})
	if err != nil {
		return fmt.Errorf("reservation-controller: %w", err)
	}
	leaseClient, err := buildAdmissionClient(*admissionURL, os.Getenv(*tokenEnv), *caFile, *admissionTimeout)
	if err != nil {
		return fmt.Errorf("reservation-controller: %w", err)
	}
	locks, err := acquireWriterLocks(*queueFile, *notificationsFile)
	if err != nil {
		return fmt.Errorf("reservation-controller: %w", err)
	}
	defer releaseLocks(locks)
	registry := metrics.New()
	controller := &Controller{
		QueueFile: *queueFile, NotificationFile: *notificationsFile, SnapshotPath: *snapshotPath,
		Topology: topo, Devices: devices,
		Gate:             reconcile.Gate{MarginMiB: *marginMiB, MaxAgeMillis: maxAge.Milliseconds()},
		Scorer:           scoring.Scorer{Weights: weights},
		HoldBeforeMillis: holdBefore.Milliseconds(), ReminderLead: reminderLead.Milliseconds(),
		SearchHorizon: searchHorizon.Milliseconds(),
		Sender:        sender, Registry: registry, KeepTerminal: *keepTerminal,
		PodStartTimeoutMillis: podStartTimeout.Milliseconds(),
		RespectHoldIntervals:  *holdSafePlanning,
		StrictHardEnd:         *strictHardEnd,
		ReadyMaxAgeMillis:     max(3*interval.Milliseconds(), int64(30_000)),
	}
	if *createWorkloads {
		kubeClient, err := buildKubeClient(*kubeconfig)
		if err != nil {
			return fmt.Errorf("reservation-controller: %w", err)
		}
		prealloc := &claim.Preallocator{
			Admission:  leaseClient,
			Claims:     kubeClient.ResourceV1().ResourceClaims(*workloadNamespace),
			Pods:       kubeClient.CoreV1().Pods(*workloadNamespace),
			DriverName: *driverName, DeviceClassName: *deviceClass,
			AttributeDomain: *attributeDomain, DeviceType: *deviceType,
		}
		var allowedImages []string
		for _, image := range strings.Split(*allowedPodImages, ",") {
			if trimmed := strings.TrimSpace(image); trimmed != "" {
				allowedImages = append(allowedImages, trimmed)
			}
		}
		controller.Runtime = &ClaimRuntime{
			Preallocator: prealloc, DefaultNamespace: *workloadNamespace,
			Nodes: kubeClient.CoreV1().Nodes(), AllowedImages: allowedImages,
		}
	}
	if *strictHardEnd && controller.Runtime == nil {
		return errors.New("reservation-controller: -strict-hard-end requires a workload runtime (-create-workloads)")
	}
	if *metricsAddr != "" {
		controlToken := ""
		if *controlTokenEnv != "" {
			controlToken = os.Getenv(*controlTokenEnv)
		}
		control := newControlHandler(controller, leaseClient, controlToken)
		stop, err := serveMetricsWithControl(*metricsAddr, registry, control, func() error {
			return controller.Ready(time.Now().UnixMilli())
		}, *metricsTLSCert, *metricsTLSKey)
		if err != nil {
			return err
		}
		defer stop()
	}
	if *once {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, err := controller.Reconcile(ctx, time.Now().UnixMilli(), leaseClient); err != nil {
			return err
		}
		return nil
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	reconcile := func() {
		if _, err := controller.Reconcile(ctx, time.Now().UnixMilli(), leaseClient); err != nil {
			slog.Warn("reservation reconcile failed", "error", err)
		}
	}
	reconcile()
	ticker := time.NewTicker(*interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			reconcile()
		}
	}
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

func validWeights(weights scoring.Weights) bool {
	values := []float64{weights.Interference, weights.Gap, weights.Packing}
	total := 0.0
	for _, value := range values {
		if value < 0 || value != value || value > 1e308 {
			return false
		}
		total += value
	}
	return total > 0 && total <= 1e308
}

func buildAdmissionClient(rawURL, token, caFile string, timeout time.Duration) (*admissionclient.Client, error) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if caFile != "" {
		pemData, err := os.ReadFile(caFile)
		if err != nil {
			return nil, fmt.Errorf("read -admission-ca: %w", err)
		}
		roots, err := x509.SystemCertPool()
		if err != nil || roots == nil {
			roots = x509.NewCertPool()
		}
		if !roots.AppendCertsFromPEM(pemData) {
			return nil, fmt.Errorf("-admission-ca contains no certificates")
		}
		transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	}
	httpClient := &http.Client{Timeout: timeout, Transport: transport}
	return admissionclient.NewWithConfig(admissionclient.Config{BaseURL: rawURL, Token: token, HTTPClient: httpClient})
}

func serveMetricsWithControl(addr string, registry *metrics.Registry, control http.Handler, ready func() error, tlsCert, tlsKey string) (func(), error) {
	mux := http.NewServeMux()
	mux.HandleFunc("/metrics", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		_ = registry.WritePrometheus(w)
	})
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) {
		if ready != nil {
			if err := ready(); err != nil {
				http.Error(w, err.Error(), http.StatusServiceUnavailable)
				return
			}
		}
		w.WriteHeader(http.StatusOK)
	})
	if control != nil {
		mux.Handle("/v1/", control)
	}
	server := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("reservation-controller: listen %s: %w", addr, err)
	}
	go func() {
		var serveErr error
		if tlsCert != "" {
			serveErr = server.ServeTLS(listener, tlsCert, tlsKey)
		} else {
			serveErr = server.Serve(listener)
		}
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			slog.Warn("metrics server stopped", "error", serveErr)
		}
	}()
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = server.Shutdown(ctx)
	}, nil
}
