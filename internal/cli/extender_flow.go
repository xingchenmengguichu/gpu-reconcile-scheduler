package cli

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/http"
	"os"
	"time"

	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/extender"
)

func buildFlowConfig(admissionURL, tokenEnv, caFile string, timeout time.Duration, reservations, notifications, topologyFile string) (*extender.FlowConfig, error) {
	if admissionURL == "" && reservations == "" && notifications == "" && topologyFile == "" {
		return nil, nil
	}
	if timeout <= 0 {
		return nil, fmt.Errorf("extender: -flow-admission-timeout must be > 0")
	}
	cfg := &extender.FlowConfig{
		ReservationFile: reservations, NotificationFile: notifications, TopologyFile: topologyFile,
		Timeout: timeout,
	}
	if admissionURL != "" {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		if caFile != "" {
			pemData, err := os.ReadFile(caFile)
			if err != nil {
				return nil, fmt.Errorf("extender: read -flow-admission-ca: %w", err)
			}
			roots, err := x509.SystemCertPool()
			if err != nil || roots == nil {
				roots = x509.NewCertPool()
			}
			if !roots.AppendCertsFromPEM(pemData) {
				return nil, fmt.Errorf("extender: -flow-admission-ca contains no certificates")
			}
			transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
		}
		client, err := admissionclient.NewWithConfig(admissionclient.Config{
			BaseURL: admissionURL, Token: os.Getenv(tokenEnv),
			HTTPClient: &http.Client{Timeout: timeout, Transport: transport},
		})
		if err != nil {
			return nil, fmt.Errorf("extender: flow admission client: %w", err)
		}
		cfg.Leases = client
	}
	return cfg, nil
}
