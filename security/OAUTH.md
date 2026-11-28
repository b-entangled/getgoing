# OAuth 2.0 and OpenID Connect

**OAuth 2.0** is a framework for **delegated authorization**: letting an
application access an API on someone's behalf without their password.
**OpenID Connect (OIDC)** adds **authentication**: telling the
application who signed in.

Standards status, checked November 2026: OAuth 2.0 is
[RFC 6749](https://www.rfc-editor.org/rfc/rfc6749). The security best
current practice is [RFC 9700](https://www.rfc-editor.org/rfc/rfc9700)
(January 2025). [OAuth 2.1](https://datatracker.ietf.org/doc/draft-ietf-oauth-v2-1/),
which consolidates them, is still an **Internet-Draft**.

---

## 1. The problem it solves

A photo-printing app needs your photos. Giving it your password would give
it everything, for as long as you keep that password, with no way to
revoke just that app. OAuth instead gives it a **limited, revocable
token**.

### Roles

| Role | Example |
|---|---|
| Resource owner | the user |
| Client | the application asking for access |
| Authorization server | issues tokens after authenticating the user and obtaining consent |
| Resource server | the API that accepts the tokens |

| Client type | Can keep a secret? | Examples |
|---|---|---|
| Confidential | yes | server-side web app, backend service |
| Public | no | single-page app, mobile or desktop app, CLI |

A secret compiled into an app can be extracted, so it is not a secret.

---

## 2. Vocabulary

| Term | Meaning |
|---|---|
| Authorization grant | what the client exchanges for a token |
| Access token | credential presented to the resource server |
| Refresh token | credential for getting new access tokens |
| Scope | a limit on what the token may be used for |
| Redirect URI | where the authorization response is sent |
| Consent | the user approving the requested access |
| Audience | the resource server a token is meant for |

**A scope is not a permission check.** `orders:read` says the token may be
used for reading orders. Whether *this user* may read *this order* is still
[authorization](AUTHORIZATION.md) in your service.

The access token's format is the authorization server's business: opaque
or JWT. **Clients should treat it as opaque.**

---

## 3. Authorization code flow with PKCE

This is the flow for anything with a user present.

```text
1. client creates: code_verifier (random), state, and
   code_challenge = BASE64URL(SHA256(code_verifier))

2. browser → authorization server
   GET /authorize?response_type=code&client_id=...&redirect_uri=...
       &scope=orders:read&state=...&code_challenge=...&code_challenge_method=S256

3. the user authenticates THERE (the client never sees the password)
   and consents

4. authorization server → browser → client's redirect URI
   ?code=SHORT_LIVED_SINGLE_USE&state=...&iss=...

5. client checks state (and iss), then calls the token endpoint directly
   POST /token  grant_type=authorization_code&code=...&redirect_uri=...
       &code_verifier=...        (+ client authentication if confidential)

6. server checks SHA256(code_verifier) == code_challenge and that the
   code is unused → returns access token (and refresh/ID token)
```

### Why each piece exists

| Piece | Attack it stops |
|---|---|
| A code instead of a token in the redirect | tokens leaking through browser history, logs and referrers |
| Single-use, short-lived code | replay |
| **PKCE** | an intercepted or injected code is useless without the verifier |
| `state` bound to the user's session | cross-site request forgery on the callback (PKCE also gives CSRF protection when the server enforces it) |
| **Exact** redirect URI matching | codes sent to an attacker's URL |
| `iss` in the response (RFC 9207) | mix-up attacks when a client uses several authorization servers |

The [`pkce`](pkce) package implements the S256 method and checks the
published RFC 7636 test pair.

### RFC 9700 essentials

| Topic | Requirement |
|---|---|
| PKCE | public clients **must** use it; recommended for confidential clients; authorization servers must support it and prevent downgrade |
| Redirect URIs | exact string matching (the port may vary only for native-app localhost redirects) |
| Implicit grant | should not be used; use the code flow |
| Resource owner password grant | **must not** be used |
| Public-client refresh tokens | **must** be sender-constrained or rotated |
| Access tokens | sender-constraining (mTLS or DPoP) is recommended |

Also restrict each access token to the **audience** and scopes it needs.

### Native and single-page apps

Native apps use the system browser, not an embedded web view, which could
read the password. Browser apps can run the code flow with PKCE, or use a
[backend for frontend](AUTHENTICATION.md#where-a-browser-app-keeps-tokens)
that keeps tokens off the browser.

---

## 4. Other grant types

### Client credentials: machine to machine

No user. The client authenticates as itself.

```bash
curl -X POST https://auth.example.com/oauth/token \
  -u "$CLIENT_ID:$CLIENT_SECRET" \
  -d grant_type=client_credentials -d scope=inventory:read
```

Prefer asymmetric client authentication (`private_key_jwt` or mTLS) or
workload identity federation over a long-lived shared secret. Cache the
token until near expiry instead of requesting one per call.

### Device authorization (RFC 8628)

For TVs and CLIs without a convenient browser: the device shows a code and
URL, the user approves on another device, and the device polls the token
endpoint. Phishers abuse this by sending *their* code to a victim, so show
clearly what is being approved and use short lifetimes. Do not offer it
where the normal browser flow works.

### Refresh

`grant_type=refresh_token` exchanges a refresh token for new tokens. See
[rotation](AUTHENTICATION.md#access-and-refresh-tokens).

### Token exchange (RFC 8693)

A service swaps an incoming token for a new one with a narrower audience
and scope to call the next service. See
[token propagation](MICROSERVICES.md#6-carrying-the-user-through-service-calls).

| Situation | Use |
|---|---|
| User in a web, mobile or single-page app | authorization code + PKCE |
| Service acting as itself | client credentials or workload identity |
| Input-constrained device | device authorization |
| Service calling another on a user's behalf | token exchange |
| Anything, using a password grant or implicit flow | migrate away |

---

## 5. OpenID Connect

OAuth says “this token may call that API”. It does **not** say who the user
is to the client. Using an access token as proof of login is unsafe, since
it may have been issued to a different application.

OIDC adds the **ID token**, a JWT **for the client** describing the
authentication. Request it with the `openid` scope.

| | ID token | Access token |
|---|---|---|
| Audience | the client | the resource server |
| Meaning | who authenticated, when and how | what may be called |
| Send to APIs? | **no** | yes |

### ID token claims and checks

| Claim | Check |
|---|---|
| `iss` | equals the expected provider |
| `aud` | contains your client ID (check `azp` when there are several audiences) |
| `exp`, `iat` | current |
| `nonce` | equals the value you sent, which blocks replay |
| `sub` | stable identifier **within that issuer** |
| `auth_time`, `acr`, `amr` | when and how strongly the user authenticated |

Plus signature verification with the provider's published keys.

**Identify users by the pair (`iss`, `sub`)**, never by e-mail alone.
E-mail addresses can change, be reassigned or be unverified. Linking
accounts automatically by e-mail is a well-known takeover path.

Other pieces: the **UserInfo** endpoint for profile claims, **discovery** at
`/.well-known/openid-configuration` for endpoints and the JWKS URL, and
several logout mechanisms. Logging out of your app does not necessarily
end the provider session, and the reverse.

---

## 6. Sender-constrained tokens

A stolen bearer token works for anyone. Sender-constraining ties it to a
key.

| | Mutual TLS (RFC 8705) | DPoP (RFC 9449) |
|---|---|---|
| Binding | to the client certificate | to a key the client holds |
| Proof | the TLS handshake | a signed JWT per request covering method, URL, time and a unique ID |
| Fits | backend clients | public clients, including browsers and mobile |
| Difficulty | certificates through proxies | per-request signing and replay tracking |

With DPoP the resource server checks the proof signature, that the key
matches the one bound in the token, the method and URL, the freshness and
the access-token hash, and rejects replayed proof IDs. It does not stop
malicious script that can use the key while running in the page.

---

## 7. Resource server duties

For every request:

1. Take the token from the `Authorization` header, over TLS.
2. Validate it: [JWT checks](AUTHENTICATION.md#verification-checklist), or
   introspection (RFC 7662) for opaque tokens.
3. Check **audience**: was this token meant for this API?
4. Check scopes for the operation.
5. Check sender-constraint if used.
6. **Authorize the specific object** against the subject and tenant.
7. Reply `401` for missing or invalid credentials and `403` for
   insufficient rights (sometimes `404` to avoid revealing existence).

---

## 8. Common mistakes

| Mistake | Consequence |
|---|---|
| Wildcard or prefix redirect URI matching | authorization codes stolen |
| An open redirect on the client's allowed host | the code is forwarded to an attacker |
| No `state` or PKCE | login CSRF and code injection |
| Using the ID token to call APIs | wrong audience accepted by a lax API |
| API accepting any token from the issuer | a token for another app works here |
| Account matching by e-mail | account takeover |
| Client secret in a mobile or browser app | the “secret” is public |
| Overbroad scopes, long lifetimes | large blast radius after theft |
| Tokens in URLs or logs | leaked credentials |
| Skipping signature checks because “it came over HTTPS” | acceptable only in narrow back-channel cases a library handles; verify |

### Build or buy

Running an authorization server means owning protocol edge cases, key
management, MFA, recovery, abuse defence and audits. Use a mature product
or service and a maintained client library. In Go, `golang.org/x/oauth2`
handles client flows (including PKCE helpers), and an OIDC library such as
`github.com/coreos/go-oidc` verifies ID tokens.

---

## Check your understanding

1. An attacker intercepts the authorization code. Why can they not redeem
   it?
2. Why is “the user presented a valid access token” not proof of login?
3. What goes wrong if an API does not check `aud`?
4. Which grant should a nightly batch job use, and how should it
   authenticate?
5. Why identify a user by `iss` and `sub` instead of e-mail?

## Further reading

- [RFC 6749: OAuth 2.0](https://www.rfc-editor.org/rfc/rfc6749) and [RFC 7636: PKCE](https://www.rfc-editor.org/rfc/rfc7636)
- [RFC 9700: OAuth 2.0 security best current practice](https://www.rfc-editor.org/rfc/rfc9700)
- [RFC 8628: device grant](https://www.rfc-editor.org/rfc/rfc8628), [RFC 8693: token exchange](https://www.rfc-editor.org/rfc/rfc8693), [RFC 9449: DPoP](https://www.rfc-editor.org/rfc/rfc9449), [RFC 9207: issuer identification](https://www.rfc-editor.org/rfc/rfc9207)
- [OpenID Connect Core](https://openid.net/specs/openid-connect-core-1_0.html)
