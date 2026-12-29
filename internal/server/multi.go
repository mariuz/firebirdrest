package server

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/mariuz/firebirdrest/internal/config"
	"github.com/mariuz/firebirdrest/internal/query"
)

// Multi serves several databases, each under /<name>/ (the [name] sections
// of the configuration). Each database has its own Server: pools, schema
// cache, settings. A database that can't be reached at start doesn't hold
// up the others; its requests answer 503 until it connects.
type Multi struct {
	log    *slog.Logger
	dbs    []*database
	byName map[string]*database
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

type database struct {
	name string
	log  *slog.Logger
	mu   sync.Mutex
	cfg  *config.Config // the settings to start it with, updated by Apply until it connects
	srv  *Server        // nil until connected
	err  error          // the last failed attempt
}

func (d *database) server() *Server {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.srv
}

// NewMulti starts connecting to every database of cfg.Databases and returns
// at once; ctx ends the attempts.
func NewMulti(ctx context.Context, cfg *config.Config, log *slog.Logger) *Multi {
	ctx, cancel := context.WithCancel(ctx)
	m := &Multi{log: log, byName: map[string]*database{}, cancel: cancel}
	for _, dc := range cfg.Databases {
		d := &database{name: dc.Name, cfg: dc, log: log.With("db", dc.Name)}
		m.dbs = append(m.dbs, d)
		m.byName[d.name] = d
		m.wg.Add(1)
		go m.connect(ctx, d)
	}
	return m
}

func (m *Multi) connect(ctx context.Context, d *database) {
	defer m.wg.Done()
	for attempt := 1; ; attempt++ {
		d.mu.Lock()
		cfg := d.cfg
		d.mu.Unlock()
		srv, err := New(ctx, cfg, d.log)
		if err == nil {
			d.mu.Lock()
			if ctx.Err() != nil { // closed meanwhile
				d.mu.Unlock()
				srv.Close()
				return
			}
			d.srv, d.err = srv, nil
			d.mu.Unlock()
			d.log.Info("database connected")
			return
		}
		d.mu.Lock()
		d.err = err
		d.mu.Unlock()
		wait := time.Duration(min(attempt, 10)) * time.Second
		d.log.Error("database not ready, retrying", "err", err, "in", wait)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// ErrNoDatabase is returned for a database name that isn't configured.
var ErrNoDatabase = errors.New("no such database")

// Names lists the databases, in configuration order.
func (m *Multi) Names() []string {
	out := make([]string, len(m.dbs))
	for i, d := range m.dbs {
		out[i] = d.name
	}
	return out
}

// Server returns the Server of a connected database, or nil.
func (m *Multi) Server(name string) *Server {
	if d := m.byName[name]; d != nil {
		return d.server()
	}
	return nil
}

// ServeHTTP sends /<name>/... to the database's Server as /..., and answers
// GET / with the list of databases.
func (m *Multi) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name, rest, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if name == "" {
		m.serveIndex(w, r)
		return
	}
	d := m.byName[name]
	if d == nil {
		writeError(w, &query.Error{Status: 404, Code: "FBRST142", Message: fmt.Sprintf("no database named %q", name),
			Hint: "the databases are listed at GET /"})
		return
	}
	srv := d.server()
	if srv == nil {
		w.Header().Set("Retry-After", "5")
		writeError(w, &query.Error{Status: 503, Code: "FBRST143", Message: fmt.Sprintf("the database %q is not connected yet", name)})
		return
	}
	r2 := new(http.Request)
	*r2 = *r
	u := *r.URL
	u.Path = "/" + rest
	if u.RawPath != "" {
		_, raw, _ := strings.Cut(strings.TrimPrefix(u.RawPath, "/"), "/")
		u.RawPath = "/" + raw
	}
	r2.URL = &u
	srv.ServeHTTP(w, r2)
}

func (m *Multi) serveIndex(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
	case http.MethodOptions:
		w.Header().Set("Allow", "OPTIONS,GET,HEAD")
		w.WriteHeader(http.StatusOK)
		return
	default:
		writeError(w, &query.Error{Status: 405, Code: "FBRST117", Message: "only GET is allowed on /"})
		return
	}
	var b bytes.Buffer
	b.WriteString("[")
	for i, d := range m.dbs {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"name":%q,"path":%q,"connected":%t}`, d.name, "/"+d.name+"/", d.server() != nil)
	}
	b.WriteString("]")
	w.Header().Set("Content-Type", mimeJSON+"; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method == http.MethodHead {
		return
	}
	w.Write(b.Bytes())
}

// Ready reports whether every database is connected and answers.
func (m *Multi) Ready(ctx context.Context) error {
	var errs []error
	for _, d := range m.dbs {
		if err := m.ReadyDB(ctx, d.name); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// ReadyDB reports whether one database is connected and answers.
func (m *Multi) ReadyDB(ctx context.Context, name string) error {
	d := m.byName[name]
	if d == nil {
		return fmt.Errorf("%w: %q", ErrNoDatabase, name)
	}
	srv := d.server()
	if srv == nil {
		return fmt.Errorf("%s: not connected", name)
	}
	if err := srv.Ready(ctx); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// Reload reloads the schema cache of every connected database.
func (m *Multi) Reload(ctx context.Context) error {
	var errs []error
	for _, d := range m.dbs {
		if srv := d.server(); srv != nil {
			if err := srv.Reload(ctx); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", d.name, err))
			}
		}
	}
	return errors.Join(errs...)
}

// ReloadDB reloads the schema cache of one database.
func (m *Multi) ReloadDB(ctx context.Context, name string) error {
	d := m.byName[name]
	if d == nil {
		return fmt.Errorf("%w: %q", ErrNoDatabase, name)
	}
	srv := d.server()
	if srv == nil {
		return fmt.Errorf("%s: not connected", name)
	}
	return srv.Reload(ctx)
}

// Apply takes the reloadable settings of each database from cfg (SIGHUP).
// Databases added or removed need a restart. Changed settings are named
// "<database>.<setting>".
func (m *Multi) Apply(cfg *config.Config) (changed, restart []string, err error) {
	var errs []error
	for _, d := range m.dbs {
		nc := cfg.Database(d.name)
		if nc == nil {
			restart = append(restart, d.name+" (removed)")
			continue
		}
		d.mu.Lock()
		srv := d.srv
		if srv == nil {
			d.cfg = nc // used by the next attempt
		}
		d.mu.Unlock()
		if srv == nil {
			continue
		}
		c, r, err := srv.Apply(nc)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", d.name, err))
			continue
		}
		for _, k := range c {
			changed = append(changed, d.name+"."+k)
		}
		for _, k := range r {
			restart = append(restart, d.name+"."+k)
		}
	}
	for _, nc := range cfg.Databases {
		if m.byName[nc.Name] == nil {
			restart = append(restart, nc.Name+" (added)")
		}
	}
	return changed, restart, errors.Join(errs...)
}

// Close stops the connection attempts and closes every database.
func (m *Multi) Close() {
	m.cancel()
	m.wg.Wait()
	for _, d := range m.dbs {
		if srv := d.server(); srv != nil {
			srv.Close()
		}
	}
}

// processMetrics are about the process, not a database: written once,
// without a db label.
var processMetrics = map[string]bool{
	"firebirdrest_start_time_seconds": true, "go_goroutines": true, "go_memstats_heap_alloc_bytes": true,
	"go_memstats_sys_bytes": true, "go_gc_cycles_total": true,
}

// Metrics serves the metrics of every database, each sample with a db label.
func (m *Multi) Metrics() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		m.writeMetrics(w)
	})
}

type family struct {
	head    []string
	samples []string
}

func (m *Multi) writeMetrics(out io.Writer) {
	fams := map[string]*family{}
	var order []string
	add := func(name string) *family {
		f := fams[name]
		if f == nil {
			f = &family{}
			fams[name] = f
			order = append(order, name)
		}
		return f
	}
	up := add("firebirdrest_database_up")
	up.head = []string{"# HELP firebirdrest_database_up 1 when the database is connected, 0 while FirebirdREST is still trying to connect.",
		"# TYPE firebirdrest_database_up gauge"}
	first := true
	for _, d := range m.dbs {
		srv := d.server()
		v := 0
		if srv != nil {
			v = 1
		}
		up.samples = append(up.samples, fmt.Sprintf("firebirdrest_database_up{db=%s} %d", lv(d.name), v))
		if srv == nil {
			continue
		}
		var buf bytes.Buffer
		srv.writeMetrics(&buf)
		sc := bufio.NewScanner(&buf)
		sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
		var cur *family
		var curName string
		for sc.Scan() {
			line := sc.Text()
			if strings.HasPrefix(line, "# ") {
				f := strings.Fields(line)
				if len(f) >= 3 && (f[1] == "HELP" || f[1] == "TYPE") {
					curName = f[2]
					cur = add(curName)
					if len(cur.head) < 2 && !containsLine(cur.head, line) {
						cur.head = append(cur.head, line)
					}
				}
				continue
			}
			if cur == nil || line == "" {
				continue
			}
			if processMetrics[curName] {
				if first {
					cur.samples = append(cur.samples, line)
				}
				continue
			}
			cur.samples = append(cur.samples, withLabel(line, "db", d.name))
		}
		first = false
	}
	var b strings.Builder
	for _, name := range order {
		f := fams[name]
		if len(f.samples) == 0 {
			continue
		}
		for _, h := range f.head {
			b.WriteString(h)
			b.WriteByte('\n')
		}
		for _, s := range f.samples {
			b.WriteString(s)
			b.WriteByte('\n')
		}
	}
	io.WriteString(out, b.String())
}

func containsLine(lines []string, l string) bool {
	for _, x := range lines {
		if x == l {
			return true
		}
	}
	return false
}

// withLabel adds a label to a sample line: `a{x="1"} 2` becomes
// `a{db="sales",x="1"} 2`, and `a 2` becomes `a{db="sales"} 2`.
func withLabel(line, key, value string) string {
	label := key + "=" + lv(value)
	if i := strings.IndexByte(line, '{'); i >= 0 && i < strings.IndexByte(line, ' ') {
		if line[i+1] == '}' {
			return line[:i+1] + label + line[i+1:]
		}
		return line[:i+1] + label + "," + line[i+1:]
	}
	if i := strings.IndexByte(line, ' '); i > 0 {
		return line[:i] + "{" + label + "}" + line[i:]
	}
	return line
}
