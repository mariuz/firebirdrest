# Upgrading

FirebirdREST keeps no state outside its configuration and the database, so an upgrade is a new
binary or image and a restart. What needs attention is listed per version below; the
[stability promise](references/stability.md) says what never changes without notice.

## Procedure

1. Read the changelog entries between your version and the new one, starting with each
   version's *behaviour changes to check before upgrading*.
2. Check the configuration with the new binary before rolling it out:
   ```sh
   firebirdrest -check /etc/firebirdrest.conf
   ```
   It loads the configuration (file and `FBREST_*` variables), reports unknown or invalid
   settings and deprecation warnings, and exits with status 0 when all is well. Nothing is
   connected or served.
3. Deploy. With several instances behind a load balancer, roll them one at a time; the admin
   endpoint `GET /ready` returns `200` once an instance has loaded its schema cache.
4. If something is wrong, roll back to the previous binary or image tag: nothing in the
   database or the configuration format changes between versions.

Client code written against the documented API keeps working. If you use
[firebirdrest-js](https://github.com/mariuz/firebirdrest-js), its suite skips features newer
than the server, so a newer client works with an older server.

## 0.15.0 → 0.16.0

No behaviour changes for a single database. [Several databases](references/databases.md) are
served only when the config file has `[name]` sections, or when an `FBREST_<NAME>__<SETTING>`
variable (two underscores) names a setting, such as `FBREST_SALES__DB_URI`. Before 0.16.0 such
variables were ignored; if your environment has one left over, `-check` lists the databases it
would serve.

## 0.14.0 → 0.15.0

No behaviour changes; the [audit log](references/security.md#audit-log) is off unless `audit-log`
is set. The packages' systemd unit now has `LogsDirectory=firebirdrest`, so systemd creates
`/var/log/firebirdrest/` for the service, and `/etc/logrotate.d/firebirdrest` rotates `*.log` files
there weekly, with a `systemctl reload` that also reloads the schema cache.

## 0.13.3 → 0.14.0

- A token with `"exp": 0` is refused as expired (`401`); before, it was accepted as if it had no
  `exp`. Tokens meant not to expire should leave `exp` out.

## 0.13.1 → 0.13.3

(0.13.2 was never published.)

No behaviour changes. The binaries and images are built with Go 1.27.5, which fixes Go
vulnerabilities in the HTTP server, so upgrade soon. Building from source needs Go 1.27.5 or
newer. From this release on, you can [verify downloads](references/security.md#verifying-downloads).

## 0.13.0 → 0.13.1

No behaviour changes besides the fix: reads also fall back to the primary when the replica's
server can't open the database.

## 0.12.0 → 0.13.0

| Change | Affects | What to do |
|---|---|---|
| `SIGHUP` (`systemctl reload`) applies changed settings from the config file, not only the schema cache, the TLS certificate and `log-level`. Settings that need a restart are logged and keep their values. | Anyone who edits the file and reloads before the edit is meant to take effect. | Check edits with `firebirdrest -check` before reloading; see [Reloading settings](references/configuration.md#reloading-settings). |
| `GET` answers carry a weak `ETag`, and `If-None-Match` with it answers `304` without a body. | Clients or proxies that treat `304` as an error; browsers handle it. | `server-etag = false` turns it off. |
| `admin-server-port` equal to `server-port`, or the same file for both Unix sockets, is refused at startup. | Configurations that set them so by mistake (the second listener could never start). | Give the admin server its own port or socket. |
| A warning at startup when FirebirdREST connects as `SYSDBA`, the database owner or a user with `RDB$ADMIN`. | Installations that connect that way: every request bypasses the grants. | Connect as a user without privileges of its own ([Security and roles](references/security.md#the-authenticator-user-and-roles)). |

New and off by default: `client-error-verbosity`, `admin-server-unix-socket`, `server-reuseport`,
`db-statement-timeout` and `db-role-statement-timeout` (Firebird 4+), `db-uri-read`, and
`firebirdrest -ready`. `log-query` now takes `true`/`false`; `all` and `disabled` still work.

## 0.11.0 → 0.12.0

Two behaviour changes in the connection pool:

| Change | Affects | What to do |
|---|---|---|
| A request waits at most 10 seconds for a free database connection, then gets `504` (`FBRST003`); before, it waited up to `server-request-timeout`. | Servers whose pool is often exhausted under load. | Raise `db-pool`, or set `db-pool-acquisition-timeout = 0` for the old behaviour. |
| Connections are replaced after 30 minutes (`db-pool-max-lifetime`). | Nothing visible; a few more connects. | `db-pool-max-lifetime = 0` keeps them. |

New and off by default: `response.status` and `response.headers` from SQL, `db-tx-end` (its
default keeps `Prefer: tx=rollback` working), `db-root-spec`, `server-trace-header`,
`server-unix-socket`, `log-query`, `-dump-config` and `-dump-schema`. A database whose
routines, triggers or views already use context variables named `response.status` or
`response.headers` for something else now sets the response with them: rename those variables.

## 0.10.0 → 0.11.0

No behaviour changes for existing requests. Views now have the relationships of their base
tables, so the OpenAPI document lists more `foreignKeys` (marked `viaView`); regenerate typed
clients (`firebirdrest-js gen types`) to embed through views. `or`/`and` trees accept embedded
columns (`authors.name.eq.X`), which were refused before.

## 0.9.0 → 0.10.0

No behaviour changes. New and off by default: rate and concurrency limits per client
(`server-rate-limit`, `server-rate-limit-anon`, `server-rate-burst`, `server-max-concurrent`,
and `server-client-ip-header` behind a proxy). Clients that may now receive `429` should honour
`Retry-After`.

## 0.8.1 → 0.9.0

No behaviour changes for working setups. Two fixes change answers that were wrong before:
`Accept: application/vnd.pgrst.array+json` returns a JSON array (it returned one raw value), and
a `jwt-role-claim-key` naming a claim with dots, such as `https://example.com/role`, now finds
that claim (it found nothing, so those tokens fell back to `db-anon-role`). Check that the role
such tokens now get is the one intended.

New and optional: `jwt-iss`, `jwt-leeway`, `db-password-file`, `(any)`/`(all)` filter modifiers,
CSV request bodies, `nulls=stripped`, and array indexes and quoted keys in `jwt-role-claim-key`.
A new startup warning flags `jwt-jwks-url` without `jwt-aud`.

## 0.8.0 → 0.8.1

No behaviour changes. Reads with a to-many embed use less memory; embedded rows without an
`order` may come in a different order than before (their order was never defined), so give
`<embed>.order` where the order matters.

## 0.7.0 → 0.8.0

Two behaviour changes:

| Change | Who is affected | What to do |
|---|---|---|
| The admin server listens on `127.0.0.1` when `admin-server-host` isn't set, instead of on `server-host` (by default every interface). The Docker image sets `0.0.0.0`, so containers are unaffected. | Binary or package installs whose health checks or Prometheus reach the admin port from another machine. | Set `admin-server-host` to the address to listen on, and `admin-server-token` to protect `/reload` and `/metrics` (the scraper then sends the token). |
| `error` and `reset` are refused as names in `db-events`. | Databases posting events with those names. | Post another name. |

New: `admin-server-token`, and resumable event streams (`Last-Event-ID` and `event: reset`;
upgrade firebirdrest-js to 0.4.0 to use them).

## 0.6.0 → 0.7.0

No behaviour changes. The OpenAPI document gains `x-firebirdrest` fields for client generators
(tools that read the document ignore unknown `x-` fields), and routines without a description
are summarised as `function` or `selectable procedure` instead of `function function`. Upgrade
firebirdrest-js to 0.3.0 for `gen types`.

## 0.5.0 → 0.6.0

One behaviour change:

| Change | Who is affected | What to do |
|---|---|---|
| `SIGHUP` reloads the schema cache (and the TLS certificate, when one is set) instead of stopping the process, Go's default. | Scripts or supervisors that stop FirebirdREST with `SIGHUP`. | Stop it with `SIGTERM` or `SIGINT`, which still shut down gracefully. |

New and off by default: OpenTelemetry traces (`otel-traces-endpoint`) and built-in TLS
(`server-tls-cert`, `server-tls-key`). Releases now include `.deb` and `.rpm` packages; moving a
manual install to them means the binary goes to `/usr/bin` and the configuration to
`/etc/firebirdrest/firebirdrest.conf`, run by a `firebirdrest` user instead of the
`DynamicUser` of the documented unit ([packages](references/deployment.md#debian-ubuntu-rhel-fedora-packages)).

## 0.4.0 → 0.5.0

Two behaviour changes, both widening what was refused before:

| Change | Who is affected | What to do |
|---|---|---|
| `Accept: application/vnd.pgrst.plan` on `POST`, `PATCH`, `PUT` and `DELETE` returns the plans instead of `405` (`FBRST132`). The request runs in a transaction that is always rolled back. | Only deployments with `db-plan-enabled = true`, which should not be production. Clients that relied on the `405` to keep plan requests read-only. | Nothing; nothing is written. Leave `db-plan-enabled` off where writes must not run at all. |
| `Prefer: params=multiple-objects` on a selectable procedure accepts up to 1024 objects instead of 200. | Clients that split arrays at 200. | Nothing; larger arrays now work in one request. |

New and off by default: realtime events (`db-events`, `db-events-roles`, `GET /events/<name>`).
The `+json` plan format gains a `tree` field next to `plan`. Plain JSON reads use less memory;
responses are byte-for-byte the same.

## 0.3.0 → 0.4.0

Three behaviour changes, from the performance work and the schema support:

| Change | Who is affected | What to do |
|---|---|---|
| `GET`/`HEAD` requests reuse a read-only `READ COMMITTED` transaction per connection instead of starting one each; a transaction serves up to 1000 requests or 5 minutes. Results are the same as with a fresh transaction. | Monitoring that counts transactions on the Firebird side; a `db-pre-request` procedure that relies on transaction-level state between requests. | Nothing for most deployments. `db-read-tx-reuse = false` restores one transaction per request. |
| Multi-row inserts run as one batch (Firebird 4+, `return=minimal`) or in `EXECUTE BLOCK`s of up to 100 rows, and a transaction is bound to one pooled connection. | Triggers or procedures that observe how rows arrive, e.g. counting statements; `db-pool = 1` deployments, where a read transaction and a write now take turns on the single connection. | Nothing for most deployments. Rows of a view are still inserted one by one. |
| On Firebird 6, a foreign key between tables of two exposed schemas is an embeddable relationship. | Clients that relied on such an embed being refused with `FBRST200`. | Nothing; expose only the schemas that may be embedded. |

New: `firebirdrest -check`, the benchmarks page and the stability promise change no behaviour.

## 0.2.x → 0.3.0

Six behaviour changes, all from the security review and the monitoring work:

| Change | Who is affected | What to do |
|---|---|---|
| The CORS wildcard (`server-cors-allowed-origins = "*"`, the default) answers `Access-Control-Allow-Origin: *` and no longer sends `Access-Control-Allow-Credentials: true`. | Browser clients that send cookies or HTTP auth from a proxy in front of FirebirdREST. Bearer tokens set by JavaScript are not affected. | List the origins explicitly: `server-cors-allowed-origins = "https://app.example"`. |
| `GET /` describes only what the caller's role is granted (`openapi-mode = "follow-privileges"`). | Tools that fetched the whole schema anonymously, e.g. a code generator run without a token. | Send a token with the role whose view you want, or set `openapi-mode = "ignore-privileges"`. |
| Requests are limited: 60 s (`server-request-timeout`), 16 MB bodies (`server-max-body-size`), `and=`/`or=` nested at most 16 levels, at most 1000 values in `in.()`. | Bulk inserts over 16 MB, uploads, long-running procedures, generated filters with huge `in` lists. | Raise `server-max-body-size` or `server-request-timeout` (`0` disables the timeout); split long `in` lists over requests or use a selectable procedure. |
| Permission errors no longer include Firebird's "Effective user is ..." line; unexpected errors return `internal server error` and the cause goes to the log. | Anything matching on those strings. | Match on `code` (SQLSTATE `28000`, `FBRST000`) instead. |
| Pool and statement cache metrics label roles in upper case (`role="WEB_USER"`). | Prometheus queries and dashboards. | Update the label values. |
| Every response carries `X-Content-Type-Options: nosniff` and `Content-Security-Policy: default-src 'none'; sandbox`; single values requested as HTML, SVG, XML, script or PDF are sent as downloads. | Pages that embedded API URLs directly as documents. | Serve such content through your application, or request it with `fetch` and render it there. |

New settings have defaults that keep the old behaviour otherwise: `jwt-secret-is-base64`,
`jwt-jwks-url`, `jwt-jwks-refresh`, `jwt-cache-max-entries`, `server-timing-enabled`,
`admin-server-host`.

## 0.1.x → 0.2.0

No behaviour changes. `db-schemas` is new and off by default; on Firebird 6 the `PUBLIC`
schema is served as before.

## 0.1.0 → 0.1.1 and 0.1.2

No behaviour changes. New preferences (`count=planned`, `count=estimated`, `handling=strict`,
`max-affected`, `timezone`, `params=...`) are off unless sent; query plans need
`db-plan-enabled`.
