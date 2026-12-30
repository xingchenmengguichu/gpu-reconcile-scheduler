package cli

import (
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"strings"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/internal/version"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/cardownership"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/config"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/extender"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scheduling"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

func runExtender(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("extender", flag.ContinueOnError)
	fs.SetOutput(stderr)
	addr := fs.String("addr", ":8080", "listen address")
	margin := fs.Int64("margin-mib", 512, "reconciliation margin in MiB")
	maxAge := fs.Duration("max-age", 10*time.Second, "maximum telemetry sample age; must be > 0 on the active path")
	declaredMaxAgeMillis := fs.Int64("declared-max-age-millis", 0, "maximum declared-channel sample age in milliseconds; zero disables")
	requireFreshness := fs.Bool("require-freshness", true, "freshness is required on the active path; retained for compatibility")
	allowNoMaxAge := fs.Bool("allow-no-max-age", false, "retired: not accepted on the active path")
	requireSliceAccounting := fs.Bool("require-slice-accounting", false, "require measured slice accounting in the reconciliation gate")
	tlsCert := fs.String("tls-cert", "", "TLS certificate file; requires -tls-key")
	tlsKey := fs.String("tls-key", "", "TLS key file; requires -tls-cert")
	authToken := fs.String("auth-token", os.Getenv("EXTENDER_AUTH_TOKEN"), "shared bearer token; empty disables authentication")
	adminAddr := fs.String("admin-addr", "", "admin listener address; empty disables the operator console")
	adminToken := fs.String("admin-token", os.Getenv("EXTENDER_ADMIN_TOKEN"), "admin bearer token; required with -admin-addr unless -admin-auth-config is set")
	adminIngestToken := fs.String("admin-ingest-token", os.Getenv("EXTENDER_ADMIN_INGEST_TOKEN"), "optional ingest-only bearer token; requires -admin-addr and falls back to -admin-token")
	adminAuthConfig := fs.String("admin-auth-config", "", "strict JSON file with named admin identities {identities:[{name,role,token}]}; requires -admin-addr and is additive with legacy tokens; reloaded atomically on change, keeping previous identities on error")
	adminTLSCert := fs.String("admin-tls-cert", "", "TLS certificate for the admin listener; requires -admin-tls-key and -admin-addr")
	adminTLSKey := fs.String("admin-tls-key", "", "TLS key for the admin listener; requires -admin-tls-cert and -admin-addr")
	adminClientCA := fs.String("admin-client-ca", "", "PEM CA bundle for verifying admin listener client certificates; requires -admin-tls-cert, -admin-tls-key, and -admin-addr")
	runtimeConfigFile := fs.String("runtime-config-file", "", "optional JSON file for durable runtime configuration; same-host advisory-locked with revision checks; loaded at startup; empty keeps process-local state")
	snapshot := fs.String("telemetry-snapshot", "", "telemetry snapshot enabling the standard kube-scheduler extender at /extender")
	snapshotDir := fs.String("telemetry-dir", "", "directory of *.json telemetry snapshots, one per node; mutually exclusive with -telemetry-snapshot")
	requireTelemetry := fs.Bool("require-telemetry", false, "report not-ready when no telemetry source is configured")
	inventory := fs.String("pod-inventory", "", "UID-to-card inventory for standard preempt meta victims")
	reconcileEnabled := fs.Bool("reconcile-enabled", true, "initial gate state; explicit flag wins over config reconcile.enabled")
	interferenceWeight := fs.Float64("interference-weight", 1, "scoring interference weight; explicit flag wins over config scoring.interference_weight")
	gapWeight := fs.Float64("gap-weight", 1, "scoring gap weight; explicit flag wins over config scoring.gap_weight")
	packingWeight := fs.Float64("packing-weight", 0.5, "scoring packing weight; explicit flag wins over config scoring.packing_weight")
	topologyFile := fs.String("topology-file", "", "topology JSON file enabling the opt-in fragmentation/topology scoring policy")
	fragmentationWeight := fs.Float64("fragmentation-weight", 0, "opt-in fragmentation weight; 0 disables the policy")
	topologyWeight := fs.Float64("topology-weight", 0, "opt-in topology headroom weight; 0 disables the policy")
	formPolicy := fs.String("form-policy", "", "card form policy: legacy (default) or strict")
	ownershipFile := fs.String("ownership-file", "", "strict JSON card ownership manifest; standard paths keep only owner=lease cards and caller-supplied non-lease cards are rejected")
	flowAdmissionURL := fs.String("flow-admission-url", "", "optional read-only admission base URL for the console scheduling-flow view")
	flowAdmissionTokenEnv := fs.String("flow-admission-token-env", "ADMISSION_TOKEN", "environment variable holding the flow-view admission bearer token")
	flowAdmissionCA := fs.String("flow-admission-ca", "", "optional PEM CA bundle for an https -flow-admission-url")
	flowAdmissionTimeout := fs.Duration("flow-admission-timeout", 10*time.Second, "read-only flow admission request timeout")
	flowReservationsFile := fs.String("flow-reservations-file", "", "optional reservation queue JSON file for the console scheduling-flow view")
	flowNotificationsFile := fs.String("flow-notifications-file", "", "optional notification outbox JSON file for the console scheduling-flow view")
	leaseAdmissionURL := fs.String("lease-admission-url", "", "optional read-only admission base URL for the lease-aware standard extender")
	leaseTokenEnv := fs.String("lease-token-env", "ADMISSION_LEASE_TOKEN", "environment variable holding the read-only lease admission bearer token")
	requireLease := fs.Bool("require-lease", false, "require a matching live lease for GPU Pods in the standard extender; requires -lease-admission-url and a non-empty -lease-token-env")
	configPath := fs.String("config", "", "JSON config file for defaults; explicit flags win")
	if err := fs.Parse(args); err != nil {
		return flagParseExit(err)
	}
	*ownershipFile = cleanCLIPath(*ownershipFile)
	*adminClientCA = cleanCLIPath(*adminClientCA)
	*runtimeConfigFile = cleanCLIPath(*runtimeConfigFile)
	*flowAdmissionCA = cleanCLIPath(*flowAdmissionCA)
	*flowReservationsFile = cleanCLIPath(*flowReservationsFile)
	*flowNotificationsFile = cleanCLIPath(*flowNotificationsFile)
	if (*tlsCert == "") != (*tlsKey == "") {
		fmt.Fprintln(stderr, "both -tls-cert and -tls-key are required for TLS")
		return 2
	}
	if *adminAddr == "" && *adminToken != "" {
		fmt.Fprintln(stderr, "both -admin-addr and -admin-token are required together")
		return 2
	}
	if *adminAuthConfig != "" && *adminAddr == "" {
		fmt.Fprintln(stderr, "-admin-auth-config requires -admin-addr")
		return 2
	}
	if *adminAddr != "" && *adminToken == "" && *adminAuthConfig == "" {
		fmt.Fprintln(stderr, "both -admin-addr and -admin-token are required together; -admin-auth-config may replace -admin-token")
		return 2
	}
	if *adminIngestToken != "" && *adminAddr == "" {
		fmt.Fprintln(stderr, "-admin-ingest-token requires -admin-addr")
		return 2
	}
	if (*adminTLSCert == "") != (*adminTLSKey == "") {
		fmt.Fprintln(stderr, "both -admin-tls-cert and -admin-tls-key are required together")
		return 2
	}
	if *adminTLSCert != "" && *adminAddr == "" {
		fmt.Fprintln(stderr, "-admin-tls-cert and -admin-tls-key require -admin-addr")
		return 2
	}
	if *adminClientCA != "" && *adminAddr == "" {
		fmt.Fprintln(stderr, "-admin-client-ca requires -admin-addr")
		return 2
	}
	if *adminClientCA != "" && (*adminTLSCert == "" || *adminTLSKey == "") {
		fmt.Fprintln(stderr, "-admin-client-ca requires -admin-tls-cert and -admin-tls-key")
		return 2
	}
	if *snapshot != "" && *snapshotDir != "" {
		fmt.Fprintln(stderr, "-telemetry-snapshot and -telemetry-dir are mutually exclusive")
		return 2
	}
	if *margin < 0 {
		fmt.Fprintln(stderr, "-margin-mib must be >= 0")
		return 2
	}
	if *maxAge < 0 {
		fmt.Fprintln(stderr, "-max-age must be >= 0")
		return 2
	}
	if *maxAge > 0 && maxAge.Milliseconds() == 0 {
		fmt.Fprintln(stderr, "-max-age must be 0 or at least 1ms")
		return 2
	}
	if *declaredMaxAgeMillis < 0 {
		fmt.Fprintln(stderr, "-declared-max-age-millis must be >= 0")
		return 2
	}
	marginValue := *margin
	maxAgeValue := *maxAge
	declaredMaxAgeMillisValue := *declaredMaxAgeMillis
	allowNoMaxAgeValue := *allowNoMaxAge
	requireSliceAccountingValue := *requireSliceAccounting
	explicit := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) { explicit[f.Name] = true })
	if explicit["require-freshness"] && !*requireFreshness {
		fmt.Fprintln(stderr, "-require-freshness=false is not supported on the active path")
		return 2
	}
	topologyFileValue := *topologyFile
	fragmentationWeightValue := *fragmentationWeight
	topologyWeightValue := *topologyWeight
	formPolicyValue := feasibility.FormPolicy(*formPolicy)
	var weights scoring.Weights
	weightsSet := false
	var reconcileEnabledValue *bool
	if explicit["interference-weight"] || explicit["gap-weight"] || explicit["packing-weight"] {
		weights = scoring.Weights{
			Interference: *interferenceWeight,
			Gap:          *gapWeight,
			Packing:      *packingWeight,
		}
		weightsSet = true
	}
	if explicit["reconcile-enabled"] {
		if !*reconcileEnabled {
			fmt.Fprintln(stderr, "-reconcile-enabled=false is not supported on the active path")
			return 2
		}
		enabled := *reconcileEnabled
		reconcileEnabledValue = &enabled
	}
	if *configPath != "" {
		cfg, err := config.Load(*configPath)
		if err != nil {
			fmt.Fprintf(stderr, "extender: config: %v\n", err)
			return 1
		}
		if !explicit["margin-mib"] {
			marginValue = cfg.Reconcile.MarginMiB
		}
		if !explicit["max-age"] {
			maxAgeValue = time.Duration(cfg.Telemetry.MaxAge)
		}
		if !explicit["declared-max-age-millis"] {
			declaredMaxAgeMillisValue = cfg.Reconcile.DeclaredMaxAgeMillis
		}
		if !explicit["allow-no-max-age"] {
			allowNoMaxAgeValue = cfg.Reconcile.AllowNoMaxAge
		}
		if !explicit["require-slice-accounting"] {
			requireSliceAccountingValue = cfg.Reconcile.RequireSliceAccounting
		}
		if cfg.Topology != nil {
			if !explicit["topology-file"] {
				topologyFileValue = cfg.Topology.File
			}
			if !explicit["fragmentation-weight"] {
				fragmentationWeightValue = cfg.Topology.FragmentationWeight
			}
			if !explicit["topology-weight"] {
				topologyWeightValue = cfg.Topology.TopologyWeight
			}
		}
		cfgWeights := scoring.Weights{
			Interference: cfg.Scoring.InterferenceWeight,
			Gap:          cfg.Scoring.GapWeight,
			Packing:      cfg.Scoring.PackingWeight,
		}
		if !weightsSet {
			weights = cfgWeights
		} else {
			if !explicit["interference-weight"] {
				weights.Interference = cfgWeights.Interference
			}
			if !explicit["gap-weight"] {
				weights.Gap = cfgWeights.Gap
			}
			if !explicit["packing-weight"] {
				weights.Packing = cfgWeights.Packing
			}
		}
		weightsSet = true
		if !cfg.Reconcile.Enabled && !explicit["reconcile-enabled"] {
			fmt.Fprintln(stderr, "extender: config reconcile.enabled=false is not supported on the active path")
			return 1
		}
		if !explicit["form-policy"] {
			formPolicyValue = cfg.FormPolicy
		}
	}
	if declaredMaxAgeMillisValue < 0 {
		fmt.Fprintln(stderr, "-declared-max-age-millis must be >= 0")
		return 2
	}
	if maxAgeValue <= 0 {
		fmt.Fprintln(stderr, "-max-age must be > 0 on the active path")
		return 2
	}
	if allowNoMaxAgeValue {
		fmt.Fprintln(stderr, "-allow-no-max-age is not accepted on the active path")
		return 2
	}
	allowNoMaxAgeValue = false
	if weightsSet {
		if !finiteNonNegative(weights.Interference) || !finiteNonNegative(weights.Gap) || !finiteNonNegative(weights.Packing) {
			fmt.Fprintln(stderr, "-interference-weight, -gap-weight, and -packing-weight must be finite and >= 0")
			return 2
		}
		total := weights.Interference + weights.Gap + weights.Packing
		if total <= 0 || math.IsInf(total, 0) {
			fmt.Fprintln(stderr, "at least one scoring weight must be > 0 and the sum must be finite")
			return 2
		}
	}
	policyWeights := scheduling.Weights{
		Fragmentation: fragmentationWeightValue,
		Topology:      topologyWeightValue,
	}
	if err := policyWeights.Validate(); err != nil {
		fmt.Fprintf(stderr, "extender: %v\n", err)
		return 2
	}
	if err := formPolicyValue.Validate(); err != nil {
		fmt.Fprintf(stderr, "extender: form-policy: %v\n", err)
		return 2
	}
	if *requireLease {
		if strings.TrimSpace(*leaseAdmissionURL) == "" {
			fmt.Fprintln(stderr, "-require-lease requires -lease-admission-url")
			return 2
		}
		if strings.TrimSpace(*leaseTokenEnv) == "" {
			fmt.Fprintln(stderr, "-require-lease requires -lease-token-env")
			return 2
		}
	}
	leaseAdmissionToken := ""
	if strings.TrimSpace(*leaseTokenEnv) != "" {
		leaseAdmissionToken = os.Getenv(*leaseTokenEnv)
	}
	if *requireLease && leaseAdmissionToken == "" {
		fmt.Fprintf(stderr, "-require-lease requires environment variable %s to hold a lease admission token\n", *leaseTokenEnv)
		return 2
	}
	var ownership *cardownership.Policy
	if *ownershipFile != "" {
		loaded, err := cardownership.LoadPolicy(*ownershipFile)
		if err != nil {
			fmt.Fprintf(stderr, "extender: ownership file: %v\n", err)
			return 1
		}
		ownership = loaded
	}
	flowConfig, err := buildFlowConfig(*flowAdmissionURL, *flowAdmissionTokenEnv, *flowAdmissionCA, *flowAdmissionTimeout, *flowReservationsFile, *flowNotificationsFile, topologyFileValue)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if err := extender.RunActive(extender.Options{
		Addr:                   *addr,
		BuildVersion:           version.Version,
		MarginMiB:              marginValue,
		MaxAge:                 maxAgeValue,
		DeclaredMaxAgeMillis:   declaredMaxAgeMillisValue,
		RequireFreshness:       true,
		AllowNoMaxAge:          allowNoMaxAgeValue,
		RequireSliceAccounting: requireSliceAccountingValue,
		TLSCert:                *tlsCert,
		TLSKey:                 *tlsKey,
		AuthToken:              *authToken,
		AdminAddr:              *adminAddr,
		AdminToken:             *adminToken,
		AdminIngestToken:       *adminIngestToken,
		AdminAuthConfig:        *adminAuthConfig,
		AdminTLSCert:           *adminTLSCert,
		AdminTLSKey:            *adminTLSKey,
		AdminClientCA:          *adminClientCA,
		RuntimeConfigFile:      *runtimeConfigFile,
		TelemetrySnapshot:      *snapshot,
		TelemetryDir:           *snapshotDir,
		RequireTelemetry:       *requireTelemetry,
		PodInventory:           *inventory,
		Weights:                weights,
		ReconcileEnabled:       reconcileEnabledValue,
		TopologyFile:           topologyFileValue,
		FragmentationWeight:    fragmentationWeightValue,
		TopologyWeight:         topologyWeightValue,
		FormPolicy:             formPolicyValue,
		Ownership:              ownership,
		Flow:                   flowConfig,
		LeaseAdmissionURL:      *leaseAdmissionURL,
		LeaseAdmissionToken:    leaseAdmissionToken,
		RequireLease:           *requireLease,
	}); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

func finiteNonNegative(value float64) bool {
	return value >= 0 && !math.IsNaN(value) && !math.IsInf(value, 0)
}
