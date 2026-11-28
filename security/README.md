# Security: foundations, threat modeling and the runnable examples

Security is the set of properties a system keeps while someone is
actively trying to break them. This section starts with the ideas, then
covers each layer in depth, with small Go packages whose tests prove the
important behaviour.

| Guide | Question it answers |
|---|---|
| This page | What are we protecting, from whom, with which building blocks? |
| [TLS and PKI](TLS.md) | How is a connection encrypted and the peer identified? |
| [Authentication](AUTHENTICATION.md) | Who is calling: passwords, passkeys, sessions, tokens, JWT |
| [OAuth 2.0 and OpenID Connect](OAUTH.md) | How is access delegated and sign-in federated? |
| [Authorization](AUTHORIZATION.md) | What may they do: ACL, RBAC, ABAC, ReBAC, tenancy |
| [Microservice security](MICROSERVICES.md) | TLS and identity between services, meshes, token propagation |
| [API security](API.md) | The ways APIs are actually broken, and the defences |
| [Database security](DATABASE.md) | Access, injection, row-level security, encryption, audit |

```bash
go test -race ./security/...
```

> These packages are teaching code. They have tests, not an independent
> security review. In production use maintained libraries and managed
> services, and use these to understand what to configure and verify.

---

## 1. The vocabulary

| Term | Meaning |
|---|---|
| Asset | what you protect: data, money, availability, reputation |
| Threat | something that could cause harm |
| Vulnerability | a weakness that lets it happen |
| Risk | likelihood combined with impact |
| Control | what reduces likelihood or impact |
| Attack surface | every place an attacker can send input or exert influence |
| Trust boundary | a line where data or control passes between different levels of trust |

The classic goals are **confidentiality** (only the right parties read),
**integrity** (changes are authorized and detectable) and **availability**
(it works when needed). Often you also need **authenticity**,
**accountability** (actions trace to actors) and **privacy**, which is
about appropriate use of personal data even by those who may access it.

Three questions are easy to confuse:

| | Question | Example failure |
|---|---|---|
| Identification | who do you claim to be? | trusting a `user_id` field in the request |
| Authentication | can you prove it? | accepting an unverified token |
| Authorization | may you do this? | any logged-in user reads any invoice |

---

## 2. Design principles

- **Least privilege.** Grant the smallest set of rights, for the shortest
  time.
- **Default deny.** Anything not explicitly allowed is refused.
- **Defence in depth.** Assume each control can fail; place another
  behind it.
- **Complete mediation.** Check every access to every object, on the
  server, at the time of use.
- **Fail securely.** An error in a check must not grant access. “The
  policy service timed out” means *no*, unless a deliberate, documented
  decision says otherwise.
- **Economy of mechanism.** Small, well-trodden designs are easier to get
  right.
- **Open design.** Security rests on secret keys, not secret algorithms.
- **Separate duties.** No single credential should both do a dangerous
  thing and erase the record of it.
- **Do not trust the client.** Browser and mobile code is under the
  user's, or an attacker's, control.

“Zero trust” applies these to networks: being inside the network grants
nothing, and each request is authenticated and authorized from verified
identity and context.

---

## 3. Threat modeling

Do it while designing, when changes are cheap. Four questions:

1. **What are we building?** Draw components, data flows and trust
   boundaries.
2. **What can go wrong?**
3. **What will we do about it?** Mitigate, avoid, transfer or accept, with
   an owner.
4. **Did we do a good job?** Test the mitigations and revisit on change.

**STRIDE** is a prompt list for question 2:

| Threat | Violates | Typical controls |
|---|---|---|
| Spoofing | authenticity | MFA, mTLS, signed tokens |
| Tampering | integrity | TLS, signatures, MACs, append-only logs |
| Repudiation | accountability | audit logs the actor cannot alter |
| Information disclosure | confidentiality | authorization, encryption, minimization |
| Denial of service | availability | limits, quotas, timeouts, capacity |
| Elevation of privilege | authorization | least privilege, validation, isolation |

Worked example, a password reset link:

