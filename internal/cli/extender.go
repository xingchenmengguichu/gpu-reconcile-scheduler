package cli

import (
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/config"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/extender"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scheduling"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

func runExtender(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("extender", flag.ContinueOnError)
	fs.SetOutput(stderr)
	addr := fs.String("addr", ":8080", "listen address")
	margin := fs.Int64("margin-mib", 512, "reconciliation margin in MiB")
	maxAge := fs.Duration("max-age", 10*time.Second, "maximum telemetry sample age; zero disables the check")
	tlsCert := fs.String("tls-cert", "", "TLS certificate file; requires -tls-key")
	tlsKey := fs.String("tls-key", "", "TLS key file; requires -tls-cert")
	authToken := fs.String("auth-token", os.Getenv("EXTENDER_AUTH_TOKEN"), "shared bearer token; empty disables authentication")
	adminAddr := fs.String("admin-addr", "", "admin listener address; empty disables the operator console")
	adminToken := fs.String("admin-token", os.Getenv("EXTENDER_ADMIN_TOKEN"), "admin bearer token; required with -admin-addr")
	adminIngestToken := fs.String("admin-ingest-token", os.Getenv("EXTENDER_ADMIN_INGEST_TOKEN"), "optional ingest-only bearer token; requires -admin-addr and falls back to -admin-token")
	adminTLSCert := fs.String("admin-tls-cert", "", "TLS certificate for the admin listener; requires -admin-tls-key and -admin-addr")
	adminTLSKey := fs.String("admin-tls-key", "", "TLS key for the admin listener; requires -admin-tls-cert and -admin-addr")
	snapshot := fs.String("telemetry-snapshot", "", "telemetry snapshot enabling the standard kube-scheduler extender at /extender")
	snapshotDir := fs.String("telemetry-dir", "", "directory of *.json telemetry snapshots, one per node; mutually exclusive with -telemetry-snapshot")
	requireTelemetry := fs.Bool("require-telemetry", false, "report not-ready when no telemetry source is configured")
	inventory := fs.String("pod-inventory", "", "UID-to-card inventory for standard preempt meta victims")
	topologyFile := fs.String("topology-file", "", "topology JSON file enabling the opt-in fragmentation/topology scoring policy")
	fragmentationWeight := fs.Float64("fragmentation-weight", 0, "opt-in fragmentation weight; 0 disables the policy")
	topologyWeight := fs.Float64("topology-weight", 0, "opt-in topology headroom weight; 0 disables the policy")
	configPath := fs.String("config", "", "JSON config file for defaults; explicit flags win")
	if err := fs.Parse(args); err != nil {
		return flagParseExit(err)
	}
	if (*tlsCert == "") != (*tlsKey == "") {
		fmt.Fprintln(stderr, "both -tls-cert and -tls-key are required for TLS")
		return 2
	}
	if (*adminAddr == "") != (*adminToken == "") {
		fmt.Fprintln(stderr, "both -admin-addr and -admin-token are required together")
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
	marginValue := *margin
	maxAgeValue := *maxAge
	topologyFileValue := *topologyFile
	fragmentationWeightValue := *fragmentationWeight
	topologyWeightValue := *topologyWeight
	var weights scoring.Weights
	var reconcileEnabled *bool
	// Precedence for topology settings: explicit flags > -config values >
	// built-in defaults (topology off, zero weights). Setting both weights to
	// zero disables the opt-in policy even when a topology file is supplied.
	if *configPath != "" {
		cfg, err := config.Load(*configPath)
		if err != nil {
			fmt.Fprintf(stderr, "extender: config: %v\n", err)
			return 1
		}
		explicit := make(map[string]bool)
		fs.Visit(func(f *flag.Flag) { explicit[f.Name] = true })
		if !explicit["margin-mib"] {
			marginValue = cfg.Reconcile.MarginMiB
		}
		if !explicit["max-age"] {
			maxAgeValue = time.Duration(cfg.Telemetry.MaxAge)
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
		weights = scoring.Weights{
			Interference: cfg.Scoring.InterferenceWeight,
			Gap:          cfg.Scoring.GapWeight,
			Packing:      cfg.Scoring.PackingWeight,
		}
		enabled := cfg.Reconcile.Enabled
		reconcileEnabled = &enabled
	}
	policyWeights := scheduling.Weights{
		Fragmentation: fragmentationWeightValue,
		Topology:      topologyWeightValue,
	}
	if err := policyWeights.Validate(); err != nil {
		fmt.Fprintf(stderr, "extender: %v\n", err)
		return 2
	}
	if err := extender.Run(extender.Options{
		Addr:                *addr,
		MarginMiB:           marginValue,
		MaxAge:              maxAgeValue,
		TLSCert:             *tlsCert,
		TLSKey:              *tlsKey,
		AuthToken:           *authToken,
		AdminAddr:           *adminAddr,
		AdminToken:          *adminToken,
		AdminIngestToken:    *adminIngestToken,
		AdminTLSCert:        *adminTLSCert,
		AdminTLSKey:         *adminTLSKey,
		TelemetrySnapshot:   *snapshot,
		TelemetryDir:        *snapshotDir,
		RequireTelemetry:    *requireTelemetry,
		PodInventory:        *inventory,
		Weights:             weights,
		ReconcileEnabled:    reconcileEnabled,
		TopologyFile:        topologyFileValue,
		FragmentationWeight: fragmentationWeightValue,
		TopologyWeight:      topologyWeightValue,
	}); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}
