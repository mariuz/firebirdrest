package server

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/mariuz/firebirdrest/internal/config"
)

// auditLines reads the records of an audit log file.
func auditLines(t *testing.T, path string) []map[string]any {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []map[string]any
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var m map[string]any
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("not one JSON object per line: %q: %v", sc.Text(), err)
		}
		out = append(out, m)
	}
	return out
}

func TestAuditLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.log")
	ts := testServerWith(t, func(c *config.Config) {
		c.AuditLog = path
		c.AuditLogClaims = []string{"sub", "email"}
		c.TraceHeader = "X-Request-Id"
	})
	user := "Bearer " + token(t, jwt.MapClaims{"role": "web_user", "sub": "u-42", "email": "a@example.com", "other": "x"})

	do(t, ts, "GET", "/books?select=id&limit=1", "") // a read: not audited by default
	if r := do(t, ts, "POST", "/authors", `[{"name":"Audit A","country":"AU"},{"name":"Audit B","country":"AU"}]`,
		"Authorization", user, "X-Request-Id", "req-1"); r.status != 201 {
		t.Fatalf("insert: %d %s", r.status, r.body)
	}
	if r := do(t, ts, "PATCH", "/authors?country=eq.AU", `{"country":"AV"}`, "Authorization", user, "Prefer", "tx=rollback"); r.status != 204 {
		t.Fatalf("rolled-back update: %d %s", r.status, r.body)
	}
	if r := do(t, ts, "DELETE", "/authors", "", "Authorization", user); r.status != 400 { // db-safe-updates
		t.Fatalf("unfiltered delete: %d %s", r.status, r.body)
	}
	if r := do(t, ts, "POST", "/authors", `{"name":"Anon"}`); r.status != 401 {
		t.Fatalf("anonymous insert: %d %s", r.status, r.body)
	}
	if r := do(t, ts, "DELETE", "/authors?country=eq.AU", "", "Authorization", user); r.status != 204 {
		t.Fatalf("cleanup: %d %s", r.status, r.body)
	}

	recs := auditLines(t, path)
	if len(recs) != 5 {
		t.Fatalf("want 5 records (no read), got %d: %v", len(recs), recs)
	}
	want := []struct {
		event, method string
		status        float64
		rows          any // nil = absent
		tx, err       string
	}{
		{"write", "POST", 201, 2.0, "commit", ""},
		{"write", "PATCH", 204, 2.0, "rollback", ""},
		{"write", "DELETE", 400, nil, "rollback", "FBRST122"},
		{"denied", "POST", 401, nil, "rollback", ""},
		{"write", "DELETE", 204, 2.0, "commit", ""},
	}
	for i, w := range want {
		r := recs[i]
		if r["event"] != w.event || r["method"] != w.method || r["status"] != w.status || r["rows"] != w.rows {
			t.Errorf("record %d: %v, want %+v", i, r, w)
		}
		if tx, _ := r["tx"].(string); tx != w.tx {
			t.Errorf("record %d: tx %q, want %q", i, tx, w.tx)
		}
		if w.err != "" && r["error"] == nil {
			t.Errorf("record %d: no error code: %v", i, r)
		}
		if r["client_ip"] != "127.0.0.1" || r["path"] != "/authors" || r["time"] == nil || r["took_ms"] == nil {
			t.Errorf("record %d: %v", i, r)
		}
	}
	first := recs[0]
	if first["role"] != "web_user" || first["trace_header"] != "req-1" {
		t.Errorf("role or trace header: %v", first)
	}
	claims, _ := first["claims"].(map[string]any)
	if len(claims) != 2 || claims["sub"] != "u-42" || claims["email"] != "a@example.com" {
		t.Errorf("claims: %v (only audit-log-claims)", first["claims"])
	}
	if recs[3]["anonymous"] != true || recs[3]["role"] != "web_anon" || recs[3]["claims"] != nil {
		t.Errorf("anonymous record: %v", recs[3])
	}
	if recs[1]["query"] != "country=eq.AU" {
		t.Errorf("query: %v", recs[1]["query"])
	}
}

