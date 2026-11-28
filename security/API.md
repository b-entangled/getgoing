# API security: how APIs are broken and how to defend them

This guide follows the **OWASP API Security Top 10 (2023)**, which was
still the latest edition when checked in November 2026, then covers the
cross-cutting defences. Protocol background is in
[web services](../webservices/README.md).

---

## 1. The top ten

| ID | Risk | In one line | Main defence |
|---|---|---|---|
| API1 | Broken Object Level Authorization | change the ID, read someone else's data | authorize every object access |
| API2 | Broken Authentication | weak login, token or reset handling | [standard authentication](AUTHENTICATION.md), rate limits |
| API3 | Broken Object Property Level Authorization | responses expose, or requests set, fields they should not | explicit input and output schemas |
| API4 | Unrestricted Resource Consumption | requests cost more than you bound | limits on size, rate, time, cost |
| API5 | Broken Function Level Authorization | a normal user calls an admin function | default deny per operation |
| API6 | Unrestricted Access to Sensitive Business Flows | automation abuses a legitimate flow, such as buying all stock | flow-level limits and abuse detection |
| API7 | Server Side Request Forgery | the server fetches an attacker's URL | allow lists and egress control |
| API8 | Security Misconfiguration | debug endpoints, permissive CORS, verbose errors | hardened defaults, checked in CI |
| API9 | Improper Inventory Management | forgotten versions and test hosts | an inventory, owners, retirement |
| API10 | Unsafe Consumption of APIs | trusting data from third-party APIs | treat it as untrusted input |

---

## 2. Authorization failures (API1, API3, API5)

```http
GET /v1/invoices/1002        → 200, but invoice 1002 belongs to another tenant   (API1)
PATCH /v1/me  {"role":"admin"} → role updated                                    (API3, mass assignment)
GET /v1/users/7              → response includes password_hash                   (API3, exposure)
DELETE /v1/admin/users/7     → works for a normal user                           (API5)
```

Never bind a request directly onto a database model. Decode into a type
that contains **only the fields the caller may set**, and build responses
from an explicit output type.

```go
// Only these fields can be changed by the user. There is no Role field
// for a request to reach.
type updateProfileRequest struct {
	DisplayName string `json:"display_name"`
	Timezone    string `json:"timezone"`
}

func decodeJSON[T any](w http.ResponseWriter, r *http.Request) (T, error) {
	var v T
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10) // bound the size
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields() // reject, rather than ignore, extras
	if err := dec.Decode(&v); err != nil {
		return v, err
	}
	if err := dec.Decode(new(struct{})); err != io.EOF {
		return v, errors.New("unexpected data after JSON value")
	}
	return v, nil
}
```

Note that `encoding/json` (v1 behaviour) matches field names
case-insensitively and accepts duplicate keys with the last one winning. If
another component parses the same body differently, that gap can be
exploited. Validate once and pass the parsed value on.

See [authorization](AUTHORIZATION.md) for models and test matrices.

---

## 3. Input validation and injection

**Validate** type, length, range, format and allowed values at the
boundary, preferring allow lists. Validation reduces risk but does **not**
replace safe APIs for each interpreter.

