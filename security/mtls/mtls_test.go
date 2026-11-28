package mtls

import (
	"crypto/tls"
	"crypto/x509"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

const (
	orders   = "spiffe://shop.test/orders"
	reports  = "spiffe://shop.test/reports"
	payments = "spiffe://shop.test/payments"
)

func newCA(t *testing.T) *CA {
	t.Helper()
	ca, err := NewCA("test-ca", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return ca
}

func issue(t *testing.T, ca *CA, id string, usage x509.ExtKeyUsage, ttl time.Duration) tls.Certificate {
	t.Helper()
	l := Leaf{ID: id, Usage: usage, TTL: ttl}
	if usage == x509.ExtKeyUsageServerAuth {
		l.IPs = []net.IP{net.IPv4(127, 0, 0, 1)}
	}
	cert, err := ca.Issue(l)
	if err != nil {
		t.Fatal(err)
	}
	return cert
}

// serve starts a payments service that only orders may call.
func serve(t *testing.T, ca *CA) *httptest.Server {
	t.Helper()
	h := Require(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, "charged")
	}), orders)
	s := httptest.NewUnstartedServer(h)
	s.TLS = ServerConfig(issue(t, ca, payments, x509.ExtKeyUsageServerAuth, time.Hour), ca.Pool())
	s.Config.ErrorLog = log.New(io.Discard, "", 0) // expected handshake failures
	s.StartTLS()
	t.Cleanup(s.Close)
	return s
}

func call(t *testing.T, url string, cfg *tls.Config) (int, error) {
	t.Helper()
	tr := &http.Transport{TLSClientConfig: cfg}
	defer tr.CloseIdleConnections()
	resp, err := (&http.Client{Transport: tr, Timeout: 5 * time.Second}).Get(url)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	return resp.StatusCode, nil
}

func TestAllowedWorkloadIsServed(t *testing.T) {
	ca := newCA(t)
	s := serve(t, ca)
	cert := issue(t, ca, orders, x509.ExtKeyUsageClientAuth, time.Hour)
	if code, err := call(t, s.URL, ClientConfig(cert, ca.Pool())); err != nil || code != http.StatusOK {
		t.Fatalf("code=%d err=%v", code, err)
	}
}

func TestAuthenticatedButUnlistedWorkloadIsForbidden(t *testing.T) {
	ca := newCA(t)
	s := serve(t, ca)
	cert := issue(t, ca, reports, x509.ExtKeyUsageClientAuth, time.Hour)
	if code, err := call(t, s.URL, ClientConfig(cert, ca.Pool())); err != nil || code != http.StatusForbidden {
		t.Fatalf("code=%d err=%v, want 403", code, err)
	}
}

func TestHandshakeRejectsBadClientCertificates(t *testing.T) {
	ca := newCA(t)
	s := serve(t, ca)
	other := newCA(t)
	for name, cfg := range map[string]*tls.Config{
		"no certificate": {RootCAs: ca.Pool(), MinVersion: tls.VersionTLS13},
		"other CA":       ClientConfig(issue(t, other, orders, x509.ExtKeyUsageClientAuth, time.Hour), ca.Pool()),
		"expired":        ClientConfig(issue(t, ca, orders, x509.ExtKeyUsageClientAuth, -time.Second), ca.Pool()),
		"server-only":    ClientConfig(issue(t, ca, orders, x509.ExtKeyUsageServerAuth, time.Hour), ca.Pool()),
	} {
		if code, err := call(t, s.URL, cfg); err == nil {
			t.Errorf("%s: request completed with status %d", name, code)
		}
	}
}

func TestClientRejectsAnUntrustedServer(t *testing.T) {
	ca, impostor := newCA(t), newCA(t)
	s := serve(t, impostor)
	cert := issue(t, ca, orders, x509.ExtKeyUsageClientAuth, time.Hour)
	if _, err := call(t, s.URL, ClientConfig(cert, ca.Pool())); err == nil {
		t.Fatal("client trusted a server from another CA")
	}
}

func TestIssueRequiresASPIFFEID(t *testing.T) {
	if _, err := newCA(t).Issue(Leaf{ID: "orders", TTL: time.Hour}); err == nil {
		t.Error("non-SPIFFE identity accepted")
	}
	if _, err := PeerID(&tls.ConnectionState{}); err == nil {
		t.Error("identity returned without a verified chain")
	}
}
