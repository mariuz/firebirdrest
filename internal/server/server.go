// Package server implements the HTTP API.
package server

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/nakagami/firebirdsql"

	"github.com/mariuz/firebirdrest/internal/config"
	"github.com/mariuz/firebirdrest/internal/query"
	"github.com/mariuz/firebirdrest/internal/schema"
)

// Server serves the REST API for one Firebird database.
type Server struct {
	cfg     atomic.Pointer[config.Config] // replaced on SIGHUP (Apply)
	base    *sql.DB                       // connection without a role, used to read the schema
	catalog atomic.Pointer[schema.Catalog]
	log     *slog.Logger
	m       *metrics
	jwt     atomic.Pointer[jwtVerifier]

	mu    sync.Mutex
	pools map[string]*rolePool
	basep *rolePool

	events  *eventHub               // nil unless db-events is set
	limits  atomic.Pointer[limiter] // nil unless a rate or concurrency limit is set
	pruning sync.Once

	replicaWarned atomic.Int64             // when a replica failure was last logged (Unix seconds)
	auditl        atomic.Pointer[auditLog] // nil unless audit-log is set
	auditWarned   atomic.Int64             // when an audit write failure was last logged
	tracer        *tracer                  // nil unless otel-traces-endpoint is set
}

// rolePool is the connection pool of one Firebird role plus its statement cache.
type rolePool struct {
	read  bool // on the read replica (db-uri-read)
	db    *sql.DB
	cache *stmtCache // nil when db-prepared-statements = false
	reads readTxPool // idle read-only transactions (readtx.go)
}

func (s *Server) newRolePool(db *sql.DB) *rolePool {
	rp := &rolePool{db: db}
	if s.conf().DBPreparedStatements > 0 {
		rp.cache = newStmtCache(db, s.conf().DBPreparedStatements, time.Duration(s.conf().DBPreparedStatementsIdle)*time.Second)
	}
	return rp
}

// New opens the database and loads the schema cache.
func New(ctx context.Context, cfg *config.Config, log *slog.Logger) (*Server, error) {
	db, err := openPool(cfg, cfg.DBURI, "", 0)
	if err != nil {
		return nil, err
	}
	s := &Server{base: db, log: log, pools: map[string]*rolePool{}, m: newMetrics()}
	s.cfg.Store(cfg)
	jv, err := newJWTVerifier(cfg, log, s.m)
	if err != nil {
		db.Close()
		return nil, err
	}
	s.jwt.Store(jv)
	al, err := openAuditLog(cfg.AuditLog)
	if err != nil {
		jv.close()
		db.Close()
		return nil, err
	}
	s.auditl.Store(al)
	s.basep = s.newRolePool(db)
	if err := s.Reload(ctx); err != nil {
		db.Close()
		return nil, err
	}
	if cfg.DBStatementTimeout > 0 || len(cfg.DBRoleStatementTimeouts) > 0 {
		if v := s.catalog.Load().Version; schema.MajorVersion(v) < 4 {
			log.Warn("db-statement-timeout needs Firebird 4 or later; this server is " + v + ": statements run without a limit")
		}
	}
	if who := privilegedLogin(ctx, db, s.catalog.Load().Version); who != "" {
		log.Warn("connected as " + who + ", which bypasses every GRANT: every request can read and change everything; connect as a user without privileges of its own (see Security and roles)")
	}
	if cfg.OTelEndpoint != "" {
		s.tracer = newTracer(cfg.OTelEndpoint, parseOTLPHeaders(cfg.OTelHeaders), cfg.OTelServiceName, cfg.OTelSampleRatio, log)
	}
	s.setLimiter(cfg)
	s.startEvents()
	return s, nil
}

// Reload re-reads the schema cache.
func (s *Server) Reload(ctx context.Context) error {
	start := time.Now()
	cat, err := schema.LoadCatalog(ctx, s.base, s.conf().DBSchemas)
	s.m.reloads.Add(1)
	if err != nil {
		s.m.reloadErrors.Add(1)
		return fmt.Errorf("loading schema: %w", err)
	}
	s.catalog.Store(cat)
	s.m.lastLoadNanos.Store(int64(time.Since(start)))
	s.m.lastLoadAt.Store(time.Now().Unix())
	s.jwtv().clearCache()
	// cached statements may refer to objects that were just altered
	s.mu.Lock()
	for _, rp := range append(s.poolList(), s.basep) {
		if rp != nil && rp.cache != nil {
			rp.cache.clear()
		}
	}
	s.mu.Unlock()
	for _, sc := range cat.Schemas {
		s.log.Info("schema cache loaded", "firebird", cat.Version, "schema", sc.Name, "relations", len(sc.Relations),
			"routines", len(sc.Routines), "foreign_keys", len(sc.ForeignKeys),
			"request_context", s.conf().DBRequestContext == "always" || s.conf().DBRequestContext != "never" && sc.UsesRequestContext,
			"took", time.Since(start).Round(time.Millisecond))
	}
	return nil
}

