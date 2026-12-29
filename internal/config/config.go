// Package config loads settings from a config file and FBREST_* environment variables.
package config

import (
	"bufio"
	"fmt"
	"math"
	"net"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Config holds all runtime settings.
type Config struct {
	DBURI      string // nakagami/firebirdsql DSN: user:password@host:port/path/to/db.fdb
	DBAnonRole string // role for requests without a JWT ("" = reject them)
	// DBURIRead is a read replica: GET and HEAD requests run there ("" = none).
	DBURIRead     string
	DBPool        int
	DBMaxRows     int
	DBPreRequest  string // executable procedure run before each request
	DBSafeUpdates bool   // reject PATCH/DELETE without filters
	DBAggregates  bool   // allow count()/sum()/avg()/min()/max() in select
	DBPlan        bool   // allow Accept: application/vnd.pgrst.plan (query plans)
	// DBSchemas lists the SQL schemas to expose (Firebird 6+); the first is the
	// default. Empty means PUBLIC.
	DBSchemas []string
	// DBRequestContext: "auto" sets the request.* context variables only when
	// some database object reads them; "always" or "never" force it.
	DBRequestContext string
	// DBPreparedStatements is the number of prepared statements cached per
	// role (0 disables the cache).
	DBPreparedStatements int
	// DBPreparedStatementsIdle closes cached statements unused for this many
	// seconds, releasing their metadata locks (0 = never).
	DBPreparedStatementsIdle int
	DBReloadEvent            string // POST_EVENT name that triggers a schema reload
	// DBPoolAcquireTimeout is how long a request waits for a free connection
	// before 504 (seconds, 0 = until server-request-timeout).
	DBPoolAcquireTimeout int
	DBPoolMaxLifetime    int // seconds a connection is kept before it is replaced (0 = forever)
	DBPoolMaxIdle        int // seconds an unused connection stays open (0 = forever)
	// ETag adds a weak ETag to 200 responses to GET and answers 304 when
	// If-None-Match lists it (server-etag).
	ETag bool
	// DBStatementTimeout cancels a statement running longer than this
	// (Firebird 4+, SET STATEMENT TIMEOUT; 0 = no limit).
	DBStatementTimeout time.Duration
	// DBRoleStatementTimeouts overrides DBStatementTimeout per role (keys
	// in upper case, as Firebird folds role names).
	DBRoleStatementTimeouts map[string]time.Duration
	// DBTxEnd is how transactions end: commit, commit-allow-override,
	// rollback or rollback-allow-override (Prefer: tx= may change it).
	DBTxEnd string
	// DBRootSpec names a routine whose result answers GET / instead of the
	// generated OpenAPI document.
	DBRootSpec string
	// LogQuery logs the SQL text of every statement (log-query = all).
	LogQuery bool
	// TraceHeader is a request header (X-Request-Id) echoed in the response
	// and written to the request log.
	TraceHeader    string
	UnixSocket     string // serve on this Unix socket instead of server-host and server-port
	UnixSocketMode uint32 // permissions of the socket file
	// AdminUnixSocket serves the admin endpoints on a Unix socket instead of
	// admin-server-host and admin-server-port.
	AdminUnixSocket     string
	AdminUnixSocketMode uint32
	// ReusePort lets several instances listen on the same port (SO_REUSEPORT).
	ReusePort bool
	// ClientErrorVerbosity: "verbose" sends errors with details and hint,
	// "minimal" leaves them out.
	ClientErrorVerbosity string
	// DBEvents lists the Firebird events clients may listen for at
	// GET /events/<name>; empty disables the endpoint. DBEventsRoles limits
	// listening to these roles (empty: any authenticated role).
	DBEvents      []string
	DBEventsRoles []string
	// OTelEndpoint is the OTLP/HTTP URL traces are posted to ("" disables
	// tracing); OTelHeaders are sent with each export.
	OTelEndpoint    string
	OTelHeaders     string
	OTelServiceName string
	OTelSampleRatio float64
	// DBReadTxFresh gives every read its own transaction instead of reusing
	// a read-only one per connection (db-read-tx-reuse = false).
	DBReadTxFresh      bool
	JWTSecret          string // HMAC secret, PEM public key, JWK or JWKS; "@file" reads it from a file
	JWTSecretIsBase64  bool   // the HMAC secret is base64 encoded
	JWTJWKSURL         string // JWKS fetched over HTTP(S) and refreshed
	JWTJWKSRefresh     int    // seconds between fetches of JWTJWKSURL
	JWTCacheMaxEntries int    // accepted tokens remembered (0 disables the cache)
	JWTAudience        string
	JWTIssuers         []string // accepted iss claims (any when empty)
	JWTLeeway          int      // seconds of clock skew allowed on exp, nbf and iat
	JWTRoleClaim       string   // dotted path, e.g. "role" or "app_metadata.role"
	ServerHost         string
	ServerPort         int
	TLSCert            string  // PEM certificate (chain) file; with TLSKey, serve HTTPS
	TLSKey             string  // PEM private key file
	ServerTimeout      int     // seconds a request may take, including reading its body (0 = no limit)
	RateLimit          float64 // requests per second per client with a token (0 = none)
	RateLimitAnon      float64 // requests per second per anonymous client IP (0 = RateLimit)
	RateBurst          int     // requests above the rate a client may make at once (0 = 2× the rate)
	MaxConcurrent      int     // requests in progress per client (0 = no limit)
	ClientIPHeader     string  // header with the client address behind a proxy (X-Real-IP, X-Forwarded-For)
	ServerMaxBody      int     // largest request body, in MB
	AdminHost          string  // listen address of the admin server (default 127.0.0.1)
	AdminToken         string  // bearer token for /reload, /metrics and /debug/pprof/ ("" = none)
	AdminPort          int     // 0 = disabled; serves /live and /ready
	AdminPprof         bool    // also serve Go profiling endpoints at /debug/pprof/ on the admin port
	ServerTiming       bool    // add a Server-Timing header to responses
	CORSOrigins        string
	OpenAPIProxyURI    string
	OpenAPIMode        string // follow-privileges, ignore-privileges or disabled
	LogLevel           string
	// AuditLog is where audit records go: a file path, "stdout" or "stderr"
	// ("" = no audit log). AuditLogReads adds reads; AuditLogClaims are the
	// token claims each record carries.
	AuditLog       string
	AuditLogReads  bool
	AuditLogClaims []string
	// Databases are the [name] sections of the file: each database served
	// under /<name>/, with its own settings. Empty for a single database.
	Databases []*Config
	// Name and BasePath are a database's section name and "/<name>" ("" for
	// a single database).
	Name     string
	BasePath string
	// Warnings are deprecation notices and advice found while loading; the
	// server logs them at startup and -check prints them.
	Warnings []string
	// effective holds each setting as loaded, for -dump-config.
	effective map[string]string
}

// deprecated maps old setting keys to their replacements. An old key keeps
// working for at least one minor version, with a warning.
var deprecated = map[string]string{}

// RedactURI hides the password of a db-uri for logs and messages.
func RedactURI(uri string) string {
	at := strings.LastIndex(uri, "@")
	if at < 0 {
		return uri
	}
	cred := uri[:at]
	if i := strings.Index(cred, ":"); i >= 0 {
		return cred[:i] + ":***" + uri[at:]
	}
	return uri
}

// keys maps config-file keys to environment variable names.
var keys = map[string]string{
	"db-uri":                        "FBREST_DB_URI",
	"db-uri-read":                   "FBREST_DB_URI_READ",
	"db-anon-role":                  "FBREST_DB_ANON_ROLE",
	"db-pool":                       "FBREST_DB_POOL",
	"db-max-rows":                   "FBREST_DB_MAX_ROWS",
	"db-pre-request":                "FBREST_DB_PRE_REQUEST",
	"db-safe-updates":               "FBREST_DB_SAFE_UPDATES",
	"db-aggregates-enabled":         "FBREST_DB_AGGREGATES_ENABLED",
	"db-plan-enabled":               "FBREST_DB_PLAN_ENABLED",
	"db-schemas":                    "FBREST_DB_SCHEMAS",
	"db-request-context":            "FBREST_DB_REQUEST_CONTEXT",
	"db-prepared-statements":        "FBREST_DB_PREPARED_STATEMENTS",
	"db-prepared-statements-idle":   "FBREST_DB_PREPARED_STATEMENTS_IDLE",
	"db-reload-event":               "FBREST_DB_RELOAD_EVENT",
	"db-events":                     "FBREST_DB_EVENTS",
	"db-events-roles":               "FBREST_DB_EVENTS_ROLES",
	"server-rate-limit":             "FBREST_SERVER_RATE_LIMIT",
	"server-rate-limit-anon":        "FBREST_SERVER_RATE_LIMIT_ANON",
	"server-rate-burst":             "FBREST_SERVER_RATE_BURST",
	"server-max-concurrent":         "FBREST_SERVER_MAX_CONCURRENT",
	"server-client-ip-header":       "FBREST_SERVER_CLIENT_IP_HEADER",
	"server-tls-cert":               "FBREST_SERVER_TLS_CERT",
	"server-tls-key":                "FBREST_SERVER_TLS_KEY",
	"otel-traces-endpoint":          "FBREST_OTEL_TRACES_ENDPOINT",
	"otel-traces-sample-ratio":      "FBREST_OTEL_TRACES_SAMPLE_RATIO",
	"otel-service-name":             "FBREST_OTEL_SERVICE_NAME",
	"db-read-tx-reuse":              "FBREST_DB_READ_TX_REUSE",
	"jwt-secret":                    "FBREST_JWT_SECRET",
	"jwt-secret-is-base64":          "FBREST_JWT_SECRET_IS_BASE64",
	"jwt-jwks-url":                  "FBREST_JWT_JWKS_URL",
	"jwt-jwks-refresh":              "FBREST_JWT_JWKS_REFRESH",
	"jwt-cache-max-entries":         "FBREST_JWT_CACHE_MAX_ENTRIES",
	"jwt-aud":                       "FBREST_JWT_AUD",
	"jwt-iss":                       "FBREST_JWT_ISS",
	"jwt-leeway":                    "FBREST_JWT_LEEWAY",
	"db-password-file":              "FBREST_DB_PASSWORD_FILE",
	"jwt-role-claim-key":            "FBREST_JWT_ROLE_CLAIM_KEY",
	"server-host":                   "FBREST_SERVER_HOST",
	"server-port":                   "FBREST_SERVER_PORT",
	"server-request-timeout":        "FBREST_SERVER_REQUEST_TIMEOUT",
	"server-max-body-size":          "FBREST_SERVER_MAX_BODY_SIZE",
	"admin-server-host":             "FBREST_ADMIN_SERVER_HOST",
	"admin-server-token":            "FBREST_ADMIN_SERVER_TOKEN",
	"server-timing-enabled":         "FBREST_SERVER_TIMING_ENABLED",
	"admin-server-port":             "FBREST_ADMIN_SERVER_PORT",
	"admin-pprof":                   "FBREST_ADMIN_PPROF",
	"server-cors-allowed-origins":   "FBREST_SERVER_CORS_ALLOWED_ORIGINS",
	"openapi-server-proxy-uri":      "FBREST_OPENAPI_SERVER_PROXY_URI",
	"openapi-mode":                  "FBREST_OPENAPI_MODE",
	"log-level":                     "FBREST_LOG_LEVEL",
	"audit-log":                     "FBREST_AUDIT_LOG",
	"audit-log-reads":               "FBREST_AUDIT_LOG_READS",
	"audit-log-claims":              "FBREST_AUDIT_LOG_CLAIMS",
	"log-query":                     "FBREST_LOG_QUERY",
	"db-pool-acquisition-timeout":   "FBREST_DB_POOL_ACQUISITION_TIMEOUT",
	"db-pool-max-lifetime":          "FBREST_DB_POOL_MAX_LIFETIME",
	"db-pool-max-idletime":          "FBREST_DB_POOL_MAX_IDLETIME",
	"db-tx-end":                     "FBREST_DB_TX_END",
	"db-root-spec":                  "FBREST_DB_ROOT_SPEC",
	"server-trace-header":           "FBREST_SERVER_TRACE_HEADER",
	"server-unix-socket":            "FBREST_SERVER_UNIX_SOCKET",
	"server-unix-socket-mode":       "FBREST_SERVER_UNIX_SOCKET_MODE",
	"admin-server-unix-socket":      "FBREST_ADMIN_SERVER_UNIX_SOCKET",
	"admin-server-unix-socket-mode": "FBREST_ADMIN_SERVER_UNIX_SOCKET_MODE",
	"server-reuseport":              "FBREST_SERVER_REUSEPORT",
	"client-error-verbosity":        "FBREST_CLIENT_ERROR_VERBOSITY",
	"db-statement-timeout":          "FBREST_DB_STATEMENT_TIMEOUT",
	"server-etag":                   "FBREST_SERVER_ETAG",
	"db-role-statement-timeout":     "FBREST_DB_ROLE_STATEMENT_TIMEOUT",
}

// secretKeys are shown as *** by -dump-config.
var secretKeys = map[string]bool{"jwt-secret": true, "admin-server-token": true}

// Load reads the optional config file, then lets environment variables override it.
func Load(path string) (*Config, error) {
	vals, sections, order, warnings, err := readFile(path)
	if err != nil {
		return nil, err
	}
	var fromEnv []string // databases named only by FBREST_<NAME>__* variables
	for name := range envDatabases() {
		if _, ok := sections[name]; !ok {
			sections[name] = map[string]string{}
			fromEnv = append(fromEnv, name)
		}
	}
	sort.Strings(fromEnv)
	order = append(order, fromEnv...)
	if len(order) == 0 {
		return build(vals, nil, "", warnings)
	}
	return buildMulti(vals, sections, order, warnings)
}

// readFile reads a config file: the settings before the first [name] line,
// and those of each section, keyed by environment variable name.
func readFile(path string) (vals map[string]string, sections map[string]map[string]string, order, warnings []string, err error) {
	vals, sections = map[string]string{}, map[string]map[string]string{}
	if path == "" {
		return vals, sections, nil, nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	line := 0
	cur, section := vals, ""
	for sc.Scan() {
		line++
		t := strings.TrimSpace(sc.Text())
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]") {
			section = strings.TrimSpace(t[1 : len(t)-1])
			if !validDBName(section) {
				return nil, nil, nil, nil, fmt.Errorf("%s:%d: database name %q: use lower-case letters, digits and single underscores, starting with a letter", path, line, section)
			}
			if _, dup := sections[section]; dup {
				return nil, nil, nil, nil, fmt.Errorf("%s:%d: [%s] appears twice", path, line, section)
			}
			cur = map[string]string{}
			sections[section] = cur
			order = append(order, section)
			continue
		}
		k, v, ok := strings.Cut(t, "=")
		if !ok {
			return nil, nil, nil, nil, fmt.Errorf("%s:%d: expected key = value", path, line)
		}
		k = strings.TrimSpace(k)
		if repl, old := deprecated[k]; old {
			warnings = append(warnings, fmt.Sprintf("%s:%d: %s is deprecated, use %s", path, line, k, repl))
			k = repl
		}
		env, known := keys[k]
		if !known {
			return nil, nil, nil, nil, fmt.Errorf("%s:%d: unknown setting %q", path, line, k)
		}
		if section != "" && processKeys[k] {
			return nil, nil, nil, nil, fmt.Errorf("%s:%d: %s applies to the whole server: set it before the first [database] section", path, line, k)
		}
		v = strings.TrimSpace(v)
		if uq, err := strconv.Unquote(v); err == nil {
			v = uq
		} else if len(v) >= 2 && v[0] == '\'' && v[len(v)-1] == '\'' {
			v = v[1 : len(v)-1]
		}
		cur[env] = v
	}
	if err := sc.Err(); err != nil {
		return nil, nil, nil, nil, err
	}
	return vals, sections, order, warnings, nil
}

