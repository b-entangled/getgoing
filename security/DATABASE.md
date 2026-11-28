# Database security

The database usually holds the asset an attacker wants. This guide layers
the controls: network, authentication, privileges, safe queries,
row-level security, encryption, auditing and recovery. Examples use
PostgreSQL; for engine behaviour see
[database internals](../database/README.md) and
[transactions](../concepts/TRANSACTIONS.md).

> **Tested.** The privilege setup in section 2 and the row-level security
> policy in section 5, including the owner and superuser bypasses, were run
> against PostgreSQL 16 in November 2026. Other statements and settings,
> including PostgreSQL 19 behaviour, come from documentation.

---

## 1. Network and authentication

1. **Do not expose the database to the internet.** Use private networks,
   firewall or security-group rules and, for people, a bastion, VPN or
   identity-aware proxy.
2. Listen only on needed interfaces.
3. Require TLS, and make the **client verify the server**.

| libpq `sslmode` | Encrypts | Verifies server certificate | Verifies host name |
|---|---|---|---|
| `disable` | no | no | no |
| `prefer` (default) | if offered | no | no |
| `require` | yes | not by itself | no |
| `verify-ca` | yes | yes | no |
| `verify-full` | yes | yes | **yes** |

`require` encrypts but does not stop an active man in the middle. Use
`verify-full`. (If a root certificate file is present, `require` behaves
like `verify-ca`, but do not rely on that.) Go drivers have their own
settings: check what each mode actually verifies. On the server, use
`hostssl` entries in `pg_hba.conf` so non-TLS connections are refused.

### Authentication methods

| PostgreSQL method | Guidance (checked against PostgreSQL 19 documentation) |
|---|---|
| `scram-sha-256` | the strongest built-in password method |
| `md5` | deprecated since 18 and to be removed; 19 warns after successful MD5 authentication |
| `password` | sends the password in clear text; avoid |
| `trust` | no authentication; never for networked access |
| `cert` | client certificate |
| `oauth`, GSSAPI, LDAP and others | integrate with central identity |

PostgreSQL 19 also removed RADIUS authentication. `pg_hba.conf` is matched
in order and the **first** matching line wins, so put specific rules before
broad ones and review the whole file.

Prefer short-lived credentials (cloud IAM database authentication or
secrets-manager issued users) over a password that lives forever in
configuration.

---

## 2. Least privilege

Separate who **owns** the schema from who **uses** it.

```sql
-- owns objects and runs migrations; not used by the running application
CREATE ROLE app_owner NOLOGIN;

-- group roles hold privileges
CREATE ROLE orders_rw NOLOGIN;
GRANT USAGE ON SCHEMA orders TO orders_rw;
GRANT SELECT, INSERT, UPDATE ON orders.orders, orders.order_items TO orders_rw;

-- new tables created later by app_owner get the same grants
ALTER DEFAULT PRIVILEGES FOR ROLE app_owner IN SCHEMA orders
    GRANT SELECT, INSERT, UPDATE ON TABLES TO orders_rw;

-- a login for the service; set the password through a secure channel
CREATE ROLE orders_service LOGIN IN ROLE orders_rw;

REVOKE CREATE ON SCHEMA public FROM PUBLIC;
```

| Rule | Reason |
|---|---|
| The application is not a superuser and not the table owner | injection or a bug cannot drop or reconfigure things |
| One login per service | audit, revoke and limit separately |
| Separate migration, read-only, analytics and admin roles | smaller blast radius |
| No shared human accounts | accountability |
| Time-limited, approved admin access | less standing privilege |

Set per-role guards such as `statement_timeout`, `lock_timeout`,
`idle_in_transaction_session_timeout` and a connection limit. They are
availability protections, not security boundaries: a session can often
change its own settings.

Be careful with `SECURITY DEFINER` functions, which run with the owner's
rights. Set a safe `search_path` on them and revoke the default `EXECUTE`
grant to `PUBLIC`.

---

## 3. SQL injection

Injection happens when data is parsed as SQL.

```go
// VULNERABLE: name = "x' OR '1'='1" changes the query's meaning.
q := "SELECT id FROM users WHERE name = '" + name + "'"
rows, err := db.QueryContext(ctx, q)

// Safe: the value travels separately from the SQL text.
rows, err = db.QueryContext(ctx, `SELECT id FROM users WHERE name = $1`, name)
```

