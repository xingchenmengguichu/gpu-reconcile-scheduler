package extender

import (
	"encoding/json"
	"testing"
)

// FuzzExtenderPod checks that arbitrary pod JSON cannot panic the extender
// conversion. Invalid input may return an error; it must not crash the server.
func FuzzExtenderPod(f *testing.F) {
	f.Add([]byte(`{"metadata":{"name":"pod-1","namespace":"default"},"spec":{"containers":[{"resources":{"requests":{"nvidia.com/gpu":"1"}}}]}}`))
	f.Add([]byte(`{"metadata":{"name":"pod-1"},"spec":{"containers":[{"resources":{"requests":{"nvidia.com/gpumem":"1024"}}}]}}`))
	f.Add([]byte(`{}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		var pod ExtenderPod
		if err := json.Unmarshal(data, &pod); err != nil {
			return
		}
		_, _ = extenderPod(&pod)
	})
}
