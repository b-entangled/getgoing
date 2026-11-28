# Authorization: ACL, RBAC, ABAC, ReBAC and multi-tenancy

Authorization answers: **may this subject perform this action on this
resource in this context?** Broken access control is first in the OWASP
Top 10:2025, and broken object-level authorization is first in the API
Security Top 10.

---

## 1. Anatomy of a decision

```text
subject   who (user or service), with roles, groups, attributes
action    read, update, refund, delete
resource  which object: type, ID, owner, tenant, state
context   time, network, device, authentication strength, risk
          ↓
policy → allow or deny, with a reason
```

| Component (XACML terms, widely used) | Role |
|---|---|
| PEP, enforcement point | intercepts the request and enforces the answer |
| PDP, decision point | evaluates policy |
| PIP, information point | supplies attributes |
| PAP, administration point | manages policy |

---

## 2. Levels of check

You usually need **all** of these:

| Level | Question | Failure name |
|---|---|---|
| Function / endpoint | may this role call `DELETE /users`? | broken function-level authorization |
| Object | may they delete **user 42**? | broken object-level authorization (BOLA, also called IDOR) |
| Property | may they see or set the `role` field? | broken object property level authorization (data exposure, mass assignment) |
| Tenant | is user 42 in their organization? | cross-tenant access |

A gateway can do the first. Only code that knows the object can do the
rest.

```go
// Vulnerable: any authenticated user can read any invoice by ID.
row := db.QueryRowContext(ctx,
	`SELECT id, amount FROM invoices WHERE id = $1`, invoiceID)

// Fixed: the tenant comes from the verified identity, never the request.
row = db.QueryRowContext(ctx,
	`SELECT id, amount FROM invoices WHERE id = $1 AND tenant_id = $2`,
	invoiceID, principal.TenantID)
```

Random, unguessable IDs make enumeration harder but are **not**
authorization: IDs leak through logs, links and referrers.

---

## 3. Access control models

### ACL: access control lists

Each object lists who may do what.

```text
document:42  →  alice: read, write;  bob: read;  group:legal: read
```

Simple and precise for individual sharing. It becomes hard to answer “what
can Alice access?” and to remove her everywhere.

### DAC and MAC

**Discretionary** access control lets owners grant access (file
permissions, document sharing). **Mandatory** access control enforces
central policy that owners cannot override (SELinux, classification
labels).

### RBAC: role-based access control

Permissions go to **roles**; roles go to **users**.

```text
user ──assigned──▶ role ──grants──▶ permission (action on resource type)
alice → editor → document:update
```

| RBAC variant | Adds |
|---|---|
| Hierarchical | roles inherit others (`admin` ⊇ `editor` ⊇ `viewer`) |
| Constrained | separation of duties: e.g. nobody holds both *request payment* and *approve payment* |

- **Static** separation of duties limits which roles can be *assigned*
  together; **dynamic** limits which can be *active* at once.
- **Scope the assignment**: “editor **of project 7**”, not “editor”.
- Check **permissions** in code (`can(user, "invoice:refund")`), not role
  names (`if user.Role == "admin"`), so roles can change without code
  changes.

Strengths: understandable, auditable, easy to review. Weakness: **role
explosion**, when rules depend on attributes such as
`editor_eu_finance_daytime`.

A typical schema:

```sql
CREATE TABLE roles (id bigint PRIMARY KEY, tenant_id bigint NOT NULL, name text NOT NULL,
                    UNIQUE (tenant_id, name));
CREATE TABLE role_permissions (role_id bigint REFERENCES roles(id), permission text NOT NULL,
                               PRIMARY KEY (role_id, permission));
CREATE TABLE role_assignments (user_id bigint NOT NULL, role_id bigint REFERENCES roles(id),
                               scope_type text NOT NULL, scope_id bigint NOT NULL,
                               expires_at timestamptz,
                               PRIMARY KEY (user_id, role_id, scope_type, scope_id));
```

### ABAC: attribute-based access control

