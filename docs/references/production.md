# Production checklist

Go through this list before exposing FirebirdREST to the internet, and again after upgrades.
Each item links to the details. `firebirdrest -check` catches some of these from the
configuration alone; the rest are about the database and the machine around it.

```sh
firebirdrest -check /etc/firebirdrest.conf    # warnings, then "configuration ok"
firebirdrest -dump-config /etc/firebirdrest.conf    # every setting in use, secrets hidden
```

## Database access

- [ ] **Connect as a user without privileges of its own**, never as `SYSDBA`, the database owner
  or a user with `RDB$ADMIN`: those bypass every `GRANT`. FirebirdREST logs a warning at startup
  when it connects as one of them.
  ([The authenticator user and roles](security.md#the-authenticator-user-and-roles))
- [ ] **Grant each role only what it needs.** The roles in tokens and `db-anon-role` are the whole
  permission model; review `GRANT`s on tables, views, procedures and packages. Row-level rules go in
  views or `pre-request` checks. ([Row-level security](security.md#row-level-security))
- [ ] **Decide on anonymous access.** Leave `db-anon-role` empty to require a token for every
  request; if it is set, that role's grants are public.
- [ ] **Keep `db-safe-updates = true`** (the default), so a `PATCH` or `DELETE` without a filter is
  refused.
- [ ] **Set `db-max-rows`** so one read can't return a whole table (for example `1000`).
- [ ] **Leave `db-plan-enabled = false`** (the default) unless clients need query plans; plans show
  table and index names.
- [ ] **Consider `openapi-mode`.** The default lists only what the caller's role may use; set
  `disabled` if the API shape itself should stay private.

## Authentication

- [ ] **A strong JWT key**: a random HMAC secret of 32 characters or more, or better a public key or a JWKS from
  your identity provider (`jwt-jwks-url`), so FirebirdREST cannot issue tokens itself.
  ([JSON Web Tokens](security.md#json-web-tokens))
- [ ] **Set `jwt-aud` and `jwt-iss`** when the identity provider issues tokens for other services
  too, so their tokens are refused here.
  ([Audience, issuer and clock skew](security.md#audience-issuer-and-clock-skew))
- [ ] **Check `jwt-role-claim-key`** against a real token: a token without the claim falls back to
  `db-anon-role`.

## Secrets

- [ ] **Read secrets from files**: `db-password-file`, `jwt-secret = "@/path"`,
  `admin-server-token = "@/path"`, not from the config file or the environment.
  ([Secrets](deployment.md#secrets))
- [ ] **Readable only by the service user** (`chmod 640`, owned by root, group `firebirdrest`).

## Network

- [ ] **HTTPS**: with `server-tls-cert` and `server-tls-key`, or in a reverse proxy.
  ([TLS](deployment.md#tls))
- [ ] **Firebird not on the internet.** Only FirebirdREST needs to reach port 3050; firewall it.
  Keep `wire_crypt` on (the default) when the database is on another machine.
  ([`db-uri` options](configuration.md#db-uri-options))
- [ ] **The admin server private**: on `127.0.0.1` (the default outside containers), on a Unix socket
  (`admin-server-unix-socket`), or with `admin-server-token` when anything else can reach it.
  Don't publish its port from a container unless a monitor needs it.
  ([Health checks](deployment.md#health-checks))
- [ ] **Leave `admin-pprof` off**, or protect it with the token.
- [ ] **CORS limited to your origins**: `server-cors-allowed-origins = "https://app.example.com"`
  instead of `*` when the API serves one web application. ([CORS](security.md#cors))
- [ ] **Behind a proxy**: set `server-client-ip-header` so rate limits and logs see the client, and
  `openapi-server-proxy-uri` for the public URL. ([Behind a reverse proxy](deployment.md#behind-a-reverse-proxy))

## Limits

- [ ] **Rate limits** with `server-rate-limit` and `server-rate-limit-anon`, here or in the proxy.
  ([Rate and concurrency limits](security.md#rate-and-concurrency-limits))
- [ ] **`server-max-concurrent` below `db-pool`**, so one client can't take every connection.
- [ ] **A statement timeout** on Firebird 4+ (`db-statement-timeout`, and `db-role-statement-timeout`
  for roles that need more or less), so Firebird cancels runaway queries.
  ([Statement timeouts](security.md#statement-timeouts))
- [ ] **`server-request-timeout`** (60 s by default) and **`server-max-body-size`** (16 MB) fit
  your slowest legitimate request and largest upload. ([Request limits](security.md#request-limits))
- [ ] **Pool sizes add up**: each role in use opens up to `db-pool` connections, per instance.
  Check the total against Firebird's limits and memory. ([Sizing](deployment.md#sizing))
- [ ] **`client-error-verbosity = minimal`** if error `details` (constraint names, key values)
  should not reach clients; they are still logged.

## Operations

- [ ] **Health checks** on `/live` and `/ready`, or `firebirdrest -ready` in Docker.
  ([Health checks](deployment.md#health-checks))
- [ ] **Metrics scraped and alerts set** for 5xx rates, latency, pool waits and failed schema
  reloads. ([Example alerts](observability.md#example-alerts))
- [ ] **Logs kept**: `log-level = info` logs every request; `server-trace-header` ties them to the
  proxy's logs. Leave `log-query` off except when debugging. ([Logs](observability.md#logs))
- [ ] **An audit log**, if you need to know who changed what: `audit-log` records every write
  and refusal with the role, token claims and client address; triggers can keep the values.
  Alert on `firebirdrest_audit_write_errors_total`. ([Audit log](security.md#audit-log))
- [ ] **Setting changes**: edit the file, run `firebirdrest -check`, then `systemctl reload`; the
  log lists what changed and what needs a restart. ([Reloading settings](configuration.md#reloading-settings))
- [ ] **Schema reload after DDL**: deploy scripts run `POST_EVENT 'fbrest_reload'` or call
  `POST /reload`. ([Schema cache](schema-cache.md))
- [ ] **Database backups** with `gbak` or `nbackup`, and a tested restore. FirebirdREST keeps no
  state of its own.
- [ ] **Upgrades**: read the [upgrade notes](../upgrading.md), run `-check` with the new binary,
  roll one instance at a time. With `server-reuseport`, a restart refuses no connections.
  ([Zero-downtime restarts](deployment.md#zero-downtime-restarts))
- [ ] **Verify what you install**: the signature on `checksums.txt`, or `cosign verify` for the
  image, and keep up with releases: each fixes the Go vulnerabilities known by then.
  ([Verifying downloads](security.md#verifying-downloads))
- [ ] **Run as a service user**, not root: the packages' systemd unit and the Docker image do.
  ([systemd](deployment.md#systemd))
