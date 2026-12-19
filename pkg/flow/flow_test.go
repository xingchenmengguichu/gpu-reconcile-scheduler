package flow

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestRunDeterministicClosure(t *testing.T) {
	first, err := Run(context.Background())
	if err != nil {
		t.Fatalf("first run: %v", err)
	}
	second, err := Run(context.Background())
	if err != nil {
		t.Fatalf("second run: %v", err)
	}
	if strings.Join(first.Lines, "\n") != strings.Join(second.Lines, "\n") {
		t.Fatalf("flow is not deterministic:\nfirst=%v\nsecond=%v", first.Lines, second.Lines)
	}
	text := strings.Join(first.Lines, "\n")
	for _, want := range []string{
		"flow step=placement card=card-a device=gpu-0 pool=node-a",
		"flow step=reservation request=future card=card-a device=gpu-0 start=11000",
		"flow step=reminder request=future lead_ms=1000",
		"flow step=hold request=future",
		"flow step=lifecycle action=complete lease=lease-1",
		"flow step=panel leases=2 active=1 reservations=2 notifications=5",
		"flow step=final leases=2 state=ok notifications=5",
		"flow ok",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("flow transcript misses %q:\n%s", want, text)
		}
	}
	var buf bytes.Buffer
	if _, err := first.WriteTo(&buf); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(buf.String(), "flow ok\n") {
		t.Fatalf("WriteTo output = %q", buf.String())
	}
}
