package httpsec

import (
	"crypto/tls"
	"crypto/x509"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestOutboundTransportsNegotiateHybridKeyExchange pins Go's default post
// quantum key exchange on the shared outbound transports (#4483). A curve list
// on a transport, a godebug line in go.mod or a change of Go's default fails it.
func TestOutboundTransportsNegotiateHybridKeyExchange(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(srv.Close)
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())

	for name, rt := range map[string]http.RoundTripper{
		"default proxy":  DefaultProxyTransport(),
		"guarded":        GuardedTransport(PolicyLANLoopback),
		"direct guarded": DirectGuardedTransport(PolicyLANLoopback),
		"metadata":       MetadataTransport(),
	} {
		t.Run(name, func(t *testing.T) {
			// A clone, so trusting the test server never reaches the shared pool.
			transport := rt.(*http.Transport).Clone()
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
		})
	}
}

// TestNothingOverridesTheKeyExchange covers what the handshake test cannot see:
// a transport built elsewhere with its own curve list, and a //go:debug line in
// a main package.
func TestNothingOverridesTheKeyExchange(t *testing.T) {
	root := filepath.Join("..", "..")
	check := func(path string) {
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, setting := range []string{"CurvePreferences", "tlsmlkem"} {
			if strings.Contains(string(src), setting) {
				t.Errorf("%s sets %s, which can turn off the hybrid post quantum key exchange (#4483)", path, setting)
			}
		}
	}

	check(filepath.Join(root, "go.mod"))
	for _, dir := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() && strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go") {
				check(path)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", dir, err)
		}
	}
}
