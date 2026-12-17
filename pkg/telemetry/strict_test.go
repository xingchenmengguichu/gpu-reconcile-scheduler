package telemetry

import (
	"strings"
	"testing"
)

func TestParseSnapshotRejectsUnknownFieldsAndTrailingValues(t *testing.T) {
	valid := `{"sampled_at_millis":1000,"cards":[{"id":"card-0","node":"node-0","form":"timeslice","slice_count":4,"used_slices":1,"memory_mib":4096,"free_mib":3072,"used_mib":1024,"sampled_at_millis":1000}]}`
	if _, _, err := ParseSnapshot([]byte(valid), 1000, 0); err != nil {
		t.Fatalf("valid snapshot rejected: %v", err)
	}
	cases := []struct {
		name string
		data string
		want string
	}{
		{
			name: "unknown top-level field",
			data: strings.Replace(valid, `"sampled_at_millis":1000`, `"sampled_at_millis":1000,"typo":true`, 1),
			want: "unknown field",
		},
		{
			name: "unknown card field",
			data: strings.Replace(valid, `"free_mib":3072`, `"declared_fre_mib":3072`, 1),
			want: "unknown field",
		},
		{
			name: "trailing object",
			data: valid + `{"sampled_at_millis":2000,"cards":[]}`,
			want: "one JSON object",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := ParseSnapshot([]byte(tc.data), 1000, 0); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("ParseSnapshot error = %v, want substring %q", err, tc.want)
			}
		})
	}
}
