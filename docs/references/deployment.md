# Deployment

FirebirdREST is one static binary with no dependencies. Run it close to the database: every
request makes a few round trips, so latency between the two adds up.

Before going live, go through the [production checklist](production.md).

## Docker

```sh
docker run -d --name firebirdrest -p 3000:3000 -p 3001:3001 \
  -e FBREST_DB_URI='authenticator:secret@db.internal:3050/data/app.fdb' \
  -e FBREST_DB_ANON_ROLE=web_anon \
  -e FBREST_JWT_SECRET="$(cat /run/secrets/jwt_secret)" \
  -e FBREST_ADMIN_SERVER_PORT=3001 \
  -e FBREST_ADMIN_SERVER_TOKEN="$(cat /run/secrets/admin_token)" \
  ghcr.io/mariuz/firebirdrest:latest
```

Images are published for `linux/amd64` and `linux/arm64` with tags `latest`, `X.Y` and `X.Y.Z`.
They are based on distroless, run as a non-root user and are signed
([how to verify](security.md#verifying-downloads)).

[`docker-compose.yml`](https://github.com/mariuz/firebirdrest/blob/main/docker-compose.yml) in the
repository runs Firebird, FirebirdREST and Swagger UI together.

## Debian, Ubuntu, RHEL, Fedora: packages

Every release has `.deb` and `.rpm` packages for amd64 and arm64. They install the binary, a
hardened systemd service that runs as a `firebirdrest` system user, and a configuration in
`/etc/firebirdrest/` that upgrades leave alone:

```sh
# Debian, Ubuntu
curl -LO https://github.com/mariuz/firebirdrest/releases/download/v0.13.1/firebirdrest_0.13.1_amd64.deb
sudo apt install ./firebirdrest_0.13.1_amd64.deb
# RHEL, Rocky, Alma, Fedora, openSUSE
sudo dnf install https://github.com/mariuz/firebirdrest/releases/download/v0.13.1/firebirdrest-0.13.1.x86_64.rpm

sudoedit /etc/firebirdrest/firebirdrest.conf        # db-uri, jwt-secret, ...
sudo systemctl enable --now firebirdrest
```

To check a package before installing it, see [Verifying downloads](security.md#verifying-downloads).

| Path | |
|---|---|
| `/usr/bin/firebirdrest` | the binary |
| `/etc/firebirdrest/firebirdrest.conf` | the configuration, `root:firebirdrest`, mode `0640` (it holds the database password); kept on upgrade and on removal |
| `/usr/lib/systemd/system/firebirdrest.service` | the service; override settings with `systemctl edit firebirdrest` |
| `/usr/share/doc/firebirdrest/` | README, changelog, license and the example database scripts |

The service checks the configuration (`firebirdrest -check`) before starting, so a typo shows up
in `systemctl status firebirdrest` instead of a crash loop. `systemctl reload firebirdrest`
reloads the TLS certificate and the schema cache. The first install doesn't start the service;
an upgrade restarts it if it was running. Logs go to the journal:
`journalctl -u firebirdrest -f`.

## systemd

Without the packages, the same unit works for a binary in `/usr/local/bin`:

```ini
# /etc/systemd/system/firebirdrest.service
[Unit]
Description=FirebirdREST
After=network-online.target firebird.service
Wants=network-online.target

[Service]
ExecStartPre=/usr/local/bin/firebirdrest -check /etc/firebirdrest/firebirdrest.conf
ExecStart=/usr/local/bin/firebirdrest /etc/firebirdrest/firebirdrest.conf
# SIGHUP reloads settings, the TLS certificate and the schema cache; SIGUSR1 only the schema cache
ExecReload=/bin/sh -c 'kill -HUP $MAINPID'
Restart=on-failure
DynamicUser=yes
NoNewPrivileges=yes
ProtectSystem=strict

[Install]
WantedBy=multi-user.target
```

The packaged unit adds further hardening; see
[`packaging/firebirdrest.service`](https://github.com/mariuz/firebirdrest/blob/main/packaging/firebirdrest.service).

## TLS

FirebirdREST can serve HTTPS itself, without a reverse proxy:

```ini
server-tls-cert = "/etc/firebirdrest/tls/fullchain.pem"   # certificate and chain, PEM
server-tls-key = "/etc/firebirdrest/tls/privkey.pem"
```

It speaks TLS 1.2 and 1.3, and HTTP/2 when the client offers it (event streams included). The
certificate is read at startup, checked by `firebirdrest -check` (which prints its expiry), and
read again on `SIGHUP` (`systemctl reload firebirdrest`): new connections get the renewed
certificate, open ones keep theirs, and a renewal that fails to load keeps the current
certificate and logs an error. A certificate that expires within 14 days is logged as a warning
at startup and on reload. With Let's Encrypt and certbot, a deploy hook copies the files where the
service user can read them and reloads:

```sh
# /etc/letsencrypt/renewal-hooks/deploy/firebirdrest
#!/bin/sh
install -m 0640 -g firebirdrest "$RENEWED_LINEAGE/fullchain.pem" "$RENEWED_LINEAGE/privkey.pem" /etc/firebirdrest/tls/
systemctl reload firebirdrest
```

The admin server (`admin-server-port`: health checks, metrics) stays plain HTTP; keep it on a
local or private address. On Windows a renewed certificate needs a restart.

## Behind a reverse proxy

A reverse proxy is the place for rate limiting, and for TLS when it terminates several services;
for example with nginx:

```nginx
location /api/ {
    proxy_pass http://127.0.0.1:3000/;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
}
```

Set `openapi-server-proxy-uri = "https://example.com/api"` so the OpenAPI document shows the public
URL. `X-Forwarded-For` is available to PSQL as `request.header.x-forwarded-for`.

On the same machine, the proxy can reach FirebirdREST through a Unix socket instead of a TCP
port. Then no other host can connect, and file permissions decide who may:

```ini
server-unix-socket = "/run/firebirdrest/api.sock"
server-unix-socket-mode = "660"   # owner and group: add the proxy's user to the group
```

```nginx
location /api/ {
    proxy_pass http://unix:/run/firebirdrest/api.sock:/;
    proxy_set_header X-Real-IP $remote_addr;
}
```

A socket file left by an earlier run is replaced at startup. With rate limits, set
`server-client-ip-header = "X-Real-IP"`. Connections over the socket carry no client address,
so without that header every client counts as the same one.

## Secrets

Keep the database password and the JWT secret out of the configuration file and the
environment, which other processes and `docker inspect` can read, by reading them from files:

```ini
db-uri = "authenticator@db.internal:3050/data/app.fdb"
db-password-file = "/run/secrets/firebird_password"
jwt-secret = "@/run/secrets/jwt_secret"
admin-server-token = "@/run/secrets/admin_token"
```

The password may contain any character; FirebirdREST encodes it for the connection string.
In Kubernetes, mount a `Secret` as files and point the settings at them.

## Health checks

With `admin-server-port` set:

| Endpoint | |
|---|---|
| `GET /live` | `200` while the process runs |
| `GET /ready` | `200` when the database answers, `503` otherwise |
| `POST /reload` | reload the schema cache (`204`); needs the token when `admin-server-token` is set |
| `GET /metrics` | metrics in the Prometheus format ([list](observability.md#metrics)); needs the token when set |

`/live` and `/ready` never need the token, so probes work without credentials. The admin server
listens on `127.0.0.1` outside containers and on every interface in the Docker image; publish its
port only where it is needed, and set `admin-server-token` when anything beyond the machine can
reach it.

```yaml
# Kubernetes
livenessProbe:  { httpGet: { path: /live,  port: 3001 } }
readinessProbe: { httpGet: { path: /ready, port: 3001 } }
```

The Docker image has no shell or `curl`, so a Docker or Compose health check runs
`firebirdrest -ready`, which asks the admin server and exits with status 0 when it is ready:

```yaml
# compose.yaml
services:
  api:
    image: ghcr.io/mariuz/firebirdrest
    environment:
      FBREST_ADMIN_SERVER_PORT: "3001"
    healthcheck:
      test: ["CMD", "firebirdrest", "-ready"]
      interval: 10s
```

To keep the admin server off the network altogether, give it a Unix socket
(`admin-server-unix-socket = "/run/firebirdrest/admin.sock"`); `-ready` and a proxy on the same
machine use the socket.

## Zero-downtime restarts

With `server-reuseport = true` (Linux and BSD), the API and admin ports are opened with
`SO_REUSEPORT`, so a new FirebirdREST process can listen on them while the old one is still
running. The kernel spreads new connections over both. Start the new process, wait until
`firebirdrest -ready` succeeds, then stop the old one with `SIGTERM`: it finishes the requests
in progress and exits, and no connection is refused in between. Every process sharing the port
must have the setting.

## Sizing

- `db-pool` is per role. With several roles in use, the database sees up to
  roles × `db-pool` connections from each FirebirdREST instance.
- FirebirdREST keeps no state besides its caches, so you can run several instances behind a load
  balancer. Reload each one after DDL; the `POST_EVENT` route reaches all of them at once.
- See [Benchmarks](../benchmarks.md) for throughput figures and the load tool.

## Read replicas

Firebird 4 and later replicate a database to replicas that accept only reads
([replication](https://firebirdsql.org/file/documentation/release_notes/html/en/4_0/rlsnotes40.html)).
With `db-uri-read`, FirebirdREST sends reads there and keeps writes on the primary:

```ini
db-uri = "authenticator@primary.internal:3050/data/app.fdb"
db-uri-read = "authenticator@replica.internal:3050/data/app.fdb"
db-password-file = "/run/secrets/firebird_password"   # used for both unless db-uri-read has a password
```

- `GET` and `HEAD` requests run on the replica, including `GET /rpc/...` (they use read-only
  transactions anyway). `POST`, `PATCH`, `PUT` and `DELETE` run on the primary, and so do the
  schema cache, realtime events, `POST_EVENT` reloads and `/ready`.
- Each role gets a pool on the replica too, so the replica sees up to roles × `db-pool`
  connections per instance.
- If the replica can't be reached, or its Firebird server can't open the database (a missing
  file, a database shut down for maintenance), reads go to the primary. The log says so at most once a minute,
  and `firebirdrest_db_replica_fallbacks_total` counts them; the next reads try the replica again.
- Replication is asynchronous unless configured otherwise: a read right after a write may not see
  it yet. To show a client what it just wrote, return it from the write
  (`Prefer: return=representation`).
- The replica must have the same schema (Firebird replicates DDL), the same users and the same
  grants. Reload the schema cache after DDL as usual; it is read from the primary.

Any read-only database works as a replica, including one made with `gfix -mode read_only`; the
test suite uses such a copy.

## Upgrading

Download the new binary or pull the new image and restart. Settings and behaviour changes are
listed in the [changelog](../changelog.md).

## Firebird 6

Firebird 6 is not released yet. CI runs the full integration suite against the nightly
`firebirdsql/firebird:6-snapshot` image on every push and once a week, so problems show up
before the release. Firebird 6 adds SQL schemas, which FirebirdREST can expose with `db-schemas`
(see [Schemas](schemas.md)); by default it serves `PUBLIC`.

Known issue with the current snapshot: text columns declared `CHARACTER SET NONE` (the default
in a database created without `DEFAULT CHARACTER SET`) fail with *string right truncation*
once a value is longer than a quarter of the column's size, when the client connects as UTF8
(FirebirdREST's default). Firebird 6 reads the row buffer the driver asks for as UTF8 characters
(4 bytes each) instead of bytes, as Firebird 5 does. A fix in the Go driver FirebirdREST uses,
which sizes that buffer for the connection character set, is proposed in
[nakagami/firebirdsql#317](https://github.com/nakagami/firebirdsql/pull/317). The Python driver
`firebirdsql` has the same problem and the same fix, proposed in
[nakagami/pyfirebirdsql#142](https://github.com/nakagami/pyfirebirdsql/pull/142). Until a
driver release includes it, either create the database with a character set:

```sql
CREATE DATABASE 'app.fdb' DEFAULT CHARACTER SET UTF8;
```

or connect with the database's own character set, for example
`db-uri = "user:pass@host/app.fdb?charset=NONE"`.

A second issue of the same kind affects binary data: with the current driver, Firebird 6 refuses
to read `CHARACTER SET OCTETS` columns and to write binary values under 32 KB (into `BLOB
SUB_TYPE BINARY` or `OCTETS` columns) with *Malformed string*, because it validates them as
UTF8 text. `BLOB SUB_TYPE BINARY` reads, and writes of 32 KB and more, work. The driver fix is
on the branch [`fix-fb6-octets`](https://github.com/mariuz/firebirdsql/tree/fix-fb6-octets), being sent upstream.
