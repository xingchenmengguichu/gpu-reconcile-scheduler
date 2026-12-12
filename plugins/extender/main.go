// Command extender runs the HTTP decision service as a standalone process.
// The implementation lives in pkg/extender so the unified CLI can call it too.
package main

import (
	"flag"
	"log"
	"os"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/extender"
)

func main() {
	addr := flag.String("addr", ":8080", "listen address")
	margin := flag.Int64("margin-mib", 512, "reconciliation margin in MiB")
	maxAge := flag.Duration("max-age", 10*time.Second, "maximum telemetry sample age; zero disables the check")
	tlsCert := flag.String("tls-cert", "", "TLS certificate file; requires -tls-key")
	tlsKey := flag.String("tls-key", "", "TLS key file; requires -tls-cert")
	authToken := flag.String("auth-token", os.Getenv("EXTENDER_AUTH_TOKEN"), "shared bearer token; empty disables authentication")
	adminAddr := flag.String("admin-addr", "", "admin listener address; empty disables the operator console")
	adminToken := flag.String("admin-token", os.Getenv("EXTENDER_ADMIN_TOKEN"), "admin bearer token; required with -admin-addr")
	flag.Parse()

	if (*tlsCert == "") != (*tlsKey == "") {
		log.Fatal("both -tls-cert and -tls-key are required for TLS")
	}
	if (*adminAddr == "") != (*adminToken == "") {
		log.Fatal("both -admin-addr and -admin-token are required together")
	}
	if err := extender.Run(extender.Options{
		Addr:       *addr,
		MarginMiB:  *margin,
		MaxAge:     *maxAge,
		TLSCert:    *tlsCert,
		TLSKey:     *tlsKey,
		AuthToken:  *authToken,
		AdminAddr:  *adminAddr,
		AdminToken: *adminToken,
	}); err != nil {
		log.Fatal(err)
	}
}
