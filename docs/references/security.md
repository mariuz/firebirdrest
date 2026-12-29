# Security and roles

FirebirdREST follows PostgREST's model: it authenticates requests, then leaves authorization to
the database.

## The authenticator user and roles

1. FirebirdREST logs in as one database user, the **authenticator**, which has *no privileges of
   its own*.
2. Each request runs in its own transaction under a **Firebird role**: the JWT's role claim, or
   `db-anon-role` for requests without a token.
3. The `GRANT`s on tables, views, procedures, functions and packages for that role decide what
   the request may do. A refused statement becomes `401` (anonymous) or `403` (authenticated).

```sql
CREATE USER authenticator PASSWORD 'a long random password';

CREATE ROLE web_anon;
CREATE ROLE web_user;

GRANT SELECT ON books TO ROLE web_anon;
GRANT ALL    ON books TO ROLE web_user;
GRANT EXECUTE ON PROCEDURE place_order TO ROLE web_user;

GRANT web_anon TO USER authenticator;
GRANT web_user TO USER authenticator;
```

!!! danger "Don't connect as SYSDBA or the database owner"
    In Firebird, `SYSDBA`, the database owner and users with the `RDB$ADMIN` role bypass every
    grant: every request would be able to read and change everything. Create a separate user.
    Note that the official Docker image makes `FIREBIRD_USER` the owner of the database it
    creates. FirebirdREST logs a warning at startup when it connects as any of these.

Firebird silently ignores a role that hasn't been granted to the connecting user and carries on
with no role. FirebirdREST checks `CURRENT_ROLE` when it opens a role's connection pool and
refuses requests for such roles with `403 FBRST300`.

Each role gets its own connection pool of `db-pool` connections, opened when the role is first
used.

## JSON Web Tokens

Send `Authorization: Bearer <token>`. The token is verified with the keys of `jwt-secret`,
`jwt-jwks-url`, or both:

| `jwt-secret` | Algorithms |
|---|---|
| a string (32+ characters recommended) | `HS256`, `HS384`, `HS512` |
| the same, base64 encoded, with `jwt-secret-is-base64 = true` | `HS256`, `HS384`, `HS512` |
| a PEM public key or certificate (`-----BEGIN PUBLIC KEY-----`, `-----BEGIN RSA PUBLIC KEY-----` or `-----BEGIN CERTIFICATE-----`); several blocks give several keys | RSA: `RS256/384/512`, `PS256/384/512`; ECDSA: `ES256/384/512`; Ed25519: `EdDSA` |
| a JWK (`{"kty": "RSA", ...}`) or a JWKS (`{"keys": [...]}`) as JSON | as for PEM, plus `HS*` for `"kty": "oct"` keys |
| `@/path/to/file`: any of the above, read from the file at startup | |

A key only verifies tokens of its own type: an RSA key never accepts an `HS256` token, so a
public key can't be misused as an HMAC secret. A JWK with `alg` accepts only that algorithm, and
JWKS entries with `"use": "enc"` are ignored. When the token names a key with `kid`, only keys
with that `kid` (or without one) are tried; otherwise every key of the right type is.

!!! note "Secret files"
    An `@file` HMAC secret is used byte for byte, including a trailing newline if the file has
    one. Write it with `printf '%s' "$SECRET" > file`, or use base64 and `jwt-secret-is-base64`.

### Audience, issuer and clock skew

- `jwt-aud` accepts only tokens issued for this API. With an identity provider it is the
  important one: without it, a token the provider issued for any of its other applications is
  accepted too (FirebirdREST warns when `jwt-jwks-url` is set without it).
- `jwt-iss` accepts only tokens from the listed issuers, exactly as they appear in the `iss`
  claim. Use it when the same keys can sign tokens for several tenants or realms, or as a second
  check next to `jwt-aud`. Several issuers are comma separated.
- `jwt-leeway` tolerates a small clock difference between the provider and this server, in
  seconds, when checking `exp`, `nbf` and `iat`. Leave it at 0 when the clocks are synchronized;
  a few seconds are enough otherwise.