// Close releases all connections.
func (s *Server) Close() {
	if s.events != nil {
		s.events.close()
	}
	s.tracer.close()
	s.jwtv().close()
	s.setAudit(nil)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range append(s.poolList(), s.basep) {
		p.closeReads()
		if p.cache != nil {
			p.cache.close()
		}
		if p.db != s.base {
			p.db.Close()
		}
	}
	s.base.Close()
}

// Ready reports whether the database answers.
func (s *Server) Ready(ctx context.Context) error {
	return s.base.PingContext(ctx)
}

func withParam(dsn, key, value string) string {
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	return dsn + sep + key + "=" + url.QueryEscape(value)
}

func openPool(cfg *config.Config, dsn, role string, stmtTimeout time.Duration) (*sql.DB, error) {
	if role != "" {
		dsn = withParam(dsn, "role", role)
	}
	db, err := sql.Open("firebirdsql", dsn)
	if err != nil {
		return nil, err
	}
	if stmtTimeout > 0 {
		base, err := db.Driver().(driver.DriverContext).OpenConnector(dsn)
		db.Close()
		if err != nil {
			return nil, err
		}
		db = sql.OpenDB(initConnector{base, fmt.Sprintf("SET STATEMENT TIMEOUT %d MILLISECOND", stmtTimeout.Milliseconds())})
	}
	db.SetMaxOpenConns(cfg.DBPool)
	db.SetMaxIdleConns(cfg.DBPool)
	db.SetConnMaxIdleTime(time.Duration(cfg.DBPoolMaxIdle) * time.Second)
	db.SetConnMaxLifetime(time.Duration(cfg.DBPoolMaxLifetime) * time.Second)
	return db, nil
}

// initConnector runs a statement on each new connection, such as SET
// STATEMENT TIMEOUT, which lasts for the connection's life.
type initConnector struct {
	driver.Connector
	init string
}

