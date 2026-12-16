package cli

import (
	"bytes"
	"testing"
)

func TestExtenderRejectsInvalidAdminTLSFlags(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{name: "cert without key", args: []string{"extender", "-admin-addr", ":9091", "-admin-token", "secret", "-admin-tls-cert", "cert.pem"}},
		{name: "key without cert", args: []string{"extender", "-admin-addr", ":9091", "-admin-token", "secret", "-admin-tls-key", "key.pem"}},
		{name: "tls without admin addr", args: []string{"extender", "-admin-tls-cert", "cert.pem", "-admin-tls-key", "key.pem"}},
		{name: "ingest token without admin addr", args: []string{"extender", "-admin-ingest-token", "ingest-secret"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := Run(tc.args, &stdout, &stderr); code != 2 {
				t.Fatalf("code = %d, stderr = %s", code, stderr.String())
			}
		})
	}
}
