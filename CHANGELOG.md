# Changelog

All notable changes to FirebirdREST are listed here. The project follows
[semantic versioning](https://semver.org); until 1.0, minor versions may change the API.

## [Unreleased]

## [0.16.0] - 2026-12-29

Multiple databases.

### Added

- **Several databases in one process**: `[name]` sections in the config file, each served under
  `/<name>/` with its own pools, schema cache and settings; shared settings go before the first
  section. `FBREST_<NAME>__<SETTING>` sets one database's setting, and can define a database
  without a file. `GET /` lists the databases; an unknown one answers `404` (`FBRST142`), one
  not connected yet `503` (`FBRST143`) while it is retried in the background, without holding
  up the others.
- Admin `/ready/<name>` and `POST /reload/<name>`; `/ready` checks every database.
- Metrics of every database with a `db` label, and `firebirdrest_database_up`. Request logs,
  audit records (`db`) and traces (`firebirdrest.database`) name the database.
- `-check`, `-dump-config` and `-dump-schema` handle several databases.

## [0.15.0] - 2026-12-29

An audit log.

### Added
- An audit log: `audit-log` writes one JSON line per write and per request refused with `401` or
  `403`, with the role, chosen token claims (`audit-log-claims`), client address, rows changed,
  whether the transaction committed, and the trace IDs; `audit-log-reads` adds reads. The file is
  reopened on `SIGHUP`, so logrotate can move it; the packages rotate `/var/log/firebirdrest/*.log`
  weekly, and the service may write there. `firebirdrest_audit_write_errors_total` counts failed
  writes ([audit log](https://mariuz.github.io/firebirdrest/references/security/#audit-log)).

## [0.14.0] - 2026-12-28

Updated JWT library and Firebird driver.

### Behaviour changes to check before upgrading
- A token with `"exp": 0` is now refused as expired; before, it was accepted as if it had no
  `exp`. (golang-jwt v5.4.0, which also refuses an `aud` claim of the wrong type with a clearer
  error; such tokens were already refused when `jwt-aud` is set.)

### Changed
- Updated the Firebird driver to nakagami/firebirdsql v0.9.26.

## [0.13.3] - 2026-12-28

A security update, and the first signed release. (0.13.2 was tagged but never published: its
release jobs failed to start.)

### Security
- Built with Go 1.27.5 (was 1.24.7), which fixes the Go standard library vulnerabilities that
  `govulncheck` finds in earlier release binaries, among them HTTP server crashes and excessive
  CPU use in `net/http` and certificate checks in `crypto/x509`. `golang.org/x/text` is updated
  to v0.45.0. Building from source needs Go 1.27.5 or newer.

### Added
- Signed releases: `checksums.txt` and the Docker image are signed with cosign (keyless, through
  Sigstore), every file and the image have GitHub build provenance (`gh attestation verify`), and
  each archive and the image come with an SPDX SBOM
  ([how to verify](https://mariuz.github.io/firebirdrest/references/security/#verifying-downloads)).
- CI runs `govulncheck` on every push and weekly, and a release waits while it reports a known
  vulnerability; Dependabot proposes module, action and base image updates weekly.

## [0.13.1] - 2026-12-28

### Fixed
- Reads fall back to the primary also when the replica's Firebird server answers but can't open
  the `db-uri-read` database (SQLSTATE class `08`: a missing file, a database shut down);
  before, such reads failed with `503`.

## [0.13.0] - 2026-12-07

### Added
- `firebirdrest -ready` checks the running server through its admin server and exits with 0 when
  it is ready: a health check for the Docker image, which has no shell or `curl`.
- `client-error-verbosity = minimal` leaves `details` and `hint` out of error responses.
- `admin-server-unix-socket` and `admin-server-unix-socket-mode` serve the admin server on a Unix
  socket.
- `server-reuseport` sets `SO_REUSEPORT` (Linux and BSD), so a new process can take over the ports
  without refusing connections.
- `jwt-role-claim-key` takes JSONPath (`$.realm_access.roles[?search(@, "^app_")]`), as in
  PostgREST 13 and later; the older syntax gains the `[?(@ == "x")]` filters.
- `Prefer: timezone` accepts numeric offsets (`+05:30`, `-04:00`, `-4`).
- `SIGHUP` reloads settings from the config file without a restart: JWT keys and claims, rate
  and concurrency limits, CORS, `db-max-rows`, `db-anon-role`, the log level and more
  ([list](https://mariuz.github.io/firebirdrest/references/configuration/#reloading-settings)).
  Changed settings that need a restart are logged and keep their values.
- Statement timeouts on Firebird 4+: `db-statement-timeout` and, per role,
  `db-role-statement-timeout` (`web_anon=2, reports=120`) make Firebird cancel statements that
  run too long; the request answers `504` with SQLSTATE `HY008`. The example database gains
  `spin(n)` to try it.
- `ETag` and `304 Not Modified`: a `200` answer to `GET` carries a weak `ETag`, and a request
  sending it back in `If-None-Match` gets `304` without a body when the result is unchanged. An
  `ETag` set from SQL is used instead of the hash. `server-etag = false` turns it off.
- `db-uri-read`: a read replica. `GET` and `HEAD` requests run there, writes on `db-uri`; reads
  go to the primary while the replica can't be reached. Pool metrics gain a `db` label
  (`primary`, `read`) when it is set, and `firebirdrest_db_replica_fallbacks_total` counts the
  fallbacks.
- A warning at startup when FirebirdREST connects as `SYSDBA`, the database owner or a user with
  the `RDB$ADMIN` role, which bypass every grant.
- A [production checklist](https://mariuz.github.io/firebirdrest/references/production/) in the
  documentation.
- Responses carry `Vary` (`Accept, Prefer, Range, Accept-Profile, Authorization`) and
  `Content-Length`; error responses carry `Proxy-Status` and, with `server-timing-enabled`,
  `Server-Timing`.

### Behaviour changes to check before upgrading
- `SIGHUP` (`systemctl reload`) now applies changed settings from the config file; before, it
  only reloaded the schema cache, the TLS certificate and `log-level`. Don't leave unfinished edits
  in the file when reloading.
- `GET` answers carry an `ETag` by default; browsers that cached one send `If-None-Match` and
  may now get `304` (their `fetch` hands back the cached body as usual). `server-etag = false`
  turns it off.
- A configuration where `admin-server-port` equals `server-port`, or both Unix sockets are the
  same file, is refused.

### Changed
- `log-query` takes `true` or `false`, as in PostgREST 14; `all` and `disabled` still work.

## [0.12.0] - 2026-11-26

### Added
- Status and headers set from SQL, as PostgREST's `response.status` and `response.headers`: a
  procedure, function, trigger or view sets them as `USER_TRANSACTION` context variables, and the
  response gets them (`POST /rpc/add_author` answers `201` with a `Location`). Headers longer
  than one variable's 255 characters continue in `response.headers.2` … `.16`. They are read back
  only for requests that can reach an object setting them, found through `RDB$DEPENDENCIES`, so
  other requests cost nothing more
  ([details](https://mariuz.github.io/firebirdrest/api/rpc/#status-and-headers-from-sql)).
- `db-tx-end` (`commit`, `commit-allow-override`, `rollback`, `rollback-allow-override`) decides how
  transactions end and whether `Prefer: tx=` may change it.
- `db-root-spec`: a routine whose result answers `GET /` instead of the generated OpenAPI document.
- `db-pool-acquisition-timeout`, `db-pool-max-lifetime` and `db-pool-max-idletime`.
- `server-trace-header` (such as `X-Request-Id`): copied into the response, the request log, the
  trace and `request.header.<name>` for PSQL.
- `server-unix-socket` and `server-unix-socket-mode`: serve on a Unix socket, for a proxy on the
  same machine.
- `log-query = all` logs the text of every SQL statement, without parameter values.
- `-dump-config` prints the settings in use as a config file (secrets hidden); `-dump-schema`
  prints the schema cache as JSON.
- The example database gains `set_response`, `add_author`, `cached_titles` and `root_spec`.

### Behaviour changes to check before upgrading
- A request now waits at most 10 seconds for a free database connection, then gets `504`
  (`FBRST003`), instead of waiting up to `server-request-timeout`. Set
  `db-pool-acquisition-timeout = 0` for the old behaviour.
- Connections are replaced after 30 minutes (`db-pool-max-lifetime`); they were kept until idle.

## [0.11.0] - 2026-11-12

### Added
- `or`/`and` trees can name columns of embedded resources, as in PostgREST:
  `or=(authors.name.eq.Stanislaw Lem,title.eq.Small Gods)`, also to-many, many-to-many and
  nested (`orders.order_items.qty.gt.2`). A condition holds when some related row matches.
- Views embed like their base tables: a view that exposes all the columns of a base table's
  foreign key inherits the relationship, in both directions (`books_with_authors?select=tags(name)`,
  `order_items?select=books_with_authors(title)`). The OpenAPI document marks such keys `viaView`.

### Fixed
- `(any)`/`(all)` values inside an `or`/`and` tree were split at their commas
  (`or=(title.like(any).{*a*,*b*})` was refused).

## [0.10.0] - 2026-11-10

### Added
- Rate and concurrency limits per client, off by default: `server-rate-limit` and
  `server-rate-limit-anon` (requests per second, a token bucket with `server-rate-burst`),
  `server-max-concurrent` (requests in progress), and `server-client-ip-header` for the client
  address behind a proxy. A client is a token's role and `sub`, or an anonymous IP. Refusals get
  `429` with `Retry-After` and code `FBRST138`, and are counted in `/metrics`
  ([limits](https://mariuz.github.io/firebirdrest/references/security/#rate-and-concurrency-limits)).

## [0.9.0] - 2026-11-09

### Added
- `(any)` and `(all)` filter modifiers, as in PostgREST: `title=like(any).{*dragon*,*sea*}`,
  `id=not.eq(any).{1,2}`, on `eq`, `neq`, the comparisons, `like`, `ilike`, `similar`,
  `containing` and `starting`.
- CSV request bodies (`Content-Type: text/csv`) for inserts: a header row, then one line per row;
  empty fields are `NULL`.
- `nulls=stripped` on `application/vnd.pgrst.array+json` and `application/vnd.pgrst.object+json`
  leaves `null` members out of the response, as supabase-js `.stripNulls()` asks.
- `jwt-role-claim-key` takes PostgREST's path syntax: array indexes (`realm_access.roles[0]`,
  `[-1]`) and keys in double quotes (`."https://example.com/role"`).
- `jwt-iss`: accepted token issuers, comma separated; tokens from other issuers, or without
  one, are refused with `401` ("JWT not from an accepted issuer").
- `jwt-leeway`: seconds of clock difference tolerated on `exp`, `nbf` and `iat`, up to 300.
- `db-password-file`: the database password from a file, for Docker and Kubernetes secrets;
  `db-uri` then names only the user. Any character works in the password.
- A warning at startup and in `-check` when `jwt-jwks-url` is set without `jwt-aud`, which
  would accept tokens the identity provider issued for other applications.

### Fixed
- `Accept: application/vnd.pgrst.array+json` was taken for a custom media type and answered with
  one raw value (or `406` for several columns); it is a JSON array now, as in PostgREST.
- `jwt-role-claim-key` set to a claim name containing dots, such as the documented
  `https://example.com/role`, never found the claim: it was split at the dots. The whole name is
  tried first now.

## [0.8.1] - 2026-11-02

### Changed
- Reads with a to-many embed encode and release their rows 400 parents at a time instead of
  building the whole tree first: 2,000 authors with their 100,000 books (a 9.5 MB response)
  peak at about 40 MB of process memory instead of 110 MB, and finish slightly faster. The
  queries are the same ones. Child rows also no longer keep their raw database values alive.
  Embedded rows without an `order` may come in a different order than before; their order
  was never defined. Small responses start with a small buffer, so they cost no more than before.

## [0.8.0] - 2026-11-01

### Added
- Resumable event streams: notifications have ids (`<server>-<number>`), the last 1,000 are kept,
  and a stream reopened with `Last-Event-ID` first gets the notifications it missed. When that
  can't be known (a restart, another instance, a gap while the database connection was lost, an
  id older than the buffer, or a stream that fell behind) the stream sends `event: reset` with
  the reason, so a client never misses notifications silently. The events page documents a
  change-log table for clients that must see every change across restarts
  ([events](https://mariuz.github.io/firebirdrest/api/events/#reconnecting-without-missing-notifications)).

- `admin-server-token`: when set, the admin server's `/reload`, `/metrics` and `/debug/pprof/`
  need `Authorization: Bearer <token>`; `/live` and `/ready` stay open for probes. A warning at
  startup and in `-check` says when the admin server is reachable beyond the machine without one.

### Changed
- The admin server listens on `127.0.0.1` unless `admin-server-host` says otherwise; it used to
  follow `server-host`, which listens on every interface. The Docker image sets `0.0.0.0`, where
  the published ports decide who can reach it.
- `error` and `reset` can't be listed in `db-events`: they are the event stream's own message
  types.

### Fixed
- Configuration warnings found after the config file was read, such as `db-events-roles` without
  `db-events`, were dropped instead of being logged and shown by `-check`.

## [0.7.0] - 2026-10-30

### Added
- The OpenAPI document carries `x-firebirdrest` extensions for client generators: each table's
  or view's kind, primary key, foreign keys (with columns, referenced relation and columns,
  one-to-one, and schema when it crosses one) and computed fields; each routine's kind and which
  arguments have defaults; and the exposed schemas. firebirdrest-js's `gen types` reads them.

### Fixed
- Routines without a description were summarised in the OpenAPI document as "function function".

## [0.6.0] - 2026-10-26

### Added
- OpenTelemetry traces over OTLP/HTTP: `otel-traces-endpoint` (or the standard `OTEL_EXPORTER_OTLP_*`
  variables) exports a span per request with children for the JWT check, the transaction and
  each SQL statement; W3C `traceparent` joins the caller's trace and decides sampling,
  `otel-traces-sample-ratio` samples the rest. No new dependencies: the exporter is written for
  FirebirdREST, like the metrics. Checked against Jaeger
  ([traces](https://mariuz.github.io/firebirdrest/references/observability/#traces)).
- Built-in TLS: `server-tls-cert` and `server-tls-key` serve HTTPS (TLS 1.2+, HTTP/2). `SIGHUP`
  reloads the certificate without dropping connections, keeping the current one if the new
  files don't load, and reloads the schema cache; `-check` validates the files and prints the
  expiry, and a certificate expiring within 14 days is logged
  ([TLS](https://mariuz.github.io/firebirdrest/references/deployment/#tls)).
- `.deb` and `.rpm` packages for amd64 and arm64 with every release: the binary, a hardened
  systemd service running as a `firebirdrest` user with a configuration check before start,
  and `/etc/firebirdrest/firebirdrest.conf` kept on upgrade
  ([packages](https://mariuz.github.io/firebirdrest/references/deployment/#debian-ubuntu-rhel-fedora-packages)).
- A tutorial, *Sign-in with Keycloak*: tokens from an identity provider checked with
  `jwt-jwks-url` and `jwt-aud`, a role claim mapped from a user attribute, key rotation, and
  the settings for Auth0 and Microsoft Entra ID. `examples/keycloak/` has the Compose file and
  the realm setup script, tested against Keycloak 26.4.
- A fuzz test of the URL grammar, run in CI: arbitrary query strings must produce SQL whose
  values are all parameters and whose identifiers all come from the schema, and must be refused
  with a 4xx error rather than a panic or a 500.

### Changed
- `SIGHUP` now reloads the schema cache (and the TLS certificate), like `SIGUSR1`; the documented
  systemd unit uses it for `systemctl reload`. The HTTP server's own errors, such as failed TLS
  handshakes, go to the structured log at debug level.

### Fixed
- Many-to-many embedding found no relationship when the junction table's foreign keys were not
  linked to a loaded schema; only schemas built in memory (tests, tools) were affected.

## [0.5.0] - 2026-10-26

### Added
- Realtime events: `GET /events/<name>[,<name>...]` streams Firebird `POST_EVENT` notifications
  as Server-Sent Events, for the names listed in `db-events` and the roles in `db-events-roles`.
  One database attachment serves every stream; keepalives every 15 s; metrics for streams and
  notifications ([events](https://mariuz.github.io/firebirdrest/api/events/)). The example
  database posts `order_placed` from `place_order` and has a `notify(name)` procedure.
- Query plans for writes: `Accept: application/vnd.pgrst.plan` on `POST`, `PATCH`, `PUT` and
  `DELETE` runs the request in a transaction that is always rolled back and returns the plans
  of its statements, as PostgREST does.
- `application/vnd.pgrst.plan+json` adds `tree`, the explained plan parsed into
  `{node, children}` nodes, next to the text in `plan`.

### Changed
- Plain JSON reads (no embedded resources) encode each row as it is read instead of keeping
  every row and then the JSON: a 200,000-row, 106 MB response peaks at 216 MB of process memory
  instead of 536 MB and takes 1.7 s instead of 4.5 s.
- `Prefer: params=multiple-objects` on a selectable procedure takes up to 1024 objects (their
  arguments within 48 KB) instead of 200: the calls are driven by a counting CTE in one
  statement, so the procedure is one context however many objects there are.

## [0.4.0] - 2026-10-24

### Changed
- Reads cost 4 round trips to Firebird instead of 7: `GET`/`HEAD` requests reuse a long-lived
  read-only `READ COMMITTED` transaction per connection (same results as a fresh one, see
  [Transactions](https://mariuz.github.io/firebirdrest/references/security/#transactions);
  `db-read-tx-reuse = false` restores the old behaviour), and the request context block no
  longer triggers a row-count request. On the benchmark database: a row by key +30%, a
  function call +60%, a computed field with order +25%, a 25-row embed +30%.
- Multi-row inserts no longer run one statement per row. On Firebird 4+, a plain insert with
  `return=minimal` goes through the wire protocol's batch API (one batch per column set);
  everything else (Firebird 3, upserts, `return=representation`, BLOB values) runs in
  `EXECUTE BLOCK`s of up to 100 rows that return every row's keys. A 100-row insert takes a
  third of the time it took, a 1000-row one less. Rows of a view are still inserted one by
  one. Transactions are now bound to one pooled connection each, which the batch API needs.

### Added
- Relationships across SQL schemas on Firebird 6: a foreign key between tables of two exposed
  schemas (`db-schemas`) is an embeddable relationship in both directions, as in PostgREST,
  also when the request's schema has a table of the same name. Foreign keys into schemas that
  aren't exposed stay out ([schemas](https://mariuz.github.io/firebirdrest/references/schemas/#relationships-across-schemas)).
- Benchmarks against PostgREST on identical data, with the PostgreSQL schema and seed in
  `bench/postgrest/` and the results and their interpretation on the Benchmarks page.
- A [stability promise](https://mariuz.github.io/firebirdrest/references/stability/) saying
  which interfaces are stable, which are experimental, and how deprecations and behaviour
  changes are announced, and an [upgrade guide](https://mariuz.github.io/firebirdrest/upgrading/)
  with the changes to check for each version.
- `firebirdrest -check [config-file]` validates the configuration and prints warnings without
  connecting; the warnings are also logged at startup. Deprecated setting names, when there
  are any, keep working for a minor version with a warning.

## [0.3.0] - 2026-10-23

Production readiness: Prometheus metrics, `Server-Timing`, JWKS keys from identity providers
with a token cache, single values and files in any media type, raw bodies for RPC, and the fixes
of a security review. A JavaScript client with the supabase-js API,
[firebirdrest-js](https://github.com/mariuz/firebirdrest-js), checks compatibility in CI.

Behaviour changes to check before upgrading:

- `server-cors-allowed-origins = "*"` no longer sends `Access-Control-Allow-Credentials`; list
  the origins explicitly if browsers must send credentials.
- `GET /` describes only what the caller's role is granted; set
  `openapi-mode = "ignore-privileges"` for the old document.
- Requests are limited to 60 seconds and 16 MB bodies (`server-request-timeout`,
  `server-max-body-size`), and `and=`/`or=` nesting to 16 levels, `in.()` to 1000 values.
- Permission errors no longer include Firebird's "Effective user is ..." line, and unexpected
  errors return a generic message (the cause is logged).
- Pool and statement cache metrics label roles in upper case.
- Responses carry `X-Content-Type-Options: nosniff` and a sandboxing `Content-Security-Policy`.

### Security

A review of the SQL generation, authentication and HTTP surface found no injection or
authentication bypass, and these weaknesses, all fixed here:

- A deeply nested `and=`/`or=` filter or a long `in.()` list could take the Firebird connection
  down or burn CPU for tens of seconds: nesting is limited to 16 levels and `in.()` to 1000
  values (`400` beyond).
- A `Range` header with a huge end overflowed the limit arithmetic and removed `db-max-rows`;
  such ranges are refused with `416`.
- A single value requested as `text/html` (or SVG, XML, script) was served as a page of the
  API's origin: stored script in a column could run there. Every response now carries
  `X-Content-Type-Options: nosniff` and a sandboxing `Content-Security-Policy`, and those types
  are sent as downloads.
- With the default `server-cors-allowed-origins = "*"`, any origin was reflected together with
  `Access-Control-Allow-Credentials: true`; the wildcard now answers `*` without credentials, and
  only listed origins get credentials (with `Vary: Origin`).
- `GET /` described every table and routine to anonymous callers. The document now follows the
  caller's privileges (`openapi-mode`, default `follow-privileges`).
- Permission errors named the database login ("Effective user is ..."), and unexpected errors
  returned their internal text; both are now generic for the client and logged on the server.
- Each case spelling of a role name (`web_user`, `WEB_USER`...) opened its own connection pool;
  names are folded to upper case, as Firebird does.
- The HTTP server had no request timeout and read request bodies inside the transaction:
  `server-request-timeout` (60 s), `server-max-body-size` (16 MB) and header limits are
  enforced, and bodies are read before the transaction starts.
- An empty boolean in the config file (`admin-pprof =`) counted as true; it now keeps the
  default.
- `admin-server-host` binds the admin server to its own address, e.g. `127.0.0.1`.

### Added
- Metrics in the Prometheus format at `GET /metrics` on the admin port: requests by method and
  status, a request duration histogram, error codes, connection pool and statement cache usage
  per role, schema cache loads, JWT cache and JWKS fetches, and Go runtime figures. See
  [Monitoring](https://mariuz.github.io/firebirdrest/references/observability/).
- `server-timing-enabled` adds a `Server-Timing` header (`jwt`, `parse`, `transaction`,
  `response`), as in PostgREST.
- `jwt-secret` accepts a JWK or a JWKS as JSON, PEM certificates and PKCS#1 RSA keys, several PEM
  keys at once, Ed25519 keys (`EdDSA`) and `@/path/to/file`; `PS256/384/512` tokens are accepted
  with RSA keys. Tokens with a `kid` are checked against the matching key.
- `jwt-secret-is-base64` for base64 encoded HMAC secrets.
- `jwt-jwks-url` fetches the signing keys of an identity provider (Auth0, Keycloak, Okta, Azure
  AD, ...) at startup and every `jwt-jwks-refresh` seconds, and again when a token names an
  unknown `kid`, so rotated keys work right away.
- A JWT validation cache (`jwt-cache-max-entries`, default 1000) skips the signature check for
  tokens already accepted, until they expire or for 5 minutes.

- Single values as is: any concrete `Accept` type that isn't a built-in format (`text/plain`,
  `application/octet-stream`, `image/png`, `application/geo+json`...) returns the one selected
  value of the one matching row as the body, with that `Content-Type`. Binary columns are sent
  as their bytes, so files can be served straight from the database. Works for reads, writes
  with `return=representation` and RPC.
- Raw request bodies for RPC: a `POST /rpc/<name>` whose `Content-Type` isn't JSON or a form puts
  the body into the routine's only parameter, as text or bytes (`FBRST133` otherwise).
- The example database has a `covers` table with a binary BLOB and a `blob_size` function.
- A raw single-value response sends a binary value as the driver returns it, without a base64
  encode/decode round trip, so serving a file holds one copy of it in memory.

### Fixed
- `Accept` entries with a parameter that has no value, such as the
  `application/vnd.pgrst.plan+text; for="application/json"; options=;` that postgrest-js sends
  for `explain()`, were rejected with `406`. The media type is now read even when a parameter
  is malformed.

- Responses are sent only after the transaction commits. A failed `COMMIT` now returns an error
  instead of a success response, and headers set before an error (such as `Content-Range` on a
  `416`) no longer appear on the error response.
- Graceful shutdown waits for requests in flight (up to 10 seconds) before closing the database
  connections; before, requests running at `SIGTERM` could fail with `500`.

## [0.2.0] - 2026-10-20

SQL schemas for Firebird 6, chosen per request with `Accept-Profile` and `Content-Profile`.
Schema support is **experimental**: it is tested against the Firebird 6 snapshot and may change
if Firebird 6 changes before its release. Existing setups keep working as before: Firebird 3-5
are unaffected, and Firebird 6 without `db-schemas` serves `PUBLIC` as it did.

### Added
- SQL schemas (Firebird 6, experimental): `db-schemas` lists the schemas to expose, the first
  being the default (`public` when unset). Requests pick one with `Accept-Profile` (reads) or `Content-Profile`
  (writes), as in PostgREST; responses carry `Content-Profile`, and unexposed schemas get `406`
  (`FBRST106`). Each schema has its own cache and OpenAPI description, statements use
  schema-qualified names, and embedding follows foreign keys within the schema.
  `examples/bookstore-fb6.sql` adds an `inventory` schema. `db-pre-request` accepts `schema.proc`.

### Fixed
- On Firebird 6 the schema cache matches system-table rows by schema as well as by name (domains,
  constraints, indexes, routine parameters), instead of relying on names being unique.

## [0.1.2] - 2026-10-19

Write guards with `max-affected`, query plans, and per-request time zones.

### Added
- `Prefer: handling=strict` refuses unknown or invalid preferences (`FBRST130`); the default
  `lenient` ignores them, as before.
- `Prefer: max-affected=n` (with `handling=strict`, as in PostgREST): a `PATCH` or `DELETE` that
  would change more than `n` rows fails with `FBRST131` and is rolled back.
- Query plans: with `db-plan-enabled = true`, `Accept: application/vnd.pgrst.plan` (`+text` or
  `+json`) returns Firebird's explained plan of every statement a `GET`/`HEAD` request runs,
  including embeds and counts, instead of the data.
- `Prefer: timezone=<IANA name>` (Firebird 4+): `TIME`/`TIMESTAMP WITH TIME ZONE` values are
  returned in that zone, and the Firebird session runs in it (`SET TIME ZONE`, reset before the
  connection is reused). Unknown zones are ignored, or refused with `handling=strict`.
- `examples/bookstore-fb4.sql` adds a `meetings` table with time zone columns for Firebird 4+.
- The release workflow can also publish the Docker image to Docker Hub, a Homebrew cask and a
  Scoop manifest, each once its secret is configured (see `RELEASING.md`).

### Changed
- Release notes are taken from the version's section of `CHANGELOG.md`, also for a release first
  drafted on GitHub. `RELEASING.md` describes the release steps.

## [0.1.1] - 2026-10-19

Ordering by embedded columns, limited `PATCH`/`DELETE`, bulk RPC calls, estimated counts, and
Firebird 6 support (tested against the 6.0 snapshot).

### Added
- Ordering by a column of a to-one embed, as in PostgREST: `order=authors(name).desc`. It works at
  any level (`books.order=authors(name)`), by alias and on spread embeds. To-many embeds are
  refused with `FBRST126`.
- `PATCH` and `DELETE` with `limit` and `offset`, as in PostgREST: `?order=created_at&limit=10`
  changes only the first 10 matching rows. A limit needs an `order` (`FBRST127`), and the primary
  key is added to it as a tie-breaker. `db-safe-updates` accepts a limit instead of a filter.
- `Prefer: params=multiple-objects` on `/rpc`: an array body calls the routine once per object in
  one transaction. Selectable procedures return the combined rows as one result (one `UNION ALL`
  query, so `select`, filters, `order` and `limit` apply to all of them; at most 200 objects),
  executable procedures and functions an array of results.
- `Prefer: params=single-object` on `/rpc`: the raw JSON body is passed to a routine's only text
  parameter. The example database has `log_request` for this.
- `Prefer: count=planned` and `count=estimated`. `planned` estimates a table's rows from the
  statistics of its unique indexes without reading the table; `estimated` counts exactly up to
  `db-max-rows` (or 1000) and uses the estimate above. Where no estimate applies (filters, views,
  procedures, no statistics) the count is exact and `Preference-Applied` says `count=exact`.
  Unknown `count=` values are ignored instead of being treated as `exact`. The example database
  computes its index statistics after loading data.
- CI runs the integration suite against the Firebird 6 snapshot (`firebirdsql/firebird:6-snapshot`)
  on every push and weekly. The job may fail without failing the build until Firebird 6 is released.

### Fixed
- A `PATCH` with `?limit=` and `return=representation` updated every matching row but returned
  only `limit` of them; the limit now applies to the update itself.
- Schema loading reports errors that happen while reading the system tables, instead of
  silently loading an incomplete schema (on Firebird 6 this hid every foreign key).
- Foreign keys and unique constraints load on Firebird 6.
- On Firebird 6, the `hint` of a PSQL exception names the exception without the `"PUBLIC".`
  schema prefix, as on earlier versions.

## [0.1.0] - 2026-10-18

First release. Supports Firebird 3, 4 and 5.

### Reading
- Tables and views at `/<name>`, with PostgREST's URL grammar: `select` (aliases, casts),
  filters (`eq`, `neq`, `gt`, `gte`, `lt`, `lte`, `like`, `ilike`, `in`, `is`, `isdistinct`, `not.`),
  plus Firebird's `containing`, `starting` and `similar`; nested `or`/`and` trees; `order`;
  `limit`/`offset` and the `Range` header; `Prefer: count=exact`.
- Resource embedding through foreign keys: many-to-one, one-to-many, many-to-many through junction
  tables, nested embeds, `!hint` disambiguation, `!inner`, `embed=is.null`, and per-embed
  filters, order and limits.
- Spread embeds (`...rel(cols)`): to-one values are merged into the parent; to-many columns
  become arrays.
- Aggregates `count()`, `sum()`, `avg()`, `min()`, `max()` with automatic grouping, inside embeds
  too (`authors?select=name,books(count)`).
- Computed fields (PSQL functions) and computed relationships (selectable and executable
  procedures) declared with `TYPE OF COLUMN` parameters.
- JSON, CSV and single-object (`application/vnd.pgrst.object+json`) responses.

### Writing
- `POST` (single or bulk), upserts with `Prefer: resolution=merge-duplicates|ignore-duplicates`
  and `on_conflict`, `PATCH`, `PUT`, `DELETE`, `Prefer: return=representation` with `select`
  and embeds, `?columns=`, `Prefer: missing=default`, `Prefer: tx=rollback`.
- `PATCH`/`DELETE` without filters are refused unless `db-safe-updates = false`.

### Routines
- `/rpc/<name>` for selectable procedures (filterable like tables), executable procedures and
  PSQL functions, plus public routines of packages at `/rpc/<package>.<name>`.
- `GET` requests run in read-only transactions.

### Performance
- Prepared statement cache per role (`db-prepared-statements`, default 256), with idle
  expiry (`db-prepared-statements-idle`, default 30 s) so `DROP` statements are not blocked.
- The `request.*` context variables are only set when the database reads them
  (`db-request-context = auto|always|never`), in a single `EXECUTE BLOCK` together with
  `db-pre-request`.
- Faster JSON encoding of result rows; bulk inserts reuse one prepared statement.
- See `docs/benchmarks.md` for numbers and the load tool.

### Security and operations
- JWT (HS256/384/512 secret, or RS*/ES* public key) mapped to Firebird roles; anonymous role;
  requests are refused if the role isn't granted to the database user.
- JWT claims, role, method, path and selected headers exposed to PSQL through
  `RDB$GET_CONTEXT('USER_TRANSACTION', ...)`; optional `db-pre-request` procedure.
- OpenAPI 3 document at `/`.
- Schema cache reload with `POST_EVENT 'fbrest_reload'`, `SIGUSR1` or `POST /reload` on the
  admin server, which also serves `/live` and `/ready`.
- Config file or `FBREST_*` environment variables; CORS; Docker image and docker-compose example.
- Documentation site at <https://mariuz.github.io/firebirdrest/> (built from `docs/`).
- `bench/` load tool with a data seeder.
- `admin-pprof` serves Go profiling endpoints on the admin port.
- Release workflow can be started from GitHub (Actions, then Release, then Run workflow).

[Unreleased]: https://github.com/mariuz/firebirdrest/compare/v0.16.0...HEAD
[0.16.0]: https://github.com/mariuz/firebirdrest/compare/v0.15.0...v0.16.0
[0.15.0]: https://github.com/mariuz/firebirdrest/compare/v0.14.0...v0.15.0
[0.14.0]: https://github.com/mariuz/firebirdrest/compare/v0.13.3...v0.14.0
[0.13.3]: https://github.com/mariuz/firebirdrest/compare/v0.13.1...v0.13.3
[0.13.1]: https://github.com/mariuz/firebirdrest/compare/v0.13.0...v0.13.1
[0.13.0]: https://github.com/mariuz/firebirdrest/compare/v0.12.0...v0.13.0
[0.12.0]: https://github.com/mariuz/firebirdrest/compare/v0.11.0...v0.12.0
[0.11.0]: https://github.com/mariuz/firebirdrest/compare/v0.10.0...v0.11.0
[0.10.0]: https://github.com/mariuz/firebirdrest/compare/v0.9.0...v0.10.0
[0.9.0]: https://github.com/mariuz/firebirdrest/compare/v0.8.1...v0.9.0
[0.8.1]: https://github.com/mariuz/firebirdrest/compare/v0.8.0...v0.8.1
[0.8.0]: https://github.com/mariuz/firebirdrest/compare/v0.7.0...v0.8.0
[0.7.0]: https://github.com/mariuz/firebirdrest/compare/v0.6.0...v0.7.0
[0.6.0]: https://github.com/mariuz/firebirdrest/compare/v0.5.0...v0.6.0
[0.5.0]: https://github.com/mariuz/firebirdrest/compare/v0.4.0...v0.5.0
[0.4.0]: https://github.com/mariuz/firebirdrest/compare/v0.3.0...v0.4.0
[0.3.0]: https://github.com/mariuz/firebirdrest/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/mariuz/firebirdrest/compare/v0.1.2...v0.2.0
[0.1.2]: https://github.com/mariuz/firebirdrest/compare/v0.1.1...v0.1.2
[0.1.1]: https://github.com/mariuz/firebirdrest/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/mariuz/firebirdrest/releases/tag/v0.1.0