// build turns settings into a Config. vals are the shared settings; section,
// for a database of several, its own. A database's settings come first
// (FBREST_<NAME>__DB_URI, then its section), then FBREST_DB_URI, then the
// shared part of the file.
func build(vals, section map[string]string, name string, warnings []string) (*Config, error) {
	effective := map[string]string{}
	get := func(env, def string) string {
		// a database's own: FBREST_<NAME>__X, then its section; then shared
		var v string
		ok := false
		if name != "" && name != multiTop {
			if v, ok = os.LookupEnv(dbEnv(name, env)); !ok {
				v, ok = section[env]
			}
		}
		if !ok {
			v, ok = os.LookupEnv(env)
		}
		if !ok {
			if v, ok = vals[env]; !ok {
				v = def
			}
		}
		effective[env] = v
		return v
	}
	// note replaces what get recorded with the value in use, after parsing
	// or defaulting
	note := func(env, v string) { effective[env] = v }
	// an empty value keeps the default: "admin-pprof =" must not enable pprof
	getBool := func(env string, def bool) bool {
		s := strings.TrimSpace(get(env, ""))
		b := def
		if s != "" {
			b = isTrue(s)
		}
		note(env, strconv.FormatBool(b))
		return b
	}
	geti := func(env string, def int) (int, error) {
		s := get(env, "")
		if s == "" {
			note(env, strconv.Itoa(def))
			return def, nil
		}
		n, err := strconv.Atoi(s)
		if err != nil {
			return 0, fmt.Errorf("%s must be an integer: %w", env, err)
		}
		note(env, strconv.Itoa(n))
		return n, nil
	}
	c := &Config{
		DBURI:           get("FBREST_DB_URI", ""),
		DBAnonRole:      get("FBREST_DB_ANON_ROLE", ""),
		DBPreRequest:    get("FBREST_DB_PRE_REQUEST", ""),
		DBReloadEvent:   get("FBREST_DB_RELOAD_EVENT", "fbrest_reload"),
		JWTSecret:       get("FBREST_JWT_SECRET", ""),
		JWTAudience:     get("FBREST_JWT_AUD", ""),
		JWTJWKSURL:      get("FBREST_JWT_JWKS_URL", ""),
		JWTRoleClaim:    get("FBREST_JWT_ROLE_CLAIM_KEY", "role"),
		ServerHost:      get("FBREST_SERVER_HOST", "0.0.0.0"),
		AdminHost:       get("FBREST_ADMIN_SERVER_HOST", "127.0.0.1"),
		CORSOrigins:     get("FBREST_SERVER_CORS_ALLOWED_ORIGINS", "*"),
		OpenAPIProxyURI: get("FBREST_OPENAPI_SERVER_PROXY_URI", ""),
		LogLevel:        get("FBREST_LOG_LEVEL", "info"),
	}
	var err error
	if c.DBPool, err = geti("FBREST_DB_POOL", 10); err != nil {
		return nil, err
	}
	if c.DBMaxRows, err = geti("FBREST_DB_MAX_ROWS", 0); err != nil {
		return nil, err
	}
	if c.DBPreparedStatements, err = geti("FBREST_DB_PREPARED_STATEMENTS", 256); err != nil {
		return nil, err
	}
	if c.DBPreparedStatementsIdle, err = geti("FBREST_DB_PREPARED_STATEMENTS_IDLE", 30); err != nil {
		return nil, err
	}
	if c.JWTJWKSRefresh, err = geti("FBREST_JWT_JWKS_REFRESH", 3600); err != nil {
		return nil, err
	}
	if c.JWTJWKSRefresh < 30 {
		return nil, fmt.Errorf("jwt-jwks-refresh must be at least 30 seconds, got %d", c.JWTJWKSRefresh)
	}
	if c.JWTCacheMaxEntries, err = geti("FBREST_JWT_CACHE_MAX_ENTRIES", 1000); err != nil {
		return nil, err
	}
	if c.JWTCacheMaxEntries < 0 {
		return nil, fmt.Errorf("jwt-cache-max-entries must not be negative, got %d", c.JWTCacheMaxEntries)
	}
	if c.JWTJWKSURL != "" && !strings.HasPrefix(c.JWTJWKSURL, "https://") && !strings.HasPrefix(c.JWTJWKSURL, "http://") {
		return nil, fmt.Errorf("jwt-jwks-url must be an http:// or https:// URL, got %q", c.JWTJWKSURL)
	}
	if c.ServerPort, err = geti("FBREST_SERVER_PORT", 3000); err != nil {
		return nil, err
	}
	if c.AdminPort, err = geti("FBREST_ADMIN_SERVER_PORT", 0); err != nil {
		return nil, err
	}
	if c.ServerTimeout, err = geti("FBREST_SERVER_REQUEST_TIMEOUT", 60); err != nil {
		return nil, err
	}
	if c.ServerMaxBody, err = geti("FBREST_SERVER_MAX_BODY_SIZE", 16); err != nil {
		return nil, err
	}
	if c.ServerMaxBody < 1 {
		return nil, fmt.Errorf("server-max-body-size must be at least 1 (MB), got %d", c.ServerMaxBody)
	}
	c.DBSafeUpdates = getBool("FBREST_DB_SAFE_UPDATES", true)
	c.DBAggregates = getBool("FBREST_DB_AGGREGATES_ENABLED", true)
	c.DBPlan = getBool("FBREST_DB_PLAN_ENABLED", false)
	for _, name := range strings.Split(get("FBREST_DB_SCHEMAS", ""), ",") {
		if name = strings.TrimSpace(name); name != "" {
			c.DBSchemas = append(c.DBSchemas, name)
		}
	}
	for _, name := range strings.Split(get("FBREST_DB_EVENTS", ""), ",") {
		if name = strings.TrimSpace(name); name != "" {
			c.DBEvents = append(c.DBEvents, name)
		}
	}
	for _, role := range strings.Split(get("FBREST_DB_EVENTS_ROLES", ""), ",") {
		if role = strings.TrimSpace(role); role != "" {
			c.DBEventsRoles = append(c.DBEventsRoles, role)
		}
	}
	for _, name := range c.DBEvents {
		// the stream's own message types
		if strings.EqualFold(name, "error") || strings.EqualFold(name, "reset") {
			return nil, fmt.Errorf("db-events: %q is reserved for the stream's own messages; post another name", name)
		}
	}
	if c.AdminHost == "" {
		c.AdminHost = "127.0.0.1"
	}
	c.AdminToken = strings.TrimSpace(get("FBREST_ADMIN_SERVER_TOKEN", ""))
	if strings.HasPrefix(c.AdminToken, "@") {
		b, err := os.ReadFile(c.AdminToken[1:])
		if err != nil {
			return nil, fmt.Errorf("admin-server-token: %w", err)
		}
		c.AdminToken = strings.TrimSpace(string(b))
	}
	if c.AdminToken != "" && len(c.AdminToken) < 16 {
		return nil, fmt.Errorf("admin-server-token must be at least 16 characters")
	}
	if c.AdminPort > 0 && c.AdminPort == c.ServerPort {
		return nil, fmt.Errorf("admin-server-port and server-port must differ, both are %d", c.ServerPort)
	}
	if c.AdminPort > 0 && c.AdminToken == "" && !loopbackHost(c.AdminHost) {
		c.Warnings = append(c.Warnings, fmt.Sprintf("the admin server listens on %s without admin-server-token: anyone who can reach port %d can reload the schema cache and read the metrics", c.AdminHost, c.AdminPort))
	}
	if len(c.DBEventsRoles) > 0 && len(c.DBEvents) == 0 {
		c.Warnings = append(c.Warnings, "db-events-roles is set but db-events is empty: no event is exposed")
	}
	getf := func(env string) (float64, error) {
		s := strings.TrimSpace(get(env, ""))
		if s == "" {
			return 0, nil
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil || f < 0 || math.IsInf(f, 0) || math.IsNaN(f) {
			return 0, fmt.Errorf("%s must be a number of requests per second, got %q", env, s)
		}
		note(env, strconv.FormatFloat(f, 'g', -1, 64))
		return f, nil
	}
	if c.RateLimit, err = getf("FBREST_SERVER_RATE_LIMIT"); err != nil {
		return nil, err
	}
	if c.RateLimitAnon, err = getf("FBREST_SERVER_RATE_LIMIT_ANON"); err != nil {
		return nil, err
	}
	if c.RateBurst, err = geti("FBREST_SERVER_RATE_BURST", 0); err != nil {
		return nil, err
	}
	if c.MaxConcurrent, err = geti("FBREST_SERVER_MAX_CONCURRENT", 0); err != nil {
		return nil, err
	}
	if c.RateBurst < 0 || c.MaxConcurrent < 0 {
		return nil, fmt.Errorf("server-rate-burst and server-max-concurrent must not be negative")
	}
	c.ClientIPHeader = strings.TrimSpace(get("FBREST_SERVER_CLIENT_IP_HEADER", ""))
	if c.MaxConcurrent > 0 && c.MaxConcurrent >= c.DBPool {
		c.Warnings = append(c.Warnings, fmt.Sprintf("server-max-concurrent (%d) is not below db-pool (%d): one client can still use every connection", c.MaxConcurrent, c.DBPool))
	}
	c.TLSCert = strings.TrimSpace(get("FBREST_SERVER_TLS_CERT", ""))
	c.TLSKey = strings.TrimSpace(get("FBREST_SERVER_TLS_KEY", ""))
	if (c.TLSCert == "") != (c.TLSKey == "") {
		return nil, fmt.Errorf("server-tls-cert and server-tls-key must be set together")
	}
	// traces: our settings first, then the standard OpenTelemetry variables
	c.OTelEndpoint = strings.TrimSpace(get("FBREST_OTEL_TRACES_ENDPOINT", ""))
	if c.OTelEndpoint == "" {
		c.OTelEndpoint = strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT"))
	}
	if c.OTelEndpoint == "" {
		if base := strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT")); base != "" {
			c.OTelEndpoint = strings.TrimRight(base, "/") + "/v1/traces"
		}
	}
	if c.OTelEndpoint != "" && !strings.HasPrefix(c.OTelEndpoint, "http://") && !strings.HasPrefix(c.OTelEndpoint, "https://") {
		return nil, fmt.Errorf("otel-traces-endpoint must be an http:// or https:// URL, got %q", c.OTelEndpoint)
	}
	note("FBREST_OTEL_TRACES_ENDPOINT", c.OTelEndpoint)
	c.OTelHeaders = os.Getenv("OTEL_EXPORTER_OTLP_TRACES_HEADERS")
	if c.OTelHeaders == "" {
		c.OTelHeaders = os.Getenv("OTEL_EXPORTER_OTLP_HEADERS")
	}
	c.OTelServiceName = get("FBREST_OTEL_SERVICE_NAME", "")
	if c.OTelServiceName == "" {
		c.OTelServiceName = os.Getenv("OTEL_SERVICE_NAME")
	}
	if c.OTelServiceName == "" {
		c.OTelServiceName = "firebirdrest"
	}
	note("FBREST_OTEL_SERVICE_NAME", c.OTelServiceName)
	c.OTelSampleRatio = 1
	if s := strings.TrimSpace(get("FBREST_OTEL_TRACES_SAMPLE_RATIO", "")); s != "" {
		f, err := strconv.ParseFloat(s, 64)
		if err != nil || f < 0 || f > 1 {
			return nil, fmt.Errorf("otel-traces-sample-ratio must be a number from 0 to 1, got %q", s)
		}
		c.OTelSampleRatio = f
	}
	note("FBREST_OTEL_TRACES_SAMPLE_RATIO", strconv.FormatFloat(c.OTelSampleRatio, 'g', -1, 64))
	c.JWTSecretIsBase64 = getBool("FBREST_JWT_SECRET_IS_BASE64", false)
	c.ServerTiming = getBool("FBREST_SERVER_TIMING_ENABLED", false)
	c.AdminPprof = getBool("FBREST_ADMIN_PPROF", false)
	c.DBReadTxFresh = !getBool("FBREST_DB_READ_TX_REUSE", true)
	c.OpenAPIMode = strings.ToLower(get("FBREST_OPENAPI_MODE", "follow-privileges"))
	switch c.OpenAPIMode {
	case "follow-privileges", "ignore-privileges", "disabled":
	default:
		return nil, fmt.Errorf("openapi-mode must be follow-privileges, ignore-privileges or disabled, got %q", c.OpenAPIMode)
	}
	c.DBRequestContext = strings.ToLower(get("FBREST_DB_REQUEST_CONTEXT", "auto"))
	switch c.DBRequestContext {
	case "auto", "always", "never":
	default:
		return nil, fmt.Errorf("db-request-context must be auto, always or never, got %q", c.DBRequestContext)
	}
	if c.DBPoolAcquireTimeout, err = geti("FBREST_DB_POOL_ACQUISITION_TIMEOUT", 10); err != nil {
		return nil, err
	}
	if c.DBPoolMaxLifetime, err = geti("FBREST_DB_POOL_MAX_LIFETIME", 1800); err != nil {
		return nil, err
	}
	if c.DBPoolMaxIdle, err = geti("FBREST_DB_POOL_MAX_IDLETIME", 300); err != nil {
		return nil, err
	}
	if c.DBPoolAcquireTimeout < 0 || c.DBPoolMaxLifetime < 0 || c.DBPoolMaxIdle < 0 {
		return nil, fmt.Errorf("db-pool-acquisition-timeout, db-pool-max-lifetime and db-pool-max-idletime must not be negative")
	}
	c.ETag = getBool("FBREST_SERVER_ETAG", true)
	c.AuditLog = strings.TrimSpace(get("FBREST_AUDIT_LOG", ""))
	c.AuditLogReads = getBool("FBREST_AUDIT_LOG_READS", false)
	for _, k := range strings.Split(get("FBREST_AUDIT_LOG_CLAIMS", "sub"), ",") {
		if k = strings.TrimSpace(k); k != "" {
			c.AuditLogClaims = append(c.AuditLogClaims, k)
		}
	}
	st := strings.TrimSpace(get("FBREST_DB_STATEMENT_TIMEOUT", "0"))
	if c.DBStatementTimeout, err = parseSeconds(st); err != nil {
		return nil, fmt.Errorf("db-statement-timeout: %w", err)
	}
	note("FBREST_DB_STATEMENT_TIMEOUT", formatSeconds(c.DBStatementTimeout))
	rst := get("FBREST_DB_ROLE_STATEMENT_TIMEOUT", "")
	if c.DBRoleStatementTimeouts, err = parseRoleTimeouts(rst); err != nil {
		return nil, fmt.Errorf("db-role-statement-timeout: %w", err)
	}
	c.DBTxEnd = strings.ToLower(strings.TrimSpace(get("FBREST_DB_TX_END", "commit-allow-override")))
	switch c.DBTxEnd {
	case "commit", "commit-allow-override", "rollback", "rollback-allow-override":
	default:
		return nil, fmt.Errorf("db-tx-end must be commit, commit-allow-override, rollback or rollback-allow-override, got %q", c.DBTxEnd)
	}
	note("FBREST_DB_TX_END", c.DBTxEnd)
	if strings.HasPrefix(c.DBTxEnd, "rollback") {
		c.Warnings = append(c.Warnings, "db-tx-end = "+c.DBTxEnd+": every transaction is rolled back, nothing is ever saved")
	}
	c.DBRootSpec = strings.TrimSpace(get("FBREST_DB_ROOT_SPEC", ""))
	// PostgREST 14+ takes a boolean; "all" and "disabled" are ours
	switch q := strings.ToLower(strings.TrimSpace(get("FBREST_LOG_QUERY", "false"))); q {
	case "", "disabled", "false", "off", "no", "0":
	case "all", "main-query", "true", "on", "yes", "1":
		c.LogQuery = true
	default:
		return nil, fmt.Errorf("log-query must be true or false, got %q", q)
	}
	note("FBREST_LOG_QUERY", strconv.FormatBool(c.LogQuery))
	c.TraceHeader = strings.TrimSpace(get("FBREST_SERVER_TRACE_HEADER", ""))
	if c.TraceHeader != "" && !validHeaderName(c.TraceHeader) {
		return nil, fmt.Errorf("server-trace-header must be a header name such as X-Request-Id, got %q", c.TraceHeader)
	}
	c.UnixSocket = strings.TrimSpace(get("FBREST_SERVER_UNIX_SOCKET", ""))
	if c.UnixSocketMode, err = socketMode(get("FBREST_SERVER_UNIX_SOCKET_MODE", "660"), "server-unix-socket-mode"); err != nil {
		return nil, err
	}
	c.AdminUnixSocket = strings.TrimSpace(get("FBREST_ADMIN_SERVER_UNIX_SOCKET", ""))
	if c.AdminUnixSocketMode, err = socketMode(get("FBREST_ADMIN_SERVER_UNIX_SOCKET_MODE", "660"), "admin-server-unix-socket-mode"); err != nil {
		return nil, err
	}
	if c.AdminUnixSocket != "" && c.AdminUnixSocket == c.UnixSocket {
		return nil, fmt.Errorf("server-unix-socket and admin-server-unix-socket must differ")
	}
	c.ReusePort = getBool("FBREST_SERVER_REUSEPORT", false)
	c.ClientErrorVerbosity = strings.ToLower(strings.TrimSpace(get("FBREST_CLIENT_ERROR_VERBOSITY", "verbose")))
	switch c.ClientErrorVerbosity {
	case "verbose", "minimal":
	default:
		return nil, fmt.Errorf("client-error-verbosity must be verbose or minimal, got %q", c.ClientErrorVerbosity)
	}
	note("FBREST_CLIENT_ERROR_VERBOSITY", c.ClientErrorVerbosity)
	if c.UnixSocket != "" && c.TLSCert != "" {
		c.Warnings = append(c.Warnings, "server-unix-socket is set with TLS: clients must speak HTTPS over the socket")
	}
	if c.DBURI == "" && name != multiTop {
		if name != "" {
			return nil, fmt.Errorf("db-uri (FBREST_%s__DB_URI) is required in [%s]", strings.ToUpper(name), name)
		}
		return nil, fmt.Errorf("db-uri (FBREST_DB_URI) is required, e.g. user:password@localhost:3050/var/lib/firebird/data/app.fdb")
	}
	c.DBURIRead = strings.TrimSpace(get("FBREST_DB_URI_READ", ""))
	if pf := strings.TrimSpace(get("FBREST_DB_PASSWORD_FILE", "")); pf != "" {
		if c.DBURI, err = withPasswordFile(c.DBURI, pf); err != nil {
			return nil, err
		}
		// the replica takes the same password unless its URI has one
		if at := strings.Index(c.DBURIRead, "@"); at > 0 && !strings.Contains(c.DBURIRead[:at], ":") {
			if c.DBURIRead, err = withPasswordFile(c.DBURIRead, pf); err != nil {
				return nil, err
			}
		}
	}
	if c.DBURIRead != "" && c.DBURIRead == c.DBURI {
		c.Warnings = append(c.Warnings, "db-uri-read is the same as db-uri: reads gain nothing")
	}
	for _, iss := range strings.Split(get("FBREST_JWT_ISS", ""), ",") {
		if iss = strings.TrimSpace(iss); iss != "" {
			c.JWTIssuers = append(c.JWTIssuers, iss)
		}
	}
	if c.JWTLeeway, err = geti("FBREST_JWT_LEEWAY", 0); err != nil {
		return nil, err
	}
	if c.JWTLeeway < 0 || c.JWTLeeway > 300 {
		return nil, fmt.Errorf("jwt-leeway must be between 0 and 300 seconds, got %d", c.JWTLeeway)
	}
	if c.JWTJWKSURL != "" && c.JWTAudience == "" {
		warnings = append(warnings, "jwt-jwks-url is set without jwt-aud: tokens the provider issued for any other application are accepted too")
	}
	if c.JWTSecret == "" && c.JWTJWKSURL == "" && c.DBAnonRole == "" {
		warnings = append(warnings, "neither jwt-secret, jwt-jwks-url nor db-anon-role is set: every request will be refused")
	}
	if c.JWTSecret != "" && !strings.HasPrefix(c.JWTSecret, "@") && !strings.HasPrefix(strings.TrimSpace(c.JWTSecret), "-----BEGIN") &&
		!strings.HasPrefix(strings.TrimSpace(c.JWTSecret), "{") && len(c.JWTSecret) < 32 {
		warnings = append(warnings, "jwt-secret is shorter than 32 characters: use a longer random secret")
	}
	if c.CORSOrigins == "*" {
		warnings = append(warnings, "server-cors-allowed-origins is \"*\": any website may call the API from a browser (without credentials)")
	}
	// warnings collected while reading the file come first, then those
	// added while checking the settings
	c.Warnings = append(warnings, c.Warnings...)
	c.effective = map[string]string{}
	for key, env := range keys {
		if v, ok := effective[env]; ok {
			c.effective[key] = v
		}
	}
	return c, nil
}