Policy is a predicate over attributes of subject, resource, action and
context ([NIST SP 800-162](https://csrc.nist.gov/pubs/sp/800/162/upd2/final)).

```text
allow if subject.department == resource.department
     and resource.classification <= subject.clearance
     and context.time within business hours
     and context.mfa == true
```

Strengths: expressive, avoids role explosion, uses context. Weaknesses:
harder to audit (“who can access X?” means evaluating policy), depends on
**accurate, trustworthy attributes**, and policies interact in surprising
ways.

Decide what happens when an attribute is **missing**: it should not
accidentally satisfy a condition. (In the example above, an unset
department on both sides must not compare as equal.)

### ReBAC: relationship-based access control

Access follows a graph of relationships, popularized by Google's
[Zanzibar](https://research.google/pubs/zanzibar-googles-consistent-global-authorization-system/).

```text
folder:finance#viewer@group:finance#member
document:budget#parent@folder:finance
group:finance#member@user:alice
rule: a document's viewers include viewers of its parent folder
check(user:alice, view, document:budget) → allowed
```

Natural for sharing, nesting and teams. Open-source implementations include
SpiceDB and OpenFGA. Watch **consistency**: after removing access and then
adding sensitive content, a stale check must not use the old graph. Zanzibar
addresses this “new enemy” problem with consistency tokens.

### PBAC and capability tokens

**Policy-based** access control usually means externalized rules (which may
express RBAC, ABAC or both) in a policy language. A **capability** is an
unforgeable token that itself grants a specific right, such as a signed,
expiring download URL; whoever holds it can use it, so keep it narrow and
short-lived.

---

## 4. Choosing

| If access depends on | Consider |
|---|---|
| a few stable job functions | RBAC |
| ownership, status, department, time, risk | RBAC plus ABAC conditions |
| sharing, folders, teams, nested orgs | ReBAC |
| individual ad-hoc grants on few objects | ACL |
| temporary delegated access to one thing | capability |

Most real systems are **hybrids**: roles for coarse capability, attributes
to narrow it, relationships for sharing.

### The example engine

[`authz`](authz) combines them, and shows the evaluation order:

```text
no subject?           → deny
tenant mismatch?      → deny      (no policy can override this)
any deny rule match?  → deny      (deny overrides allow)
any role permission whose condition holds? → allow
otherwise             → deny      (default deny)
```

```go
engine, err := authz.New(
	[]authz.Role{
		{Name: "viewer", Permissions: []authz.Permission{{Action: "read", Type: "doc"}}},
		{Name: "author", Inherits: []string{"viewer"}, Permissions: []authz.Permission{
			{Action: "update", Type: "doc", When: authz.IsOwner},
		}},
	},
	[]authz.DenyRule{{Name: "locked-is-read-only", Applies: func(r authz.Request) bool {
		return r.Resource.Locked && r.Action != "read"
	}}},
)
```

---

## 5. Policy as code

Moving rules out of application code allows review, testing and
consistent reuse. Examples: **Open Policy Agent** (Rego), **Cedar**,
Casbin.

An illustrative Cedar policy:

```text
permit (principal in Role::"editor", action == Action::"update", resource)
when { resource.owner == principal && !resource.locked };

forbid (principal, action, resource)
when { resource.tenant != principal.tenant };
```

In Cedar, a matching `forbid` overrides any `permit`, and nothing permitted
means deny.

| Decision point placement | Latency | Consistency |
|---|---|---|
| Library in the service | lowest | policy and data must be distributed |
| Sidecar or local agent | low | bundles propagate with delay |
| Central service | network hop | one place; it becomes a critical dependency |

Version policies, test allow **and deny** cases, log decisions with the
policy version, and decide the failure behaviour in advance (normally deny).

---

## 6. Multi-tenancy

| Isolation | How | Trade-off |
|---|---|---|
| Database per tenant | separate databases or clusters | strongest and simplest to reason about; higher cost and operations |
| Schema per tenant | one database, separate schemas | middle ground; migrations multiply |
| Shared tables with `tenant_id` | every row tagged | cheapest; one missing filter leaks data |

For shared tables:

1. Derive the tenant from **verified identity**, never from a request
   parameter or header the client can set.
2. Enforce in the data layer as well, for example with
   [row-level security](DATABASE.md#5-row-level-security).
3. Include `tenant_id` in unique constraints and foreign keys so references
   cannot cross tenants.
4. Include the tenant in **cache keys**, search filters, queue messages,
   object-storage paths and export jobs.
5. Test with two tenants: every endpoint must refuse the other's IDs.

---

## 7. Delegation, impersonation and the confused deputy

A **confused deputy** has more authority than its caller and is tricked
into using it for them. Example: a report service with read access to
everything generates a report for any ID it is given.

Defences: carry the **end user's identity** to the point of decision, and
authorize both *may this service call me* and *may this user do this*.
Intersect their rights; do not use the union.

For support staff acting as a user, record **both** identities, require a
reason, limit time and scope, show the user, and audit.

---

## 8. Lifecycle

| Concern | Practice |
|---|---|
| Granting | request, approval, expiry date |
| Reviewing | periodic access reviews; remove unused rights |
| Leaving | deprovision automatically (SCIM can synchronize users and groups) |
| Elevation | just-in-time, time-boxed admin access |
| Break glass | emergency access that is loud, logged and reviewed |
| Caching decisions | bounded TTL; know how long a revocation takes to apply |

Roles inside a long-lived token stay valid until it expires. For fast
revocation, look rights up at decision time or keep lifetimes short.

---

## 9. Testing authorization

Build a **matrix** and test every cell, especially the denials:

| | own doc | colleague's doc | other tenant's doc |
|---|---|---|---|
| anonymous | deny | deny | deny |
| viewer | allow read | allow read | deny |
| author | allow update | deny update | deny |
| admin | allow | allow | deny |

Also test: new endpoints are denied by default, list and search results are
filtered (not only single reads), bulk and export operations check each
item, nested routes verify that the child belongs to the parent, and
background jobs apply the same rules.

---

## Check your understanding

1. A gateway verifies that the caller has the `user` role. Why can they
   still read someone else's order?
2. Your RBAC has 400 roles. What is that a sign of?
3. In ABAC, why is a missing attribute dangerous?
4. A service with admin database rights serves user requests. What is the
   risk, and how do you limit it?
5. Which results must be filtered besides `GET /things/{id}`?

## Further reading

- [OWASP Authorization cheat sheet](https://cheatsheetseries.owasp.org/cheatsheets/Authorization_Cheat_Sheet.html)
- [NIST RBAC](https://csrc.nist.gov/projects/role-based-access-control) and [SP 800-162: ABAC](https://csrc.nist.gov/pubs/sp/800/162/upd2/final)
- [Zanzibar](https://research.google/pubs/zanzibar-googles-consistent-global-authorization-system/)
- [Open Policy Agent](https://www.openpolicyagent.org/docs/) and [Cedar](https://docs.cedarpolicy.com/)
