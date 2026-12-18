package extender

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"os"
)

// adminTLSConfig loads the admin listener certificate and optional client CA.
// When clientCAFile is set, the listener requires and verifies a client
// certificate signed by that bundle. Empty clientCAFile preserves server-only
// TLS behavior.
func adminTLSConfig(certFile, keyFile, clientCAFile string) (*tls.Config, error) {
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, fmt.Errorf("load admin TLS certificate: %w", err)
	}
	config := &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS12,
	}
	if clientCAFile != "" {
		pool, err := loadClientCAPool(clientCAFile)
		if err != nil {
			return nil, fmt.Errorf("load admin client CA: %w", err)
		}
		config.ClientCAs = pool
		config.ClientAuth = tls.RequireAndVerifyClientCert
	}
	return config, nil
}

func loadClientCAPool(path string) (*x509.CertPool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read client CA %s: %w", path, err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(data) {
		return nil, fmt.Errorf("client CA %s contains no valid PEM certificates", path)
	}
	return pool, nil
}