func (c initConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	ex, ok := conn.(driver.ExecerContext)
	if !ok {
		conn.Close()
		return nil, fmt.Errorf("the driver cannot run %q", c.init)
	}
	if _, err := ex.ExecContext(ctx, c.init, nil); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

// statementTimeout is the role's statement timeout, 0 on Firebird 3, which
// has none.
func (s *Server) statementTimeout(role string) time.Duration {
	if cat := s.catalog.Load(); cat == nil || schema.MajorVersion(cat.Version) < 4 {
		return 0
	}
	return s.conf().StatementTimeout(role)
}

var roleName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_$]{0,62}$`)

// pool returns the connection pool for a Firebird role, creating it on first use.
// Firebird silently falls back to no role when the user is not granted the
// requested one, so the effective CURRENT_ROLE is checked before use.
func (s *Server) poolList() []*rolePool {
	out := make([]*rolePool, 0, len(s.pools))
	for _, p := range s.pools {
		out = append(out, p)
	}
	return out
}

func (s *Server) pool(ctx context.Context, role string) (*rolePool, error) {
	return s.poolOn(ctx, role, false)
}

// readPool returns the role's pool on the read replica (db-uri-read), or
// on the primary when there is none or it can't be reached.
func (s *Server) readPool(ctx context.Context, role string) (*rolePool, error) {
	if s.conf().DBURIRead == "" || role == "" {
		return s.pool(ctx, role)
	}
	p, err := s.poolOn(ctx, role, true)
	if err != nil && replicaUnreachable(err) && ctx.Err() == nil {
		s.replicaDown(err)
		return s.pool(ctx, role)
	}
	return p, err
}

// replicaDown counts a read sent to the primary because the replica failed,
// and logs it at most once a minute.
func (s *Server) replicaDown(err error) {
	s.m.replicaFallbacks.Add(1)
	now := time.Now().Unix()
	if last := s.replicaWarned.Load(); now-last >= 60 && s.replicaWarned.CompareAndSwap(last, now) {
		s.log.Warn("db-uri-read cannot be reached; reading from db-uri", "err", err)
	}
}

func (s *Server) poolOn(ctx context.Context, role string, read bool) (*rolePool, error) {
	if role == "" {
		return s.basep, nil
	}
	// Firebird folds unquoted role names to upper case, so "web_user" and
	// "WEB_USER" are one role and share a pool
	key := strings.ToUpper(role)
	dsn := s.conf().DBURI
	if read {
		key += readKey
		dsn = s.conf().DBURIRead
	}
	s.mu.Lock()
	if p, ok := s.pools[key]; ok {
		s.mu.Unlock()
		return p, nil
	}
	s.mu.Unlock()
	// opened without the lock: the round trips must not stall other roles
	p, err := openPool(s.conf(), dsn, role, s.statementTimeout(role))
	if err != nil {
		return nil, err
	}
	var current string
	if err := p.QueryRowContext(ctx, `SELECT CURRENT_ROLE FROM RDB$DATABASE`).Scan(&current); err != nil {
		p.Close()
		return nil, err
	}
	if !strings.EqualFold(strings.TrimSpace(current), role) {
		p.Close()
		return nil, &query.Error{Status: 403, Code: "FBRST300",
			Message: fmt.Sprintf("role %q is not granted to the database user", role),
			Hint:    fmt.Sprintf("GRANT %s TO USER <authenticator>", role)}
	}
	rp := s.newRolePool(p)
	rp.read = read
	s.mu.Lock()
	defer s.mu.Unlock()
	if other, ok := s.pools[key]; ok { // another request opened it meanwhile
		if rp.cache != nil {
			rp.cache.close()
		}
		p.Close()
		return other, nil
	}
	s.pools[key] = rp
	return rp, nil
}

// reqCtx carries per-request state.
type reqCtx struct {
	w      http.ResponseWriter
	r      *http.Request
	sc     *schema.Schema
	role   string
	anon   bool
	claims map[string]any
	prefer prefer
	tx     *cachedTx
	status int
	plan   *planCapture // set for Accept: application/vnd.pgrst.plan
	timing timing
	rawCol *schema.Column // the single selected column, for raw responses
	// traceHeader is server-trace-header, also exposed to SQL as request.header.<name>
	traceHeader string
	// respond: the request may reach an object that sets response.status or
	// response.headers, which are then read after its statements
	respond bool
	// for the audit log: the rows a write changed (when wrote is set), and
	// how its transaction ended
	rows      int64
	wrote     bool
	txOutcome string
}

// changed records the rows a write changed, for the audit log.
func (rc *reqCtx) changed(n int64) { rc.rows, rc.wrote = n, true }

// ServeHTTP routes requests.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	var slot *auditSlot
	if s.auditl.Load() != nil {
		r, slot = withAuditSlot(r)
	}
	rw := &statusWriter{ResponseWriter: w, status: 200}
	errCode := ""
	// responses are data, never documents: stop browsers from sniffing a
	// type or running anything a value may contain
	rw.Header().Set("X-Content-Type-Options", "nosniff")
	rw.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	// what a cached response depends on besides the URL
	rw.Header().Set("Vary", "Accept, Prefer, Range, Accept-Profile, Authorization")
	var traceVal string
	if s.conf().TraceHeader != "" {
		if traceVal = r.Header.Get(s.conf().TraceHeader); traceVal != "" {
			rw.Header().Set(s.conf().TraceHeader, traceVal)
		}
	}
	sp := s.tracer.startRequest(r, start)
	if sp != nil {
		r = r.WithContext(context.WithValue(r.Context(), spanCtxKey{}, sp))
		if s.conf().TraceHeader != "" && r.Header.Get(s.conf().TraceHeader) != "" {
			sp.set("http.request.header."+strings.ToLower(s.conf().TraceHeader), r.Header.Get(s.conf().TraceHeader))
		}
	}
	if s.conf().ServerTimeout > 0 && !isEventStream(r) {
		ctx, cancel := context.WithTimeout(r.Context(), time.Duration(s.conf().ServerTimeout)*time.Second)
		defer cancel()
		r = r.WithContext(ctx)
	}
	defer func() {
		if rec := recover(); rec != nil {
			s.log.Error("panic", "err", rec, "path", r.URL.Path)
			errCode = "FBRST000"
			writeError(rw, &query.Error{Status: 500, Code: errCode, Message: "internal server error"})
		}
		s.m.request(r.Method, rw.status, time.Since(start), errCode)
		if sp != nil {
			sp.set("http.response.status_code", int64(rw.status))
			if errCode != "" {
				sp.set("error.type", errCode)
			}
			if rw.status >= 500 {
				sp.fail(errCode)
			}
			sp.finish(time.Now())
		}
		attrs := []any{"method", r.Method, "path", r.URL.Path, "status", rw.status, "took", time.Since(start).Round(time.Microsecond)}
		traceID := ""
		if sp != nil {
			traceID = hex.EncodeToString(sp.trace[:])
			attrs = append(attrs, "trace_id", traceID)
		}
		if traceVal != "" {
			attrs = append(attrs, strings.ToLower(s.conf().TraceHeader), traceVal)
		}
		s.log.Info("request", attrs...)
		if slot != nil {
			s.audit(r, slot, rw.status, errCode, start, traceID, traceVal)
		}
	}()
	s.cors(rw, r)
	if r.Method == http.MethodOptions {
		rw.Header().Set("Allow", "OPTIONS,GET,HEAD,POST,PUT,PATCH,DELETE")
		rw.WriteHeader(http.StatusOK)
		return
	}
	if err := s.handle(rw, r); err != nil {
		e := toAPIError(err)
		errCode = e.Code
		if e.Status >= 500 {
			// the client gets a generic message; the cause goes to the log
			s.log.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
		}
		if s.conf().ClientErrorVerbosity == "minimal" && (e.Details != "" || e.Hint != "") {
			c := *e
			c.Details, c.Hint = "", ""
			e = &c
		}
		writeError(rw, e)
	}
}

func (s *Server) cors(w http.ResponseWriter, r *http.Request) {
	origin := r.Header.Get("Origin")
	if origin == "" || s.conf().CORSOrigins == "" {
		return
	}
	h := w.Header()
	if s.conf().CORSOrigins == "*" {
		// any origin, without credentials: a reflected origin plus
		// Allow-Credentials would let any site read responses with a
		// browser-stored credential
		h.Set("Access-Control-Allow-Origin", "*")
	} else {
		allowed := false
		for _, o := range strings.Split(s.conf().CORSOrigins, ",") {
			if strings.TrimSpace(o) == origin {
				allowed = true
			}
		}
		if !allowed {
			return
		}
		h.Set("Access-Control-Allow-Origin", origin)
		h.Set("Access-Control-Allow-Credentials", "true")
		if v := h.Get("Vary"); v != "" {
			h.Set("Vary", v+", Origin")
		} else {
			h.Set("Vary", "Origin")
		}
	}
	expose := "Content-Encoding, Content-Location, Content-Range, Content-Type, Date, Location, Server, Transfer-Encoding, Range-Unit, Preference-Applied, Content-Profile, Retry-After"
	if s.conf().TraceHeader != "" {
		expose += ", " + s.conf().TraceHeader
	}
	h.Set("Access-Control-Expose-Headers", expose)
	if r.Method == http.MethodOptions {
		h.Set("Access-Control-Allow-Methods", "GET, POST, PATCH, PUT, DELETE, OPTIONS, HEAD")
		h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Accept, Accept-Language, Content-Language, Prefer, Range, Accept-Profile, Content-Profile")
		h.Set("Access-Control-Max-Age", "86400")
	}
}

func (s *Server) handle(w http.ResponseWriter, r *http.Request) (err error) {
	cat := s.catalog.Load()
	sc, err := pickSchema(cat, r)
	if err != nil {
		return err
	}
	if len(cat.Schemas) > 1 {
		w.Header().Set("Content-Profile", sc.Name)
	}
	path := strings.Trim(r.URL.Path, "/")
	parts := strings.Split(path, "/")
	for i := range parts {
		if u, err := url.PathUnescape(parts[i]); err == nil && utf8.ValidString(u) {
			parts[i] = u
		}
	}

	if sp := spanFrom(r.Context()); sp != nil {
		if name := s.conf().Name; name != "" {
			sp.set("firebirdrest.database", name)
		}
		route := "/" + parts[0]
		switch {
		case path == "":
			route = "/"
		case parts[0] == "rpc" && len(parts) == 2:
			route = "/rpc/" + parts[1]
		case parts[0] == "events":
			route = "/events"
		case len(parts) > 1:
			route = "/" + path
		}
		sp.set("http.route", route)
		sp.setName(r.Method + " " + route)
		if len(cat.Schemas) > 1 {
			sp.set("firebirdrest.schema", sc.Name)
		}
	}
	if path == "" {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			return &query.Error{Status: 405, Code: "FBRST117", Message: "only GET is allowed on /"}
		}
		if s.conf().DBRootSpec != "" {
			return s.rootSpec(w, r, sc)
		}
		return s.serveOpenAPI(w, r, sc)
	}

	if normalizeAccept(r) {
		r = r.WithContext(query.WithStripNulls(r.Context()))
	}
	rc := &reqCtx{w: w, r: r, sc: sc, prefer: parsePrefer(r.Header.Values("Prefer")), traceHeader: s.conf().TraceHeader}
	if slot := auditSlotFrom(r.Context()); slot != nil {
		slot.rc = rc
	}
	if s.conf().ServerTiming {
		defer func() {
			if err != nil { // a success adds it when the response is sent
				w.Header().Set("Server-Timing", rc.timing.header())
			}
		}()
	}
	if err := rc.prefer.check(); err != nil {
		return err
	}
	if err := rc.prefer.txEnd(s.conf().DBTxEnd); err != nil {
		return err
	}
	if err := s.readRequestBody(rc); err != nil {
		return err
	}
	jwtStart := time.Now()
	var jsp *span
	if r.Header.Get("Authorization") != "" {
		jsp = spanFrom(r.Context()).child("jwt", 1, jwtStart)
	}
	err = s.authenticate(rc)
	since(&rc.timing.jwt, jwtStart)
	if err != nil {
		jsp.fail(toAPIError(err).Code)
		jsp.finish(time.Now())
		return err
	}
	jsp.finish(time.Now())
	if sp := spanFrom(r.Context()); sp != nil {
		sp.set("firebirdrest.role", rc.role)
	}
	if l := s.limits.Load(); l != nil {
		release, err := l.admit(rc, parts[0] == "events")
		if err != nil {
			var le *limitError
			if errors.As(err, &le) {
				w.Header().Set("Retry-After", strconv.Itoa(le.retry))
			}
			return err
		}
		if release != nil {
			defer release()
		}
	}
	if parts[0] == "events" {
		if len(parts) != 2 {
			return &query.Error{Status: 404, Code: "FBRST136", Message: "no event named",
				Hint: "GET /events/<name>[,<name>...]"}
		}
		return s.streamEvents(rc, parts[1])
	}
	if rc.prefer.loc != nil {
		if !hasTimeZones(sc.Version) {
			// Firebird 3 has no time zone support: nothing to apply
			rc.prefer.dropApplied("timezone")
			rc.prefer.timezone, rc.prefer.loc = "", nil
		} else {
			rc.r = rc.r.WithContext(query.WithTimeZone(rc.r.Context(), rc.prefer.loc))
		}
	}
	if rawType(r, mimeJSON, mimeObject, mimeCSV) != "" {
		// one value sent as is: keep binary values as bytes, not base64
		rc.r = rc.r.WithContext(query.WithRawBinary(rc.r.Context()))
	}
	if format := planFormat(r); format != "" {
		if err := s.startPlan(rc, format); err != nil {
			return err
		}
	}
	err = s.route(rc, parts)
	if err == nil && rc.plan != nil {
		if f := s.timingHeader(rc); f != nil {
			f(w.Header())
		}
		return rc.plan.write(w)
	}
	if err != nil && rc.anon {
		// like PostgREST: permission errors for anonymous requests ask for credentials
		if e := toAPIError(err); e.Status == 403 {
			e.Status = 401
			return e
		}
	}
	return err
}

func (s *Server) route(rc *reqCtx, parts []string) error {
	sc, r := rc.sc, rc.r

	switch {
	case len(parts) == 2 && parts[0] == "rpc":
		rt := sc.Routine(parts[1])
		if rt == nil {
			return &query.Error{Status: 404, Code: "FBRST202",
				Message: fmt.Sprintf("could not find the procedure or function %q in the schema cache", parts[1])}
		}
		rc.respond = rt.SetsResponse || s.preRequestResponds(sc)
		return s.withTx(rc, readOnly(r.Method), func() error { return s.rpc(rc, rt) })
	case len(parts) == 1:
		rel := sc.Relation(parts[0])
		if rel == nil {
			return &query.Error{Status: 404, Code: "FBRST205",
				Message: fmt.Sprintf("could not find the table %q in the schema cache", parts[0])}
		}
		var fn func() error
		switch r.Method {
		case http.MethodGet, http.MethodHead:
			fn = func() error { return s.read(rc, rel) }
		case http.MethodPost:
			fn = func() error { return s.insert(rc, rel) }
		case http.MethodPatch:
			fn = func() error { return s.update(rc, rel) }
		case http.MethodPut:
			fn = func() error { return s.put(rc, rel) }
		case http.MethodDelete:
			fn = func() error { return s.delete(rc, rel) }
		default:
			return &query.Error{Status: 405, Code: "FBRST117", Message: "method not allowed"}
		}
		rc.respond = rel.SetsResponse || s.preRequestResponds(sc)
		return s.withTx(rc, readOnly(r.Method), fn)
	}
	return &query.Error{Status: 404, Code: "FBRST125", Message: "invalid path"}
}

// readRequestBody reads the body before any transaction starts, so a slow
// client can't hold a connection while sending, and bounds its size.
func (s *Server) readRequestBody(rc *reqCtx) error {
	r := rc.r
	if r.Body == nil || r.ContentLength == 0 || r.Method == http.MethodGet || r.Method == http.MethodHead {
		return nil
	}
	max := int64(s.conf().ServerMaxBody) << 20
	if max <= 0 {
		max = 16 << 20 // the config default, for a Config built by hand
	}
	if r.ContentLength > max {
		return bodyTooLarge(max)
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, max+1))
	if err != nil {
		return err
	}
	if int64(len(data)) > max {
		return bodyTooLarge(max)
	}
	r.Body = io.NopCloser(bytes.NewReader(data))
	r.ContentLength = int64(len(data))
	return nil
}

func bodyTooLarge(max int64) error {
	return &query.Error{Status: 413, Code: "FBRST134",
		Message: fmt.Sprintf("the request body is larger than %d MB (server-max-body-size)", max>>20)}
}

func readOnly(method string) bool { return method == http.MethodGet || method == http.MethodHead }

// withTx runs fn inside a transaction for the request's role, after setting
// the request context variables and running the optional pre-request procedure.
func (s *Server) withTx(rc *reqCtx, ro bool, fn func() error) error {
	ctx := rc.r.Context()
	var p *rolePool
	var err error
	if ro {
		p, err = s.readPool(ctx, rc.role)
	} else {
		p, err = s.pool(ctx, rc.role)
	}
	if err != nil {
		return err
	}
	rc.timing.txStart = time.Now()
	// A read reuses a long-lived read-only transaction (see readtx.go);
	// a write gets its own, bound to a connection of our own so driver-level
	// features (the batch API) can reach the connection it runs on.
	// (plans read the MON$ tables, whose snapshot is taken once per
	// transaction, so they need a fresh one)
	reuse := ro && !s.conf().DBReadTxFresh && rc.plan == nil
	var rt *readTx
	var conn *sql.Conn
	var tx *sql.Tx
	if reuse {
		rt, err = p.acquireRead(ctx, s.conf().DBPoolAcquireTimeout)
		if err != nil && p.read && replicaUnreachable(err) && ctx.Err() == nil {
			// the replica went away: this read goes to the primary, the
			// next ones try the replica again
			s.replicaDown(err)
			if p, err = s.pool(ctx, rc.role); err == nil {
				rt, err = p.acquireRead(ctx, s.conf().DBPoolAcquireTimeout)
			}
		}
		if err != nil {
			return err
		}
		conn, tx = rt.conn, rt.tx
	} else {
		p.freeForWrite()
		conn, err = acquire(ctx, p.db, s.conf().DBPoolAcquireTimeout)
		if err != nil && p.read && replicaUnreachable(err) && ctx.Err() == nil {
			s.replicaDown(err)
			if p, err = s.pool(ctx, rc.role); err == nil {
				p.freeForWrite()
				conn, err = acquire(ctx, p.db, s.conf().DBPoolAcquireTimeout)
			}
		}
		if err != nil {
			return err
		}
		defer conn.Close() // back to the pool once the transaction has ended
		if tx, err = conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: ro}); err != nil {
			return err
		}
	}
	tsp := spanFrom(ctx).child("transaction", 1, rc.timing.txStart)
	tsp.set("firebirdrest.read_only", ro)
	tsp.set("firebirdrest.tx_reused", reuse)
	var stmts *stmtSpans
	if tsp != nil {
		stmts = &stmtSpans{parent: tsp}
	}
	rc.tx = &cachedTx{tx: tx, conn: conn, cache: p.cache, stmts: stmts}
	if s.conf().LogQuery {
		rc.tx.log = s.log.With("role", rc.role)
	}
	// hold the response until COMMIT succeeds (plan mode discards it anyway)
	out := rc.w
	var held *txWriter
	if rc.plan == nil {
		held = newTxWriter()
		held.head = rc.r.Method == http.MethodHead
		rc.w = held
		defer func() { rc.w = out }()
	}
	zoned := false
	// the connection goes back to the pool: undo SET TIME ZONE first
	resetZone := func() {
		if zoned {
			zoned = false
			tx.ExecContext(context.Background(), "SET TIME ZONE LOCAL")
		}
	}
	var prevVars map[string]bool
	if rt != nil {
		prevVars = rt.vars
	}
	run := func() error {
		if rc.prefer.timezone != "" {
			if _, err := tx.ExecContext(ctx, "SET TIME ZONE '"+strings.ReplaceAll(rc.prefer.timezone, "'", "''")+"'"); err != nil {
				if rc.prefer.handling == "strict" {
					return &query.Error{Status: 400, Code: "FBRST130", Message: "invalid preferences given with handling=strict",
						Details: "timezone=" + rc.prefer.timezone + ": " + firstLine(err.Error())}
				}
				// Firebird doesn't know this zone: ignore the preference
				rc.prefer.dropApplied("timezone")
				rc.r = rc.r.WithContext(query.WithTimeZone(rc.r.Context(), nil))
			} else {
				zoned = true
			}
		}
		vars, err := s.setContext(rc, prevVars)
		if err != nil {
			return err
		}
		if rt != nil {
			rt.vars = vars
		}
		if rc.plan != nil {
			rc.tx.record = &rc.plan.queries
		}
		if err := fn(); err != nil {
			return err
		}
		if rc.plan != nil {
			rc.tx.record = nil
			if err := rc.plan.explain(rc); err != nil {
				return err
			}
			return nil
		}
		if rc.respond {
			return s.applyResponseVars(rc, held)
		}
		return nil
	}
	err = run()
	resetZone()
	if reuse {
		if err != nil && !connectionLost(err) && rt.vars == nil {
			// the context block may have run before fn failed: clear next time
			rt.vars = prevVars
		}
		// a failed request may leave response.* variables set by a
		// procedure: end the transaction rather than pass them on
		p.releaseRead(rt, err != nil && (connectionLost(err) || rc.respond))
	} else if err != nil {
		tx.Rollback()
		rc.txOutcome = "rollback"
	} else if rc.prefer.tx == "rollback" || rc.plan != nil {
		// a plan request runs the statements (a write included) only to
		// learn them: never committed
		err = tx.Rollback()
		rc.txOutcome = "rollback"
	} else if err = tx.Commit(); err == nil {
		rc.txOutcome = "commit"
	} else {
		rc.txOutcome = "rollback"
	}
	rc.timing.tx = time.Since(rc.timing.txStart)
	if tsp != nil {
		now := time.Now()
		stmts.end(now)
		outcome := "commit"
		switch {
		case reuse:
			outcome = "reuse"
		case err != nil || rc.prefer.tx == "rollback" || rc.plan != nil:
			outcome = "rollback"
		}
		tsp.set("firebirdrest.tx_outcome", outcome)
		if err != nil {
			tsp.fail(toAPIError(err).Code)
		}
		tsp.finish(now)
	}
	if err != nil || held == nil {
		return err
	}
	if s.conf().ETag && rc.r.Method == http.MethodGet {
		held.etag(rc.r.Header.Get("If-None-Match"))
	}
	held.flush(out, s.timingHeader(rc))
	return nil
}

// timingHeader adds Server-Timing when server-timing-enabled is set.
func (s *Server) timingHeader(rc *reqCtx) func(http.Header) {
	if !s.conf().ServerTiming {
		return nil
	}
	return func(h http.Header) { h.Set("Server-Timing", rc.timing.header()) }
}

// setContext exposes request data to SQL via RDB$GET_CONTEXT('USER_TRANSACTION', ...).
// setContext exposes request data to SQL via RDB$GET_CONTEXT('USER_TRANSACTION', ...),
// and runs the pre-request procedure. prev names the variables a previous
// request left in a reused transaction; the ones not set now are cleared.
// It returns the names set.
func (s *Server) setContext(rc *reqCtx, prev map[string]bool) (map[string]bool, error) {
	withVars := s.conf().DBRequestContext == "always" ||
		s.conf().DBRequestContext != "never" && rc.sc.UsesRequestContext
	pre := s.conf().DBPreRequest
	if !withVars && pre == "" && len(prev) == 0 {
		return nil, nil // nothing in the database reads the variables: save a round trip
	}
	var vars [][2]string
	if withVars {
		vars = requestVars(rc)
	}
	set := make(map[string]bool, len(vars))
	for _, v := range vars {
		set[truncate(v[0], 80)] = true
	}
	for name := range prev {
		if !set[name] {
			vars = append(vars, [2]string{name, ""}) // NULL: cleared
		}
	}
	// One EXECUTE BLOCK sets every variable and runs the pre-request procedure,
	// in a single round trip and without a result set to fetch.
	var sb strings.Builder
	sb.WriteString("EXECUTE BLOCK")
	args := make([]any, 0, len(vars)*2)
	if len(vars) > 0 {
		sb.WriteString(" (")
		for i, v := range vars {
			if i > 0 {
				sb.WriteString(", ")
			}
			fmt.Fprintf(&sb, "k%d VARCHAR(80) = ?, v%d VARCHAR(255) = ?", i, i)
			var val any = truncate(v[1], 255)
			if !set[truncate(v[0], 80)] {
				val = nil
			}
			args = append(args, truncate(v[0], 80), val)
		}
		sb.WriteString(")")
	}
	sb.WriteString(" AS DECLARE r INTEGER; BEGIN ")
	for i := range vars {
		fmt.Fprintf(&sb, "r = RDB$SET_CONTEXT('USER_TRANSACTION', :k%d, :v%d); ", i, i)
	}
	if pre != "" {
		sb.WriteString("EXECUTE PROCEDURE " + quoteDotted(pre) + "; ")
	}
	sb.WriteString("END")
	// run as a query: the driver then uses op_execute2 alone, without the
	// row-count request it adds after an Exec
	rows, err := rc.tx.QueryContext(rc.r.Context(), sb.String(), args...)
	if err != nil {
		return nil, err
	}
	rows.Close()
	if len(set) == 0 {
		return nil, nil
	}
	return set, nil
}

// requestVars lists the context variables for a request, in a stable order.
func requestVars(rc *reqCtx) [][2]string {
	vars := [][2]string{
		{"request.method", rc.r.Method},
		{"request.path", rc.r.URL.Path},
		{"request.role", rc.role},
	}
	if rc.claims != nil {
		if b, err := jsonMarshal(rc.claims); err == nil && len(b) <= 255 {
			vars = append(vars, [2]string{"request.jwt.claims", string(b)})
		}
		keys := make([]string, 0, len(rc.claims))
		for k := range rc.claims {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			switch x := rc.claims[k].(type) {
			case string:
				vars = append(vars, [2]string{"request.jwt.claim." + k, x})
			case float64, bool:
				vars = append(vars, [2]string{"request.jwt.claim." + k, fmt.Sprint(x)})
			}
		}
	}
	hs := []string{"Origin", "User-Agent", "X-Forwarded-For"}
	if th := rc.traceHeader; th != "" && !slices.Contains(hs, http.CanonicalHeaderKey(th)) {
		hs = append(hs, th)
	}
	for _, h := range hs {
		if v := rc.r.Header.Get(h); v != "" {
			vars = append(vars, [2]string{"request.header." + strings.ToLower(h), v})
		}
	}
	return vars
}

// truncate cuts s to at most n characters (not bytes).
func truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

// Unwrap lets http.ResponseController reach the server's writer (to lift
// the write deadline of an event stream and to flush it).
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

// hasTimeZones reports whether the engine version (e.g. "5.0.4") supports
// time zones (Firebird 4+).
func hasTimeZones(version string) bool {
	major, _, _ := strings.Cut(version, ".")
	n, err := strconv.Atoi(major)
	return err == nil && n >= 4
}

// quoteDotted quotes a possibly schema-qualified name such as
// "inventory.check_request": each part is upper-cased (an unquoted
// identifier) and quoted.
func quoteDotted(name string) string {
	parts := strings.Split(name, ".")
	for i, p := range parts {
		parts[i] = schema.Quote(strings.ToUpper(strings.TrimSpace(p)))
	}
	return strings.Join(parts, ".")
}

// pickSchema returns the schema a request asks for: Accept-Profile for GET
// and HEAD, Content-Profile for the other methods (as in PostgREST), or the
// first exposed schema.
func pickSchema(cat *schema.Catalog, r *http.Request) (*schema.Schema, error) {
	header := "Content-Profile"
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		header = "Accept-Profile"
	}
	name := strings.TrimSpace(r.Header.Get(header))
	if name == "" {
		return cat.Default(), nil
	}
	if cat.Default().Name == "" {
		return nil, &query.Error{Status: 406, Code: "FBRST106",
			Message: fmt.Sprintf("%s is not supported: Firebird %s has no schemas", header, cat.Version),
			Hint:    "schemas need Firebird 6 or later"}
	}
	sc := cat.Lookup(name)
	if sc == nil {
		return nil, &query.Error{Status: 406, Code: "FBRST106",
			Message: "the schema must be one of the following: " + strings.Join(cat.Names(), ", "),
			Details: fmt.Sprintf("%s: %s", header, name),
			Hint:    "expose more schemas with db-schemas"}
	}
	return sc, nil
}

// DumpSchema connects with cfg, loads the schema cache and returns it as
// JSON (-dump-schema).
func DumpSchema(ctx context.Context, cfg *config.Config) ([]byte, error) {
	db, err := openPool(cfg, cfg.DBURI, "", 0)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	cat, err := schema.LoadCatalog(ctx, db, cfg.DBSchemas)
	if err != nil {
		return nil, err
	}
	return cat.Dump()
}

// preRequestResponds reports whether the db-pre-request procedure may set
// response.status or response.headers.
func (s *Server) preRequestResponds(sc *schema.Schema) bool {
	if s.conf().DBPreRequest == "" || sc.Response == nil {
		return false
	}
	for _, part := range strings.Split(s.conf().DBPreRequest, ".") {
		if sc.Response.Has(strings.ToUpper(strings.TrimSpace(part))) {
			return true
		}
	}
	return false
}

// privilegedLogin names what makes the connecting user bypass grants
// (SYSDBA, the database owner, or the RDB$ADMIN role), or returns "".
// A failed check returns "": it is advice, not a requirement.
func privilegedLogin(ctx context.Context, db *sql.DB, version string) string {
	q := `SELECT TRIM(CURRENT_USER), (SELECT FIRST 1 TRIM(RDB$OWNER_NAME) FROM RDB$RELATIONS WHERE RDB$RELATION_NAME = 'RDB$DATABASE'), 0 FROM RDB$DATABASE`
	if schema.MajorVersion(version) >= 4 {
		q = `SELECT TRIM(CURRENT_USER), (SELECT FIRST 1 TRIM(RDB$OWNER_NAME) FROM RDB$RELATIONS WHERE RDB$RELATION_NAME = 'RDB$DATABASE'), IIF(RDB$ROLE_IN_USE('RDB$ADMIN'), 1, 0) FROM RDB$DATABASE`
	}
	var user, owner string
	var admin int
	if err := db.QueryRowContext(ctx, q).Scan(&user, &owner, &admin); err != nil {
		return ""
	}
	switch {
	case strings.EqualFold(user, "SYSDBA"):
		return "SYSDBA"
	case strings.EqualFold(user, owner):
		return user + ", the owner of the database"
	case admin == 1:
		return user + " with the RDB$ADMIN role"
	}
	return ""
}

// conf returns the configuration in use; SIGHUP may replace it.
func (s *Server) conf() *config.Config { return s.cfg.Load() }

// jwtv returns the token verifier in use; SIGHUP may replace it.
func (s *Server) jwtv() *jwtVerifier { return s.jwt.Load() }

// setLimiter installs the rate and concurrency limits of cfg (none when it
// sets none). Clients start with full buckets.
func (s *Server) setLimiter(cfg *config.Config) {
	l := newLimiter(cfg.RateLimit, cfg.RateLimitAnon, cfg.RateBurst, cfg.MaxConcurrent, cfg.ClientIPHeader)
	s.limits.Store(l)
	if l != nil {
		s.pruning.Do(func() {
			go func() {
				for range time.Tick(time.Minute) {
					if l := s.limits.Load(); l != nil {
						l.prune()
					}
				}
			}()
		})
	}
}

// Apply takes the reloadable settings of cfg (see config.Reloaded) into the
// running server: the JWT keys are read again (also from "@file" secrets
// and the JWKS URL), and rate limits start afresh when they changed. It
// returns the settings that changed and those that need a restart. On an
// error nothing changes.
func (s *Server) Apply(cfg *config.Config) (changed, restart []string, err error) {
	next, changed, restart := s.conf().Reloaded(cfg)
	jv, err := newJWTVerifier(next, s.log, s.m)
	if err != nil {
		return nil, nil, err
	}
	// reopened on every reload, changed or not: logrotate may have moved it
	if err := s.applyAudit(next.AuditLog); err != nil {
		jv.close()
		return nil, nil, err
	}
	old := s.jwt.Swap(jv)
	s.cfg.Store(next)
	old.close()
	for _, k := range changed {
		if strings.HasPrefix(k, "server-rate-") || k == "server-max-concurrent" || k == "server-client-ip-header" {
			s.setLimiter(next)
			break
		}
	}
	return changed, restart, nil
}

// readKey marks a replica pool in Server.pools.
const readKey = "@read"

// replicaUnreachable reports an error that means the replica can't serve
// reads right now: the network failed, or Firebird answered but can't open
// the database (SQLSTATE class 08: a missing file, a shutdown database).
func replicaUnreachable(err error) bool {
	if connectionLost(err) {
		return true
	}
	var fe *firebirdsql.FbError
	return errors.As(err, &fe) && strings.HasPrefix(fe.SQLState, "08")
}