### Keys from an identity provider

Identity providers such as Auth0, Keycloak, Okta, Azure AD or Google publish their signing keys
as a JWKS at a URL, and rotate them. Point `jwt-jwks-url` at it:

```ini
jwt-jwks-url = "https://example.eu.auth0.com/.well-known/jwks.json"
jwt-aud = "https://api.example.com"
jwt-iss = "https://example.eu.auth0.com/"
jwt-role-claim-key = "https://example.com/role"
```

FirebirdREST fetches the URL at startup and every `jwt-jwks-refresh` seconds (default 3600).
A token whose `kid` isn't known yet triggers an extra fetch, at most once every 30 seconds, so a
newly rotated key works right away. If a fetch fails the previous keys stay in use; if the
first fetch fails, FirebirdREST starts anyway (anonymous requests keep working) and retries every
30 seconds. A key that disappears from the JWKS stops working as soon as the change is fetched.

### Validation cache

Checking an RSA or ECDSA signature costs far more than the rest of the authentication, so
accepted tokens are remembered: up to `jwt-cache-max-entries` tokens (default 1000; 0 turns the
cache off), each until its `exp` or for 5 minutes, whichever is sooner. The cache is emptied when
the JWKS keys change and when the schema cache reloads. Rejected tokens are never cached.

`exp` and `nbf` are checked when present. With `jwt-aud` set, the `aud` claim must match.

The role is read from the `role` claim. Use `jwt-role-claim-key` for another place, with
PostgREST's path syntax:

```ini
jwt-role-claim-key = "app_metadata.role"            # a nested claim
jwt-role-claim-key = "realm_access.roles[0]"        # the first of a list (Keycloak); [-1] is the last
jwt-role-claim-key = '."https://example.com/role"'  # a claim whose name has dots, in double quotes
```

A path starting with `$` is read as JSONPath (RFC 9535), as in PostgREST 13 and later, with a
filter that picks the first matching element of a list:

```ini
jwt-role-claim-key = '$.realm_access.roles[?search(@, "^app_")]'  # the first role starting with app_
jwt-role-claim-key = '$.roles[?@ == "admin"]'                     # admin, when the list has it
jwt-role-claim-key = "$['https://example.com/role']"              # a key with dots
```

Filters compare with `==` and `!=`, `search(@, "regex")` (anywhere in the value) and
`match(@, "regex")` (the whole value), and PostgREST's older `^==` (starts with), `==^` (ends with)
and `*==` (contains); the older syntax also takes them without `$` (`roles[?(@ ^== "app_")]`).

A claim named exactly as the setting, dots included, is read as that claim, so
`jwt-role-claim-key = "https://example.com/role"` works too.

A valid token without a role claim uses `db-anon-role`. Role names must be plain identifiers
(`[A-Za-z_][A-Za-z0-9_$]*`).

| Problem | Response |
|---|---|
| no token and no `db-anon-role` | `401 FBRST302` |
| malformed, badly signed, expired or wrong audience | `401 FBRST301` |
| role not granted to the authenticator | `403 FBRST300` |
| token sent but neither `jwt-secret` nor `jwt-jwks-url` configured | `500 FBRST300` |
| no key for the token's algorithm or `kid` | `401 FBRST301` |

## Request context in PSQL

Request data is available to views, triggers, procedures, functions and check constraints as
transaction-scoped context variables in the `USER_TRANSACTION` namespace:

| Variable | Value |
|---|---|
| `request.role` | Firebird role of the request |
| `request.method`, `request.path` | HTTP method and path |
| `request.jwt.claim.<name>` | each string, number or boolean claim, e.g. `request.jwt.claim.sub` |
| `request.jwt.claims` | the whole claims object as JSON, if it fits in 255 characters |
| `request.header.origin`, `request.header.user-agent`, `request.header.x-forwarded-for` | those headers, when sent |

```sql
SELECT RDB$GET_CONTEXT('USER_TRANSACTION', 'request.jwt.claim.sub') FROM RDB$DATABASE
```

Values longer than 255 characters are truncated (a Firebird limit).

### Row-level security

