package reconcile

import (
	"strings"
	"testing"
)

func TestValidateActiveContractGate(t *testing.T) {
	valid := Gate{MarginMiB: 512, MaxAgeMillis: 1000, NowMillis: 2000}
	if err := valid.ValidateActive(); err != nil {
		t.Fatalf("valid active gate rejected: %v", err)
	}
	cases := []struct {
		name string
		gate Gate
		want string
	}{
		{name: "zero max age", gate: Gate{MarginMiB: 0, MaxAgeMillis: 0}, want: "MaxAgeMillis"},
		{name: "negative max age", gate: Gate{MarginMiB: 0, MaxAgeMillis: -1}, want: "MaxAgeMillis"},
		{name: "disabled gate", gate: Gate{MarginMiB: 0, MaxAgeMillis: 1000, Disabled: true}, want: "disabled"},
		{name: "negative margin", gate: Gate{MarginMiB: -1, MaxAgeMillis: 1000}, want: "margin"},
		{name: "negative declared max age", gate: Gate{MarginMiB: 0, MaxAgeMillis: 1000, DeclaredMaxAgeMillis: -1}, want: "DeclaredMaxAgeMillis"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.gate.ValidateActive()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("ValidateActive error = %v, want substring %q", err, tc.want)
			}
		})
	}
}
