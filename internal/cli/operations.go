package cli

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/internal/operations"
)

const operationsUsage = `usage:
  gpu-reconcile-scheduler operations list -operations-log <path> [filters]
  gpu-reconcile-scheduler operations show -operations-log <path> <id> [-json]

The operations command reads local diagnostic operation logs only. It never
mutates admission state and accepts no token flags.
`

func runOperations(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || (len(args) == 1 && (args[0] == "-h" || args[0] == "--help")) {
		if len(args) == 1 {
			fmt.Fprint(stdout, operationsUsage)
			return 0
		}
		fmt.Fprint(stderr, operationsUsage)
		return 2
	}
	switch args[0] {
	case "list":
		return runOperationsList(args[1:], stdout, stderr)
	case "show":
		return runOperationsShow(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "operations: unknown subcommand %q\n%s", args[0], operationsUsage)
		return 2
	}
}

func runOperationsList(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("operations list", flag.ContinueOnError)
	fs.SetOutput(stderr)
	logPath := fs.String("operations-log", "", "append-only JSONL operation log path; required")
	source := fs.String("source", "", "filter by source (cli or api)")
	status := fs.String("status", "", "filter by status")
	role := fs.String("role", "", "filter by recorded role")
	actor := fs.String("actor", "", "filter by recorded actor")
	scope := fs.String("scope", "", "filter by recorded scope")
	action := fs.String("action", "", "filter by action")
	target := fs.String("target", "", "filter by target")
	limit := fs.Int("limit", operations.DefaultListLimit, "maximum records to print")
	offset := fs.Int("offset", 0, "record offset")
	jsonOutput := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return flagParseExit(err)
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "operations list: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	if strings.TrimSpace(*logPath) == "" {
		fmt.Fprintln(stderr, "operations list: -operations-log is required")
		return 2
	}
	if *limit < 1 || *limit > operations.MaxListLimit {
		fmt.Fprintf(stderr, "operations list: -limit must be between 1 and %d\n", operations.MaxListLimit)
		return 2
	}
	if *offset < 0 {
		fmt.Fprintln(stderr, "operations list: -offset must be >= 0")
		return 2
	}
	switch strings.TrimSpace(*source) {
	case "", "cli", "api":
	default:
		fmt.Fprintln(stderr, "operations list: -source must be cli or api")
		return 2
	}
	records, err := operations.Read(cleanCLIPath(*logPath))
	if err != nil {
		fmt.Fprintln(stderr, "operations list:", err)
		return 1
	}
	filter := operations.Filter{
		Source: strings.TrimSpace(*source),
		Status: strings.TrimSpace(*status),
		Role:   strings.TrimSpace(*role),
		Actor:  strings.TrimSpace(*actor),
		Scope:  strings.TrimSpace(*scope),
		Action: strings.TrimSpace(*action),
		Target: strings.TrimSpace(*target),
		Limit:  *limit,
		Offset: *offset,
	}
	page, total := operations.FilterRecords(records, filter)
	if *jsonOutput {
		payload := struct {
			Records []operations.Record `json:"records"`
			Total   int                 `json:"total"`
			Limit   int                 `json:"limit"`
			Offset  int                 `json:"offset"`
		}{Records: page, Total: total, Limit: *limit, Offset: *offset}
		encoder := json.NewEncoder(stdout)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(payload); err != nil {
			fmt.Fprintf(stderr, "operations list: write output: %v\n", err)
			return 1
		}
		return 0
	}
	if len(page) == 0 {
		fmt.Fprintf(stdout, "No operation records found (total %d).\n", total)
		return 0
	}
	fmt.Fprintf(stdout, "Showing %d of %d operation record(s) (offset %d)\n", len(page), total, *offset)
	writer := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(writer, "TIME\tSOURCE\tID\tROLE\tACTOR\tACTION\tTARGET\tSTATUS\tEXIT")
	for _, record := range page {
		exit := "-"
		if record.ExitStatus != nil {
			exit = fmt.Sprintf("%d", *record.ExitStatus)
		}
		fmt.Fprintf(writer, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			formatOperationTime(record.StartedAtMS), record.Source, record.ID,
			catalogOrDash(record.Role), catalogOrDash(record.Actor), record.Action,
			catalogOrDash(record.Target), record.Status, exit)
	}
	if err := writer.Flush(); err != nil {
		fmt.Fprintf(stderr, "operations list: write output: %v\n", err)
		return 1
	}
	return 0
}

