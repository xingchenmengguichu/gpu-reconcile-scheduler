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

func TestRunRejectsNegativeMargin(t *testing.T) {
	err := Run(Options{Addr: "127.0.0.1:0", MarginMiB: -1})
	if err == nil || !strings.Contains(err.Error(), "margin") {
		t.Fatalf("Run error = %v, want negative margin rejection", err)
	}
}
