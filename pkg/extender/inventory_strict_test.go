package extender

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadInventoryRejectsUnknownFieldsAndTrailingValues(t *testing.T) {
	dir := t.TempDir()
	valid := `{"sampled_at_millis":1000,"pods":[{"uid":"uid-1","card":"card-0","slices":1,"memory_mib":1024}]}`
	validPath := filepath.Join(dir, "valid.json")
	if err := os.WriteFile(validPath, []byte(valid), 0o600); err != nil {
		t.Fatal(err)
	}
	if entries, err := loadInventory(validPath, 1000, 1000); err != nil || len(entries) != 1 {
		t.Fatalf("valid inventory = %+v, err=%v", entries, err)
	}
	cases := []struct {
		name string
		body string
		want string
	}{
		{
			name: "unknown top-level field",
			body: strings.Replace(valid, `"sampled_at_millis":1000`, `"sampled_at_millis":1000,"typo":true`, 1),
			want: "unknown field",
		},
		{
			name: "unknown pod field",
			body: strings.Replace(valid, `"memory_mib":1024`, `"memory_mib":1024,"node":"node-a"`, 1),
			want: "unknown field",
		},
		{
			name: "trailing object",
			body: valid + `{"sampled_at_millis":2000,"pods":[]}`,
			want: "one JSON object",
		},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, "invalid-"+string(rune('a'+i))+".json")
			if err := os.WriteFile(path, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := loadInventory(path, 1000, 1000); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("loadInventory error = %v, want substring %q", err, tc.want)
			}
		})
	}
}
