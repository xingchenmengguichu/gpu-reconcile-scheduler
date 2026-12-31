package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestRunRejectsInvalidDeviceReleaseBaselineFile(t *testing.T) {
	baseArgs := []string{
		"-admission-url=http://127.0.0.1:1",
		"-role=observer",
		"-device-release-snapshot=/tmp/telemetry.json",
		"-device-release-source=static-capacity",
		"-lease-read-url=http://127.0.0.1:1",
	}
	cases := []struct {
		name    string
		path    string
		content *string
		want    string
	}{
		{name: "missing file", path: filepath.Join(t.TempDir(), "missing.json"), want: "device-release baseline file"},
		{name: "empty file", path: filepath.Join(t.TempDir(), "empty.json"), content: stringPointer(""), want: "empty"},
		{name: "unknown field", path: filepath.Join(t.TempDir(), "unknown.json"), content: stringPointer(`{"cards":{"node-a/card-0":{"used_mib":0,"used_slices":0,"extra":1}}}`), want: "unknown field"},
		{name: "duplicate identity", path: filepath.Join(t.TempDir(), "duplicate.json"), content: stringPointer(`{"cards":{"node-a/card-0":{"used_mib":0,"used_slices":0,"uuid":"GPU-a"},"node-a/card-1":{"used_mib":0,"used_slices":0,"uuid":"GPU-a"}}}`), want: "duplicate card uuid"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if testCase.content != nil {
				path := writeDeviceReleaseBaselineFile(t, *testCase.content)
				testCase.path = path
			}
			args := append(append([]string(nil), baseArgs...), "-device-release-baseline-file="+testCase.path)
			if err := run(args); err == nil || !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(testCase.want)) {
				t.Fatalf("run error = %v, want substring %q", err, testCase.want)
			}
		})
	}
}

func stringPointer(value string) *string {
	return &value
}
