package cli

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/audit"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

const maxAuditInputBytes = 4 << 20

type auditInput struct {
	Cards        []auditCard      `json:"cards"`
	Leases       []auditLease     `json:"leases"`
	BaseDeclared map[string]int64 `json:"base_declared"`
}

type auditCard struct {
	ID               string `json:"id"`
	Node             string `json:"node"`
	SliceCount       int    `json:"slice_count"`
	UsedSlices       int    `json:"used_slices"`
	MemoryMiB        int64  `json:"memory_mib"`
	DeclaredFreeMiB  int64  `json:"declared_free_mib"`
	MeasuredFreeMiB  int64  `json:"measured_free_mib"`
	MeasuredUsedMiB  int64  `json:"measured_used_mib"`
	SensitiveUsedMiB int64  `json:"sensitive_used_mib"`
	MeasuredAtMillis int64  `json:"measured_at_millis"`
	Stale            bool   `json:"stale"`
}

type auditLease struct {
	ID               string `json:"id"`
	PodID            string `json:"pod_id"`
	CardID           string `json:"card_id"`
	Node             string `json:"node"`
	State            string `json:"state"`
	StartMillis      int64  `json:"start_millis"`
	EndMillis        int64  `json:"end_millis"`
	LastActiveMillis int64  `json:"last_active_millis"`
	MemoryMiB        int64  `json:"memory_mib"`
	Slices           int    `json:"slices"`
	Tenant           string `json:"tenant"`
	Sensitive        bool   `json:"sensitive"`
}

// runAudit is the read-only capacity audit command. It accepts the
// pkg/audit.Snapshot shape with snake_case JSON keys, rejects unknown fields,
// and exits 0 for a clean snapshot, 1 for violations or input errors, and 2
// for usage errors.
func runAudit(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("audit", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("input", "", "JSON audit snapshot file (cards, leases, optional base_declared)")
	if err := fs.Parse(args); err != nil {
		return flagParseExit(err)
	}
	if *path == "" {
		fmt.Fprintln(stderr, "audit: -input is required")
		return 2
	}
	file, err := os.Open(*path)
	if err != nil {
		fmt.Fprintf(stderr, "audit: %v\n", err)
		return 1
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, maxAuditInputBytes+1))
	if err != nil {
		fmt.Fprintf(stderr, "audit: %v\n", err)
		return 1
	}
	if len(data) > maxAuditInputBytes {
		fmt.Fprintf(stderr, "audit: input exceeds %d bytes\n", maxAuditInputBytes)
		return 1
	}
	var input auditInput
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		fmt.Fprintf(stderr, "audit: %v\n", err)
		return 1
	}
	if err := ensureJSONEOF(decoder); err != nil {
		fmt.Fprintf(stderr, "audit: %v\n", err)
		return 1
	}
	violations := audit.Check(toAuditSnapshot(input))
	if len(violations) == 0 {
		fmt.Fprintf(stdout, "audit: clean (%d cards, %d leases)\n", len(input.Cards), len(input.Leases))
		return 0
	}
	for _, violation := range violations {
		fmt.Fprintf(stdout, "audit: %s\n", violation)
	}
	return 1
}

func ensureJSONEOF(decoder *json.Decoder) error {
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return fmt.Errorf("unexpected trailing JSON value")
		}
		return err
	}
	return nil
}

func toAuditSnapshot(input auditInput) audit.Snapshot {
	snapshot := audit.Snapshot{
		Cards:        make([]model.Card, 0, len(input.Cards)),
		Leases:       make([]model.Lease, 0, len(input.Leases)),
		BaseDeclared: input.BaseDeclared,
	}
	for _, card := range input.Cards {
		snapshot.Cards = append(snapshot.Cards, model.Card{
			ID:               card.ID,
			Node:             card.Node,
			SliceCount:       card.SliceCount,
			UsedSlices:       card.UsedSlices,
			MemoryMiB:        card.MemoryMiB,
			DeclaredFreeMiB:  card.DeclaredFreeMiB,
			MeasuredFreeMiB:  card.MeasuredFreeMiB,
			MeasuredUsedMiB:  card.MeasuredUsedMiB,
			SensitiveUsedMiB: card.SensitiveUsedMiB,
			MeasuredAtMillis: card.MeasuredAtMillis,
			Stale:            card.Stale,
		})
	}
	for _, lease := range input.Leases {
		snapshot.Leases = append(snapshot.Leases, model.Lease{
			ID:               lease.ID,
			PodID:            lease.PodID,
			Placement:        model.Placement{Node: lease.Node, CardID: lease.CardID},
			State:            model.LeaseState(lease.State),
			StartMillis:      lease.StartMillis,
			EndMillis:        lease.EndMillis,
			LastActiveMillis: lease.LastActiveMillis,
			MemoryMiB:        lease.MemoryMiB,
			Slices:           lease.Slices,
			Tenant:           lease.Tenant,
			Sensitive:        lease.Sensitive,
		})
	}
	return snapshot
}
