package admission

import "testing"

func TestTerminalLeaseErrorMessage(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		error *TerminalLeaseError
		want  string
	}{
		{
			name:  "nil receiver",
			error: nil,
			want:  "admission: create request resolved to a terminal lease",
		},
		{
			name:  "empty lease",
			error: &TerminalLeaseError{},
			want:  "admission: create request resolved to a terminal lease",
		},
		{
			name:  "terminal lease",
			error: &TerminalLeaseError{Lease: LeaseView{ID: "lease-1", State: "terminal"}},
			want:  `admission: create request resolved to terminal lease "lease-1" in state "terminal"`,
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if got := test.error.Error(); got != test.want {
				t.Fatalf("TerminalLeaseError.Error() = %q, want %q", got, test.want)
			}
		})
	}
}