| Injection | Safe practice |
|---|---|
| SQL | parameterized queries ([database security](DATABASE.md#3-sql-injection)) |
| OS command | avoid the shell; pass argument arrays; beware arguments starting with `-` |
| NoSQL | do not accept raw operator objects from clients |
| LDAP / XPath | library escaping or parameterization |
| Cross-site scripting | context-aware output encoding (`html/template`), CSP as a second layer |
| Path traversal | `os.Root` or `os.OpenInRoot` (Go 1.24+), or generate server-side names |
| Template injection | never compile user input as a template |
| Header / log injection | reject control characters |
| Unsafe deserialization | do not deserialize untrusted data into arbitrary types |
| Prompt injection (LLM features) | treat model output and retrieved text as untrusted; limit tool permissions |

```go
// exec without a shell: the value is one argument, not shell syntax.
// "--" stops a value such as "-rf" being read as an option, for
// programs that honour it.
cmd := exec.CommandContext(ctx, "file", "--brief", "--", userPath)
```

---

## 4. Resource limits (API4, API6)

| Limit | Example |
|---|---|
| Request body, headers | `MaxBytesReader`, server `MaxHeaderBytes` |
| Time | read-header, read, write and idle timeouts; context deadlines downstream |
| Pagination | maximum page size; no unbounded lists |
| Complexity | GraphQL depth and cost limits; bound filters and regexes |
| Decompression | cap the **expanded** size |
| Concurrency | in-flight limit per client and globally |
| Rate | per user, key, tenant, and for expensive operations |
| Spend | quotas on costly side effects: SMS, e-mail, LLM calls |

```go
srv := &http.Server{
	ReadHeaderTimeout: 5 * time.Second,
	ReadTimeout:       15 * time.Second,
	WriteTimeout:      30 * time.Second, // streaming endpoints need their own handling
	IdleTimeout:       60 * time.Second,
	MaxHeaderBytes:    64 << 10,
}
```

Return `429` with `Retry-After`. Rate-limit keys matter: per IP alone
punishes shared networks and is evaded with many addresses; combine
identity, IP and behaviour. See [rate limiters](../sdesign/ratelimit).

For **business flows** (API6) a technically valid request is the problem:
limit per customer, require stronger verification for high-value actions,
watch for automation patterns, and design the flow so abuse is
unprofitable.

---

## 5. Server-side request forgery (SSRF, API7)

Features that fetch URLs (webhooks, imports, previews) let an attacker aim
your server at internal services or cloud metadata
(`169.254.169.254`).

Block lists on URL strings fail against redirects, alternative IP
spellings, IPv6 forms and **DNS rebinding** (a name that resolves to a
public address during the check and a private one during the fetch).

Defence, in order of strength:

1. **Allow list** the destinations you need.
2. Put the fetcher in an isolated network with **egress rules** that cannot
   reach internal or metadata addresses.
3. If arbitrary public URLs are required, check the **resolved IP at
   connection time**, and check every redirect:

```go
dialer := &net.Dialer{
	Timeout: 5 * time.Second,
	// Control runs after DNS resolution, with the address about to be
	// dialled, so a rebinding answer cannot slip past an earlier check.
	Control: func(network, address string, _ syscall.RawConn) error {
		ap, err := netip.ParseAddrPort(address)
		if err != nil {
			return err
		}
		ip := ap.Addr().Unmap()
		if !ip.IsGlobalUnicast() || ip.IsPrivate() {
			return fmt.Errorf("blocked address %s", ip)
		}
		return nil
	},
}
```

This is **not complete**: `IsGlobalUnicast` and `IsPrivate` do not cover
every special-purpose range (carrier-grade NAT `100.64.0.0/10`, for
example, and IPv6 transition ranges that embed IPv4 addresses). Maintain an
explicit deny list of such ranges, disable proxies from the environment for
this client, restrict schemes and ports, limit response size and time, do
not return raw responses to the user, and keep the network control as the
real boundary. Require session-oriented cloud metadata access (such as
IMDSv2 on AWS).

---

## 6. Browser-facing APIs: CORS, CSRF and headers

**CORS relaxes** the browser's same-origin policy so listed origins may read
responses. It is not authentication and does not affect non-browser
clients.

| Mistake | Result |
|---|---|
| Reflecting any `Origin` with credentials allowed | any website can read your users' data |
| Allowing `null` origin | sandboxed pages gain access |
| Sloppy suffix matching (`evil-example.com`) | attacker origin accepted |

Allow exact origins, send `Vary: Origin` when the response depends on it,
and allow credentials only when needed. (Browsers refuse the combination of
`Access-Control-Allow-Origin: *` with credentials.)

**CSRF** applies when the browser attaches credentials automatically:
cookies, and also HTTP auth or client certificates. See
[CSRF defences](AUTHENTICATION.md#csrf). An API that accepts only a token
the application adds explicitly in a header is not exposed to classic CSRF.

| Header | Purpose |
|---|---|
| `Strict-Transport-Security` | require HTTPS |
| `Content-Security-Policy` | restrict what a page may load and execute |
| `X-Content-Type-Options: nosniff` | stop content-type guessing |
| `Cache-Control: no-store` | keep sensitive responses out of caches |
| `Content-Security-Policy: frame-ancestors 'none'` | prevent framing |

---

## 7. REST, GraphQL, gRPC and WebSocket

| Style | Specific concerns |
|---|---|
| REST | object IDs in paths; method confusion; cache keys |
| GraphQL | authorize **per field and object** in resolvers; limit depth, cost, aliases and batching, which can bypass per-request rate limits; consider restricting introspection and using persisted queries |
| gRPC | authenticate and authorize in interceptors **and** check objects in handlers; set message size and deadline limits; protect reflection |
| WebSocket | authenticate at connection, **check `Origin`** (cross-site WebSocket hijacking), authorize each message or subscription, expire and re-check long-lived connections, bound message size and rate |
| Webhooks | see below |

---

## 8. Webhooks and signed requests

A webhook receiver is a public endpoint. Verify before doing anything:

1. Read the **raw bytes** with a size limit.
2. Verify the signature in constant time over exactly those bytes (plus
   timestamp and ID, as the provider defines).
3. Reject timestamps outside a small window.
4. Reject message IDs already processed. This stops replay **inside** the
   window and handles legitimate redelivery.
5. Acknowledge quickly and process asynchronously and idempotently.
6. For important events, confirm state with the provider's API.

The [`webhook`](webhook) package implements steps 2 and 3. As a **sender**,
protect against SSRF (customers choose the URL), sign every delivery, and
support secret rotation.

---

## 9. Errors, logging, inventory and dependencies

- Return stable error codes; keep stack traces, SQL and internal hosts out
  of responses.
- Use the same response for “not found” and “not yours” where existence is
  sensitive.
- Log decisions without secrets; redact `Authorization`, cookies and
  tokens.
- **Inventory** (API9): every host, version, environment and data flow,
  with an owner. Retire old versions. Non-production systems with real data
  need production controls.
- **Consuming APIs** (API10): verify TLS, set timeouts and size limits,
  validate responses, do not follow redirects blindly, and treat their data
  like user input.

---

## 10. Testing

| Method | Finds |
|---|---|
| Authorization matrix tests in CI | API1, API3, API5 regressions |
| Schema-based tests from OpenAPI or protobuf | undocumented fields and unhandled input |
| Fuzzing parsers (`go test -fuzz`) | crashes and edge cases |
| Static analysis and `govulncheck` | known-bad patterns and vulnerable dependencies |
| Dynamic scanning | common misconfiguration |
| Manual testing and threat modeling | logic and business-flow flaws that scanners miss |

Test only systems you own or have written permission to test.

## Release checklist

- Every operation: authentication requirement stated; default deny.
- Every object access: owner and tenant checked.
- Explicit request and response types.
- Parameterized queries; no shell with user input.
- Size, time, page, rate and cost limits.
- Outbound fetches restricted.
- CORS exact; CSRF handled for cookie authentication.
- Secrets out of URLs and logs.
- Old endpoints and debug routes removed or protected.

## Further reading

- [OWASP API Security Top 10](https://api-security.owasp.org/)
- [OWASP SSRF prevention](https://cheatsheetseries.owasp.org/cheatsheets/Server_Side_Request_Forgery_Prevention_Cheat_Sheet.html), [input validation](https://cheatsheetseries.owasp.org/cheatsheets/Input_Validation_Cheat_Sheet.html) and [REST security](https://cheatsheetseries.owasp.org/cheatsheets/REST_Security_Cheat_Sheet.html)
- [RFC 9457: problem details for HTTP APIs](https://www.rfc-editor.org/rfc/rfc9457)
- [Go: `os.Root`](https://pkg.go.dev/os#Root) and [fuzzing](https://go.dev/doc/security/fuzz/)
