// Command serve-etcd runs the admission HTTP service with an etcd-backed
// linearizable lease store and leader election. It is separate from the
// dependency-free root serve command so the file backend remains the default.
package main

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/backends/etcd"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/cardownership"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stderr))
}

func run(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("serve-etcd", flag.ContinueOnError)
	fs.SetOutput(stderr)
	addr := fs.String("addr", ":8080", "listen address")
	endpointsFlag := fs.String("etcd-endpoints", os.Getenv("ETCD_ENDPOINTS"), "comma-separated etcd endpoints")
	prefix := fs.String("etcd-prefix", "", "etcd key prefix (required)")
	holder := fs.String("etcd-holder", defaultHolder(), "unique holder identity for this replica")
	ttl := fs.Duration("etcd-ttl", 10*time.Second, "leader election TTL")
	dialTimeout := fs.Duration("etcd-dial-timeout", 5*time.Second, "etcd dial timeout")
	etcdOpTimeout := fs.Duration("etcd-operation-timeout", 5*time.Second, "etcd read/commit timeout")
	etcdCA := fs.String("etcd-ca", "", "etcd CA bundle file")
	etcdCert := fs.String("etcd-cert", "", "etcd client certificate file")
	etcdKey := fs.String("etcd-key", "", "etcd client key file")
	snapshot := fs.String("telemetry-snapshot", "", "trusted telemetry snapshot file for admission cards")
	snapshotDir := fs.String("telemetry-dir", "", "directory of trusted *.json telemetry snapshots")
	allowRequestCards := fs.Bool("allow-request-cards", false, "UNSAFE: accept cards from request bodies")
	ownershipFile := fs.String("ownership-file", "", "strict JSON card ownership manifest; new admissions require owner=lease cards with matching node/card_id/UUID/PCI identity (incompatible with -allow-request-cards)")
	margin := fs.Int64("margin-mib", 512, "reconciliation margin in MiB")
	maxAge := fs.Duration("max-age", 10*time.Second, "maximum telemetry sample age; zero disables")
	declaredMaxAgeMillis := fs.Int64("declared-max-age-millis", 0, "maximum declared-channel sample age in milliseconds; zero disables")
	maxLiveLeasesPerCard := fs.Int("max-live-leases-per-card", 0, "maximum pending or active leases per card; zero keeps legacy unlimited behavior")
	requireFreshness := fs.Bool("require-freshness", false, "strict freshness: require max-age > 0 and a positive decision clock unless -allow-no-max-age is set")
	allowNoMaxAge := fs.Bool("allow-no-max-age", false, "UNSAFE: allow max-age=0 with -require-freshness")
	requireFreshActivation := fs.Bool("require-fresh-activation", false, "revalidate card freshness, gate, and feasibility against the trusted snapshot at /activate")
	requireActivationWindow := fs.Bool("require-activation-window", false, "reject /activate at or after the lease scheduled/hard end with 409 activation_window_elapsed")
	requireSliceAccounting := fs.Bool("require-slice-accounting", false, "require measured slice accounting in the reconciliation gate")
	requireTerminalEvidence := fs.Bool("require-terminal-evidence", false, "require PodGone and DeviceReleased evidence on active-lease /complete and /abort")
	formPolicy := fs.String("form-policy", "", "card form policy: legacy (default) or strict")
	idleAfter := fs.Duration("idle-after", 5*time.Minute, "expire active leases idle for at least this duration; 0 disables")
	retention := fs.Duration("retention", 0, "remove terminal leases ended older than this duration; 0 disables")
	interval := fs.Duration("interval", 30*time.Second, "reclaim loop interval")
	operationTimeout := fs.Duration("operation-timeout", 5*time.Second, "bound ordinary store operations waiting for locks")
	tlsCert := fs.String("tls-cert", "", "TLS certificate file; requires -tls-key")
	tlsKey := fs.String("tls-key", "", "TLS key file; requires -tls-cert")
	authToken := fs.String("auth-token", os.Getenv("ADMISSION_AUTH_TOKEN"), "shared bearer token; empty disables authentication")
	authConfig := fs.String("auth-config", "", "JSON file with named callers {name,token,tenants}; replaces -auth-token")
	rateLimitPerSecond := fs.Float64("rate-limit-per-second", 0, "opt-in per-credential in-memory token refill rate; zero with burst zero disables")
	rateLimitBurst := fs.Int("rate-limit-burst", 0, "opt-in per-credential token bucket burst capacity; zero with per-second zero disables")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	formPolicyValue := feasibility.FormPolicy(*formPolicy)
	if err := formPolicyValue.Validate(); err != nil {
		fmt.Fprintf(stderr, "serve-etcd: -form-policy: %v\n", err)
		return 2
	}
	rateLimit := admission.RateLimit{PerSecond: *rateLimitPerSecond, Burst: *rateLimitBurst}
	if err := rateLimit.Validate(); err != nil {
		fmt.Fprintf(stderr, "serve-etcd: -rate-limit-per-second/-rate-limit-burst: %v\n", err)
		return 2
	}
	endpoints := splitEndpoints(*endpointsFlag)
	if len(endpoints) == 0 {
		fmt.Fprintln(stderr, "serve-etcd: -etcd-endpoints is required")
		return 2
	}
	if strings.TrimSpace(*prefix) == "" {
		fmt.Fprintln(stderr, "serve-etcd: -etcd-prefix is required")
		return 2
	}
	if strings.TrimSpace(*holder) == "" {
		fmt.Fprintln(stderr, "serve-etcd: -etcd-holder must not be empty")
		return 2
	}
	if *ttl < time.Second {
		fmt.Fprintln(stderr, "serve-etcd: -etcd-ttl must be at least 1s")
		return 2
	}
	if *dialTimeout <= 0 || *etcdOpTimeout <= 0 {
		fmt.Fprintln(stderr, "serve-etcd: etcd timeouts must be > 0")
		return 2
	}
	*snapshot = cleanPath(*snapshot)
	*snapshotDir = cleanPath(*snapshotDir)
	*authConfig = cleanPath(*authConfig)
	*ownershipFile = cleanPath(*ownershipFile)
	*etcdCA = cleanPath(*etcdCA)
	*etcdCert = cleanPath(*etcdCert)
	*etcdKey = cleanPath(*etcdKey)
	*tlsCert = cleanPath(*tlsCert)
	*tlsKey = cleanPath(*tlsKey)
	if *snapshot != "" && *snapshotDir != "" {
		fmt.Fprintln(stderr, "serve-etcd: -telemetry-snapshot and -telemetry-dir are mutually exclusive")
		return 2
	}
	if *allowRequestCards && (*snapshot != "" || *snapshotDir != "") {
		fmt.Fprintln(stderr, "serve-etcd: -allow-request-cards cannot be combined with a telemetry snapshot source")
		return 2
	}
	if !*allowRequestCards && *snapshot == "" && *snapshotDir == "" {
		fmt.Fprintln(stderr, "serve-etcd: -telemetry-snapshot or -telemetry-dir is required (or explicit -allow-request-cards)")
		return 2
	}
	if *allowRequestCards && *ownershipFile != "" {
		fmt.Fprintln(stderr, "serve-etcd: -allow-request-cards cannot be combined with -ownership-file; request-supplied card identity is untrusted")
		return 2
	}
	if (*tlsCert == "") != (*tlsKey == "") {
		fmt.Fprintln(stderr, "serve-etcd: both -tls-cert and -tls-key are required for TLS")
		return 2
	}
	if (*etcdCert == "") != (*etcdKey == "") {
		fmt.Fprintln(stderr, "serve-etcd: both -etcd-cert and -etcd-key are required for etcd client TLS")
		return 2
	}
	if *margin < 0 || *maxAge < 0 || *idleAfter < 0 || *retention < 0 || *declaredMaxAgeMillis < 0 {
		fmt.Fprintln(stderr, "serve-etcd: margin, max-age, declared-max-age-millis, idle-after, and retention must be >= 0")
		return 2
	}
	if *maxLiveLeasesPerCard < 0 {
		fmt.Fprintln(stderr, "serve-etcd: -max-live-leases-per-card must be >= 0")
		return 2
	}
	if *maxAge > 0 && maxAge.Milliseconds() == 0 {
		fmt.Fprintln(stderr, "serve-etcd: -max-age must be 0 or at least 1ms")
		return 2
	}
	if *idleAfter > 0 && idleAfter.Milliseconds() == 0 {
		fmt.Fprintln(stderr, "serve-etcd: -idle-after must be 0 or at least 1ms")
		return 2
	}
	if *retention > 0 && retention.Milliseconds() == 0 {
		fmt.Fprintln(stderr, "serve-etcd: -retention must be 0 or at least 1ms")
		return 2
	}
	if *requireFreshness && *maxAge <= 0 && !*allowNoMaxAge {
		fmt.Fprintln(stderr, "serve-etcd: -require-freshness requires -max-age > 0 unless -allow-no-max-age is set")
		return 2
	}
	if *requireFreshActivation && *allowRequestCards {
		fmt.Fprintln(stderr, "serve-etcd: -require-fresh-activation requires a trusted telemetry snapshot source")
		return 2
	}
	if *interval <= 0 {
		fmt.Fprintln(stderr, "serve-etcd: -interval must be > 0")
		return 2
	}
	if *operationTimeout < 0 {
		fmt.Fprintln(stderr, "serve-etcd: -operation-timeout must be >= 0")
		return 2
	}
	if *authConfig != "" && *authToken != "" {
		fmt.Fprintln(stderr, "serve-etcd: -auth-config and -auth-token are mutually exclusive")
		return 2
	}
	var callers []admission.Caller
	if *authConfig != "" {
		loaded, err := admission.LoadCallersFile(*authConfig)
		if err != nil {
			fmt.Fprintf(stderr, "serve-etcd: %v\n", err)
			return 1
		}
		callers = loaded
	}
	var ownership *cardownership.Policy
	if *ownershipFile != "" {
		loaded, err := cardownership.LoadPolicy(*ownershipFile)
		if err != nil {
			fmt.Fprintf(stderr, "serve-etcd: ownership file: %v\n", err)
			return 1
		}
		ownership = loaded
	}
	if rateLimit.Enabled() && *authToken == "" && len(callers) == 0 {
		fmt.Fprintln(stderr, "serve-etcd: -rate-limit-per-second/-rate-limit-burst requires -auth-token or -auth-config")
		return 2
	}
	etcdTLS, err := loadEtcdTLS(*etcdCA, *etcdCert, *etcdKey)
	if err != nil {
		fmt.Fprintf(stderr, "serve-etcd: %v\n", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	backend, err := etcd.New(ctx, etcd.Config{
		Endpoints:        endpoints,
		Prefix:           *prefix,
		Holder:           *holder,
		Authority:        etcd.AuthorityServe,
		TTL:              *ttl,
		DialTimeout:      *dialTimeout,
		OperationTimeout: *etcdOpTimeout,
		TLS:              etcdTLS,
		Username:         os.Getenv("ETCD_USERNAME"),
		Password:         os.Getenv("ETCD_PASSWORD"),
	})
	if err != nil {
		fmt.Fprintf(stderr, "serve-etcd: %v\n", err)
		return 1
	}
	store, err := lease.OpenStoreWithBackend(backend)
	if err != nil {
		_ = backend.Close()
		fmt.Fprintf(stderr, "serve-etcd: %v\n", err)
		return 1
	}
	var cards admission.CardSource
	if !*allowRequestCards {
		cards = admission.SnapshotCardSource{Path: *snapshot, Dir: *snapshotDir}
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var lostLeadership atomic.Bool
	go func() {
		select {
		case <-backend.Done():
			lostLeadership.Store(true)
			cancel()
		case <-runCtx.Done():
		}
	}()
	runErr := admission.Run(runCtx, admission.ServerOptions{
		Addr:  *addr,
		Store: store,
		Gate: reconcile.Gate{
			MarginMiB:              *margin,
			MaxAgeMillis:           maxAge.Milliseconds(),
			DeclaredMaxAgeMillis:   *declaredMaxAgeMillis,
			RequireSliceAccounting: *requireSliceAccounting,
		},
		Checker:                 feasibility.Checker{FormPolicy: formPolicyValue},
		Cards:                   cards,
		AllowRequestCards:       *allowRequestCards,
		RequireFreshness:        *requireFreshness,
		AllowNoMaxAge:           *allowNoMaxAge,
		RequireFreshActivation:  *requireFreshActivation,
		RequireActivationWindow: *requireActivationWindow,
		RequireTerminalEvidence: *requireTerminalEvidence,
		MaxLiveLeasesPerCard:    *maxLiveLeasesPerCard,
		Ownership:               ownership,
		Token:                   *authToken,
		Callers:                 callers,
		RateLimit:               rateLimit,
		TLSCert:                 *tlsCert,
		TLSKey:                  *tlsKey,
		IdleAfterMillis:         idleAfter.Milliseconds(),
		RetentionMillis:         retention.Milliseconds(),
		Interval:                *interval,
		OperationTimeout:        *operationTimeout,
		Holder:                  *holder,
	})
	closeErr := backend.Close()
	if runErr != nil {
		fmt.Fprintf(stderr, "serve-etcd: %v\n", runErr)
		return 1
	}
	if closeErr != nil {
		fmt.Fprintf(stderr, "serve-etcd: %v\n", closeErr)
		return 1
	}
	if lostLeadership.Load() {
		fmt.Fprintln(stderr, "serve-etcd: leadership lost; stopped serving")
		return 1
	}
	return 0
}

func splitEndpoints(raw string) []string {
	var endpoints []string
	for _, endpoint := range strings.Split(raw, ",") {
		if trimmed := strings.TrimSpace(endpoint); trimmed != "" {
			endpoints = append(endpoints, trimmed)
		}
	}
	return endpoints
}

func cleanPath(path string) string {
	if path == "" {
		return ""
	}
	return filepath.Clean(path)
}

func defaultHolder() string {
	host, _ := os.Hostname()
	if host == "" {
		host = "replica"
	}
	var buf [8]byte
	_, _ = rand.Read(buf[:])
	return host + "-" + strconv.Itoa(os.Getpid()) + "-" + fmt.Sprintf("%x", buf[:])
}

func loadEtcdTLS(caFile, certFile, keyFile string) (*tls.Config, error) {
	if caFile == "" && certFile == "" && keyFile == "" {
		return nil, nil
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if caFile != "" {
		pem, err := os.ReadFile(caFile)
		if err != nil {
			return nil, fmt.Errorf("read etcd CA: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("etcd CA file contains no certificates")
		}
		cfg.RootCAs = pool
	}
	if certFile != "" {
		pair, err := tls.LoadX509KeyPair(certFile, keyFile)
		if err != nil {
			return nil, fmt.Errorf("load etcd client certificate: %w", err)
		}
		cfg.Certificates = []tls.Certificate{pair}
	}
	return cfg, nil
}
