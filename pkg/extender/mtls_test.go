package extender

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

type testPKI struct {
	caPath          string
	serverCertPath  string
	serverKeyPath   string
	clientCertPath  string
	clientKeyPath   string
	wrongCertPath   string
	wrongKeyPath    string
	expiredCertPath string
	expiredKeyPath  string
	caCert          *x509.Certificate
}

func newTestCA(t *testing.T, commonName string) (*ecdsa.PrivateKey, *x509.Certificate) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: commonName},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return key, cert
}

func writeTestCertPair(t *testing.T, dir, name string, caKey *ecdsa.PrivateKey, caCert *x509.Certificate, template *x509.Certificate) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.CreateCertificate(rand.Reader, template, caCert, &key.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPath := filepath.Join(dir, name+".crt")
	keyPath := filepath.Join(dir, name+".key")
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	return certPath, keyPath
}

func makeTestPKI(t *testing.T, dir string) testPKI {
	t.Helper()
	caKey, caCert := newTestCA(t, "test-ca")
	caPath := filepath.Join(dir, "ca.crt")
	if err := os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caCert.Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	serverCert, serverKey := writeTestCertPair(t, dir, "server", caKey, caCert, &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	})
	clientCert, clientKey := writeTestCertPair(t, dir, "client", caKey, caCert, &x509.Certificate{
		SerialNumber: big.NewInt(3),
		Subject:      pkix.Name{CommonName: "client"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	})
	wrongCAKey, wrongCACert := newTestCA(t, "wrong-ca")
	wrongCert, wrongKey := writeTestCertPair(t, dir, "wrong-client", wrongCAKey, wrongCACert, &x509.Certificate{
		SerialNumber: big.NewInt(4),
		Subject:      pkix.Name{CommonName: "wrong-client"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	})
	expiredCert, expiredKey := writeTestCertPair(t, dir, "expired-client", caKey, caCert, &x509.Certificate{
		SerialNumber: big.NewInt(5),
		Subject:      pkix.Name{CommonName: "expired-client"},
		NotBefore:    time.Now().Add(-2 * time.Hour),
		NotAfter:     time.Now().Add(-time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	})
	return testPKI{
		caPath:          caPath,
		serverCertPath:  serverCert,
		serverKeyPath:   serverKey,
		clientCertPath:  clientCert,
		clientKeyPath:   clientKey,
		wrongCertPath:   wrongCert,
		wrongKeyPath:    wrongKey,
		expiredCertPath: expiredCert,
		expiredKeyPath:  expiredKey,
		caCert:          caCert,
	}
}

func mtlsClient(pki testPKI, certPath, keyPath string) *http.Client {
	pool := x509.NewCertPool()
	pool.AddCert(pki.caCert)
	config := &tls.Config{
		RootCAs:    pool,
		ServerName: "127.0.0.1",
		MinVersion: tls.VersionTLS12,
	}
	if certPath != "" && keyPath != "" {
		cert, err := tls.LoadX509KeyPair(certPath, keyPath)
		if err == nil {
			config.Certificates = []tls.Certificate{cert}
		}
	}
	return &http.Client{
		Timeout:   2 * time.Second,
		Transport: &http.Transport{TLSClientConfig: config},
	}
}

func TestAdminListenerRequiresValidClientCertificate(t *testing.T) {
	dir := t.TempDir()
	pki := makeTestPKI(t, dir)
	config, err := adminTLSConfig(pki.serverCertPath, pki.serverKeyPath, pki.caPath)
	if err != nil {
		t.Fatalf("adminTLSConfig: %v", err)
	}
	if config.ClientAuth != tls.RequireAndVerifyClientCert || config.ClientCAs == nil {
		t.Fatalf("client CA not configured: auth=%v roots=%v", config.ClientAuth, config.ClientCAs)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tlsListener := tls.NewListener(listener, config)
	handler := NewHandler(reconcile.Gate{}, nil)
	server := &http.Server{Handler: handler.AdminMux("secret"), ReadHeaderTimeout: 5 * time.Second}
	serveErr := make(chan error, 1)
	go func() { serveErr <- server.Serve(tlsListener) }()
	defer func() {
		_ = server.Close()
		select {
		case err := <-serveErr:
			if err != nil && err != http.ErrServerClosed {
				t.Errorf("server error: %v", err)
			}
		default:
		}
	}()
	addr := listener.Addr().String()

	request := func(client *http.Client) (int, error) {
		req, err := http.NewRequest(http.MethodGet, "https://"+addr+"/admin/config", nil)
		if err != nil {
			return 0, err
		}
		req.Header.Set("Authorization", "Bearer secret")
		resp, err := client.Do(req)
		if err != nil {
			return 0, err
		}
		defer resp.Body.Close()
		return resp.StatusCode, nil
	}
	validClient := mtlsClient(pki, pki.clientCertPath, pki.clientKeyPath)
	var lastErr error
	ready := false
	for i := 0; i < 50; i++ {
		status, err := request(validClient)
		if err == nil {
			if status != http.StatusOK {
				t.Fatalf("valid client status = %d, want 200", status)
			}
			ready = true
			break
		}
		lastErr = err
		time.Sleep(20 * time.Millisecond)
	}
	if !ready {
		t.Fatalf("valid client did not connect: %v", lastErr)
	}

	cases := []struct {
		name   string
		client *http.Client
	}{
		{name: "missing client certificate", client: mtlsClient(pki, "", "")},
		{name: "wrong CA client certificate", client: mtlsClient(pki, pki.wrongCertPath, pki.wrongKeyPath)},
		{name: "expired client certificate", client: mtlsClient(pki, pki.expiredCertPath, pki.expiredKeyPath)},
		{name: "plain HTTP client", client: &http.Client{Timeout: 2 * time.Second}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, err := request(tc.client)
			if err == nil && status == http.StatusOK {
				t.Fatalf("request unexpectedly succeeded with status 200")
			}
		})
	}
}

func TestRunRejectsInvalidAdminClientCAOptions(t *testing.T) {
	dir := t.TempDir()
	pki := makeTestPKI(t, dir)
	if err := Run(Options{
		Addr: "127.0.0.1:0", AdminAddr: "127.0.0.1:0", AdminToken: "secret",
		AdminClientCA: pki.caPath,
	}); err == nil || !strings.Contains(err.Error(), "-admin-client-ca requires -admin-tls-cert") {
		t.Fatalf("Run without admin TLS err = %v, want client CA requirement", err)
	}
	if err := Run(Options{
		Addr:          "127.0.0.1:0",
		AdminClientCA: pki.caPath,
	}); err == nil || !strings.Contains(err.Error(), "-admin-client-ca requires -admin-addr") {
		t.Fatalf("Run without admin addr err = %v, want client CA requirement", err)
	}
	badCA := filepath.Join(dir, "bad-ca.pem")
	if err := os.WriteFile(badCA, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := Run(Options{
		Addr: "127.0.0.1:0", AdminAddr: "127.0.0.1:0", AdminToken: "secret",
		AdminTLSCert: pki.serverCertPath, AdminTLSKey: pki.serverKeyPath,
		AdminClientCA: badCA,
	})
	if err == nil || !strings.Contains(err.Error(), "load admin client CA") {
		t.Fatalf("Run with invalid client CA err = %v, want load client CA error", err)
	}
	if _, err := adminTLSConfig(pki.serverCertPath, pki.serverKeyPath, filepath.Join(dir, "missing-ca.pem")); err == nil {
		t.Fatal("adminTLSConfig accepted missing client CA")
	}
}
