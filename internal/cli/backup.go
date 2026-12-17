package cli

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
)

const backupUsage = `usage:
  gpu-reconcile-scheduler backup create -journal <path> [-audit-log <path>] -output <dir> [-force] [-json]
  gpu-reconcile-scheduler backup verify -input <dir> [-json]
  gpu-reconcile-scheduler backup restore -input <dir> -journal <path> [-audit-log <path>] [-force] [-json]

The writer must be stopped before create or restore; the command takes a
non-blocking probe on the journal's advisory writer lock.
`

func runBackup(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, backupUsage)
		return 2
	}
	switch args[0] {
	case "-h", "--help":
		fmt.Fprint(stdout, backupUsage)
		return 0
	case "create":
		return runBackupCreate(args[1:], stdout, stderr)
	case "verify":
		return runBackupVerify(args[1:], stdout, stderr)
	case "restore":
		return runBackupRestore(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "backup: unknown subcommand %q\n", args[0])
		fmt.Fprint(stderr, backupUsage)
		return 2
	}
}

func runBackupCreate(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("backup create", flag.ContinueOnError)
	fs.SetOutput(stderr)
	journal := fs.String("journal", "", "lease journal file to back up (required)")
	auditLog := fs.String("audit-log", "", "optional admission audit log to back up with rotated segments")
	output := fs.String("output", "", "backup output directory (required)")
	force := fs.Bool("force", false, "replace files in a non-empty output directory")
	jsonOut := fs.Bool("json", false, "print the manifest as JSON")
	if err := fs.Parse(args); err != nil {
		return flagParseExit(err)
	}
	if fs.NArg() != 0 || *journal == "" || *output == "" {
		fmt.Fprintln(stderr, "backup create: -journal and -output are required")
		return 2
	}
	manifest, err := admission.CreateBackup(admission.BackupOptions{
		JournalPath:  *journal,
		AuditLogPath: *auditLog,
		OutputDir:    *output,
		Force:        *force,
	})
	if err != nil {
		fmt.Fprintf(stderr, "backup create: %v\n", err)
		return 1
	}
	return printBackupResult(stdout, "backup create", manifest, *jsonOut)
}

func runBackupVerify(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("backup verify", flag.ContinueOnError)
	fs.SetOutput(stderr)
	input := fs.String("input", "", "backup directory to verify (required)")
	jsonOut := fs.Bool("json", false, "print the manifest as JSON")
	if err := fs.Parse(args); err != nil {
		return flagParseExit(err)
	}
	if fs.NArg() != 0 || *input == "" {
		fmt.Fprintln(stderr, "backup verify: -input is required")
		return 2
	}
	manifest, err := admission.VerifyBackup(*input)
	if err != nil {
		fmt.Fprintf(stderr, "backup verify: %v\n", err)
		return 1
	}
	return printBackupResult(stdout, "backup verify", manifest, *jsonOut)
}

func runBackupRestore(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("backup restore", flag.ContinueOnError)
	fs.SetOutput(stderr)
	input := fs.String("input", "", "verified backup directory (required)")
	journal := fs.String("journal", "", "target journal file (required)")
	auditLog := fs.String("audit-log", "", "target audit log file when the backup includes one")
	force := fs.Bool("force", false, "overwrite existing target files")
	jsonOut := fs.Bool("json", false, "print the manifest as JSON")
	if err := fs.Parse(args); err != nil {
		return flagParseExit(err)
	}
	if fs.NArg() != 0 || *input == "" || *journal == "" {
		fmt.Fprintln(stderr, "backup restore: -input and -journal are required")
		return 2
	}
	manifest, err := admission.RestoreBackup(admission.RestoreOptions{
		InputDir:     *input,
		JournalPath:  *journal,
		AuditLogPath: *auditLog,
		Force:        *force,
	})
	if err != nil {
		fmt.Fprintf(stderr, "backup restore: %v\n", err)
		return 1
	}
	return printBackupResult(stdout, "backup restore", manifest, *jsonOut)
}

func printBackupResult(stdout io.Writer, command string, manifest admission.BackupManifest, asJSON bool) int {
	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(manifest); err != nil {
			return 1
		}
		return 0
	}
	fmt.Fprintf(stdout, "%s: version=%d files=%d journal_epoch=%d journal_revision=%d audit_included=%t audit_backups=%d\n",
		command, manifest.Version, len(manifest.Files), manifest.JournalEpoch, manifest.JournalRevision, manifest.AuditIncluded, manifest.AuditBackups)
	return 0
}
