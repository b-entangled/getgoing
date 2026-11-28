# Microservice security: TLS and identity between services

Splitting an application into services turns function calls into network
calls. Each one can be observed, forged or replayed unless you prevent it.
For architecture trade-offs see
[microservices concepts](../application/MICROSERVICES.md); for the
handshake itself see [TLS](TLS.md).

---

## 1. “It is inside our network” is not a control

If services trust anything from the internal network, one compromised pod,
SSRF bug or stolen credential can call **everything**. Every call should
answer:

| Question | Mechanism |
|---|---|
| Is the channel private and intact? | TLS |
| Which **workload** is calling? | mTLS identity or a signed service token |
| On whose behalf (which **user**)? | a user token or exchanged token |
| May that workload call this operation? | service-level authorization |
| May that user do this to this object? | [object authorization](AUTHORIZATION.md#2-levels-of-check) in the service |
| Can this traffic happen at all? | network policy |

**Workload identity and user identity are different things**, and you
usually need both.

---

## 2. How TLS works across a microservice request

A common production path:

```text
 browser
   ║ 1. TLS (public certificate for api.shop.example)
   ▼
 edge load balancer / API gateway     terminates TLS; authenticates the user
   ║ 2. TLS or mTLS (private CA)
   ▼
 orders service
   ║ 3. mTLS: orders presents its identity, payments presents its own
   ▼
 payments service
   ║ 4. TLS to the database, verifying the server name
   ▼
 database
```

**Each hop is a separate TLS connection** with its own handshake,
certificates and keys. Data is plaintext inside every process that
terminates a hop. “HTTPS everywhere” is only as complete as the weakest
hop. (For end-to-end protection of a specific field through intermediaries,
add message-level encryption.)

### One mTLS call, step by step

When `orders` calls `payments`:

1. `orders` resolves the name and opens TCP.
2. ClientHello: key share, SNI `payments`, ALPN `h2`.
3. `payments` replies with its key share, requests a client certificate,
   sends its certificate, a signature over the handshake and `Finished`.
4. `orders` verifies the chain to the **mesh or internal CA** and that the
   certificate identifies `payments` (a DNS SAN, or the expected workload
   ID).
5. `orders` sends its certificate, its signature and `Finished`.
6. `payments` verifies the chain, reads the caller's identity, and checks
   **authorization**: may `orders` call this method?
7. HTTP or gRPC requests flow, encrypted. The connection is **reused** for
   many requests.

Consequences of step 7:

- Handshake cost is paid per **connection**, not per request. Pool
  connections; HTTP/2 multiplexes them.
- A certificate is checked **at connection time**. Revoking or rotating it
  does not drop existing connections, so set a maximum connection age.
- mTLS identifies the **calling process**, not the user whose request it is
  handling.

---

## 3. Mutual TLS in code

The [`mtls`](mtls) package runs real handshakes. The core:

```go
// payments (server): require and verify a client certificate
server := mtls.ServerConfig(paymentsCert, internalCA.Pool())

// orders (client): present a certificate and verify the server
client := mtls.ClientConfig(ordersCert, internalCA.Pool())

// authentication is not authorization: only orders may call this handler
handler := mtls.Require(chargeHandler, "spiffe://shop.test/orders")
```

`Require` reads the identity from `tls.ConnectionState.VerifiedChains`,
which is filled only when verification succeeded. Reading
`PeerCertificates` under a weaker `ClientAuth` mode would trust
certificates that were never verified.

| `ClientAuth` mode | Behaviour |
|---|---|
| `NoClientCert` | none requested |
| `RequestClientCert` | requested, not required, **not verified** |
| `RequireAnyClientCert` | required, **not verified** |
| `VerifyClientCertIfGiven` | verified when present |
| `RequireAndVerifyClientCert` | required and verified: the mTLS setting |

The tests show failures for no certificate, a certificate from another CA,
an expired one and a server-only certificate used as a client, and a `403`
for a valid but unlisted workload.

---

## 4. Workload identity and SPIFFE

Services need credentials, and handing each one a long-lived secret creates
the **secret zero** problem: what protects the first secret? Workload
identity answers it by having the **platform attest** what a workload is.

**SPIFFE** standardizes workload identity:

| Term | Meaning |
|---|---|
| SPIFFE ID | `spiffe://shop.example/ns/prod/sa/orders` |
| Trust domain | the authority part, `shop.example` |
| SVID | the identity document: an X.509 certificate (for mTLS) or a JWT |
| Trust bundle | the roots used to verify SVIDs |

**SPIRE** is an implementation: it attests nodes and workloads and issues
short-lived SVIDs that rotate automatically. Cloud platforms offer similar
workload identity for calling cloud APIs without stored keys, and OIDC
**workload identity federation** lets CI systems and clusters exchange
their own tokens for cloud credentials.

In Kubernetes, use **bound service account tokens** (projected, expiring,
audience-specific) and give each service its own service account. A token
meant for the API server should not be accepted by your service: check its
audience.

---

## 5. Service mesh

A mesh moves TLS, identity, retries and policy out of application code into
proxies controlled by a control plane.

```text
sidecar model:
  [orders app] ─localhost─ [proxy] ═══mTLS═══ [proxy] ─localhost─ [payments app]

sidecar-less / node-level model (for example, Istio ambient mode):
  [orders pod] ─ [node L4 proxy] ═══mTLS═══ [node L4 proxy] ─ [payments pod]
                 (an optional L7 proxy applies HTTP-level policy)

control plane: issues and rotates certificates, distributes policy
```

| The mesh gives | It does not give |
|---|---|
| automatic mTLS and rotation | object-level authorization |
| service-to-service identity | knowledge of your business rules |
| L4/L7 allow policies | safety if workloads can bypass the proxy |
| consistent telemetry | protection from a compromised application process |

Check these:

1. **Strict mode.** A permissive mode that also accepts plaintext is for
   migration. Left on, it means mTLS is optional, so attackers skip it.
2. **Default-deny policy**, then explicit allows. Encryption without
   authorization policy lets every mesh member call every other.
3. **No bypass:** traffic that skips the proxy must be blocked.
4. The app-to-proxy hop is plaintext on the loopback or node; protect that
   boundary.
5. Who can change mesh policy and reach the CA is now highly privileged.

An illustrative Istio configuration:

```yaml
apiVersion: security.istio.io/v1
kind: PeerAuthentication
metadata: {name: default, namespace: prod}
spec:
  mtls: {mode: STRICT}
---
apiVersion: security.istio.io/v1
kind: AuthorizationPolicy
metadata: {name: payments-callers, namespace: prod}
spec:
  selector: {matchLabels: {app: payments}}
  action: ALLOW
  rules:
    - from:
        - source:
            principals: ["cluster.local/ns/prod/sa/orders"]
      to:
        - operation: {methods: ["POST"], paths: ["/v1/charges"]}
```

Once an `ALLOW` policy applies to a workload, requests matching none of its
rules are denied. Other workloads need their own policy or a namespace-wide
default deny. Verify behaviour for your mesh version with negative tests.

| Approach | Good when | Cost |
|---|---|---|
| TLS in application libraries | few services, one language | every team must get it right |
| cert-manager or SPIRE plus app mTLS | you want identity without a mesh | code and rotation handling |
| Service mesh | many services, several languages | a complex system to operate and debug |

---

## 6. Carrying the user through service calls

| Option | How | Risk |
|---|---|---|
| Forward the user's original token | pass it downstream | every service receives a token valid for many audiences; any can replay it |
| Trust a header (`X-User-ID`) | gateway sets it | forgeable by anything that can reach the service |
| Gateway issues an internal signed token | short-lived, internal issuer, verified by each service | the gateway key is critical |
| **Token exchange** (RFC 8693) | each hop gets a token with the next audience and reduced scope | more issuer traffic; cache carefully |

```text
user token (aud: gateway)
  → gateway exchanges → token (aud: orders, sub: alice)
  → orders exchanges  → token (aud: payments, sub: alice,
                               act: orders, scope: charge)
  → payments verifies: mTLS peer is orders  AND  token says alice
                       AND alice may charge THIS order
```

The `act` (actor) claim records who is acting for the subject.

Rules:

- Each service **verifies** tokens itself and checks its own audience.
- Never trust identity headers unless the channel proves they came from a
  trusted component that **strips client-supplied copies**.
- For **asynchronous** work, do not store a user's access token in a queue.
  Record the actor and authorized intent, authenticate the producer, sign
  or protect messages where the broker is shared, and decide whether to
  re-check permission when the job runs.

---

## 7. Choosing service-to-service authentication

| Method | Identity bound to | Strength | Watch for |
|---|---|---|---|
| Network location (IP allow list) | an address | weak | addresses are reused and spoofable inside |
| Shared API key or password | whoever has the string | weak to moderate | sprawl, rotation, no per-caller identity |
| HMAC-signed requests | shared secret | moderate | replay protection, canonicalization |
| OAuth client credentials | client ID | good | secret storage unless asymmetric |
| Signed JWT from workload identity | platform-attested workload | good | audience and expiry checks |
| mTLS with short-lived certificates | private key in the connection | strong | PKI automation; proxies terminating TLS |

mTLS and tokens **combine** well: mTLS says which service is connected,
the token says which user and what scope.

---

## 8. Gateways and defence in depth

| Gateway does | Service still does |
|---|---|
| terminate public TLS, filter, rate-limit | verify caller identity |
| authenticate users, validate tokens | check audience and scope |
| coarse routing rules | object and tenant authorization |
| strip dangerous headers | validate input |

Make services **unreachable except through intended paths**. Kubernetes
`NetworkPolicy` (enforced only if the network plugin supports it) starts
with default deny:

```yaml
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: {name: default-deny, namespace: prod}
spec:
  podSelector: {}
  policyTypes: [Ingress, Egress]
```

Then allow specific flows, **including DNS egress**, which a default deny
also blocks. Restrict egress to limit data exfiltration and SSRF reach,
and block cloud metadata endpoints unless needed.

---

## 9. Other things that cross service boundaries

| Area | Practice |
|---|---|
| Message brokers | TLS, per-service credentials, per-topic permissions; validate every message as untrusted input |
| Secrets | one identity per service; no shared “app” credential |
| Databases | separate database users per service; no cross-service table access |
| Idempotency | keys scoped to caller and operation, so one caller cannot read another's result |
| Audit | propagate a trace ID; log caller service and end user. A trace ID is **not** a credential |
| Failure | if identity or policy services are down, cache briefly and deliberately; do not fail open silently |
| Blast radius | assume one service is compromised: what can it reach? |

---

## 10. Rolling out mTLS without an outage

1. Inventory every caller of each service.
2. Issue identities and distribute trust bundles.
3. Enable permissive mode: accept both, **measure** plaintext traffic.
4. Move clients until plaintext traffic is zero.
5. Switch to strict, service by service, with a rollback plan.
6. Add default-deny authorization in log or audit mode first, then enforce.
7. Test negatives continuously: a plaintext call and a wrong identity must
   fail.
8. Rehearse certificate and CA rotation before you need it.

## Check your understanding

1. All traffic is mTLS, yet a compromised `reports` service can call
   refunds. What is missing?
2. Why is forwarding the user's access token to every service risky?
3. A certificate is revoked. Why might calls keep succeeding?
4. What does permissive mode allow an attacker to do?
5. `payments` receives a call over mTLS from `orders` to refund order 9.
   Which two authorization questions remain?

## Further reading

- [SPIFFE concepts](https://spiffe.io/docs/latest/spiffe-about/spiffe-concepts/) and [SPIRE](https://spiffe.io/docs/latest/spire-about/)
- [Istio security](https://istio.io/latest/docs/concepts/security/)
- [NIST SP 800-204 series: microservice security](https://csrc.nist.gov/pubs/sp/800/204/final)
- [Kubernetes network policies](https://kubernetes.io/docs/concepts/services-networking/network-policies/) and [service account tokens](https://kubernetes.io/docs/concepts/security/service-accounts/)
- [OAuth token exchange](https://www.rfc-editor.org/rfc/rfc8693)
