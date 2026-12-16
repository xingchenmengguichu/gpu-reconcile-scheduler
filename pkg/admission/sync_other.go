//go:build !linux && !darwin && !freebsd && !netbsd && !openbsd && !dragonfly

package admission

// Directory fsync is not portable on this platform; atomic rename remains the
// documented durability boundary.
func syncAuditDir(string) error { return nil }
