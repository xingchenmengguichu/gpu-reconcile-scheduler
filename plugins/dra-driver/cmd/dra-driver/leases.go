package main

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/http"
	"os"
	"time"

	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
)

func buildLeaseClient(rawURL, token, caFile string, timeout time.Duration) (*admissionclient.Client, error) {
	if timeout <= 0 {
		return nil, fmt.Errorf("dra-driver: -admission-timeout must be > 0")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if caFile != "" {
		pemData, err := os.ReadFile(caFile)
		if err != nil {
			return nil, fmt.Errorf("dra-driver: read -admission-ca: %w", err)
		}
		roots, err := x509.SystemCertPool()
		if err != nil || roots == nil {
			roots = x509.NewCertPool()
		}
		if !roots.AppendCertsFromPEM(pemData) {
			return nil, fmt.Errorf("dra-driver: -admission-ca %s contains no certificates", caFile)
		}
		transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	}
	return admissionclient.NewWithConfig(admissionclient.Config{
		BaseURL:    rawURL,
		Token:      token,
		HTTPClient: &http.Client{Timeout: timeout, Transport: transport},
	})
}
