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

func foldPath(path string) string {
	if runtime.GOOS == "windows" {
		return strings.ToLower(path)
	}
	return path
}

func sameCLIPath(a, b string) bool {
	return foldPath(cleanCLIPath(a)) == foldPath(cleanCLIPath(b))
}

// isAuditSegmentPath reports whether candidate is in the rotated audit segment
// namespace "<auditLog>.<n>" or "<auditLog>.<n>.gz" for auditLog.
func isAuditSegmentPath(auditLog, candidate string) bool {
	prefix := foldPath(cleanCLIPath(auditLog)) + "."
	candidate = foldPath(cleanCLIPath(candidate))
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

// validateAdmissionPaths rejects writable admission paths whose sidecar files
// or rotated audit segments would collide. Inputs are cleaned first so
// trailing separators, "." components, and ".." traversal cannot hide a
// collision.
func validateAdmissionPaths(journalPath, auditLog string) error {
	journalPath = cleanCLIPath(journalPath)
	auditLog = cleanCLIPath(auditLog)
	if journalPath == "" || auditLog == "" {
		return nil
	}
	switch {
	case sameCLIPath(auditLog, journalPath):
		return fmt.Errorf("-audit-log must not equal -journal")
	case sameCLIPath(auditLog, journalPath+".lock"):
		return fmt.Errorf("-audit-log collides with the journal writer lock %q", journalPath+".lock")
	case sameCLIPath(auditLog, journalPath+".restore-in-progress"):
		return fmt.Errorf("-audit-log collides with the journal restore marker %q", journalPath+".restore-in-progress")
	case isAuditSegmentPath(auditLog, journalPath):
		return fmt.Errorf("-journal %q collides with the rotated audit segment namespace of -audit-log %q", journalPath, auditLog)
	}
	return nil
}
