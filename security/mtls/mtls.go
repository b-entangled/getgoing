// Package mtls shows mutual TLS between two services: each side proves
// who it is with a certificate, and the server then decides whether
// that identity may call it.
//
// Design decisions made explicit here:
//
//   - Identity is a URI SAN in SPIFFE form (spiffe://trust-domain/path),
//     not a host name or common name, so it names a workload rather
//     than an address.
//   - Both sides require TLS 1.3 and verify the peer against a private
//     CA pool. InsecureSkipVerify is never used.
//   - Authentication and authorization are separate steps: a valid
//     certificate from the CA is not enough; the caller's identity must
//     be on the server's allow list.
//   - Certificates are short-lived.
//
// The in-memory CA exists so the tests can run real handshakes. A real
// deployment uses a managed issuer (SPIRE, a service mesh, cert-manager)
// that rotates keys automatically and keeps the CA key protected.
package mtls

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"slices"
	"time"
)

// CA is a minimal private certificate authority.
type CA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func serial() (*big.Int, error) {
	return rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
}

// NewCA creates a CA valid for the given duration.
func NewCA(name string, ttl time.Duration) (*CA, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	n, err := serial()
	if err != nil {
		return nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          n,
		Subject:               pkix.Name{CommonName: name},
		NotBefore:             time.Now().Add(-time.Minute),
		NotAfter:              time.Now().Add(ttl),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		IsCA:                  true,
		BasicConstraintsValid: true,
		MaxPathLenZero:        true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	return &CA{cert: cert, key: key}, nil
}

// Pool returns the trust anchors peers should accept.
func (ca *CA) Pool() *x509.CertPool {
	p := x509.NewCertPool()
	p.AddCert(ca.cert)
	return p
}

// Leaf describes a workload certificate.
type Leaf struct {
	ID    string   // SPIFFE ID, for example spiffe://shop.test/orders
	DNS   []string // names a client dials, for server certificates
	IPs   []net.IP
	Usage x509.ExtKeyUsage
	TTL   time.Duration
}

// Issue creates a key pair and a certificate signed by the CA.
func (ca *CA) Issue(l Leaf) (tls.Certificate, error) {
	var none tls.Certificate
	id, err := url.Parse(l.ID)
	if err != nil || id.Scheme != "spiffe" || id.Host == "" {
		return none, fmt.Errorf("mtls: %q is not a SPIFFE ID", l.ID)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return none, err
	}
	n, err := serial()
	if err != nil {
		return none, err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          n,
		NotBefore:             time.Now().Add(-time.Minute),
		NotAfter:              time.Now().Add(l.TTL),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{l.Usage},
		BasicConstraintsValid: true,
		URIs:                  []*url.URL{id},
		DNSNames:              l.DNS,
		IPAddresses:           l.IPs,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		return none, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}

// ServerConfig requires every client to present a certificate that
// chains to clients.
func ServerConfig(cert tls.Certificate, clients *x509.CertPool) *tls.Config {
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    clients,
	}
}

// ClientConfig presents cert and verifies the server against servers.
func ClientConfig(cert tls.Certificate, servers *x509.CertPool) *tls.Config {
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
		RootCAs:      servers,
	}
}

// PeerID returns the verified SPIFFE ID of the caller. It reads
// VerifiedChains, which is filled only after verification succeeds.
func PeerID(state *tls.ConnectionState) (string, error) {
	if state == nil || len(state.VerifiedChains) == 0 {
		return "", errors.New("mtls: no verified peer certificate")
	}
	uris := state.VerifiedChains[0][0].URIs
	if len(uris) != 1 || uris[0].Scheme != "spiffe" {
		return "", errors.New("mtls: certificate must carry exactly one SPIFFE ID")
	}
	return uris[0].String(), nil
}

// Require wraps next so that only the listed workloads reach it.
func Require(next http.Handler, allowed ...string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, err := PeerID(r.TLS)
		if err != nil {
			http.Error(w, "client identity required", http.StatusUnauthorized)
			return
		}
		if !slices.Contains(allowed, id) {
			http.Error(w, "caller not permitted", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