// Dump returns the settings in use as a config file, sorted by key, with
// secrets and the database password hidden: what -dump-config prints.
func (c *Config) Dump() string {
	if len(c.Databases) > 0 {
		return c.dumpMulti()
	}
	var sb strings.Builder
	writeKeys(&sb, c.effective, func(string) bool { return true })
	return sb.String()
}

// socketMode parses octal permissions for a Unix socket file.
func socketMode(s, key string) (uint32, error) {
	s = strings.TrimSpace(s)
	mode, err := strconv.ParseUint(s, 8, 32)
	if err != nil || mode > 0o777 || mode&0o600 != 0o600 {
		return 0, fmt.Errorf("%s must be octal permissions from 600 to 777 that let the owner read and write, got %q", key, s)
	}
	return uint32(mode), nil
}

// validHeaderName reports whether s is an HTTP header field name (a token).
func validHeaderName(s string) bool {
	for _, r := range s {
		if r > 126 || r <= 32 || strings.ContainsRune("\"(),/:;<=>?@[\\]{}", r) {
			return false
		}
	}
	return s != ""
}

func isTrue(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "false", "0", "off", "no":
		return false
	}
	return true
}

// loopbackHost reports whether a listen address only accepts local connections.
func loopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

// withPasswordFile puts the password read from file into dsn, which must
// name the user but no password: "authenticator@host/db". The password is
// percent-encoded, since the driver reads the DSN as a URL.
func withPasswordFile(dsn, file string) (string, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return "", fmt.Errorf("db-password-file: %w", err)
	}
	pass := strings.TrimRight(string(b), "\r\n")
	if pass == "" {
		return "", fmt.Errorf("db-password-file: %s is empty", file)
	}
	at := strings.Index(dsn, "@")
	if at <= 0 {
		return "", fmt.Errorf("db-password-file: db-uri must start with the user name, e.g. authenticator@localhost:3050/data/app.fdb")
	}
	user := dsn[:at]
	if strings.Contains(user, ":") {
		return "", fmt.Errorf("db-password-file is set but db-uri has a password too; remove it from db-uri")
	}
	if u, err := url.PathUnescape(user); err == nil {
		user = u
	}
	return url.UserPassword(user, pass).String() + dsn[at:], nil
}

