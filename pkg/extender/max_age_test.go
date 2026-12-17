package extender

import (
	"strings"
	"testing"
	"time"
)

func TestRunRejectsSubMillisecondMaxAge(t *testing.T) {
	err := Run(Options{MaxAge: 500 * time.Microsecond})
	if err == nil || !strings.Contains(err.Error(), "max age") {
		t.Fatalf("Run error = %v, want sub-millisecond max age rejection", err)
	}
}