Placeholders work for **values**, not identifiers or keywords. For dynamic
sorting, map input to a fixed set:

```go
var sortColumns = map[string]string{"newest": "created_at DESC", "name": "name ASC"}

order, ok := sortColumns[r.URL.Query().Get("sort")]
if !ok {
	return errBadRequest
}
rows, err := db.QueryContext(ctx,
	`SELECT id, name FROM users WHERE tenant_id = $1 ORDER BY `+order+` LIMIT 50`,
	tenantID)
```

| Trap | Note |
|---|---|
| ORMs | safe by default for values; raw fragments and some builder methods are not |
| Stored procedures | still injectable if they concatenate into dynamic SQL; use parameters or `format()` with `%I` and `%L` |
| `IN` lists | generate placeholders or pass an array |
| `LIKE` | parameterize, and escape `%` and `_` if the user should not use wildcards |
| Second-order injection | stored input later concatenated into SQL |
| Escaping by hand | fragile; use parameters |

A web application firewall can reduce noise but is not the fix.

---

## 4. Views and functions as narrow interfaces

Grant access to a **view** exposing only needed columns, or to functions
that perform one operation, instead of base tables. By default a view
checks base-table access with the **view owner's** rights; PostgreSQL 15+
offers `security_invoker` views that use the caller's. When a view is meant
to filter rows for security, also consider `security_barrier`, so
user-supplied functions cannot observe hidden rows.

---

## 5. Row-level security

Row-level security (RLS) makes the database filter rows, as a second line
of defence behind application checks.

```sql
ALTER TABLE invoices ENABLE ROW LEVEL SECURITY;
ALTER TABLE invoices FORCE ROW LEVEL SECURITY;  -- apply to the table owner too

CREATE POLICY tenant_isolation ON invoices
    USING      (tenant_id = nullif(current_setting('app.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = nullif(current_setting('app.tenant_id', true), '')::bigint);
```

`USING` filters rows that can be seen or targeted; `WITH CHECK` limits rows
that can be written. With no matching policy, RLS denies all rows. If the
setting is missing, the expression is null and nothing matches.

Set the tenant **per transaction**, so a pooled connection cannot carry it
to the next request:

```go
tx, err := db.BeginTx(ctx, nil)
if err != nil {
	return err
}
defer tx.Rollback()

// is_local = true: the value ends with this transaction.
if _, err := tx.ExecContext(ctx,
	`SELECT set_config('app.tenant_id', $1, true)`,
	strconv.FormatInt(principal.TenantID, 10)); err != nil {
	return err
}
// ... every query below uses tx, never db ...
return tx.Commit()
```

| RLS pitfall | Detail |
|---|---|
| Superusers and `BYPASSRLS` roles | skip policies; the application must be neither |
| Table owners | skip policies unless `FORCE ROW LEVEL SECURITY` |
| Application controls the setting | RLS here guards against **missing filters**, not against an attacker who can run arbitrary SQL and change the setting |
| Session-level `SET` with a pool | leaks context between requests |
| Several permissive policies | combine with OR; restrictive policies combine with AND |
| Referential integrity and unique constraints | bypass RLS and can reveal that a value exists |
| Performance | policy predicates need indexes; check query plans |

Test it: connect as the application role and try to read and write another
tenant's rows.

---

## 6. Encryption

| Layer | Protects against | Does **not** protect against |
|---|---|---|
| In transit (TLS) | network eavesdropping and tampering | anyone with database access |
| Disk or volume (at rest) | stolen disks, discarded media, raw snapshot theft where keys are separate | a running database, SQL injection, stolen database credentials |
| Transparent database encryption | similar, at the database file level | the same |
| Column or field encryption in the application | database readers, backups and many DBA-level attacks, if keys are outside the database | a compromised application that holds the keys |

“Encrypted at rest” does not mean an injected query returns ciphertext:
the database decrypts for anyone it lets in.

### Application-level field encryption

- Use AEAD with envelope encryption and keys in a KMS.
- Pass **associated data** that binds ciphertext to its place, such as
  tenant, table, column and row ID, so values cannot be swapped between
  rows.
- Store a key version for rotation.
- Know the cost: encrypted fields cannot be searched, sorted or indexed
  normally.

