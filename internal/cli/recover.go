package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/execute"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/telemetry"
)

const defaultRecoverIdleAfter = 5 * time.Minute

type recoverSummary struct {
	Journal         string         `json:"journal"`
	Cards           int            `json:"cards"`
	NowMillis       int64          `json:"now_millis"`
	IdleAfterMillis int64          `json:"idle_after_millis"`
	Reclaimed       []recoverLease `json:"reclaimed"`
	Remaining       []recoverLease `json:"remaining"`
}

type recoverLease struct {
	ID               string `json:"id"`
	PodID            string `json:"pod_id"`
	CardID           string `json:"card_id"`
	Node             string `json:"node"`
	State            string `json:"state"`
	MemoryMiB        int64  `json:"memory_mib"`
	Slices           int    `json:"slices"`
	StartMillis      int64  `json:"start_millis"`
	LastActiveMillis int64  `json:"last_active_millis"`
	EndMillis        int64  `json:"end_millis"`
}

// runRecover is the single-writer restart path as an operator command. It
// rebuilds directory occupancy from a telemetry snapshot, expires restored
// pending leases idle for at least -idle-after, saves the post-reclaim journal,
// and prints the result. Active leases require complete release evidence and
// are never expired by the idle timer. It does not provide leader election or
// distributed fencing; the same-host writer lock only rejects stale writes, so
// stop other writers before running it against the same journal.
func runRecover(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("recover", flag.ContinueOnError)
	fs.SetOutput(stderr)
	journalPath := fs.String("journal", "", "lease journal file")
	snapshotPath := fs.String("snapshot", "", "telemetry snapshot JSON used to rebuild card occupancy")
	nowMillis := fs.Int64("now-millis", 0, "recovery clock in Unix milliseconds; 0 uses the current time")
	maxAge := fs.Duration("max-age", 10*time.Second, "maximum telemetry sample age; must be > 0 on the active path")
	idleAfter := fs.Duration("idle-after", defaultRecoverIdleAfter, "expire restored pending leases idle for at least this duration; active leases are never timer-reclaimed; 0 disables")
	jsonOutput := fs.Bool("json", false, "print a JSON summary")
	watch := fs.Bool("watch", false, "keep running as a single-writer reclaim loop until interrupted")
	interval := fs.Duration("interval", 30*time.Second, "reclaim interval for -watch")
	retention := fs.Duration("retention", 0, "with -watch, compact terminal leases older than this duration; 0 disables")
	if err := fs.Parse(args); err != nil {
		return flagParseExit(err)
	}
	if *journalPath == "" || *snapshotPath == "" {
		fmt.Fprintln(stderr, "recover: -journal and -snapshot are required")
		return 2
	}
	if *nowMillis < 0 {
		fmt.Fprintln(stderr, "recover: -now-millis must be >= 0")
		return 2
	}
	if *maxAge <= 0 || maxAge.Milliseconds() <= 0 {
		fmt.Fprintln(stderr, "recover: -max-age must be > 0 and at least 1ms")
		return 2
	}
	if *idleAfter < 0 {
		fmt.Fprintln(stderr, "recover: -idle-after must be >= 0")
		return 2
	}
	if *idleAfter > 0 && idleAfter.Milliseconds() == 0 {
		fmt.Fprintln(stderr, "recover: -idle-after must be 0 or at least 1ms")
		return 2
	}
	if *watch && *interval <= 0 {
		fmt.Fprintln(stderr, "recover: -interval must be > 0 with -watch")
		return 2
	}
	if *retention < 0 {
		fmt.Fprintln(stderr, "recover: -retention must be >= 0")
		return 2
	}
	if *retention > 0 && !*watch {
		fmt.Fprintln(stderr, "recover: -retention requires -watch")
		return 2
	}
	if *retention > 0 && retention.Milliseconds() == 0 {
		fmt.Fprintln(stderr, "recover: -retention must be 0 or at least 1ms")
		return 2
	}
	if *watch && *jsonOutput {
		fmt.Fprintln(stderr, "recover: -json cannot be combined with -watch")
		return 2
	}
	now := *nowMillis
	if now == 0 {
		now = time.Now().UnixMilli()
	}
	cards, _, err := telemetry.Load(*snapshotPath, now, maxAge.Milliseconds())
	if err != nil {
		fmt.Fprintf(stderr, "recover: snapshot: %v\n", err)
		return 1
	}
	for _, card := range cards {
		if card.Stale {
			fmt.Fprintf(stderr, "recover: snapshot card %q is stale or has an invalid timestamp\n", card.ID)
			return 1
		}
	}
	executor, store, reclaimed, err := execute.RestoreFromJournalActive(*journalPath, cards, now, idleAfter.Milliseconds())
	if err != nil {
		fmt.Fprintf(stderr, "recover: %v\n", err)
		return 1
	}
	summary := recoverSummary{
		Journal:         *journalPath,
		Cards:           len(cards),
		NowMillis:       now,
		IdleAfterMillis: idleAfter.Milliseconds(),
		Reclaimed:       leaseSummaries(reclaimed),
		Remaining:       make([]recoverLease, 0),
	}
	for _, lease := range store.Manager().List() {
		if lease.State == model.LeaseActive || lease.State == model.LeasePending {
			summary.Remaining = append(summary.Remaining, toRecoverLease(lease))
		}
	}
	if *jsonOutput {
		encoder := json.NewEncoder(stdout)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(summary); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
	}
	fmt.Fprintf(stdout, "recover: recovered %d card(s); reclaimed %d lease(s); remaining %d live lease(s)\n", summary.Cards, len(summary.Reclaimed), len(summary.Remaining))
	for _, lease := range summary.Reclaimed {
		fmt.Fprintf(stdout, "recover: reclaimed %s pod=%s card=%s\n", lease.ID, lease.PodID, lease.CardID)
	}
	for _, lease := range summary.Remaining {
		fmt.Fprintf(stdout, "recover: live %s pod=%s card=%s state=%s\n", lease.ID, lease.PodID, lease.CardID, lease.State)
	}
	if *watch {
		service := &execute.RecoveryService{
			Executor:                executor,
			Store:                   store,
			IdleAfterMillis:         idleAfter.Milliseconds(),
			TerminalRetentionMillis: retention.Milliseconds(),
			OnReclaim: func(leases []model.Lease) {
				for _, lease := range leases {
					fmt.Fprintf(stdout, "recover: watch reclaimed %s pod=%s card=%s\n", lease.ID, lease.PodID, lease.Placement.CardID)
				}
			},
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		if err := service.Run(ctx, *interval); err != nil {
			fmt.Fprintf(stderr, "recover: watch: %v\n", err)
			return 1
		}
	}
	return 0
}

func leaseSummaries(leases []model.Lease) []recoverLease {
	out := make([]recoverLease, 0, len(leases))
	for _, lease := range leases {
		out = append(out, toRecoverLease(lease))
	}
	return out
}

func toRecoverLease(lease model.Lease) recoverLease {
	return recoverLease{
		ID:               lease.ID,
		PodID:            lease.PodID,
		CardID:           lease.Placement.CardID,
		Node:             lease.Placement.Node,
		State:            string(lease.State),
		MemoryMiB:        lease.MemoryMiB,
		Slices:           lease.Slices,
		StartMillis:      lease.StartMillis,
		LastActiveMillis: lease.LastActiveMillis,
		EndMillis:        lease.EndMillis,
	}
}
