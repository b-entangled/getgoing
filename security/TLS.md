# TLS and PKI: how a secure connection works

TLS protects data between two endpoints of **one connection**. This guide
explains the handshake, certificates and trust, mutual TLS, where TLS
terminates, and how to debug it. It focuses on TLS 1.3
([RFC 8446](https://www.rfc-editor.org/rfc/rfc8446)).

---

## 1. What TLS gives you, and what it does not

| Gives | Meaning |
|---|---|
| Confidentiality | someone on the path cannot read the data |
| Integrity | changes are detected and the connection fails |
| Server authentication | the peer holds the key for a certificate valid for the name you asked for |
| Client authentication (optional) | the same in the other direction: mutual TLS |

| Does not give | Why |
|---|---|
| Authorization | knowing who connected says nothing about what they may do |
| Protection after termination | a proxy that decrypts sees plaintext |
| Protection of data at rest | storage encryption is separate |
| A trustworthy peer | a phishing site can have a valid certificate for its own name |
| Hidden metadata | addresses, timing and sizes stay visible; the server name usually does too (see §8) |

---

## 2. The building blocks

TLS combines four things:

1. **Ephemeral key exchange** (Diffie-Hellman, such as X25519, or a
   post-quantum hybrid): both sides derive a shared secret that never
   crosses the network.
2. **Certificates and signatures**: the server proves it holds the private
   key matching its certificate.
3. **Key derivation** (HKDF): separate keys for each direction and phase.
4. **AEAD record encryption**: AES-GCM or ChaCha20-Poly1305.

### Diffie-Hellman in one picture

```text
public:  group parameters
client:  secret a, sends A = g^a
server:  secret b, sends B = g^b
both:    client computes B^a, server computes A^b  →  the same g^(ab)
observer sees g, A and B but cannot feasibly compute g^(ab)
```

(X25519 does this on an elliptic curve; the idea is the same.) Diffie-
Hellman **alone** does not stop an active attacker, who can run one
exchange with each side. The certificate signature over the handshake is
what prevents that.

---

## 3. The TLS 1.3 handshake

```text
client                                                     server
  │ ClientHello: versions, cipher suites, random,              │
  │   key_share, SNI (server name), ALPN (e.g. h2) ─────────▶  │
  │                                                            │
  │ ◀───────── ServerHello: chosen suite, random, key_share    │
  │            ── from here on, everything is encrypted ──     │
  │ ◀───────── EncryptedExtensions (chosen ALPN, ...)          │
  │ ◀───────── CertificateRequest      (only for mutual TLS)   │
  │ ◀───────── Certificate (chain)                             │
  │ ◀───────── CertificateVerify (signature over handshake)    │
  │ ◀───────── Finished (MAC over handshake)                   │
  │                                                            │
  │ Certificate, CertificateVerify     (only for mutual TLS)   │
  │ Finished ───────────────────────────────────────────────▶  │
  │ ◀═══════════════ application data both ways ═════════════▶ │
```

What each step proves:

| Message | Purpose |
|---|---|
| `key_share` (both) | the shared secret, so the rest can be encrypted |
| `Certificate` | a claimed identity and public key, with the chain to a CA |
| `CertificateVerify` | the sender holds the private key **and** saw this exact handshake |
| `Finished` | both sides derived the same keys from an unmodified transcript |

A copied certificate is useless without its private key, because it cannot
produce `CertificateVerify`. The signature covers a transcript that
includes both sides' fresh values, so it cannot be replayed from another
connection.

A full handshake takes **one round trip** before the client can send data
(after the TCP handshake; QUIC combines transport and TLS setup). If the
server prefers a different key-exchange group, a `HelloRetryRequest` adds a
round trip.

With mutual TLS in 1.3, the client may consider the handshake done before
the server has validated the client certificate. A rejection then appears
as an alert on the first read, so test for failures by making a request,
not only by dialling.

### Resumption and 0-RTT

After a handshake the server can issue a **session ticket**. A later
connection uses it as a pre-shared key, usually still with a fresh key
exchange, and skips certificate transfer.

**0-RTT** early data lets the client send data in its first flight. It can
be **replayed** by an attacker and has weaker forward secrecy. Accept it
only for operations that are safe to repeat, or disable it.

### Forward secrecy

Because the key exchange is ephemeral, stealing the server's certificate
key later does not decrypt recorded sessions. TLS 1.3 removed static RSA
key transport. (Ticket encryption keys must also be rotated, or they
become a weak point.)

### What changed from TLS 1.2

TLS 1.3 removed renegotiation, compression, non-AEAD ciphers and static
RSA key exchange, encrypts most of the handshake including certificates,
and needs one fewer round trip. Use 1.3; allow 1.2 with modern AEAD suites
only where compatibility requires. TLS 1.0 and 1.1 are deprecated.

---

## 4. Certificates and PKI

An X.509 certificate binds a public key to names, signed by an issuer.

| Field | Meaning |
|---|---|
| Subject Alternative Name (SAN) | the identities it is valid for: DNS names, IPs, URIs. Clients check this, not the common name |
| Validity | `notBefore` and `notAfter` |
| Public key | the subject's key |
| Basic Constraints | whether it is a CA, and how deep a chain it may issue |
| Key Usage, Extended Key Usage | permitted purposes, such as server or client authentication |
| Issuer and signature | who vouches for it |

### The chain of trust

```text
root CA (self-signed; in the client's trust store; key kept offline)
  └─ signs intermediate CA
        └─ signs leaf certificate for api.example.com
```

The server sends the leaf and intermediates. The client validates that:

1. each certificate is signed by the next, up to a **trusted root**;
2. every certificate is within its validity period;
3. issuers are allowed to be CAs, within path and name constraints;
4. key usage permits this purpose;
5. the **name the client asked for** matches a SAN;
6. revocation status, to the extent the client checks it.

Skipping step 5 means any certificate from any trusted CA is accepted,
which defeats authentication.

### Getting a certificate

You create a key pair, then a certificate signing request containing the
public key; the private key never leaves you. A public CA verifies control
of the domain, commonly with **ACME**: an HTTP, DNS or TLS-ALPN challenge.
Issued certificates are published to **Certificate Transparency** logs, so
monitor them for names you did not request. DNS **CAA** records limit
which CAs may issue for your domain.

### Lifetimes are shrinking

The CA/Browser Forum [ballot SC081v3](https://cabforum.org/2025/04/11/ballot-sc081v3-introduce-schedule-of-reducing-validity-and-data-reuse-periods/)
reduces the maximum lifetime of publicly trusted TLS certificates from 398
days to 47 days, starting March 2026 and concluding March 2029. The
published schedule steps through 200 days (March 2026), 100 days (March
2027) and 47 days (March 2029); check the current Baseline Requirements,
which later ballots can amend. **Automate renewal**, reload certificates
without restarts, and alert well before expiry.

### Revocation

CRLs are lists of revoked serial numbers; OCSP is an online query, with
*stapling* to attach a fresh answer to the handshake. Client behaviour is
inconsistent, and some CAs have retired OCSP in favour of CRLs. This is a
main reason for short lifetimes. Private PKIs often rely on very
short-lived certificates instead of revocation.

### Private PKI

Internal services use your own CA. Keep the root offline or in an HSM,
issue from intermediates, automate issuance and rotation, and rotate trust
roots by **distributing the new root before issuing from it**.

---

## 5. Mutual TLS

In ordinary TLS only the server presents a certificate, and the client
authenticates itself later (cookie, token). In **mTLS** the server sends
`CertificateRequest` and the client proves possession of its own key.

| Strength | Cost |
|---|---|
| no shared secret travels | every client needs a key and certificate |
| identity is bound to the connection | issuance, rotation and revocation must be automated |
| strong fit for workload-to-workload | awkward for browsers and the public |

After verification, **map the certificate to an identity and authorize
it**. “Signed by our CA” means “is one of our workloads”, not “may call
this endpoint”. See the runnable [`mtls`](mtls) package.

---

## 6. TLS in Go

```go
// Server
srv := &http.Server{
	Addr:              ":8443",
	Handler:           mux,
	ReadHeaderTimeout: 5 * time.Second,
	TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS13},
}
log.Fatal(srv.ListenAndServeTLS("server.crt", "server.key"))
```

```go
// Client trusting a private CA, in addition to nothing else
pool := x509.NewCertPool()
if !pool.AppendCertsFromPEM(caPEM) {
	return errors.New("no certificates in CA file")
}
client := &http.Client{
	Timeout: 10 * time.Second,
	Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS13},
	},
}
```

To rotate certificates without restarting, supply them dynamically:

```go
var current atomic.Pointer[tls.Certificate] // updated by a watcher

cfg := &tls.Config{
	MinVersion: tls.VersionTLS13,
	GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
		return current.Load(), nil
	},
}
```

Clients use `GetClientCertificate` for the same purpose. Rotating **trust
anchors** needs its own mechanism, and existing connections keep their old
certificates until they reconnect, so bound connection lifetimes.

**Never ship `InsecureSkipVerify: true`.** It disables chain and name
verification, so anyone on the path can impersonate the server. To trust a
private CA, set `RootCAs`. To check something extra, use
`VerifyConnection` *in addition to* normal verification.

---

## 7. Where TLS terminates

```text
(a) edge termination
client ══TLS══▶ load balancer ──plaintext──▶ service

(b) re-encryption
client ══TLS══▶ load balancer ══TLS or mTLS══▶ service

(c) passthrough
client ═══════════════TLS════════════════════▶ service
          (the balancer routes by address or SNI)
```

| Pattern | Balancer sees plaintext | Layer 7 routing | Note |
|---|---|---|---|
| (a) | yes | yes | the internal hop is readable and spoofable by whoever is on it |
| (b) | yes | yes | common default for sensitive systems |
| (c) | no | no | end-to-end between client and service |

When a proxy terminates TLS and the service needs the client's identity,
the proxy passes it in a header. The service must accept that header **only
from that proxy** (enforced by mTLS and network policy), and the proxy must
delete any client-supplied copy. Otherwise anyone can claim any identity.

---

## 8. SNI, ALPN, ECH and HSTS

- **SNI** tells the server which name the client wants, so one address can
  serve many certificates. It is normally sent **in clear text**.
- **Encrypted Client Hello**
  ([RFC 9849](https://datatracker.ietf.org/doc/rfc9849/), March 2026)
  encrypts the sensitive part of the ClientHello, including the real name.
  It needs client and server support and keys published through DNS.
- **ALPN** negotiates the application protocol (`h2`, `http/1.1`; QUIC
  uses `h3`).
- **HSTS** tells browsers to use only HTTPS for a host, preventing
  downgrade to plain HTTP after the first visit (or from the start with
  preloading). Roll it out carefully: it is hard to undo.

---

## 9. Debugging

```bash
# chain, negotiated version and cipher, verification result
openssl s_client -connect api.example.com:443 -servername api.example.com -showcerts

# names and validity of a certificate file
openssl x509 -in server.crt -noout -subject -issuer -dates -ext subjectAltName

# does the chain verify against this CA?
openssl verify -CAfile root.crt -untrusted intermediate.crt server.crt

# mutual TLS from the command line
curl -v --cacert ca.crt --cert client.crt --key client.key https://payments.internal:8443/health
```

Note that `s_client` reports verification problems but continues the
connection unless asked to fail (`-verify_return_error`).

| Error | Usual cause |
|---|---|
| unknown authority | private CA not trusted, or intermediate not sent |
| name mismatch | the dialled name is not in the SAN |
| expired or not yet valid | renewal failed, or a wrong clock |
| bad certificate / certificate required | mTLS client certificate missing or rejected |
| unsupported protocol or handshake failure | no common version, suite or group |
| works in a browser, fails in code | the server omits an intermediate that the browser had cached |
| ALPN or HTTP/2 errors | a proxy in between does not negotiate `h2` |

---

## 10. Checklist

- TLS 1.3 preferred; 1.2 only with modern suites.
- Chain **and** name verification enabled everywhere.
- Complete chain served.
- Private keys readable only by the service, never in images or git.
- Automated issuance and renewal, hot reload, expiry alerts.
- HSTS on public web hosts after testing.
- 0-RTT off, or limited to replay-safe requests.
- Every termination point listed, with the next hop's protection.
- mTLS identities mapped to explicit authorization rules.

## Check your understanding

1. Why can an attacker who copies a server's certificate not impersonate
   it?
2. Diffie-Hellman already creates a shared secret. What is the certificate
   for?
3. A service trusts `X-Client-ID` set by its gateway. What two things must
   be true?
4. Why can a successful `Dial` still be followed by a client-certificate
   rejection?

## Further reading

- [RFC 8446: TLS 1.3](https://www.rfc-editor.org/rfc/rfc8446)
- [The Illustrated TLS 1.3 Connection](https://tls13.xargs.org/)
- [`crypto/tls`](https://pkg.go.dev/crypto/tls)
- [Mozilla server-side TLS guidance](https://wiki.mozilla.org/Security/Server_Side_TLS)
- [Networking: TLS and PKI](../networking/README.md#10-tls-13-and-the-certificate-pki-)