For equality search, a separate **blind index** (a keyed HMAC of the
normalized value, with a different key) can be used. It reveals which rows
share a value, and low-entropy values remain guessable by anyone holding
the key. Deterministic encryption has similar leakage.

Functions that encrypt **inside** the database (such as `pgcrypto`) need the
key sent to the server, where it can appear in memory or logs; weigh that
against your threat model.

### Passwords, tokens and minimization

User passwords are **hashed**, not encrypted
([password storage](AUTHENTICATION.md#2-passwords)). Store hashes of
session IDs, reset tokens and API keys. Best of all, **do not store** what
you do not need: tokenize or delegate payment cards, set retention periods,
and delete on schedule. Mask or synthesize data for non-production
environments.

---

## 7. Auditing and monitoring

Record authentication failures, privilege and role changes, schema changes,
administrative access, and reads of sensitive data where required
(`pgaudit` provides detailed audit logging for PostgreSQL).

- Ship logs off the database host to storage that administrators of the
  database cannot rewrite.
- Beware **sensitive data in logs**: statement logging can capture values,
  including passwords in `CREATE ROLE` or `ALTER ROLE`. Set passwords with
  `psql`'s `\password`, which sends a hash.
- Alert on unusual volume, off-hours bulk reads, new superusers, disabled
  logging and changes to `pg_hba.conf`.

---

## 8. Backups, replicas and copies

Every copy needs the same protection as the primary:

- encrypt backups, with keys stored separately;
- restrict who can read **and who can delete** them; keep immutable or
  offline copies against ransomware;
- **test restores**;
- include replicas, snapshots, exports, analytics warehouses, caches and
  developer dumps in the data inventory;
- remember that deletion requests and retention apply to copies too.

---

## 9. Patching and configuration

Run a supported major version with current minor releases. Review
extensions: some can read files or run code. Restrict `COPY ... PROGRAM` and
server-side file access to roles that truly need them (superusers and
specific predefined roles). Keep configuration in version control.

---

## 10. Other databases

| System | Watch for |
|---|---|
| Redis | never expose it; use ACL users and TLS; protected mode is not a substitute; restrict dangerous commands; its data and persistence files are sensitive |
| MongoDB | enable authentication and role-based access; bind to private addresses; reject client-supplied query operators |
| Elasticsearch / OpenSearch | require authentication and TLS; apply index and document permissions; filter by tenant on every search |
| Object storage | block public access by default; short-lived signed URLs; per-tenant paths with enforced policy |
| Warehouses | broad analyst access easily bypasses application authorization; apply column masking and row policies |
| Vector stores | embeddings and retrieved text can leak; filter by permission **at retrieval time** |

---

## Checklist

- Not publicly reachable; TLS with server name verification.
- SCRAM, certificates or short-lived identity; no shared or `trust` logins.
- Application role is not owner or superuser; one login per service.
- All values parameterized; identifiers from allow lists.
- Tenant isolation enforced in queries, and where useful by RLS, with
  negative tests.
- Secrets hashed; sensitive fields encrypted with managed keys.
- Audit logs shipped off-host, without secrets.
- Backups encrypted, deletion-protected and restore-tested.
- Patched, with extensions and privileges reviewed.

## Check your understanding

1. The disk is encrypted. What does an SQL injection return?
2. Why is `sslmode=require` not enough?
3. An RLS policy is in place, but the application connects as the table
   owner. What happens without `FORCE`?
4. Why must the tenant setting be transaction-local with a connection pool?
5. Why can placeholders not protect a user-chosen `ORDER BY` column?

## Further reading

- [PostgreSQL: client authentication](https://www.postgresql.org/docs/current/client-authentication.html), [row security](https://www.postgresql.org/docs/current/ddl-rowsecurity.html), [privileges](https://www.postgresql.org/docs/current/ddl-priv.html) and [libpq SSL](https://www.postgresql.org/docs/current/libpq-ssl.html)
- [PostgreSQL 19 release notes](https://www.postgresql.org/docs/19/release-19.html)
- [OWASP SQL injection prevention](https://cheatsheetseries.owasp.org/cheatsheets/SQL_Injection_Prevention_Cheat_Sheet.html) and [database security](https://cheatsheetseries.owasp.org/cheatsheets/Database_Security_Cheat_Sheet.html)
- [Go: avoiding SQL injection](https://go.dev/doc/database/sql-injection)
