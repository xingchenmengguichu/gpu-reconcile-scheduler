//go:build !linux && !darwin && !freebsd && !netbsd && !openbsd && !dragonfly

package lease

// Directory fsync is not portable on this platform; atomic rename remains the
// documented durability boundary.
func syncDir(string) error { return nil }
