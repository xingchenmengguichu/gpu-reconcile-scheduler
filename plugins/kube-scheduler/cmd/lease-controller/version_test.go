package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/internal/version"
)

func TestRunVersionAndHelp(t *testing.T) {
	var stdout bytes.Buffer
	if err := runWithOutput([]string{"-version"}, &stdout); err != nil {
		t.Fatalf("run -version returned error: %v", err)
	}
	if !strings.Contains(stdout.String(), version.Version) {
		t.Fatalf("version output %q does not contain %q", stdout.String(), version.Version)
	}
	if err := runWithOutput([]string{"-h"}, &stdout); err != nil {
		t.Fatalf("run -h returned error: %v", err)
	}
}