Combine the context with views and triggers:

```sql
-- users only see their own orders
CREATE VIEW my_orders AS
  SELECT o.* FROM orders o JOIN customers c ON c.id = o.customer_id
  WHERE c.email = RDB$GET_CONTEXT('USER_TRANSACTION', 'request.jwt.claim.sub');

-- and can only create orders for themselves
CREATE EXCEPTION not_your_customer 'You can only order for yourself';

SET TERM ^;
CREATE TRIGGER orders_owner FOR orders BEFORE INSERT AS
BEGIN
  IF (NOT EXISTS (SELECT 1 FROM customers c WHERE c.id = NEW.customer_id
        AND c.email = RDB$GET_CONTEXT('USER_TRANSACTION', 'request.jwt.claim.sub'))) THEN
    EXCEPTION not_your_customer;
END^
SET TERM ;^

GRANT USAGE ON EXCEPTION not_your_customer TO TRIGGER orders_owner;
GRANT SELECT ON customers TO TRIGGER orders_owner;
```

### When the variables are set

Setting the variables costs a database round trip, so by default (`db-request-context = auto`)
FirebirdREST only does it when some object in the database could read them. At each schema
load it searches the source of every view, trigger, procedure, function and package, and every
computed, default and check expression, for the text `request.`. Routines whose source is not
stored also count as possible readers. The `schema cache loaded` log line shows the outcome as
`request_context=true` or `false`.

Use `db-request-context = always` if you read the variables from code FirebirdREST can't see
(for example a UDR written in C++, or dynamic SQL that builds the names), or `never` to skip
them entirely.

## Pre-request procedure

`db-pre-request` names an executable procedure that runs at the start of every request, after
the context variables are set. Raise an exception to reject the request:

```sql
CREATE EXCEPTION banned 'This account is suspended';

SET TERM ^;
CREATE PROCEDURE check_request AS
BEGIN
  IF (EXISTS (SELECT 1 FROM banned_users
        WHERE email = RDB$GET_CONTEXT('USER_TRANSACTION', 'request.jwt.claim.sub'))) THEN
    EXCEPTION banned;
END^
SET TERM ;^

GRANT EXECUTE ON PROCEDURE check_request TO ROLE web_anon;
GRANT EXECUTE ON PROCEDURE check_request TO ROLE web_user;
GRANT SELECT ON banned_users TO PROCEDURE check_request;
GRANT USAGE ON EXCEPTION banned TO PROCEDURE check_request;
```

```ini
db-pre-request = "check_request"
```

A banned user's requests then fail with
`400 {"message":"This account is suspended","hint":"exception BANNED",...}`.

## Transactions

Every write runs in its own transaction, committed when the request succeeds and rolled back
otherwise. Reads (`GET`, `HEAD`) run in read-only `READ COMMITTED` transactions that are
reused: each connection of a role keeps one open and serves request after request with it.
A statement in such a transaction sees the data committed when the statement starts, exactly
as it would in a transaction of its own, so responses are the same; what's saved is the
transaction start and commit round trips of every read. Firebird treats read-only
read-committed transactions as pre-committed, so the long-lived ones don't hold back garbage
collection. They are recycled after 1000 requests or 5 minutes, and request context variables
set by one request are cleared by the next. `db-read-tx-reuse = false` gives every read its
own transaction. Query plan requests always use a fresh transaction.

`db-tx-end` sets how write transactions end. The default, `commit-allow-override`, commits and
lets a request roll back with `Prefer: tx=rollback`. `commit` ignores `Prefer: tx=`, or refuses
it with `Prefer: handling=strict`. `rollback` and `rollback-allow-override` roll every
transaction back (the latter unless the request sends `Prefer: tx=commit`). They are for
test and demo servers, where nothing should be saved.

Waiting for a connection is limited too. When every connection of a role's pool is busy, a
request waits up to `db-pool-acquisition-timeout` seconds (10 by default), then gets `504` with
`FBRST003`. Raise `db-pool`, or look for slow requests in the metrics.

## Rate and concurrency limits

