package newznab

import (
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestSharedTransportNegotiatesHybridKeyExchange is the newznab half of
// httpsec's TestOutboundTransportsNegotiateHybridKeyExchange (#4483). This
// package builds its own http.Transport, which that test cannot reach, so a
// TLS setting here that turns the hybrid post quantum key exchange off (a
// curve list, a TLS 1.2 ceiling) fails this one.
func TestSharedTransportNegotiatesHybridKeyExchange(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(srv.Close)
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())

	// A clone, so trusting the test server never reaches the shared pool.
	transport := sharedTransportInstance().Clone()
	t.Cleanup(transport.CloseIdleConnections)
	if transport.TLSClientConfig == nil {
		transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	transport.TLSClientConfig.RootCAs = roots

	resp, err := (&http.Client{Transport: transport}).Get(srv.URL)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	if got := resp.TLS.CurveID; got != tls.X25519MLKEM768 {
		t.Errorf("negotiated %v, want %v", got, tls.X25519MLKEM768)
	}
}
