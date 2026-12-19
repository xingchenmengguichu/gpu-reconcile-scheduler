package notify

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"math/big"
	"net"
	"strings"
	"testing"
	"time"
)

func testTLSCertificate(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(parsed)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pool
}

func serveSTARTTLSSMTP(ln net.Listener, cert tls.Certificate, received chan<- string, authOK chan<- bool) {
	conn, err := ln.Accept()
	if err != nil {
		return
	}
	defer func() { _ = conn.Close() }()
	reader := bufio.NewReader(conn)
	writer := bufio.NewWriter(conn)
	write := func(line string) {
		_, _ = writer.WriteString(line + "\r\n")
		_ = writer.Flush()
	}
	write("220 localhost ESMTP")
	tlsActive := false
	inData := false
	var data strings.Builder
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		if inData {
			if line == "." {
				inData = false
				select {
				case received <- data.String():
				default:
				}
				write("250 OK")
				continue
			}
			data.WriteString(line)
			data.WriteByte('\n')
			continue
		}
		upper := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
			if !tlsActive {
				write("250-localhost")
				write("250 STARTTLS")
			} else {
				write("250-localhost")
				write("250 AUTH PLAIN")
			}
		case upper == "STARTTLS":
			write("220 Ready to start TLS")
			tlsConn := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
			if err := tlsConn.Handshake(); err != nil {
				return
			}
			conn = tlsConn
			reader = bufio.NewReader(conn)
			writer = bufio.NewWriter(conn)
			tlsActive = true
		case strings.HasPrefix(upper, "AUTH PLAIN "):
			raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(line[len("AUTH PLAIN "):]))
			if err == nil && strings.Contains(string(raw), "user") && strings.Contains(string(raw), "pass") {
				select {
				case authOK <- true:
				default:
				}
				write("235 Authentication successful")
			} else {
				write("535 Authentication failed")
			}
		case strings.HasPrefix(upper, "MAIL FROM"), strings.HasPrefix(upper, "RCPT TO"):
			write("250 OK")
		case strings.HasPrefix(upper, "DATA"):
			inData = true
			write("354 End data with <CR><LF>.<CR><LF>")
		case strings.HasPrefix(upper, "QUIT"):
			write("221 Bye")
			return
		default:
			write("250 OK")
		}
	}
}

func TestSMTPSenderSTARTTLSAuthLoopback(t *testing.T) {
	cert, pool := testTLSCertificate(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	received := make(chan string, 1)
	authOK := make(chan bool, 1)
	go serveSTARTTLSSMTP(ln, cert, received, authOK)
	sender, err := NewSMTPSender(SMTPConfig{
		Addr: ln.Addr().String(), Host: "127.0.0.1", From: "gpu@example.invalid",
		Username: "user", Password: "pass", RequireTLS: true,
		TLS:     &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
		Timeout: 3 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := sender.Send(context.Background(), testMessage("starttls-1")); err != nil {
		t.Fatalf("Send: %v", err)
	}
	select {
	case ok := <-authOK:
		if !ok {
			t.Fatal("AUTH PLAIN was not accepted")
		}
	default:
		t.Fatal("SMTP server did not receive AUTH PLAIN")
	}
	select {
	case data := <-received:
		if !strings.Contains(data, "Subject: GPU reservation planned") {
			t.Fatalf("SMTP data missing subject:\n%s", data)
		}
	case <-time.After(time.Second):
		t.Fatal("SMTP server did not receive message data")
	}
}