func runOperationsShow(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("operations show", flag.ContinueOnError)
	fs.SetOutput(stderr)
	logPath := fs.String("operations-log", "", "append-only JSONL operation log path; required")
	jsonOutput := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return flagParseExit(err)
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "operations show: exactly one record id is required")
		return 2
	}
	if strings.TrimSpace(*logPath) == "" {
		fmt.Fprintln(stderr, "operations show: -operations-log is required")
		return 2
	}
	id := strings.TrimSpace(fs.Arg(0))
	if id == "" || len(id) > 256 {
		fmt.Fprintln(stderr, "operations show: invalid record id")
		return 2
	}
	records, err := operations.Read(cleanCLIPath(*logPath))
	if err != nil {
		fmt.Fprintln(stderr, "operations show:", err)
		return 1
	}
	for _, record := range records {
		if record.ID != id {
			continue
		}
		if *jsonOutput {
			encoder := json.NewEncoder(stdout)
			encoder.SetIndent("", "  ")
			if err := encoder.Encode(record); err != nil {
				fmt.Fprintf(stderr, "operations show: write output: %v\n", err)
				return 1
			}
			return 0
		}
		fmt.Fprintf(stdout, "id: %s\n", record.ID)
		fmt.Fprintf(stdout, "source: %s\n", record.Source)
		fmt.Fprintf(stdout, "action: %s\n", record.Action)
		if record.Command != "" {
			fmt.Fprintf(stdout, "command: %s\n", record.Command)
		}
		if record.RequestID != "" {
			fmt.Fprintf(stdout, "request_id: %s\n", record.RequestID)
		}
		if record.IdempotencyKey != "" {
			fmt.Fprintf(stdout, "idempotency_key: %s\n", record.IdempotencyKey)
		}
		if record.Actor != "" {
			fmt.Fprintf(stdout, "actor: %s\n", record.Actor)
		}
		if record.Role != "" {
			fmt.Fprintf(stdout, "role: %s\n", record.Role)
		}
		if record.Scope != "" {
			fmt.Fprintf(stdout, "scope: %s\n", record.Scope)
		}
		if record.Target != "" {
			fmt.Fprintf(stdout, "target: %s\n", record.Target)
		}
		fmt.Fprintf(stdout, "started_at: %s\n", formatOperationTime(record.StartedAtMS))
		if record.EndedAtMS > 0 {
			fmt.Fprintf(stdout, "ended_at: %s\n", formatOperationTime(record.EndedAtMS))
		}
		fmt.Fprintf(stdout, "status: %s\n", record.Status)
		if record.ExitStatus != nil {
			fmt.Fprintf(stdout, "exit_status: %d\n", *record.ExitStatus)
		}
		if record.AuditSequence > 0 {
			fmt.Fprintf(stdout, "audit_sequence: %d\n", record.AuditSequence)
		}
		if record.Error != "" {
			fmt.Fprintf(stdout, "error: %s\n", record.Error)
		}
		if len(record.Output) > 0 {
			fmt.Fprintln(stdout, "output:")
			for _, line := range record.Output {
				fmt.Fprintf(stdout, "  %s\n", line)
			}
		}
		return 0
	}
	fmt.Fprintf(stderr, "operations show: record %q not found\n", id)
	return 1
}

func formatOperationTime(millis int64) string {
	if millis <= 0 {
		return "-"
	}
	return time.UnixMilli(millis).UTC().Format("2006-01-02T15:04:05.000Z")
}
