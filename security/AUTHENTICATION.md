# Authentication: passwords, passkeys, sessions, tokens and JWT

Authentication establishes **who** is calling. It does not decide what
they may do; that is [authorization](AUTHORIZATION.md).

---

## 1. Factors and assurance

| Factor | Examples |
|---|---|
| Something you know | password, PIN |
| Something you have | phone, security key, device-bound key |
| Something you are | fingerprint or face, usually unlocking a local key |

**Multi-factor** means different categories: two passwords are one factor.

| Method | Phishable? | Main weakness |
|---|---|---|
| Password alone | yes | reuse, guessing, phishing |
| SMS or voice code | yes | SIM swap, interception, relay |
| TOTP app code | yes | a fake site relays it in real time; the shared seed can be stolen |
| Push approval | yes | approval fatigue; number matching helps |
| Passkey / FIDO2 security key | **resistant** | recovery and device or sync account security |
| Client certificate (mTLS) | resistant | distribution and lifecycle |

[NIST SP 800-63B-4](https://pages.nist.gov/800-63-4/sp800-63b.html)
defines assurance levels. At AAL2, verifiers must **offer** a
phishing-resistant option. AAL3 **requires** phishing resistance and a
non-exportable private key, so syncable passkeys do not qualify at AAL3.

---

## 2. Passwords

### Policy (NIST SP 800-63B-4)

| Rule | Requirement |
|---|---|
| Minimum length, password as the only factor | at least 15 characters |
| Minimum length, password used only within MFA | at least 8 characters |
| Maximum length | should allow at least 64 |
| Composition rules (symbols, digits) | must not be imposed |
| Periodic forced changes | must not be required; force a change on evidence of compromise |

Also screen new passwords against known-breached and common values, allow
paste so password managers work, and rate-limit attempts.

### Storage

Never store plaintext or reversibly encrypted passwords, and never use a
fast hash such as plain SHA-256: attackers can try billions per second.
Use a **slow, salted** password hash.

| Algorithm | [OWASP cheat sheet](https://cheatsheetseries.owasp.org/cheatsheets/Password_Storage_Cheat_Sheet.html) guidance (checked November 2026) |
|---|---|
| Argon2id (preferred) | minimum 19 MiB memory, 2 iterations, parallelism 1; for example 46 MiB with 1 iteration is an equivalent option |
| scrypt | minimum N=2¹⁷, r=8, p=1 |
| bcrypt (legacy systems) | work factor 10 or more; only the first 72 bytes are used |
| PBKDF2-HMAC-SHA-256 (when FIPS validation is needed) | 600,000 iterations |

- **Salt**: unique random value per password, stored beside the hash.
  Defeats precomputed tables and hides equal passwords.
- **Pepper** (optional): a secret kept outside the database, such as in a
  KMS.
- **Memory-hardness** makes GPU and custom-hardware attacks costlier.
- Store parameters with the hash so you can raise them and rehash at next
  login.
- Tune cost for your hardware, and remember a login flood spends your CPU
  and memory too: limit concurrency.

See the [`password`](password) package, which uses standard-library PBKDF2.

### Account attacks

| Attack | Defence |
|---|---|
| Brute force on one account | progressive delays and limits per account and source |
| Password spraying (few passwords, many accounts) | detect across accounts; block common passwords |
| Credential stuffing (reused leaked pairs) | breached-password checks, MFA, anomaly detection |
| User enumeration | identical messages and similar timing for login, reset and signup |
| Lockout used as denial of service | throttle rather than hard-lock indefinitely |

---

## 3. Passkeys and WebAuthn

A **passkey** is a public-key credential. The authenticator keeps the
private key; the server stores only the public key.

```text
registration:  server sends a random challenge and its site ID (RP ID)
               authenticator creates a key pair FOR THAT SITE
               server stores credential ID and public key
login:         server sends a fresh challenge
               user unlocks the authenticator (biometric or PIN, locally)
               authenticator signs the challenge plus context
               server verifies with the stored public key
```

Why phishing fails: the browser binds the credential to the site's domain.
A look-alike domain cannot ask for the real site's credential, and the
signed data includes the origin, which the server checks. A server breach
yields public keys, which cannot be used to log in.

The server must verify the challenge (single use), origin, RP ID hash,
user-presence and (when required) user-verification flags, and signature.
Use a maintained WebAuthn library.

| Synced passkey | Device-bound credential |
|---|---|
| backed up across the user's devices; easier recovery | key never leaves one device or security key |
| security also depends on the sync account | needs a second authenticator for recovery |

**Account recovery is part of authentication.** A phishing-resistant login
with an e-mail-only reset is only as strong as the reset.

---

## 4. Keeping a user logged in

After login the server needs to recognize later requests without asking
again. Two designs:

| | Server-side session | Self-contained token |
|---|---|---|
| Client holds | random opaque ID | signed claims |
| Server holds | session record | verification keys |
| Per request | a lookup | signature and claim checks |
| Revoke now | delete the record | hard: wait for expiry or keep a denylist |
| Change of permissions | immediate | stale until reissued |
| Size | small | grows with claims |
| Fits | web applications | distributed APIs with short lifetimes |

“Stateless” tokens that must be revocable end up needing state. For a
single web application, server-side sessions are usually the simpler,
safer choice.

---

## 5. Sessions and cookies

```go
http.SetCookie(w, &http.Cookie{
	Name:     "__Host-session",
	Value:    sessionID, // at least 128 random bits
	Path:     "/",       // required by the __Host- prefix
	Secure:   true,      // required by the __Host- prefix
	HttpOnly: true,
	SameSite: http.SameSiteLaxMode,
	MaxAge:   int((8 * time.Hour).Seconds()),
})
```

| Attribute | Effect |
|---|---|
| `Secure` | sent only over HTTPS |
| `HttpOnly` | JavaScript cannot read it (an XSS script can still *act* as the user) |
| `SameSite=Lax/Strict` | limits sending on cross-site requests; helps against CSRF |
| `__Host-` name prefix | browser requires `Secure`, `Path=/` and no `Domain`, so subdomains cannot set it |
| no `Domain` | the cookie stays with the exact host |

Rules:

1. **Issue a new session ID at login** and at privilege changes, which
   prevents session fixation.
2. Expire both on **idle time** and **absolute age**, enforced by the
   server.
3. Logout deletes the server record, not just the cookie.
4. Revoke all sessions on password reset or compromise.
5. Store a **hash** of the session ID, so a database read does not yield
   usable sessions.
6. Ask for re-authentication before sensitive actions.

### CSRF

A browser attaches cookies automatically, so another site can cause the
user's browser to send a state-changing request. Defences: `SameSite`
cookies, a CSRF token, and checking `Origin` or Fetch Metadata headers.
Never change state on `GET`. `SameSite` treats subdomains of the same site
as same-site, so it is not enough alone if any subdomain is untrusted.
Since Go 1.25, `http.NewCrossOriginProtection` rejects cross-origin
unsafe requests from browsers.

---

## 6. Token-based authentication

| Token | Property |
|---|---|
| **Bearer** | whoever holds it can use it, like cash |
| **Sender-constrained** | also needs proof of a key: mutual TLS (RFC 8705) or DPoP (RFC 9449) |
| **Opaque** | random string; the resource server asks the issuer (introspection) or looks it up |
| **Self-contained** | signed data such as a JWT, verified locally |

### Access and refresh tokens

| | Access token | Refresh token |
|---|---|---|
| Sent to | APIs | only the authorization server |
| Lifetime | short (minutes) | longer |
| Purpose | call APIs | obtain new access tokens |

**Refresh-token rotation:** each use returns a new refresh token and
retires the old one. If a retired token is presented again, someone has a
copy: revoke the whole token family. RFC 9700 requires refresh tokens for
public clients to be rotated or sender-constrained.

Allow for the honest case of a lost response (two quick uses) with a very
small, deliberate grace period or idempotent reissue.

### Where a browser app keeps tokens

| Storage | Exposure |
|---|---|
| `localStorage` / `sessionStorage` | any script on the page, including injected or third-party script, can read them |
| JavaScript memory | not persisted, still reachable by injected script |
| `HttpOnly` cookie | script cannot read it; needs CSRF defence |
| **Backend for frontend (BFF)** | tokens stay on your server; the browser gets only a session cookie |

For browser apps handling sensitive data, a BFF is a strong choice. No
storage choice makes an XSS vulnerability harmless.

Mobile and desktop apps use the platform's secure storage.

---

## 7. JSON Web Tokens

A signed JWT (JWS) has three base64url parts:

```text
header.payload.signature
{"alg":"EdDSA","typ":"at+jwt","kid":"2026-11"}
{"iss":"https://auth.example.com","sub":"user-123","aud":"orders-api",
 "exp":1800000300,"iat":1800000000,"scope":"orders:read"}
```

**The payload is readable by anyone.** Signing is not encryption (JWE is
the encrypted form). Do not put secrets in claims.

| Claim | Meaning |
|---|---|
| `iss` | who issued it |
| `sub` | whom it is about |
| `aud` | which service it is for |
| `exp`, `nbf`, `iat` | validity times |
| `jti` | unique ID, for replay detection or revocation |

### Symmetric or asymmetric

With **HMAC** (`HS256`), every verifier holds the secret and can therefore
**forge** tokens. With **signatures** (`EdDSA`, `ES256`, `RS256`, `PS256`),
only the issuer has the private key and services need only public keys,
usually published as a **JWKS** document. Prefer signatures when more than
one party verifies.

### Verification checklist

1. Parse with a maintained library and a size limit.
2. **Allow only the algorithms you expect.** Never accept `none`, and
   never let the token choose.
3. Choose the key from **your trusted set** by `kid`. Ignore keys or key
   URLs supplied in the token (`jwk`, `jku`, `x5u`), and never use `kid` to
   build a file path or SQL query.
4. Bind each key to one algorithm.
5. Verify the signature **before** trusting any claim.
6. Check `iss` exactly, `aud` contains your service, and `exp` (and `nbf`)
   with small clock leeway.
7. Check `typ` so one kind of token (an ID token) cannot be used as another
   (an access token). RFC 9068 uses `at+jwt` for access tokens.
8. Then **authorize**.

| Classic bug | Result |
|---|---|
| Accepting `alg: none` | unsigned tokens accepted |
| RS256 public key used as an HS256 secret | attacker forges with public data |
| Decoding without verifying | any claims accepted |
| No `aud` check | a token for a low-value service works on a high-value one |
| No `exp` | stolen tokens work forever |

The [`jwt`](jwt) package implements these checks for one algorithm, with a
test per attack. See [RFC 8725](https://www.rfc-editor.org/rfc/rfc8725),
the JWT best current practice.

### Key rotation

Publish the new public key in the JWKS **before** signing with it; wait for
caches to refresh; switch signing; keep the old key until every token it
signed has expired. Verifiers should cache the JWKS, refresh on an unknown
`kid` **with rate limiting** (so random `kid` values cannot hammer the
issuer), and keep working through short issuer outages.

### Revocation

Options: short lifetimes (accepting the window), introspection per request,
a distributed denylist of `jti` until expiry, or a per-user “tokens issued
before this time are invalid” value.

---

## 8. API keys

An API key identifies an **application or project**, usually with a
long-lived bearer secret. It is not user authentication.

- Generate 128 bits or more; add a recognisable prefix so scanners can find
  leaks and support can identify the key without seeing it.
- Show it once. Store only a hash; because the key is high-entropy, a fast
  hash or HMAC is appropriate here, unlike for passwords.
- Scope it, give it an expiry, record last use, allow two active keys for
  rotation and support instant revocation.
- Send it in a header, never in a URL, which ends up in logs.
- Keys shipped inside browser or mobile code are **public**.

Stronger alternatives for machines: [OAuth client credentials](OAUTH.md#4-other-grant-types),
mutual TLS, request signing, or platform workload identity.

---

## 9. HTTP schemes and federation, at a glance

| Mechanism | How it works | Note |
|---|---|---|
| Basic | base64 of `user:password` per request | only over TLS; sends the long-term secret every time |
| Bearer | `Authorization: Bearer <token>` | protect against leakage |
| Digest | challenge-response over a hash | legacy |
| HMAC request signing | sign method, path, body hash and time | secret never travels; canonicalization must be exact |
| mTLS | certificate in the handshake | strong for machines |
| Kerberos | tickets from a key distribution center | common in enterprise domains |
| SAML 2.0 | signed XML assertions for browser single sign-on | enterprise; XML signature handling is error-prone, use a hardened library |
| OpenID Connect | identity layer on OAuth 2.0 | modern single sign-on, see [OAuth and OIDC](OAUTH.md#5-openid-connect) |
| LDAP bind | checks credentials against a directory | use TLS; escape filter input |

---

## Check your understanding

1. Why is SHA-256 with a salt still a poor password store?
2. A passkey user visits a look-alike domain. At which point does the
   attack fail?
3. Your JWTs live 24 hours. How do you disable a stolen one now?
4. Why does `HttpOnly` not make XSS harmless?
5. Why is HS256 risky when five services verify tokens?

## Further reading

- [NIST SP 800-63B-4](https://pages.nist.gov/800-63-4/sp800-63b.html)
- [OWASP Authentication](https://cheatsheetseries.owasp.org/cheatsheets/Authentication_Cheat_Sheet.html) and [Session Management](https://cheatsheetseries.owasp.org/cheatsheets/Session_Management_Cheat_Sheet.html) cheat sheets
- [W3C Web Authentication](https://www.w3.org/TR/webauthn-3/)
- [RFC 7519: JWT](https://www.rfc-editor.org/rfc/rfc7519), [RFC 8725: JWT best practices](https://www.rfc-editor.org/rfc/rfc8725), [RFC 9068: JWT access tokens](https://www.rfc-editor.org/rfc/rfc9068)
