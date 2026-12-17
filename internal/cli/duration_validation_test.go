package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestCLIRejectsSubMillisecondDurationBoundaries(t *testing.T) {
	dir := t.TempDir()
	journal := filepath.Join(dir, "leases.json")
	snapshot := filepath.Join(dir, "snapshot.json")
	if err := os.WriteFile(snapshot, []byte(`{"sampled_at_millis":1000,"cards":[{"id":"card-0","node":"node-0","slice_count":4,"memory_mib":4096,"free_mib":4096,"used_mib":0}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		args []string
	}{
		{name: "serve max age", args: []string{"serve", "-journal", journal, "-allow-request-cards", "-max-age", "500us"}},
		{name: "serve idle after", args: []string{"serve", "-journal", journal, "-allow-request-cards", "-idle-after", "500us"}},
		{name: "recover idle after", args: []string{"recover", "-journal", journal, "-snapshot", snapshot, "-idle-after", "500us"}},
		{name: "extender max age", args: []string{"extender", "-max-age", "500us"}},
		{name: "exporter max age", args: []string{"exporter", "-max-age", "500us"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := Run(tc.args, &stdout, &stderr); code != 2 {
				t.Fatalf("code = %d, stdout=%q stderr=%q; want 2", code, stdout.String(), stderr.String())
			}
		})
	}
}
