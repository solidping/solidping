// Package webpushtest provides a fake push service to the tests of the
// packages that send Web Push messages. A push endpoint must be https, so the
// fake speaks TLS.
package webpushtest

import (
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/fclairamb/solidping/server/internal/egress"
)

// NewServer starts a TLS push service, closed at the end of the test, and
// returns a guard that allows private targets and trusts its certificate, for
// webpush.Options.Guard. Every httptest server has the same certificate, so
// the guard works for all of them.
func NewServer(tb testing.TB, handler http.HandlerFunc) (*httptest.Server, *egress.Guard) {
	tb.Helper()

	server := httptest.NewTLSServer(handler)
	tb.Cleanup(server.Close)

	return server, Trust(egress.New(true), server)
}

// Trust makes the connections of guard accept the certificate of server. Call
// it before the first request.
func Trust(guard *egress.Guard, server *httptest.Server) *egress.Guard {
	pool := x509.NewCertPool()
	pool.AddCert(server.Certificate())

	guard.HTTPTransport().TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}

	return guard
}