// StatementTimeout returns the statement timeout for a role: its own from
// db-role-statement-timeout, or db-statement-timeout.
func (c *Config) StatementTimeout(role string) time.Duration {
	if d, ok := c.DBRoleStatementTimeouts[strings.ToUpper(role)]; ok {
		return d
	}
	return c.DBStatementTimeout
}

// parseSeconds reads a number of seconds, fractions allowed, to the
// millisecond Firebird counts in.
func parseSeconds(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || f < 0 || math.IsInf(f, 0) || math.IsNaN(f) || f > 86400*24 {
		return 0, fmt.Errorf("expected a number of seconds, got %q", s)
	}
	return time.Duration(math.Round(f*1000)) * time.Millisecond, nil
}

func formatSeconds(d time.Duration) string {
	return strconv.FormatFloat(d.Seconds(), 'f', -1, 64)
}

// parseRoleTimeouts reads "web_anon=2, reports=120".
func parseRoleTimeouts(s string) (map[string]time.Duration, error) {
	out := map[string]time.Duration{}
	for _, item := range strings.Split(s, ",") {
		if strings.TrimSpace(item) == "" {
			continue
		}
		role, secs, ok := strings.Cut(item, "=")
		role = strings.TrimSpace(role)
		if !ok || !roleIdent.MatchString(role) {
			return nil, fmt.Errorf("expected role=seconds, got %q", strings.TrimSpace(item))
		}
		d, err := parseSeconds(secs)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", role, err)
		}
		out[strings.ToUpper(role)] = d
	}
	return out, nil
}

var roleIdent = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_$]{0,62}$`)
