package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/notify"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/strictjson"
)

const alertFileMaxBytes = 64 << 10

const alertsUsage = `usage:
  gpu-reconcile-scheduler alerts render -file <alert.json>
  gpu-reconcile-scheduler alerts request -file <alert.json> -confirmation-file <path> [-required-role operator] [-ttl 5m] [-confirm-base URL]
  gpu-reconcile-scheduler alerts preview -confirmation-file <path> -handle <handle>
  gpu-reconcile-scheduler alerts confirm -confirmation-file <path> -handle <handle> -actor <name> -role <role> -outbox <path> [-flush-dry-run]

Local alert templates and confirmation handles only. No command accepts a real
webhook URL or sends a network request; confirm queues into the local outbox
and optional flush uses the dry-run sender.
`

func runAlerts(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || (len(args) == 1 && (args[0] == "-h" || args[0] == "--help")) {
		if len(args) == 1 {
			fmt.Fprint(stdout, alertsUsage)
			return 0
		}
		fmt.Fprint(stderr, alertsUsage)
		return 2
	}
	switch args[0] {
	case "render":
		return runAlertsRender(args[1:], stdout, stderr)
	case "request":
		return runAlertsRequest(args[1:], stdout, stderr)
	case "preview":
		return runAlertsPreview(args[1:], stdout, stderr)
	case "confirm":
		return runAlertsConfirm(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "alerts: unknown subcommand %q\n%s", args[0], alertsUsage)
		return 2
	}
}

func loadAlertFile(path string) (notify.Alert, error) {
	path = cleanCLIPath(path)
	if path == "" {
		return notify.Alert{}, fmt.Errorf("-file is required")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return notify.Alert{}, fmt.Errorf("read -file: %w", err)
	}
	if len(data) > alertFileMaxBytes {
		return notify.Alert{}, fmt.Errorf("-file exceeds %d bytes", alertFileMaxBytes)
	}
	var alert notify.Alert
	if err := strictjson.Decode(data, &alert); err != nil {
		return notify.Alert{}, fmt.Errorf("decode -file: %w", err)
	}
	return alert, nil
}

