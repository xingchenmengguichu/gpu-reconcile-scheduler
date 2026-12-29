package telemetry

import (
	"errors"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/strictjson"
)

func TestParseSnapshotRejectsDuplicateJSONKeys(t *testing.T) {
	valid := `{"sampled_at_millis":1000,"cards":[{"id":"card-0","node":"node-a","slice_count":1,"memory_mib":1024,"free_mib":1024,"used_mib":0}]}`
	cases := map[string]string{
		"top-level duplicate": `{"sampled_at_millis":1000,"sampled_at_millis":2000,"cards":[{"id":"card-0","node":"node-a","slice_count":1,"memory_mib":1024,"free_mib":1024,"used_mib":0}]}`,
		"card duplicate":      `{"sampled_at_millis":1000,"cards":[{"id":"card-0","node":"node-a","slice_count":1,"memory_mib":1024,"free_mib":1024,"free_mib":0,"used_mib":0}]}`,
		"case-only duplicate": `{"sampled_at_millis":1000,"Sampled_At_Millis":1000,"cards":[{"id":"card-0","node":"node-a","slice_count":1,"memory_mib":1024,"free_mib":1024,"used_mib":0}]}`,
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			if _, _, err := ParseSnapshot([]byte(data), 1000, 0); !errors.Is(err, strictjson.ErrDuplicateKey) {
				t.Fatalf("ParseSnapshot error = %v, want ErrDuplicateKey", err)
			}
		})
	}
	if _, _, err := ParseSnapshot([]byte(valid), 1000, 0); err != nil {
		t.Fatalf("valid snapshot rejected: %v", err)
	}
}
