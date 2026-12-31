package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/cardownership"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/dra"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func runServe(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	addr := fs.String("addr", ":8080", "listen address")
	journal := fs.String("journal", "", "lease journal file (required)")
	snapshot := fs.String("telemetry-snapshot", "", "trusted telemetry snapshot file for admission cards")
	snapshotDir := fs.String("telemetry-dir", "", "directory of trusted *.json telemetry snapshots")
	allowRequestCards := fs.Bool("allow-request-cards", false, "retired: not accepted on the active serve path; request-supplied cards bypass trusted telemetry")
	ownershipFile := fs.String("ownership-file", "", "strict JSON card ownership manifest; new admissions require owner=lease cards with matching node/card_id/UUID/PCI identity (incompatible with -allow-request-cards)")
	deviceMapFile := fs.String("device-map", "", "optional strict DRA device mapping file supplying exact device/partition bindings for device_id requests")
	nodeZonesFile := fs.String("node-zones-file", "", "optional strict node-to-zone JSON catalog {\"zones\":{\"node-a\":\"zone-a\"}} enabling zone-filtered selection")
	margin := fs.Int64("margin-mib", 512, "reconciliation margin in MiB")
	maxAge := fs.Duration("max-age", 10*time.Second, "maximum telemetry sample age; must be > 0 on the active path")
	evidenceMaxAge := fs.Duration("evidence-max-age", 30*time.Second, "maximum age of device-release evidence at a terminal transition; must be > 0 on the active path")
	declaredMaxAgeMillis := fs.Int64("declared-max-age-millis", 0, "maximum declared-channel sample age in milliseconds; zero disables")
	maxLiveLeasesPerCard := fs.Int("max-live-leases-per-card", 0, "maximum pending or active leases per card; zero keeps legacy unlimited behavior")
	requireFreshness := fs.Bool("require-freshness", true, "freshness is required on the active path; retained for compatibility")
	allowNoMaxAge := fs.Bool("allow-no-max-age", false, "retired: not accepted on the active path")
	requireFreshActivation := fs.Bool("require-fresh-activation", false, "fresh activation is always enabled on the active path; retained for compatibility")
	requireActivationWindow := fs.Bool("require-activation-window", false, "reject /activate at or after the lease scheduled/hard end with 409 activation_window_elapsed")
	requireSliceAccounting := fs.Bool("require-slice-accounting", false, "require measured slice accounting in the reconciliation gate")
	requireTerminalEvidence := fs.Bool("require-terminal-evidence", true, "evidence is required for active-lease /complete and /abort on the active path")
	formPolicy := fs.String("form-policy", "", "card form policy: legacy (default) or strict")
	idleAfter := fs.Duration("idle-after", 5*time.Minute, "expire pending leases idle for at least this duration; active leases require terminal evidence and are not timer-reclaimed; 0 disables")
	retention := fs.Duration("retention", 0, "remove terminal leases ended older than this duration; 0 disables")
	auditLog := fs.String("audit-log", "", "append-only admission audit log JSONL file; empty disables")
	auditMaxBytes := fs.Int64("audit-max-bytes", 0, "rotate the audit log before it exceeds this many bytes; 0 disables rotation")
	auditBackups := fs.Int("audit-backups", 5, "number of rotated audit log backups to keep when rotation is enabled")
	auditCompress := fs.Bool("audit-compress", false, "gzip newly rotated audit log segments; requires audit rotation")
	interval := fs.Duration("interval", 30*time.Second, "reclaim loop interval")
	operationTimeout := fs.Duration("operation-timeout", 5*time.Second, "bound ordinary store operations waiting for locks; 0 waits indefinitely")
	tlsCert := fs.String("tls-cert", "", "TLS certificate file; requires -tls-key")
	tlsKey := fs.String("tls-key", "", "TLS key file; requires -tls-cert")
	clientCA := fs.String("client-ca", "", "PEM CA bundle for verifying client certificates; requires -tls-cert and -tls-key")
	authToken := fs.String("auth-token", os.Getenv("ADMISSION_AUTH_TOKEN"), "retired: shared bearer token is not accepted on the active serve path")
	authConfig := fs.String("auth-config", "", "JSON file with named callers {name,token,tenants,evidence_observer}; requires at least one creator and one evidence_observer")
	rateLimitPerSecond := fs.Float64("rate-limit-per-second", 0, "opt-in per-credential in-memory token refill rate; zero with burst zero disables")
	rateLimitBurst := fs.Int("rate-limit-burst", 0, "opt-in per-credential token bucket burst capacity; zero with per-second zero disables")
	if err := fs.Parse(args); err != nil {
		return flagParseExit(err)
	}
	formPolicyValue := feasibility.FormPolicy(*formPolicy)
	if err := formPolicyValue.Validate(); err != nil {
		fmt.Fprintf(stderr, "serve: -form-policy: %v\n", err)
		return 2
	}
	rateLimit := admission.RateLimit{PerSecond: *rateLimitPerSecond, Burst: *rateLimitBurst}
	if err := rateLimit.Validate(); err != nil {
		fmt.Fprintf(stderr, "serve: -rate-limit-per-second/-rate-limit-burst: %v\n", err)
		return 2
	}
	*journal = cleanCLIPath(*journal)
	*snapshot = cleanCLIPath(*snapshot)
	*snapshotDir = cleanCLIPath(*snapshotDir)
	*auditLog = cleanCLIPath(*auditLog)
	*authConfig = cleanCLIPath(*authConfig)
	*ownershipFile = cleanCLIPath(*ownershipFile)
	*deviceMapFile = cleanCLIPath(*deviceMapFile)
	*nodeZonesFile = cleanCLIPath(*nodeZonesFile)
	*tlsCert = cleanCLIPath(*tlsCert)
	*tlsKey = cleanCLIPath(*tlsKey)
	*clientCA = cleanCLIPath(*clientCA)
	if *journal == "" {
		fmt.Fprintln(stderr, "serve: -journal is required")
		return 2
	}
	if *snapshot != "" && *snapshotDir != "" {
		fmt.Fprintln(stderr, "serve: -telemetry-snapshot and -telemetry-dir are mutually exclusive")
		return 2
	}
	if *allowRequestCards && (*snapshot != "" || *snapshotDir != "") {
		fmt.Fprintln(stderr, "serve: -allow-request-cards cannot be combined with a telemetry snapshot source")
		return 2
	}
	if !*allowRequestCards && *snapshot == "" && *snapshotDir == "" {
		fmt.Fprintln(stderr, "serve: -telemetry-snapshot or -telemetry-dir is required (or explicit -allow-request-cards)")
		return 2
	}
	if *allowRequestCards && *ownershipFile != "" {
		fmt.Fprintln(stderr, "serve: -allow-request-cards cannot be combined with -ownership-file; request-supplied card identity is untrusted")
		return 2
	}
	if (*tlsCert == "") != (*tlsKey == "") {
		fmt.Fprintln(stderr, "serve: both -tls-cert and -tls-key are required for TLS")
		return 2
	}
	if *clientCA != "" && (*tlsCert == "" || *tlsKey == "") {
		fmt.Fprintln(stderr, "serve: -client-ca requires -tls-cert and -tls-key")
		return 2
	}
	if *margin < 0 {
		fmt.Fprintln(stderr, "serve: -margin-mib must be >= 0")
		return 2
	}
	if *maxAge < 0 {
		fmt.Fprintln(stderr, "serve: -max-age must be >= 0")
		return 2
	}
	if *maxAge > 0 && maxAge.Milliseconds() == 0 {
		fmt.Fprintln(stderr, "serve: -max-age must be 0 or at least 1ms")
		return 2
	}
	if *declaredMaxAgeMillis < 0 {
		fmt.Fprintln(stderr, "serve: -declared-max-age-millis must be >= 0")
		return 2
	}
	if *maxLiveLeasesPerCard < 0 {
		fmt.Fprintln(stderr, "serve: -max-live-leases-per-card must be >= 0")
		return 2
	}
	if *maxAge <= 0 {
		fmt.Fprintln(stderr, "serve: -max-age must be > 0 on the active path")
		return 2
	}
	if *evidenceMaxAge <= 0 {
		fmt.Fprintln(stderr, "serve: -evidence-max-age must be > 0 on the active path")
		return 2
	}
	if evidenceMaxAge.Milliseconds() == 0 {
		fmt.Fprintln(stderr, "serve: -evidence-max-age must be at least 1ms")
		return 2
	}
	if *allowNoMaxAge {
		fmt.Fprintln(stderr, "serve: -allow-no-max-age is not accepted on the active path")
		return 2
	}
	if !*requireFreshness {
		fmt.Fprintln(stderr, "serve: -require-freshness=false is not supported on the active path")
		return 2
	}
	*requireFreshness = true
	*allowNoMaxAge = false
	*requireTerminalEvidence = true
	if *requireFreshActivation && *allowRequestCards {
		fmt.Fprintln(stderr, "serve: -require-fresh-activation requires a trusted telemetry snapshot source")
		return 2
	}
	if *idleAfter < 0 {
		fmt.Fprintln(stderr, "serve: -idle-after must be >= 0")
		return 2
	}
	if *idleAfter > 0 && idleAfter.Milliseconds() == 0 {
		fmt.Fprintln(stderr, "serve: -idle-after must be 0 or at least 1ms")
		return 2
	}
	if *retention < 0 {
		fmt.Fprintln(stderr, "serve: -retention must be >= 0")
		return 2
	}
	if *retention > 0 && retention.Milliseconds() == 0 {
		fmt.Fprintln(stderr, "serve: -retention must be 0 or at least 1ms")
		return 2
	}
	if *auditMaxBytes < 0 {
		fmt.Fprintln(stderr, "serve: -audit-max-bytes must be >= 0")
		return 2
	}
	if *auditBackups < 0 {
		fmt.Fprintln(stderr, "serve: -audit-backups must be >= 0")
		return 2
	}
	if *auditMaxBytes > 0 && *auditLog == "" {
		fmt.Fprintln(stderr, "serve: -audit-max-bytes requires -audit-log")
		return 2
	}
	if *auditMaxBytes > 0 && *auditBackups < 1 {
		fmt.Fprintln(stderr, "serve: -audit-backups must be >= 1 when -audit-max-bytes is enabled")
		return 2
	}
	if *auditCompress && (*auditLog == "" || *auditMaxBytes <= 0) {
		fmt.Fprintln(stderr, "serve: -audit-compress requires -audit-log and -audit-max-bytes > 0")
		return 2
	}
	if *auditLog != "" && strings.HasSuffix(strings.ToLower(*auditLog), ".gz") {
		fmt.Fprintln(stderr, "serve: -audit-log must not end in .gz; use a plain .jsonl file and -audit-compress for rotated segments")
		return 2
	}
	if err := validateAdmissionPaths(*journal, *auditLog, *snapshot, *snapshotDir, *authConfig, *tlsCert, *tlsKey); err != nil {
		fmt.Fprintf(stderr, "serve: %v\n", err)
		return 2
	}
	if *interval <= 0 {
		fmt.Fprintln(stderr, "serve: -interval must be > 0")
		return 2
	}
	if *operationTimeout < 0 {
		fmt.Fprintln(stderr, "serve: -operation-timeout must be >= 0")
		return 2
	}
	if *authConfig != "" && *authToken != "" {
		fmt.Fprintln(stderr, "serve: -auth-config and -auth-token are mutually exclusive")
		return 2
	}
	if *authToken != "" {
		fmt.Fprintln(stderr, "serve: -auth-token is not accepted on the active serve path; configure named callers with -auth-config")
		return 2
	}
	if *authConfig == "" {
		fmt.Fprintln(stderr, "serve: -auth-config is required on the active serve path; configure named callers with at least one creator and one evidence_observer")
		return 2
	}
	var callers []admission.Caller
	if *authConfig != "" {
		loaded, err := admission.LoadCallersFile(*authConfig)
		if err != nil {
			fmt.Fprintf(stderr, "serve: %v\n", err)
			return 1
		}
		callers = loaded
	}
	if err := admission.ValidateActiveCallers(callers); err != nil {
		fmt.Fprintf(stderr, "serve: %v\n", err)
		return 1
	}
	var ownership *cardownership.Policy
	if *ownershipFile != "" {
		loaded, err := cardownership.LoadPolicy(*ownershipFile)
		if err != nil {
			fmt.Fprintf(stderr, "serve: ownership file: %v\n", err)
			return 1
		}
		ownership = loaded
	}
	var nodeZones map[string]string
	if *nodeZonesFile != "" {
		loaded, err := admission.LoadNodeZonesFile(*nodeZonesFile)
		if err != nil {
			fmt.Fprintf(stderr, "serve: node zones: %v\n", err)
			return 1
		}
		nodeZones = loaded
	}
	var devices admission.DeviceSource
	if *deviceMapFile != "" {
		mappings, err := dra.LoadCardMappings(*deviceMapFile)
		if err != nil {
			fmt.Fprintf(stderr, "serve: device map: %v\n", err)
			return 1
		}
		bindings := make([]admission.DeviceBinding, 0, len(mappings.Mappings()))
		for _, mapping := range mappings.Mappings() {
			bindings = append(bindings, admission.DeviceBinding{
				PoolID: mapping.Pool, DeviceID: mapping.Device, CardID: mapping.CardID, PartitionID: mapping.PartitionID,
				Slices: mapping.SliceCount, MemoryMiB: mapping.MemoryMiB,
			})
		}
		if err := admission.ValidateDeviceBindings(bindings); err != nil {
			fmt.Fprintf(stderr, "serve: device map: %v\n", err)
			return 1
		}
		devices = admission.StaticDeviceSource(bindings)
	}
	if rateLimit.Enabled() && *authToken == "" && len(callers) == 0 {
		fmt.Fprintln(stderr, "serve: -rate-limit-per-second/-rate-limit-burst requires -auth-token or -auth-config")
		return 2
	}
	if *allowRequestCards {
		fmt.Fprintln(stderr, "serve: -allow-request-cards is not accepted on the active serve path; request-supplied cards bypass trusted telemetry")
		return 2
	}
	// The active serve path uses the active store and active handler exclusively.
	store, err := lease.OpenActiveStore(*journal)
	if err != nil {
		fmt.Fprintf(stderr, "serve: %v\n", err)
		return 1
	}
	var audit *admission.AuditLog
	if *auditLog != "" {
		opened, err := admission.OpenAuditLogWithOptions(*auditLog, admission.AuditLogOptions{
			MaxBytes: *auditMaxBytes,
			Backups:  *auditBackups,
			Compress: *auditCompress,
		})
		if err != nil {
			fmt.Fprintf(stderr, "serve: %v\n", err)
			return 1
		}
		audit = opened
	}
	var cards admission.CardSource = admission.SnapshotCardSource{Path: *snapshot, Dir: *snapshotDir}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	options := admission.ServerOptions{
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
		Devices:                 devices,
		NodeZones:               nodeZones,
		AllowRequestCards:       *allowRequestCards,
		RequireFreshness:        *requireFreshness,
		AllowNoMaxAge:           *allowNoMaxAge,
		RequireFreshActivation:  *requireFreshActivation,
		RequireActivationWindow: *requireActivationWindow,
		RequireTerminalEvidence: *requireTerminalEvidence,
		EvidenceMaxAgeMillis:    evidenceMaxAge.Milliseconds(),
		MaxLiveLeasesPerCard:    *maxLiveLeasesPerCard,
		Ownership:               ownership,
		Token:                   *authToken,
		Callers:                 callers,
		RateLimit:               rateLimit,
		Audit:                   audit,
		TLSCert:                 *tlsCert,
		TLSKey:                  *tlsKey,
		ClientCA:                *clientCA,
		IdleAfterMillis:         idleAfter.Milliseconds(),
		RetentionMillis:         retention.Milliseconds(),
		Interval:                *interval,
		OperationTimeout:        *operationTimeout,
	}
	runErr := admission.RunActive(ctx, options)
	if audit != nil {
		if closeErr := audit.Close(); closeErr != nil && runErr == nil {
			runErr = closeErr
		}
	}
	if runErr != nil {
		fmt.Fprintf(stderr, "serve: %v\n", runErr)
		return 1
	}
	return 0
}