func TestAuditLogReadsAndReopen(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.log")
	ts := testServerWith(t, func(c *config.Config) {
		c.AuditLog = path
		c.AuditLogReads = true
	})
	s := serverOf(t, ts)
	do(t, ts, "GET", "/books?select=id&limit=1", "")
	if r := do(t, ts, "POST", "/rpc/add_vat", `{"amount":100}`); r.status != 200 {
		t.Fatalf("rpc: %d %s", r.status, r.body)
	}
	// logrotate: move the file, then SIGHUP (Apply) opens a new one
	if err := os.Rename(path, path+".1"); err != nil {
		t.Fatal(err)
	}
	cfg := *s.conf()
	if _, _, err := s.Apply(&cfg); err != nil {
		t.Fatal(err)
	}
	do(t, ts, "GET", "/books?select=id&limit=1", "")

	old := auditLines(t, path+".1")
	if len(old) != 2 || old[0]["event"] != "read" || old[0]["rows"] != nil || old[0]["tx"] != nil ||
		old[1]["event"] != "write" || old[1]["path"] != "/rpc/add_vat" {
		t.Errorf("before the rotation: %v", old)
	}
	if now := auditLines(t, path); len(now) != 1 || now[0]["event"] != "read" {
		t.Errorf("after the rotation: %v", now)
	}

	// turning it off on reload, as SIGHUP does: from a configuration file
	conf := filepath.Join(dir, "firebirdrest.conf")
	if err := os.WriteFile(conf, []byte("db-uri = \""+cfg.DBURI+"\"\naudit-log = \"\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	off, err := config.Load(conf)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Apply(off); err != nil {
		t.Fatal(err)
	}
	do(t, ts, "GET", "/books?select=id&limit=1", "")
	if now := auditLines(t, path); len(now) != 1 {
		t.Errorf("written with audit-log off: %v", now)
	}
}

func TestAuditLogBadPath(t *testing.T) {
	if os.Getenv("FBREST_TEST_DB_URI") == "" {
		t.Skip("FBREST_TEST_DB_URI not set")
	}
	cfg := &config.Config{DBURI: os.Getenv("FBREST_TEST_DB_URI"), JWTRoleClaim: "role",
		AuditLog: filepath.Join(t.TempDir(), "missing", "audit.log")}
	if _, err := startServer(t, cfg); err == nil {
		t.Fatal("started with an audit-log that can't be opened")
	}
}

// Records written while the file is rotated are neither lost nor split.
func TestAuditLogConcurrentRotation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.log")
	s := &Server{m: newMetrics(), log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	s.cfg.Store(&config.Config{AuditLog: path})
	a, err := openAuditLog(path)
	if err != nil {
		t.Fatal(err)
	}
	s.setAudit(a)
	const writers, each, rotations = 8, 200, 20
	var wg sync.WaitGroup
	for range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range each {
				r := httptest.NewRequest("POST", "/authors?x="+strings.Repeat("y", 300), nil)
				s.audit(r, &auditSlot{}, 201, "", time.Now(), "", "")
			}
		}()
	}
	for i := range rotations {
		if err := os.Rename(path, fmt.Sprintf("%s.%d", path, i)); err != nil {
			t.Fatal(err)
		}
		if err := s.applyAudit(path); err != nil {
			t.Fatal(err)
		}
	}
	wg.Wait()
	s.setAudit(nil)
	files, _ := filepath.Glob(path + "*")
	total := 0
	for _, f := range files {
		total += len(auditLines(t, f)) // fails on a split line
	}
	if total != writers*each || s.m.auditErrors.Load() != 0 {
		t.Errorf("%d records in %d files, %d errors; want %d", total, len(files), s.m.auditErrors.Load(), writers*each)
	}
}