func runAlertsRender(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("alerts render", flag.ContinueOnError)
	fs.SetOutput(stderr)
	filePath := fs.String("file", "", "alert JSON file; required")
	if err := fs.Parse(args); err != nil {
		return flagParseExit(err)
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "alerts render: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	alert, err := loadAlertFile(*filePath)
	if err != nil {
		fmt.Fprintln(stderr, "alerts render:", err)
		return 2
	}
	card, err := notify.RenderFeishuCard(alert)
	if err != nil {
		fmt.Fprintln(stderr, "alerts render:", err)
		return 1
	}
	if _, err := stdout.Write(append(card, '\n')); err != nil {
		fmt.Fprintf(stderr, "alerts render: write output: %v\n", err)
		return 1
	}
	return 0
}

func runAlertsRequest(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("alerts request", flag.ContinueOnError)
	fs.SetOutput(stderr)
	filePath := fs.String("file", "", "alert JSON file; required")
	confirmationFile := fs.String("confirmation-file", "", "local confirmation handle store; required")
	requiredRole := fs.String("required-role", "operator", "minimum role required to confirm")
	ttl := fs.Duration("ttl", 5*time.Minute, "confirmation handle lifetime")
	confirmBase := fs.String("confirm-base", "", "optional panel base URL for the QR confirmation link")
	if err := fs.Parse(args); err != nil {
		return flagParseExit(err)
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "alerts request: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	if strings.TrimSpace(*confirmationFile) == "" {
		fmt.Fprintln(stderr, "alerts request: -confirmation-file is required")
		return 2
	}
	if *ttl <= 0 {
		fmt.Fprintln(stderr, "alerts request: -ttl must be > 0")
		return 2
	}
	requiredRoleValue := strings.ToLower(strings.TrimSpace(*requiredRole))
	switch requiredRoleValue {
	case "viewer", "operator", "admin":
	default:
		fmt.Fprintln(stderr, "alerts request: -required-role must be viewer, operator, or admin")
		return 2
	}
	alert, err := loadAlertFile(*filePath)
	if err != nil {
		fmt.Fprintln(stderr, "alerts request:", err)
		return 2
	}
	nowMillis := time.Now().UTC().UnixMilli()
	record, handle, err := notify.CreateConfirmation(cleanCLIPath(*confirmationFile), alert, requiredRoleValue, ttl.Milliseconds(), nowMillis)
	if err != nil {
		fmt.Fprintln(stderr, "alerts request:", err)
		return 1
	}
	payload := struct {
		AlertID         string `json:"alert_id"`
		RequiredRole    string `json:"required_role"`
		ExpiresAtMillis int64  `json:"expires_at_millis"`
		Handle          string `json:"handle"`
		ConfirmationURL string `json:"confirmation_url,omitempty"`
	}{AlertID: record.Alert.ID, RequiredRole: record.RequiredRole, ExpiresAtMillis: record.ExpiresAtMillis, Handle: handle}
	if strings.TrimSpace(*confirmBase) != "" {
		confirmationURL, urlErr := notify.ConfirmationQRPayload(*confirmBase, handle)
		if urlErr != nil {
			fmt.Fprintln(stderr, "alerts request:", urlErr)
			return 2
		}
		payload.ConfirmationURL = confirmationURL
	}
	encoder := json.NewEncoder(stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(payload); err != nil {
		fmt.Fprintf(stderr, "alerts request: write output: %v\n", err)
		return 1
	}
	return 0
}

func runAlertsPreview(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("alerts preview", flag.ContinueOnError)
	fs.SetOutput(stderr)
	confirmationFile := fs.String("confirmation-file", "", "local confirmation handle store; required")
	handle := fs.String("handle", "", "confirmation handle; required")
	if err := fs.Parse(args); err != nil {
		return flagParseExit(err)
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "alerts preview: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	if strings.TrimSpace(*confirmationFile) == "" || strings.TrimSpace(*handle) == "" {
		fmt.Fprintln(stderr, "alerts preview: -confirmation-file and -handle are required")
		return 2
	}
	alert, err := notify.PreviewConfirmation(cleanCLIPath(*confirmationFile), strings.TrimSpace(*handle), time.Now().UTC().UnixMilli())
	if err != nil {
		fmt.Fprintln(stderr, "alerts preview:", err)
		return 1
	}
	card, err := notify.RenderFeishuCard(alert)
	if err != nil {
		fmt.Fprintln(stderr, "alerts preview:", err)
		return 1
	}
	fmt.Fprintf(stdout, "alert_id: %s\ntype: %s\nseverity: %s\nstatus: %s\nsummary: %s\n",
		alert.ID, alert.Type, alert.Severity, alert.Status, alert.Summary)
	if alert.Detail != "" {
		fmt.Fprintf(stdout, "detail: %s\n", alert.Detail)
	}
	fmt.Fprintf(stdout, "card: %s\n", card)
	return 0
}

func runAlertsConfirm(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("alerts confirm", flag.ContinueOnError)
	fs.SetOutput(stderr)
	confirmationFile := fs.String("confirmation-file", "", "local confirmation handle store; required")
	handle := fs.String("handle", "", "confirmation handle; required")
	actor := fs.String("actor", "", "confirming actor name; required")
	role := fs.String("role", "", "confirming role (viewer, operator, admin); required")
	outboxPath := fs.String("outbox", "", "local outbox path; required")
	flushDryRun := fs.Bool("flush-dry-run", false, "flush the local outbox with the dry-run sender")
	if err := fs.Parse(args); err != nil {
		return flagParseExit(err)
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "alerts confirm: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	if strings.TrimSpace(*confirmationFile) == "" || strings.TrimSpace(*handle) == "" ||
		strings.TrimSpace(*actor) == "" || strings.TrimSpace(*role) == "" || strings.TrimSpace(*outboxPath) == "" {
		fmt.Fprintln(stderr, "alerts confirm: -confirmation-file, -handle, -actor, -role, and -outbox are required")
		return 2
	}
	outbox, err := notify.NewOutbox(cleanCLIPath(*outboxPath), nil)
	if err != nil {
		fmt.Fprintln(stderr, "alerts confirm:", err)
		return 1
	}
	confirmed, err := notify.ConfirmAlert(
		cleanCLIPath(*confirmationFile),
		strings.TrimSpace(*handle),
		*actor,
		*role,
		time.Now().UTC().UnixMilli(),
		outbox,
	)
	if err != nil {
		fmt.Fprintln(stderr, "alerts confirm:", err)
		return 1
	}
	delivered := 0
	if *flushDryRun {
		delivered, _ = outbox.Flush(context.Background())
	}
	fmt.Fprintf(stdout, "alert_id: %s\nconfirmed_by: %s\noutbox_enqueued: %t\ndry_run_flushed: %d\n",
		confirmed.Alert.ID, confirmed.ConfirmedBy, confirmed.OutboxEnqueued, delivered)
	return 0
}
