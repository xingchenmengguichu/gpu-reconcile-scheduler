// Command timer-baseline is the experiment-only timer-only admission baseline.
//
// It runs the production admission handler and lease store with terminal
// release evidence disabled, so idle active leases are reclaimed by the timer.
// This reproduces the legacy behavior for the paired lease experiment without
// changing the production serve command or its defaults.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "timer-baseline:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	flags := flag.NewFlagSet("timer-baseline", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	addr := flags.String("addr", ":8080", "listen address")
	journal := flags.String("journal", "", "lease journal file (required)")
	snapshot := flags.String("telemetry-snapshot", "", "telemetry snapshot file (required)")
	margin := flags.Int64("margin-mib", 512, "reconciliation margin in MiB")
	maxAge := flags.Duration("max-age", 30*time.Minute, "maximum telemetry sample age; must be > 0")
	idleAfter := flags.Duration("idle-after", 3*time.Second, "expire active or pending leases idle for at least this duration")
	interval := flags.Duration("interval", time.Second, "reclaim loop interval")
	operationTimeout := flags.Duration("operation-timeout", 5*time.Second, "bound ordinary store operations")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *journal == "" || *snapshot == "" {
		return fmt.Errorf("-journal and -telemetry-snapshot are required")
	}
	if *margin < 0 || *maxAge <= 0 || *idleAfter < 0 || *interval <= 0 || *operationTimeout < 0 {
		return fmt.Errorf("invalid duration or margin flag")
	}
	store, err := lease.OpenStore(*journal)
	if err != nil {
		return err
	}
	// Explicit experiment baseline: no terminal evidence requirement and idle
	// active leases expire on the timer. Production serve forces evidence on.
	if err := store.SetRequireTerminalEvidence(false); err != nil {
		return fmt.Errorf("set terminal evidence policy: %w", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return admission.Run(ctx, admission.ServerOptions{
		Addr:  *addr,
		Store: store,
		Gate: reconcile.Gate{
			MarginMiB:    *margin,
			MaxAgeMillis: maxAge.Milliseconds(),
		},
		Checker:                 feasibility.Checker{},
		Cards:                   admission.SnapshotCardSource{Path: *snapshot},
		RequireFreshness:        true,
		RequireTerminalEvidence: false,
		IdleAfterMillis:         idleAfter.Milliseconds(),
		Interval:                *interval,
		OperationTimeout:        *operationTimeout,
	})
}