| What can go wrong | Mitigation |
|---|---|
| Token guessed | 128 bits or more from a cryptographic random source |
| Token read from a database leak | store only a hash of it |
| Token reused | single use, short expiry, invalidate siblings |
| Link points at an attacker's host | build the URL from configuration, never the `Host` header |
| Leaks through referrers or logs | keep third-party content off the page; redact query strings |
| Endpoint reveals which e-mails exist | same response and similar timing either way |
| Reset bypasses MFA | require the second factor or a deliberate recovery process |
| Old sessions survive | revoke sessions after the reset |

---

## 4. Cryptography: pick the right tool

Do not design cryptographic algorithms or protocols. Choose a standard
construction from a maintained library.

| Need | Tool | Does not give |
|---|---|---|
| Fingerprint of data | cryptographic hash: SHA-256, SHA-3, BLAKE2/3 | proof of who made it |
| Integrity with a **shared** key | MAC: HMAC-SHA-256 | proof to a third party (either holder could have made it) |
| Integrity verifiable by **anyone** | signature: Ed25519, ECDSA, RSA-PSS | confidentiality |
| Confidentiality **and** integrity | AEAD: AES-GCM, ChaCha20-Poly1305 | protection if a nonce is reused with a key |
| Agree a key over an open channel | key exchange: X25519, ML-KEM, or a hybrid | authentication on its own |
| Derive keys from a secret | HKDF | strength a weak input lacks |
| Store passwords | Argon2id, scrypt, bcrypt, PBKDF2 | protection against online guessing |
| Unpredictable values | the operating system's CSPRNG (`crypto/rand`) | `math/rand` is not for secrets |

**Encoding is not encryption.** Base64 hides nothing. **A hash is not a
MAC**: `hash(key ‖ message)` with SHA-256 is open to length extension, so
use HMAC. **Encryption without authentication** lets an attacker alter
ciphertext, so use AEAD. Compare secrets in **constant time**
(`hmac.Equal`, `subtle.ConstantTimeCompare`).

