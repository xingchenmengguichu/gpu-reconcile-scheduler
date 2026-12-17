package cli

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
)

func cleanCLIPath(path string) string {
	if path == "" {
		return ""
	}
	return filepath.Clean(path)
}

func canonicalCLIPath(path string) string {
	path = cleanCLIPath(path)
	if path == "" {
		return ""
	}
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

func foldPath(path string) string {
	if runtime.GOOS == "windows" {
		return strings.ToLower(path)
	}
	return path
}

func sameCLIPath(a, b string) bool {
	ca, cb := cleanCLIPath(a), cleanCLIPath(b)
	if ca == "" || cb == "" {
		return ca == cb
	}
	return foldPath(canonicalCLIPath(ca)) == foldPath(canonicalCLIPath(cb))
}

// isAuditSegmentPath reports whether candidate is in the rotated audit segment
// namespace "<auditLog>.<n>" or "<auditLog>.<n>.gz" for auditLog.
func isAuditSegmentPath(auditLog, candidate string) bool {
	if auditLog == "" || candidate == "" {
		return false
	}
	prefix := foldPath(canonicalCLIPath(auditLog)) + "."
	candidate = foldPath(canonicalCLIPath(candidate))
	if !strings.HasPrefix(candidate, prefix) {
		return false
	}
	suffix := strings.TrimPrefix(candidate, prefix)
	if suffix == "" {
		return false
	}
	suffix = strings.TrimSuffix(suffix, ".gz")
	if suffix == "" {
		return false
	}
	for _, r := range suffix {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// isDirectSnapshotJSON reports whether file is a direct *.json child of dir,
// which SnapshotCardSource would read as a telemetry snapshot.
func isDirectSnapshotJSON(dir, file string) bool {
	if dir == "" || file == "" {
		return false
	}
	dir = foldPath(canonicalCLIPath(dir))
	file = foldPath(canonicalCLIPath(file))
	if !strings.HasSuffix(file, ".json") {
		return false
	}
	return foldPath(canonicalCLIPath(filepath.Dir(file))) == dir
}

type admissionPathRole struct {
	flag string
	path string
}

// validateAdmissionPaths rejects overlapping writable/read-only admission
// paths and sidecar collisions. It covers the journal, its writer lock and
// restore marker, audit rotation segments, trusted snapshot files/directories,
// named-caller config, and TLS files. Inputs are cleaned first so trailing
// separators, "." components, ".." traversal, and relative-vs-absolute aliases
// cannot hide a collision.
func validateAdmissionPaths(journalPath, auditLog, snapshotPath, snapshotDir, authConfig, tlsCert, tlsKey string) error {
	roles := []admissionPathRole{
		{"-journal", cleanCLIPath(journalPath)},
		{"-audit-log", cleanCLIPath(auditLog)},
		{"-telemetry-snapshot", cleanCLIPath(snapshotPath)},
		{"-telemetry-dir", cleanCLIPath(snapshotDir)},
		{"-auth-config", cleanCLIPath(authConfig)},
		{"-tls-cert", cleanCLIPath(tlsCert)},
		{"-tls-key", cleanCLIPath(tlsKey)},
	}
	journalPath = cleanCLIPath(journalPath)
	auditLog = cleanCLIPath(auditLog)
	snapshotDir = cleanCLIPath(snapshotDir)
	for i := range roles {
		if roles[i].path == "" {
			continue
		}
		for j := i + 1; j < len(roles); j++ {
			if roles[j].path == "" {
				continue
			}
			if sameCLIPath(roles[i].path, roles[j].path) {
				return fmt.Errorf("%s and %s must not refer to the same path %q", roles[i].flag, roles[j].flag, roles[i].path)
			}
		}
	}
	if journalPath != "" {
		lock := journalPath + ".lock"
		marker := journalPath + ".restore-in-progress"
		for _, role := range roles {
			if role.path == "" || role.flag == "-journal" {
				continue
			}
			switch {
			case sameCLIPath(role.path, lock):
				return fmt.Errorf("%s collides with the journal writer lock %q", role.flag, lock)
			case sameCLIPath(role.path, marker):
				return fmt.Errorf("%s collides with the journal restore marker %q", role.flag, marker)
			}
		}
	}
	if auditLog != "" {
		for _, role := range roles {
			if role.path == "" || role.flag == "-audit-log" {
				continue
			}
			if isAuditSegmentPath(auditLog, role.path) {
				return fmt.Errorf("%s %q collides with the rotated audit segment namespace of -audit-log %q", role.flag, role.path, auditLog)
			}
		}
	}
	if snapshotDir != "" {
		for _, role := range roles {
			if role.path == "" || role.flag == "-telemetry-dir" {
				continue
			}
			if isDirectSnapshotJSON(snapshotDir, role.path) {
				return fmt.Errorf("%s %q would be read as a telemetry snapshot inside -telemetry-dir %q", role.flag, role.path, snapshotDir)
			}
		}
	}
	return nil
}