FirebirdREST can limit how much each client may ask, so one caller (or a leaked anonymous
endpoint) can't occupy every database connection:

```ini
server-rate-limit = 20          # requests per second for each client with a token
server-rate-limit-anon = 5      # for each anonymous client IP
server-rate-burst = 40          # short bursts above the rate (default: twice the rate)
server-max-concurrent = 4       # requests in progress at once, per client
```

- A client with a token is its role and `sub` claim, so two users of one role are counted apart.
  An anonymous client is its IP address.
- The rate is a token bucket: a client may send `server-rate-burst` requests at once, then
  `server-rate-limit` per second. Fractions work (`0.5` is one request every two seconds).
- `server-max-concurrent` caps requests in progress per client; keep it below `db-pool`, or one
  client can still take every connection (FirebirdREST warns). Event streams don't count, since
  they stay open; the rate limit still applies when one is opened.
- A refused request gets `429 Too Many Requests` with `Retry-After` (seconds) and code
  `FBRST138`. supabase-js and firebirdrest-js report it as an error with that code.
- Clients idle for five minutes are forgotten, so the table holds only recent ones.
  `/metrics` counts refusals by limit and the clients tracked.

Behind a reverse proxy every request comes from the proxy's address, so anonymous clients would
share one limit. Name the header the proxy sets with `server-client-ip-header`: `X-Real-IP`, or
`X-Forwarded-For`, of which the last entry is read (the one your proxy added; earlier entries
come from the client and can be forged). Without a proxy, leave it unset: a client could
otherwise send the header itself and pick its own identity.

These limits work per FirebirdREST instance. With several instances behind a load balancer, each
counts separately, so a client's effective limit is the per-instance one times the instances it
reaches; a gateway in front (nginx `limit_req`, a cloud API gateway) is the place for one shared
limit.

## Events

`GET /events/<name>` streams Firebird event notifications, which carry only a name and a count.
Only the names in `db-events` are exposed, to the roles in `db-events-roles` (any authenticated
role when unset). A listener learns that something happened, and reads what through the API with
its own grants. See [realtime events](../api/events.md).

## Audit log

`audit-log` records who changed what: one JSON line per request that writes (`POST`, `PUT`,
`PATCH`, `DELETE`, including calls of procedures and functions by `POST`), and per request
refused with `401` or `403`, whatever its method. `audit-log-reads = true` adds reads.

```toml
audit-log = "/var/log/firebirdrest/audit.log"   # or "stdout", "stderr"
audit-log-claims = "sub,email"                    # token claims to record (default: sub)
```

```json
{"time":"2026-12-29T10:15:02.48Z","event":"write","method":"PATCH","path":"/orders","query":"id=eq.17","status":204,"role":"web_user","claims":{"sub":"u-42","email":"ana@example.com"},"client_ip":"203.0.113.9","rows":1,"tx":"commit","took_ms":3.2,"trace_header":"4f1c2a"}
```