For AES-GCM, never reuse a nonce with the same key: it breaks both
confidentiality and integrity. With random 96-bit nonces, limit the number
of messages per key (NIST's guidance is 2³² invocations) and rotate.

**Post-quantum:** a future large quantum computer would break RSA and
elliptic-curve schemes. Traffic recorded today could be decrypted later,
which is why hybrid key exchange (classical plus ML-KEM) is being deployed
first. Signatures (ML-DSA and others) follow. Keep algorithms replaceable.

---

## 5. Keys and secrets

| Rule | Practice |
|---|---|
| Never in source or images | inject at run time; scan commits for leaks |
| Prefer no long-lived secret | workload identity and short-lived credentials |
| Centralize | a secrets manager or KMS with access policy and audit |
| Rotate | automate it, and support two valid versions during overlap |
| Separate | different keys per environment, purpose and often tenant |
| Assume leaks | be able to revoke quickly; a secret in git history is leaked |

**Envelope encryption:** a data key encrypts the data, and a key held in a
KMS or HSM encrypts the data key. Rotating the outer key does not require
re-encrypting all data, and the outer key never leaves the KMS.

Environment variables are better than source code but can leak through
crash dumps, debug endpoints and child processes. Mounted files or direct
secret-manager access give more control.

---

## 6. Software supply chain

Your system includes its dependencies, build tools and deployment
pipeline. *Software supply chain failures* appears in the OWASP Top
10:2025.

- Pin versions and verify checksums (`go.sum`); review what an update
  changes.
- Scan for known vulnerabilities; for Go, `govulncheck` reports whether
  vulnerable code is actually reachable.
- Protect the CI system like production: least-privilege tokens, pinned
  third-party actions by commit, no secrets exposed to untrusted pull
  requests.
- Sign artifacts, record provenance and keep a software bill of materials.
- Deploy by immutable digest.

---

## 7. Logging, detection and response

Log authentication results, authorization denials, privilege changes,
administrative actions and security-setting changes with who, what, which
object, when, from where and the outcome. **Never log** passwords, tokens,
session IDs, private keys or unnecessary personal data. Neutralize control
characters in logged user input. Send logs somewhere the application
cannot rewrite, alert on what matters, and rehearse the response: who
decides, how to revoke credentials, how to preserve evidence, whom to
notify.

---

## 8. Password hashing — [`password/`](password)

**Intent.** Make offline guessing expensive after a database leak:
per-password salt, a stored and upgradable cost, constant-time
comparison, length limits without composition rules. See
[authentication](AUTHENTICATION.md#2-passwords).

| Test | Property |
|---|---|
| `TestHashIsSaltedAndVerifies` | equal passwords produce different hashes |
| `TestRaisingTheCostFlagsOldHashesAfterSuccessOnly` | costs can be upgraded at login |
| `TestHostileStoredValuesAreRejected` | a bad record cannot cause unbounded work |

---

## 9. Token verification — [`jwt/`](jwt)

**Intent.** Show every check a signed token needs before its claims may be
believed. See [JWT](AUTHENTICATION.md#7-json-web-tokens).

| Test | Property |
|---|---|
| `TestForgedAndMisusedTokensAreRejected` | `alg:none`, algorithm confusion, tampering, wrong key or type fail |
| `TestEveryClaimCheckIsEnforced` | issuer, audience, subject and times are mandatory |

---

## 10. Proof Key for Code Exchange — [`pkce/`](pkce)

**Intent.** Bind an authorization code to the client that requested it.
See [OAuth](OAUTH.md#3-authorization-code-flow-with-pkce).

| Test | Property |
|---|---|
| `TestChallengeMatchesTheRFCVector` | matches the example in RFC 7636 |
| `TestOnlyTheMatchingVerifierRedeems` | a stolen challenge or other verifier fails |

---

## 11. Authorization engine — [`authz/`](authz)

**Intent.** Role inheritance for coarse grants, attribute conditions to
narrow them, deny rules that always win, and a tenant check no policy can
bypass. See [authorization](AUTHORIZATION.md).

| Test | Property |
|---|---|
| `TestNoRoleCrossesATenantBoundary` | even an admin stays in their tenant |
| `TestDenyOverridesEveryAllow` | restrictions cannot be undone by roles |
| `TestBrokenPoliciesFailAtConstruction` | cycles and unknown roles fail early |

---

## 12. Webhook signatures — [`webhook/`](webhook)

**Intent.** Authenticate callbacks with an HMAC over ID, timestamp and raw
body, with a replay window and key rotation. See
[API security](API.md#8-webhooks-and-signed-requests). The receiver must
also remember message IDs to stop replays *inside* the window.

| Test | Property |
|---|---|
| `TestAnyChangeBreaksTheSignature` | one added space is detected |
| `TestOldAndFutureMessagesAreStale` | old captures cannot be replayed later |

---

## 13. Mutual TLS between services — [`mtls/`](mtls)

**Intent.** Run real handshakes: both sides present certificates, identity
is a SPIFFE URI, and a valid certificate still needs to be on the allow
list. See [microservice security](MICROSERVICES.md#3-mutual-tls-in-code).

| Test | Property |
|---|---|
| `TestHandshakeRejectsBadClientCertificates` | missing, foreign-CA, expired and wrong-usage certificates fail |
| `TestAuthenticatedButUnlistedWorkloadIsForbidden` | authentication is not authorization |
| `TestClientRejectsAnUntrustedServer` | the client verifies the server too |

---

## Further reading

- [OWASP Top 10:2025](https://top10.owasp.org/2025/) and [Cheat Sheet Series](https://cheatsheetseries.owasp.org/)
- [OWASP threat modeling](https://owasp.org/www-community/Threat_Modeling)
- [Go security](https://go.dev/doc/security/) and [`govulncheck`](https://go.dev/doc/tutorial/govulncheck)
- [NIST SP 800-207: zero trust architecture](https://csrc.nist.gov/pubs/sp/800/207/final)
- [Linux execution hardening](../execution/README.md#4-execution-hardening-what-each-layer-protects) and [web services](../webservices/README.md)
