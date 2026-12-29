# Multiple databases

One FirebirdREST process can serve several Firebird databases, each under its own path:

```
GET /sales/orders?status=eq.open
GET /hr/employees?select=name,dept
```

Each database has its own connection pools, schema cache and settings; they share the
listeners, the admin server, logging and tracing. One database being down doesn't affect the
others.

## Configuration

Name each database in a `[section]` of the config file. Settings before the first section are
shared: every database uses them unless its section sets its own.

```ini
# shared
jwt-secret = "@/etc/firebirdrest/jwt.key"
db-anon-role = "web_anon"
server-port = 3000
audit-log = "/var/log/firebirdrest/audit.log"

[sales]
db-uri = "authenticator:secret@db1:3050/var/lib/firebird/data/sales.fdb"
db-uri-read = "authenticator:secret@db1-replica:3050/var/lib/firebird/data/sales.fdb"
db-pool = 20

[hr]
db-uri = "authenticator:secret@db2:3050/var/lib/firebird/data/hr.fdb"
db-anon-role = ""       # no anonymous access to hr
db-max-rows = 500
```

- A name is the path prefix: lower-case letters, digits and single underscores, starting with a
  letter (`sales`, `hr_2024`).
- Each section needs its own `db-uri`. With sections, a `db-uri` outside them is an error.
- Settings of the whole process can't be set in a section: `server-host`, `server-port`,
  `server-unix-socket`, `server-unix-socket-mode`, `server-reuseport`, `server-tls-cert`,
  `server-tls-key`, `server-request-timeout`, the `admin-*` settings, `log-level` and the
  `otel-*` settings.

Without sections, FirebirdREST serves one database at `/`, as always.

### Environment variables

`FBREST_<NAME>__<SETTING>` (two underscores) sets one database's setting, and
`FBREST_<SETTING>` sets it for all of them. For a database, its own value wins:

1. `FBREST_SALES__DB_POOL`
2. `db-pool` in `[sales]`
3. `FBREST_DB_POOL`
4. `db-pool` before the first section
5. the default

A database can also be defined by environment variables alone, without a section, for example
in a container:

```sh
docker run -p 3000:3000 \
  -e FBREST_SALES__DB_URI=authenticator:secret@db1/sales.fdb \
  -e FBREST_HR__DB_URI=authenticator:secret@db2/hr.fdb \
  -e FBREST_DB_ANON_ROLE=web_anon \
  ghcr.io/mariuz/firebirdrest:latest
```

Those databases come after the file's, in alphabetical order. `-check` warns about
`FBREST_<NAME>__*` variables that set nothing (a misspelled setting, or a process setting).

## Requests

| Path | |
|---|---|
| `GET /` | the list of databases: `[{"name":"sales","path":"/sales/","connected":true}, ...]` |
| `/<name>/...` | the database's API: `/sales/orders`, `/sales/rpc/close_order`, `/sales/events/...` |
| `GET /<name>/` | its OpenAPI document; its `servers` URL ends with `/<name>` |
| an unknown name | `404`, `FBRST142` |
| a database not connected yet | `503`, `FBRST143`, with `Retry-After` |

`Location` headers of inserts carry the prefix (`/sales/orders?id=eq.7`). With
`openapi-server-proxy-uri`, the prefix is appended to it, so set it to the URL clients use for
the root (`https://api.example.com`).

A reverse proxy can still map other paths: `location /api/sales/ { proxy_pass http://127.0.0.1:3000/sales/; }`.

### Starting

FirebirdREST starts listening at once and connects to each database in the background, retrying
every few seconds (up to 10) until it answers. Meanwhile its requests get `503`, and the others
are served.

## Settings per database

Everything not listed as a process setting is per database: roles and JWT settings, limits,
CORS, `db-events`, `db-reload-event`, `audit-log` and the rest. A few things to keep in mind:

- **Pools**: each database opens up to `db-pool` connections per role in use. Add them up
  across the databases.
- **Rate limits** (`server-rate-limit`, `server-max-concurrent`) count per database.
- **`audit-log`** can be one file for all databases: each record has a `db` field. Records of
  different databases are written whole, one line each.
- **JWT**: with one `jwt-secret`, a token works on every database whose roles it names. Use
  `jwt-aud` per database to keep a token to one of them.

## Operations

- **Admin server**: `/ready` answers `200` when every database is connected and answers, and
  otherwise `503` with the names of those that aren't. `/ready/<name>` checks one database (use
  it when a client depends on one only). `POST /reload` reloads every schema cache and
  `POST /reload/<name>` one.
- **SIGHUP** re-reads the configuration and applies each database's reloadable settings; the log
  names them as `<database>.<setting>`. Adding or removing a database needs a restart.
  `SIGUSR1` reloads every schema cache, and `db-reload-event` reloads its own database's.
- **Metrics**: every sample of a database has a `db` label
  (`firebirdrest_requests_total{db="sales",...}`), and `firebirdrest_database_up{db}` is `0`
  while a database isn't connected. Process metrics (`go_*`, start time) appear once.
- **Logs**: request lines and the database's messages have `db=<name>`; traces have the
  `firebirdrest.database` attribute.
- **`-dump-config`** prints the process settings, then each database's. `-dump-schema`
  prints an object of the schema caches by name. `-check` lists the databases.