| Field | |
|---|---|
| `time` | when the request arrived, UTC |
| `event` | `write`, `read`, or `denied` (`401`, `403`) |
| `method`, `path`, `query` | the request line; the query string holds the filters of a `PATCH` or `DELETE` |
| `status`, `error` | the response status, and the [error code](../api/formats-errors.md) of a failed request |
| `role`, `anonymous`, `claims` | the Firebird role, `true` for a request without a token, and the `audit-log-claims` of the token |
| `client_ip` | the client's address, from `server-client-ip-header` behind a proxy |
| `rows` | rows a table write changed (inserted, updated or deleted); absent for procedure calls |
| `tx` | `commit` or `rollback`: a write with `Prefer: tx=rollback`, or one that failed, changed nothing |
| `took_ms`, `trace_id`, `trace_header` | duration, the trace ID with [tracing](observability.md#traces) on, and the `server-trace-header` value |

Request bodies are not recorded: they may hold personal data, and a write's effect is better
recorded where it happens. To keep the old and new values, add triggers that copy them into a
table, with the caller from the [request context](#request-context-in-psql):

```sql
CREATE TABLE audit_trail (
  changed_at TIMESTAMP DEFAULT LOCALTIMESTAMP,
  changed_by VARCHAR(255),
  table_name VARCHAR(63),
  operation  CHAR(1),
  old_json   BLOB SUB_TYPE TEXT,
  new_json   BLOB SUB_TYPE TEXT
);

SET TERM ^;
CREATE TRIGGER orders_audit FOR orders AFTER INSERT OR UPDATE OR DELETE AS
BEGIN
  INSERT INTO audit_trail (changed_by, table_name, operation, old_json, new_json) VALUES (
    RDB$GET_CONTEXT('USER_TRANSACTION', 'request.jwt.claim.sub'), 'ORDERS',
    IIF(INSERTING, 'I', IIF(UPDATING, 'U', 'D')),
    IIF(INSERTING, NULL, '{"id":' || OLD.id || ',"status":"' || OLD.status || '"}'),
    IIF(DELETING, NULL, '{"id":' || NEW.id || ',"status":"' || NEW.status || '"}'));
END^
SET TERM ;^

-- the trigger needs the privilege itself; the API roles get none on audit_trail
GRANT INSERT ON audit_trail TO TRIGGER orders_audit;
```

The trigger runs in the request's transaction, so its row is kept exactly when the change is.
Grant nothing on `audit_trail` to the API roles, so they can't read or alter it.

The file is opened for appending, created with mode `0640` if missing, and reopened on every
`SIGHUP`. Each record is written whole, so lines never mix. If the file can't be opened at start,
FirebirdREST doesn't start; if a reload can't reopen it, the reload is refused and the old file
stays in use. A write that fails is counted in `firebirdrest_audit_write_errors_total` and
logged at most once a minute; the request itself is not affected. The `.deb` and `.rpm` packages
let the service write to `/var/log/firebirdrest/` and rotate `*.log` files there weekly.

## Verifying downloads

Releases after 0.13.1 are signed. Nothing is signed with a key that could leak: the release
workflow signs with its own GitHub identity through [Sigstore](https://www.sigstore.dev), and the
signatures are recorded in Sigstore's public transparency log. A file or image that verifies was
built by FirebirdREST's release workflow from the repository's code.

**Binaries and packages.** `checksums.txt` lists every file of a release, and
`checksums.txt.sigstore.json` is its signature. Check the signature, then the file against the
list:

```sh
cosign verify-blob checksums.txt --bundle checksums.txt.sigstore.json \
  --certificate-identity-regexp '^https://github\.com/mariuz/firebirdrest/\.github/workflows/release\.yml@' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
sha256sum --ignore-missing -c checksums.txt
```

Or check one file with the GitHub CLI, which also shows the commit and workflow run it came from
(its build provenance):

```sh
gh attestation verify firebirdrest_0.16.0_linux_amd64.tar.gz -R mariuz/firebirdrest
```

**Docker images.** The image is signed by digest, so the signature covers every tag:

```sh
cosign verify ghcr.io/mariuz/firebirdrest:0.16.0 \
  --certificate-identity-regexp '^https://github\.com/mariuz/firebirdrest/\.github/workflows/release\.yml@' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
gh attestation verify oci://ghcr.io/mariuz/firebirdrest:0.16.0 -R mariuz/firebirdrest
```

**What's inside.** Each archive has an SPDX bill of materials next to it
(`firebirdrest_<version>_<os>_<arch>.tar.gz.sbom.json`), listing the Go version and every module
in the binary. Images carry one too: `docker buildx imagetools inspect
ghcr.io/mariuz/firebirdrest:0.16.0 --format '{{json .SBOM}}'`.

## Known vulnerabilities

CI runs [govulncheck](https://go.dev/doc/security/vuln/) on every push and every week. It reports
known vulnerabilities in the Go release and the modules that FirebirdREST's code actually calls,
and a release can't be published while it reports one. Dependabot proposes updates of the Go
modules, the GitHub Actions and the Docker base images weekly.

To check a binary you run, against today's vulnerability database:

```sh
go run golang.org/x/vuln/cmd/govulncheck@latest -mode binary /usr/bin/firebirdrest
```

Report a vulnerability privately through the repository's
[Security tab](https://github.com/mariuz/firebirdrest/security/advisories/new), not in a public
issue.

## Other safeguards

The URL grammar is fuzzed in CI: `FuzzReadSQL` turns arbitrary query strings into the SQL of every
statement a read would run and checks that values only ever reach Firebird as parameters (no
string literal, comment or statement separator outside quoted identifiers), that every
identifier comes from the schema, and that bad input is refused with a 4xx error, never a panic
or a 500. It runs for a minute on every push and ten minutes in the weekly scheduled run.


- `PATCH` and `DELETE` without filters are refused (`db-safe-updates`).
- `GET` and `HEAD` run in read-only transactions.
- `db-max-rows` caps the rows a single read can return.
- Identifiers from the URL are checked against the schema cache and always quoted; values are
  always sent as parameters, never inlined into SQL.
- Error responses never carry the database login, host or internal error text: Firebird's
  "Effective user is ..." line is removed, and unexpected errors return a generic message while
  the cause goes to the log.
- The OpenAPI document at `/` lists only what the caller's role may use (`openapi-mode`).

### Request limits

A request is bounded in time and size, so one client can't tie up the server:

| | Limit | Setting |
|---|---|---|
| Time to send and handle a request | 60 s | `server-request-timeout` (`503 FBRST002` when exceeded) |
| Request body | 16 MB | `server-max-body-size` (`413 FBRST134`) |
| Request line and headers | 64 KB | fixed |
| `and=`/`or=` nesting | 16 levels | fixed (`400`) |
| Values in one `in.()` filter | 1000 | fixed (`400`) |
| Objects in `Prefer: params=multiple-objects` for a selectable procedure | 200 | fixed (`400 FBRST128`) |

The body is read in full before the transaction starts, so a slow client never holds a database
connection while sending.

### Statement timeouts

`server-request-timeout` answers the client and drops the database connection, but Firebird may
keep running the statement until it next talks to the client. On Firebird 4 and later, a
statement timeout has Firebird itself cancel statements that run too long, as PostgreSQL's
`statement_timeout` does for PostgREST:

```ini
db-statement-timeout = 5                        # seconds, for every role
db-role-statement-timeout = "web_anon=1, reports=120, batch=0"   # per role; 0 = no limit
```

Each role's connections run `SET STATEMENT TIMEOUT` when they open, so the limit costs nothing per
request. A cancelled statement rolls back its transaction and answers `504` with Firebird's
SQLSTATE `HY008`:

```json
{"code":"HY008","message":"operation was cancelled","details":"Attachment level timeout expired.","hint":"the statement ran longer than the role's statement timeout (db-statement-timeout)"}
```

PostgREST sets `statement_timeout` per role with `ALTER ROLE`; Firebird roles carry no settings,
so the timeouts live in the configuration. Keep them below `server-request-timeout`, so the
database stops first. Firebird 3 has no statement timeouts: FirebirdREST logs a warning there and
runs statements without a limit.

### CORS

`server-cors-allowed-origins = "*"` (the default) answers any origin with
`Access-Control-Allow-Origin: *` and no credentials, which is enough for bearer tokens set by
JavaScript. To let browsers send credentials (cookies, HTTP auth from a proxy in front), list
the origins explicitly: each is reflected with `Access-Control-Allow-Credentials: true` and
`Vary: Origin`. An empty value turns the CORS headers off.

### Responses as data

Every response carries `X-Content-Type-Options: nosniff` and
`Content-Security-Policy: default-src 'none'; sandbox`, so a browser never treats a value stored
in the database as a page of the API's origin. A [single value](../api/formats-errors.md#single-values-and-files)
requested as `text/html`, SVG, XML, JavaScript or PDF is sent with `Content-Disposition:
attachment`: it downloads instead of rendering.

### Roles

Role names from tokens are folded to upper case, as Firebird folds unquoted identifiers, so
`web_user` and `WEB_USER` share one connection pool. Only roles the authenticator is granted get
a pool; the check happens when the pool is opened.
