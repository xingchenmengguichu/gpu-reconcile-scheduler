package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/internal/operations"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/fsutil"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/notify"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/qr"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/strictjson"
)

const (
	alertFileMaxBytes    = 64 << 10
	alertSilenceMaxBytes = 64 << 10
	defaultAlertCLIActor = "local-cli"
)

const alertsUsage = `usage:
  gpu-reconcile-scheduler alerts render -file <alert.json>
  gpu-reconcile-scheduler alerts request -file <alert.json> -confirmation-file <path> [-required-role operator] [-ttl 5m] [-confirm-base URL] [-qr-out path.svg|path.png] [-operations-log path] [-actor name] [-role role]
  gpu-reconcile-scheduler alerts preview -confirmation-file <path> -handle <handle> [-operations-log path] [-actor name] [-role role]
  gpu-reconcile-scheduler alerts confirm -confirmation-file <path> -handle <handle> -actor <name> -role <role> -outbox <path> [-flush-dry-run] [-operations-log path]
  gpu-reconcile-scheduler alerts dispatch -event-file <event.json> -outbox <path> [-suppressor-state path] [-cooldown 5m] [-silence-file rules.json] [-operations-log path] [-flush-dry-run]

Local alert templates, confirmation handles, deterministic QR output, and
dry-run dispatch only. No command accepts a real webhook URL or sends a network
request; confirm queues into the local outbox and optional flush uses the
dry-run sender. -actor and -role are local CLI audit labels, not network
authentication.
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
	case "dispatch":
		return runAlertsDispatch(args[1:], stdout, stderr)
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

func alertRoleRank(role string) int {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "viewer":
		return 1
	case "operator":
		return 2
	case "admin":
		return 3
	default:
		return 0
	}
}

func normalizeAlertCLIRole(raw string) (string, bool) {
	role := strings.ToLower(strings.TrimSpace(raw))
	if alertRoleRank(role) == 0 {
		return "", false
	}
	return role, true
}

func normalizeAlertCLIActor(raw string) (string, error) {
	actor := strings.TrimSpace(raw)
	if actor == "" || len(actor) > 128 || strings.ContainsAny(actor, "\x00\r\n") {
		return "", errors.New("-actor must be a non-empty single-line name up to 128 bytes")
	}
	return actor, nil
}

func appendAlertCLIAudit(logPath, action, command, target, actor, role, idempotencyKey, status string, startedAtMillis, endedAtMillis int64, output []string, errText string) error {
	logPath = cleanCLIPath(logPath)
	if logPath == "" {
		return nil
	}
	if endedAtMillis < startedAtMillis {
		endedAtMillis = startedAtMillis
	}
	record := operations.Record{
		ID:             operations.NewRecordID("cli-"+strings.ReplaceAll(action, ".", "-"), time.Now()),
		Source:         "cli",
		IdempotencyKey: idempotencyKey,
		Actor:          actor,
		Role:           role,
		Scope:          "alert-confirmation",
		Action:         action,
		Command:        command,
		Target:         target,
		StartedAtMS:    startedAtMillis,
		EndedAtMS:      endedAtMillis,
		Status:         status,
		Output:         output,
		Error:          errText,
	}
	return operations.Append(logPath, record, operations.DefaultMaxLogBytes)
}

func alertAuditFailureStatus(err error) string {
	switch {
	case errors.Is(err, notify.ErrConfirmationNotFound),
		errors.Is(err, notify.ErrConfirmationExpired),
		errors.Is(err, notify.ErrConfirmationUsed),
		errors.Is(err, notify.ErrConfirmationRole):
		return "denied"
	default:
		return "error"
	}
}

// validateAlertOutputPath validates a local QR output path and returns its
// cleaned form. Parent directory traversal is rejected, the parent directory
// must already exist, and an existing directory or symlink target is refused.
func validateAlertOutputPath(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", errors.New("-qr-out path is required")
	}
	if strings.ContainsAny(raw, "\x00\r\n") {
		return "", errors.New("-qr-out path contains a control character")
	}
	unified := strings.ReplaceAll(raw, "\\", "/")
	for _, part := range strings.Split(unified, "/") {
		if part == ".." {
			return "", errors.New("-qr-out must not contain parent directory segments")
		}
	}
	cleaned := cleanCLIPath(raw)
	if cleaned == "" || cleaned == "." {
		return "", errors.New("-qr-out must name a file")
	}
	parent := filepath.Dir(cleaned)
	info, err := os.Stat(parent)
	if err != nil {
		return "", fmt.Errorf("-qr-out parent directory is unavailable: %w", err)
	}
	if !info.IsDir() {
		return "", errors.New("-qr-out parent is not a directory")
	}
	if existing, err := os.Lstat(cleaned); err == nil {
		if existing.IsDir() {
			return "", errors.New("-qr-out must not name a directory")
		}
		if existing.Mode()&os.ModeSymlink != 0 {
			return "", errors.New("-qr-out must not name a symbolic link")
		}
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("-qr-out target is unavailable: %w", err)
	}
	return cleaned, nil
}

func writeAlertOutputFile(path string, data []byte) error {
	parent := filepath.Dir(path)
	temp, err := os.CreateTemp(parent, "alert-output-*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary output: %w", err)
	}
	tempName := temp.Name()
	cleanup := func() {
		_ = temp.Close()
		_ = os.Remove(tempName)
	}
	if err := temp.Chmod(0o600); err != nil {
		cleanup()
		return fmt.Errorf("set output permissions: %w", err)
	}
	if _, err := temp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("write output: %w", err)
	}
	if err := temp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("sync output: %w", err)
	}
	if err := temp.Close(); err != nil {
		cleanup()
		return fmt.Errorf("close output: %w", err)
	}
	if err := os.Rename(tempName, path); err != nil {
		cleanup()
		return fmt.Errorf("replace output: %w", err)
	}
	if err := fsutil.SyncDir(parent); err != nil {
		return fmt.Errorf("sync output directory: %w", err)
	}
	return nil
}

func runAlertsRequest(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("alerts request", flag.ContinueOnError)
	fs.SetOutput(stderr)
	filePath := fs.String("file", "", "alert JSON file; required")
	confirmationFile := fs.String("confirmation-file", "", "local confirmation handle store; required")
	requiredRole := fs.String("required-role", "operator", "minimum role required to confirm")
	ttl := fs.Duration("ttl", 5*time.Minute, "confirmation handle lifetime")
	confirmBase := fs.String("confirm-base", "", "optional panel base URL for the QR confirmation link")
	qrOut := fs.String("qr-out", "", "optional deterministic QR output path ending in .svg or .png; requires -confirm-base")
	operationsLog := fs.String("operations-log", "", "optional append-only JSONL audit log")
	actorFlag := fs.String("actor", defaultAlertCLIActor, "local CLI actor label for audit records")
	roleFlag := fs.String("role", "operator", "local CLI role label for audit records")
	if err := fs.Parse(args); err != nil {
		return flagParseExit(err)
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "alerts request: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	startedAt := time.Now().UTC().UnixMilli()
	if strings.TrimSpace(*confirmationFile) == "" {
		fmt.Fprintln(stderr, "alerts request: -confirmation-file is required")
		return 2
	}
	if *ttl <= 0 {
		fmt.Fprintln(stderr, "alerts request: -ttl must be > 0")
		return 2
	}
	requiredRoleValue, ok := normalizeAlertCLIRole(*requiredRole)
	if !ok {
		fmt.Fprintln(stderr, "alerts request: -required-role must be viewer, operator, or admin")
		return 2
	}
	roleValue, ok := normalizeAlertCLIRole(*roleFlag)
	if !ok {
		fmt.Fprintln(stderr, "alerts request: -role must be viewer, operator, or admin")
		return 2
	}
	actorValue, err := normalizeAlertCLIActor(*actorFlag)
	if err != nil {
		fmt.Fprintln(stderr, "alerts request:", err)
		return 2
	}
	confirmBaseValue := strings.TrimSpace(*confirmBase)
	qrOutValue := strings.TrimSpace(*qrOut)
	qrFormat := ""
	var qrPath string
	if qrOutValue != "" {
		if confirmBaseValue == "" {
			fmt.Fprintln(stderr, "alerts request: -qr-out requires -confirm-base")
			return 2
		}
		switch strings.ToLower(filepath.Ext(qrOutValue)) {
		case ".svg":
			qrFormat = "svg"
		case ".png":
			qrFormat = "png"
		default:
			fmt.Fprintln(stderr, "alerts request: -qr-out must end in .svg or .png")
			return 2
		}
		validatedPath, pathErr := validateAlertOutputPath(qrOutValue)
		if pathErr != nil {
			fmt.Fprintln(stderr, "alerts request:", pathErr)
			return 2
		}
		qrPath = validatedPath
		probeURL, urlErr := notify.ConfirmationURL(confirmBaseValue, strings.Repeat("a", 43))
		if urlErr != nil {
			fmt.Fprintln(stderr, "alerts request:", urlErr)
			return 2
		}
		if _, encodeErr := qr.EncodeBytes([]byte(probeURL)); encodeErr != nil {
			fmt.Fprintln(stderr, "alerts request:", encodeErr)
			return 2
		}
	}
	alert, err := loadAlertFile(*filePath)
	if err != nil {
		fmt.Fprintln(stderr, "alerts request:", err)
		if auditErr := appendAlertCLIAudit(*operationsLog, "alert.request", "alerts request", "alert-file", actorValue, roleValue, "", "error", startedAt, time.Now().UTC().UnixMilli(), nil, err.Error()); auditErr != nil {
			fmt.Fprintln(stderr, "alerts request: audit log:", auditErr)
		}
		return 2
	}
	nowMillis := time.Now().UTC().UnixMilli()
	record, handle, err := notify.CreateConfirmation(cleanCLIPath(*confirmationFile), alert, requiredRoleValue, ttl.Milliseconds(), nowMillis)
	if err != nil {
		fmt.Fprintln(stderr, "alerts request:", err)
		if auditErr := appendAlertCLIAudit(*operationsLog, "alert.request", "alerts request", alert.ID, actorValue, roleValue, "", "error", startedAt, time.Now().UTC().UnixMilli(), []string{"required_role=" + requiredRoleValue}, err.Error()); auditErr != nil {
			fmt.Fprintln(stderr, "alerts request: audit log:", auditErr)
		}
		return 1
	}
	payload := struct {
		AlertID         string `json:"alert_id"`
		RequiredRole    string `json:"required_role"`
		ExpiresAtMillis int64  `json:"expires_at_millis"`
		Handle          string `json:"handle"`
		ConfirmationURL string `json:"confirmation_url,omitempty"`
		QRPath          string `json:"qr_path,omitempty"`
		QRFormat        string `json:"qr_format,omitempty"`
		QRSHA256        string `json:"qr_sha256,omitempty"`
		QRVersion       int    `json:"qr_version,omitempty"`
		QRModules       int    `json:"qr_modules,omitempty"`
		QRMask          *int   `json:"qr_mask,omitempty"`
		QRScale         int    `json:"qr_scale,omitempty"`
		QRQuietZone     int    `json:"qr_quiet_zone,omitempty"`
		QRErrorLevel    string `json:"qr_error_correction,omitempty"`
	}{AlertID: record.Alert.ID, RequiredRole: record.RequiredRole, ExpiresAtMillis: record.ExpiresAtMillis, Handle: handle}
	auditOutput := []string{
		"required_role=" + record.RequiredRole,
		"ttl_millis=" + fmt.Sprintf("%d", ttl.Milliseconds()),
		"confirm_base_configured=" + fmt.Sprintf("%t", confirmBaseValue != ""),
		"qr_requested=" + fmt.Sprintf("%t", qrPath != ""),
	}
	if confirmBaseValue != "" {
		confirmationURL, urlErr := notify.ConfirmationQRPayload(confirmBaseValue, handle)
		if urlErr != nil {
			fmt.Fprintln(stderr, "alerts request:", urlErr)
			if auditErr := appendAlertCLIAudit(*operationsLog, "alert.request", "alerts request", alert.ID, actorValue, roleValue, record.IdempotencyKey, "error", startedAt, time.Now().UTC().UnixMilli(), auditOutput, urlErr.Error()); auditErr != nil {
				fmt.Fprintln(stderr, "alerts request: audit log:", auditErr)
			}
			return 2
		}
		payload.ConfirmationURL = confirmationURL
		if qrPath != "" {
			code, encodeErr := qr.EncodeBytes([]byte(confirmationURL))
			if encodeErr != nil {
				fmt.Fprintln(stderr, "alerts request:", encodeErr)
				if auditErr := appendAlertCLIAudit(*operationsLog, "alert.request", "alerts request", alert.ID, actorValue, roleValue, record.IdempotencyKey, "error", startedAt, time.Now().UTC().UnixMilli(), auditOutput, encodeErr.Error()); auditErr != nil {
					fmt.Fprintln(stderr, "alerts request: audit log:", auditErr)
				}
				return 1
			}
			var rendered []byte
			var renderErr error
			switch qrFormat {
			case "svg":
				rendered, renderErr = qr.RenderSVG(code, qr.DefaultModuleScale, qr.DefaultQuietZone)
			case "png":
				rendered, renderErr = qr.RenderPNG(code, qr.DefaultModuleScale, qr.DefaultQuietZone)
			}
			if renderErr != nil {
				fmt.Fprintln(stderr, "alerts request:", renderErr)
				if auditErr := appendAlertCLIAudit(*operationsLog, "alert.request", "alerts request", alert.ID, actorValue, roleValue, record.IdempotencyKey, "error", startedAt, time.Now().UTC().UnixMilli(), auditOutput, renderErr.Error()); auditErr != nil {
					fmt.Fprintln(stderr, "alerts request: audit log:", auditErr)
				}
				return 1
			}
			if writeErr := writeAlertOutputFile(qrPath, rendered); writeErr != nil {
				fmt.Fprintln(stderr, "alerts request:", writeErr)
				if auditErr := appendAlertCLIAudit(*operationsLog, "alert.request", "alerts request", alert.ID, actorValue, roleValue, record.IdempotencyKey, "error", startedAt, time.Now().UTC().UnixMilli(), auditOutput, writeErr.Error()); auditErr != nil {
					fmt.Fprintln(stderr, "alerts request: audit log:", auditErr)
				}
				return 1
			}
			digest := sha256.Sum256(rendered)
			payload.QRPath = qrPath
			payload.QRFormat = qrFormat
			payload.QRSHA256 = hex.EncodeToString(digest[:])
			payload.QRVersion = code.Version()
			payload.QRModules = code.ModuleCount()
			maskValue := code.Mask()
			payload.QRMask = &maskValue
			payload.QRScale = qr.DefaultModuleScale
			payload.QRQuietZone = qr.DefaultQuietZone
			payload.QRErrorLevel = code.ECCLevel()
			auditOutput = append(auditOutput, "qr_format="+qrFormat, "qr_sha256="+payload.QRSHA256)
		}
	}
	encoder := json.NewEncoder(stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(payload); err != nil {
		fmt.Fprintf(stderr, "alerts request: write output: %v\n", err)
		if auditErr := appendAlertCLIAudit(*operationsLog, "alert.request", "alerts request", alert.ID, actorValue, roleValue, record.IdempotencyKey, "error", startedAt, time.Now().UTC().UnixMilli(), auditOutput, err.Error()); auditErr != nil {
			fmt.Fprintln(stderr, "alerts request: audit log:", auditErr)
		}
		return 1
	}
	if auditErr := appendAlertCLIAudit(*operationsLog, "alert.request", "alerts request", alert.ID, actorValue, roleValue, record.IdempotencyKey, "ok", startedAt, time.Now().UTC().UnixMilli(), auditOutput, ""); auditErr != nil {
		fmt.Fprintln(stderr, "alerts request: audit log:", auditErr)
		return 1
	}
	return 0
}

func runAlertsPreview(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("alerts preview", flag.ContinueOnError)
	fs.SetOutput(stderr)
	confirmationFile := fs.String("confirmation-file", "", "local confirmation handle store; required")
	handle := fs.String("handle", "", "confirmation handle; required")
	operationsLog := fs.String("operations-log", "", "optional append-only JSONL audit log")
	actorFlag := fs.String("actor", defaultAlertCLIActor, "local CLI actor label for audit records")
	roleFlag := fs.String("role", "operator", "local CLI role label used for the role-rank check")
	if err := fs.Parse(args); err != nil {
		return flagParseExit(err)
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "alerts preview: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	startedAt := time.Now().UTC().UnixMilli()
	if strings.TrimSpace(*confirmationFile) == "" || strings.TrimSpace(*handle) == "" {
		fmt.Fprintln(stderr, "alerts preview: -confirmation-file and -handle are required")
		return 2
	}
	roleValue, ok := normalizeAlertCLIRole(*roleFlag)
	if !ok {
		fmt.Fprintln(stderr, "alerts preview: -role must be viewer, operator, or admin")
		return 2
	}
	actorValue, err := normalizeAlertCLIActor(*actorFlag)
	if err != nil {
		fmt.Fprintln(stderr, "alerts preview:", err)
		return 2
	}
	handleValue := strings.TrimSpace(*handle)
	preview, err := notify.PreviewConfirmationDetails(cleanCLIPath(*confirmationFile), handleValue, time.Now().UTC().UnixMilli())
	if err != nil {
		fmt.Fprintln(stderr, "alerts preview:", err)
		if auditErr := appendAlertCLIAudit(*operationsLog, "alert.preview", "alerts preview", "confirmation", actorValue, roleValue, "", alertAuditFailureStatus(err), startedAt, time.Now().UTC().UnixMilli(), nil, err.Error()); auditErr != nil {
			fmt.Fprintln(stderr, "alerts preview: audit log:", auditErr)
		}
		return 1
	}
	if alertRoleRank(roleValue) < alertRoleRank(preview.RequiredRole) {
		err := fmt.Errorf("role cannot view this alert confirmation: role %s is below required role %s", roleValue, preview.RequiredRole)
		fmt.Fprintln(stderr, "alerts preview:", err)
		if auditErr := appendAlertCLIAudit(*operationsLog, "alert.preview", "alerts preview", preview.Alert.ID, actorValue, roleValue, preview.IdempotencyKey, "denied", startedAt, time.Now().UTC().UnixMilli(), []string{"required_role=" + preview.RequiredRole}, err.Error()); auditErr != nil {
			fmt.Fprintln(stderr, "alerts preview: audit log:", auditErr)
		}
		return 1
	}
	card, err := notify.RenderFeishuCard(preview.Alert)
	if err != nil {
		fmt.Fprintln(stderr, "alerts preview:", err)
		if auditErr := appendAlertCLIAudit(*operationsLog, "alert.preview", "alerts preview", preview.Alert.ID, actorValue, roleValue, preview.IdempotencyKey, "error", startedAt, time.Now().UTC().UnixMilli(), []string{"required_role=" + preview.RequiredRole}, err.Error()); auditErr != nil {
			fmt.Fprintln(stderr, "alerts preview: audit log:", auditErr)
		}
		return 1
	}
	fmt.Fprintf(stdout, "alert_id: %s\ntype: %s\nseverity: %s\nstatus: %s\nsummary: %s\n",
		preview.Alert.ID, preview.Alert.Type, preview.Alert.Severity, preview.Alert.Status, preview.Alert.Summary)
	if preview.Alert.Detail != "" {
		fmt.Fprintf(stdout, "detail: %s\n", preview.Alert.Detail)
	}
	fmt.Fprintf(stdout, "card: %s\n", card)
	if auditErr := appendAlertCLIAudit(*operationsLog, "alert.preview", "alerts preview", preview.Alert.ID, actorValue, roleValue, preview.IdempotencyKey, "ok", startedAt, time.Now().UTC().UnixMilli(),
		[]string{"required_role=" + preview.RequiredRole, "template_version=" + preview.Alert.TemplateVersion}, ""); auditErr != nil {
		fmt.Fprintln(stderr, "alerts preview: audit log:", auditErr)
		return 1
	}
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
	operationsLog := fs.String("operations-log", "", "optional append-only JSONL audit log")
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
	startedAt := time.Now().UTC().UnixMilli()
	roleValue := strings.ToLower(strings.TrimSpace(*role))
	actorValue := strings.TrimSpace(*actor)
	outbox, err := notify.NewOutbox(cleanCLIPath(*outboxPath), nil)
	if err != nil {
		fmt.Fprintln(stderr, "alerts confirm:", err)
		if auditErr := appendAlertCLIAudit(*operationsLog, "alert.confirm", "alerts confirm", "confirmation", actorValue, roleValue, "", "error", startedAt, time.Now().UTC().UnixMilli(), nil, err.Error()); auditErr != nil {
			fmt.Fprintln(stderr, "alerts confirm: audit log:", auditErr)
		}
		return 1
	}
	confirmed, err := notify.ConfirmAlert(
		cleanCLIPath(*confirmationFile),
		strings.TrimSpace(*handle),
		actorValue,
		roleValue,
		time.Now().UTC().UnixMilli(),
		outbox,
	)
	if err != nil {
		fmt.Fprintln(stderr, "alerts confirm:", err)
		if auditErr := appendAlertCLIAudit(*operationsLog, "alert.confirm", "alerts confirm", "confirmation", actorValue, roleValue, "", alertAuditFailureStatus(err), startedAt, time.Now().UTC().UnixMilli(), nil, err.Error()); auditErr != nil {
			fmt.Fprintln(stderr, "alerts confirm: audit log:", auditErr)
		}
		return 1
	}
	delivered := 0
	if *flushDryRun {
		var flushErr error
		delivered, _, flushErr = outbox.FlushSafe(context.Background())
		if flushErr != nil {
			fmt.Fprintln(stderr, "alerts confirm:", flushErr)
			if auditErr := appendAlertCLIAudit(*operationsLog, "alert.confirm", "alerts confirm", confirmed.Alert.ID, actorValue, roleValue, confirmed.IdempotencyKey, "error", startedAt, time.Now().UTC().UnixMilli(), []string{"outbox_enqueued=" + fmt.Sprintf("%t", confirmed.OutboxEnqueued)}, flushErr.Error()); auditErr != nil {
				fmt.Fprintln(stderr, "alerts confirm: audit log:", auditErr)
			}
			return 1
		}
	}
	fmt.Fprintf(stdout, "alert_id: %s\nconfirmed_by: %s\noutbox_enqueued: %t\ndry_run_flushed: %d\n",
		confirmed.Alert.ID, confirmed.ConfirmedBy, confirmed.OutboxEnqueued, delivered)
	if auditErr := appendAlertCLIAudit(*operationsLog, "alert.confirm", "alerts confirm", confirmed.Alert.ID, actorValue, roleValue, confirmed.IdempotencyKey, "ok", startedAt, time.Now().UTC().UnixMilli(),
		[]string{
			"outbox_enqueued=" + fmt.Sprintf("%t", confirmed.OutboxEnqueued),
			"dry_run_flushed=" + fmt.Sprintf("%d", delivered),
		}, ""); auditErr != nil {
		fmt.Fprintln(stderr, "alerts confirm: audit log:", auditErr)
		return 1
	}
	return 0
}

func loadAlertEventFile(path string) (notify.AlertEvent, error) {
	path = cleanCLIPath(path)
	if path == "" {
		return notify.AlertEvent{}, errors.New("-event-file is required")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return notify.AlertEvent{}, fmt.Errorf("read -event-file: %w", err)
	}
	if len(data) > alertFileMaxBytes {
		return notify.AlertEvent{}, fmt.Errorf("-event-file exceeds %d bytes", alertFileMaxBytes)
	}
	var event notify.AlertEvent
	if err := strictjson.Decode(data, &event); err != nil {
		return notify.AlertEvent{}, fmt.Errorf("decode -event-file: %w", err)
	}
	return event, nil
}

func loadAlertSilenceFile(path string) ([]notify.AlertSuppressionRule, error) {
	path = cleanCLIPath(path)
	if path == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read -silence-file: %w", err)
	}
	if len(data) > alertSilenceMaxBytes {
		return nil, fmt.Errorf("-silence-file exceeds %d bytes", alertSilenceMaxBytes)
	}
	var rules []notify.AlertSuppressionRule
	if err := strictjson.Decode(data, &rules); err != nil {
		return nil, fmt.Errorf("decode -silence-file: %w", err)
	}
	return rules, nil
}

func runAlertsDispatch(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("alerts dispatch", flag.ContinueOnError)
	fs.SetOutput(stderr)
	eventFile := fs.String("event-file", "", "alert event JSON file; required")
	outboxPath := fs.String("outbox", "", "local outbox path; required")
	suppressorState := fs.String("suppressor-state", "", "optional persisted cooldown state path")
	cooldown := fs.Duration("cooldown", 5*time.Minute, "cooldown window for repeated firing alerts")
	silenceFile := fs.String("silence-file", "", "optional JSON file containing an array of silence rules")
	operationsLog := fs.String("operations-log", "", "optional append-only JSONL audit log")
	actorFlag := fs.String("actor", defaultAlertCLIActor, "local CLI actor label for audit records")
	roleFlag := fs.String("role", "operator", "local CLI role label for audit records")
	flushDryRun := fs.Bool("flush-dry-run", false, "flush the local outbox with the dry-run sender")
	if err := fs.Parse(args); err != nil {
		return flagParseExit(err)
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "alerts dispatch: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	startedAt := time.Now().UTC().UnixMilli()
	if strings.TrimSpace(*eventFile) == "" || strings.TrimSpace(*outboxPath) == "" {
		fmt.Fprintln(stderr, "alerts dispatch: -event-file and -outbox are required")
		return 2
	}
	if *cooldown <= 0 {
		fmt.Fprintln(stderr, "alerts dispatch: -cooldown must be > 0")
		return 2
	}
	roleValue, ok := normalizeAlertCLIRole(*roleFlag)
	if !ok {
		fmt.Fprintln(stderr, "alerts dispatch: -role must be viewer, operator, or admin")
		return 2
	}
	actorValue, err := normalizeAlertCLIActor(*actorFlag)
	if err != nil {
		fmt.Fprintln(stderr, "alerts dispatch:", err)
		return 2
	}
	event, err := loadAlertEventFile(*eventFile)
	if err != nil {
		fmt.Fprintln(stderr, "alerts dispatch:", err)
		return 2
	}
	rules, err := loadAlertSilenceFile(*silenceFile)
	if err != nil {
		fmt.Fprintln(stderr, "alerts dispatch:", err)
		return 2
	}
	suppressor, err := notify.NewAlertSuppressor(cleanCLIPath(*suppressorState), *cooldown, rules)
	if err != nil {
		fmt.Fprintln(stderr, "alerts dispatch:", err)
		if auditErr := appendAlertCLIAudit(*operationsLog, "alert.dispatch", "alerts dispatch", event.ID, actorValue, roleValue, "", "error", startedAt, time.Now().UTC().UnixMilli(), nil, err.Error()); auditErr != nil {
			fmt.Fprintln(stderr, "alerts dispatch: audit log:", auditErr)
		}
		return 1
	}
	outbox, err := notify.NewOutbox(cleanCLIPath(*outboxPath), nil)
	if err != nil {
		fmt.Fprintln(stderr, "alerts dispatch:", err)
		if auditErr := appendAlertCLIAudit(*operationsLog, "alert.dispatch", "alerts dispatch", event.ID, actorValue, roleValue, "", "error", startedAt, time.Now().UTC().UnixMilli(), nil, err.Error()); auditErr != nil {
			fmt.Fprintln(stderr, "alerts dispatch: audit log:", auditErr)
		}
		return 1
	}
	result, err := notify.DispatchAlertEvent(outbox, suppressor, event, time.Now().UTC().UnixMilli())
	if err != nil {
		fmt.Fprintln(stderr, "alerts dispatch:", err)
		if auditErr := appendAlertCLIAudit(*operationsLog, "alert.dispatch", "alerts dispatch", event.ID, actorValue, roleValue, "", "error", startedAt, time.Now().UTC().UnixMilli(), nil, err.Error()); auditErr != nil {
			fmt.Fprintln(stderr, "alerts dispatch: audit log:", auditErr)
		}
		return 1
	}
	delivered := 0
	if *flushDryRun {
		var flushErr error
		delivered, _, flushErr = outbox.FlushSafe(context.Background())
		if flushErr != nil {
			fmt.Fprintln(stderr, "alerts dispatch:", flushErr)
			if auditErr := appendAlertCLIAudit(*operationsLog, "alert.dispatch", "alerts dispatch", event.ID, actorValue, roleValue, result.MessageID, "error", startedAt, time.Now().UTC().UnixMilli(), []string{"allowed=" + fmt.Sprintf("%t", result.Decision.Allowed)}, flushErr.Error()); auditErr != nil {
				fmt.Fprintln(stderr, "alerts dispatch: audit log:", auditErr)
			}
			return 1
		}
	}
	outboxState := ""
	for _, message := range outbox.Messages() {
		if message.ID == result.MessageID {
			outboxState = message.State
			break
		}
	}
	output := struct {
		AlertID        string `json:"alert_id"`
		MessageID      string `json:"message_id"`
		Allowed        bool   `json:"allowed"`
		Reason         string `json:"reason"`
		RetryAtMillis  int64  `json:"retry_at_millis,omitempty"`
		SuppressionKey string `json:"suppression_key"`
		Enqueued       bool   `json:"enqueued"`
		Duplicate      bool   `json:"duplicate"`
		OutboxState    string `json:"outbox_state,omitempty"`
		DryRunFlushed  int    `json:"dry_run_flushed"`
	}{
		AlertID:        event.ID,
		MessageID:      result.MessageID,
		Allowed:        result.Decision.Allowed,
		Reason:         result.Decision.Reason,
		RetryAtMillis:  result.Decision.RetryAtMillis,
		SuppressionKey: result.Decision.SuppressionKey,
		Enqueued:       result.Enqueued,
		Duplicate:      result.Duplicate,
		OutboxState:    outboxState,
		DryRunFlushed:  delivered,
	}
	encoder := json.NewEncoder(stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(output); err != nil {
		fmt.Fprintf(stderr, "alerts dispatch: write output: %v\n", err)
		if auditErr := appendAlertCLIAudit(*operationsLog, "alert.dispatch", "alerts dispatch", event.ID, actorValue, roleValue, result.MessageID, "error", startedAt, time.Now().UTC().UnixMilli(), nil, err.Error()); auditErr != nil {
			fmt.Fprintln(stderr, "alerts dispatch: audit log:", auditErr)
		}
		return 1
	}
	status := "ok"
	if !result.Decision.Allowed {
		status = "suppressed"
	}
	if auditErr := appendAlertCLIAudit(*operationsLog, "alert.dispatch", "alerts dispatch", event.ID, actorValue, roleValue, result.MessageID, status, startedAt, time.Now().UTC().UnixMilli(),
		[]string{
			"allowed=" + fmt.Sprintf("%t", result.Decision.Allowed),
			"reason=" + result.Decision.Reason,
			"enqueued=" + fmt.Sprintf("%t", result.Enqueued),
			"duplicate=" + fmt.Sprintf("%t", result.Duplicate),
			"outbox_state=" + outboxState,
			"dry_run_flushed=" + fmt.Sprintf("%d", delivered),
		}, ""); auditErr != nil {
		fmt.Fprintln(stderr, "alerts dispatch: audit log:", auditErr)
		return 1
	}
	return 0
}
