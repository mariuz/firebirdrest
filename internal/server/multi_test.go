package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/mariuz/firebirdrest/internal/config"
)

// startMulti serves the databases of a configuration file.
func startMulti(t *testing.T, conf string) (*httptest.Server, *Multi) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "firebirdrest.conf")
	if err := os.WriteFile(p, []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	m := NewMulti(context.Background(), cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ts := httptest.NewServer(m)
	t.Cleanup(func() { ts.Close(); m.Close() })
	return ts, m
}

// waitConnected waits until the named databases are connected.
func waitConnected(t *testing.T, m *Multi, names ...string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for _, n := range names {
		for m.Server(n) == nil {
			if time.Now().After(deadline) {
				t.Fatalf("%s did not connect", n)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
}

func TestMultipleDatabases(t *testing.T) {
	uri, replica := os.Getenv("FBREST_TEST_DB_URI"), os.Getenv("FBREST_TEST_DB_URI_READ")
	if uri == "" || replica == "" {
		t.Skip("FBREST_TEST_DB_URI and FBREST_TEST_DB_URI_READ not set")
	}
	audit := filepath.Join(t.TempDir(), "audit.log")
	ts, m := startMulti(t, `
jwt-secret = "`+testSecret+`"
db-anon-role = "web_anon"
audit-log = "`+audit+`"

[shop]
db-uri = "`+uri+`"

[archive]
db-uri = "`+replica+`"
db-max-rows = 1

[offline]
db-uri = "authenticator:authenticator@127.0.0.1:1/nowhere.fdb"
`)
	waitConnected(t, m, "shop", "archive")

	// the same table in two databases
	r := do(t, ts, "GET", "/shop/books?id=eq.1&select=title", "")
	if r.status != 200 || strings.Contains(r.body, "Replica: ") {
		t.Fatalf("shop: %d %s", r.status, r.body)
	}
	r = do(t, ts, "GET", "/archive/books?id=eq.1&select=title", "")
	if r.status != 200 || !strings.Contains(r.body, "Replica: ") {
		t.Fatalf("archive: %d %s", r.status, r.body)
	}
	// each database's own settings: db-max-rows = 1 only in archive
	var rows []any
	json.Unmarshal([]byte(do(t, ts, "GET", "/archive/books?select=id", "").body), &rows)
	if len(rows) != 1 {
		t.Errorf("archive db-max-rows: %d rows", len(rows))
	}
	json.Unmarshal([]byte(do(t, ts, "GET", "/shop/books?select=id", "").body), &rows)
	if len(rows) < 2 {
		t.Errorf("shop: %d rows", len(rows))
	}

	// a write: Location carries the database's path
	user := "Bearer " + token(t, jwt.MapClaims{"role": "web_user", "sub": "u-1"})
	r = do(t, ts, "POST", "/shop/authors", `{"name":"Multi","country":"MU"}`, "Authorization", user, "Prefer", "return=headers-only")
	if r.status != 201 || !strings.HasPrefix(r.header.Get("Location"), "/shop/authors?id=eq.") {
		t.Errorf("insert: %d Location %q %s", r.status, r.header.Get("Location"), r.body)
	}
	do(t, ts, "DELETE", "/shop/authors?country=eq.MU", "", "Authorization", user)

	// the OpenAPI document of a database points at its path
	r = do(t, ts, "GET", "/archive/", "")
	var doc struct {
		Servers []struct{ URL string } `json:"servers"`
	}
	if json.Unmarshal([]byte(r.body), &doc); r.status != 200 || len(doc.Servers) != 1 || !strings.HasSuffix(doc.Servers[0].URL, "/archive") {
		t.Errorf("openapi: %d %v", r.status, doc.Servers)
	}
	if r = do(t, ts, "GET", "/archive", ""); r.status != 200 {
		t.Errorf("/archive without a slash: %d", r.status)
	}

	// the list of databases, an unknown one, one not connected
	r = do(t, ts, "GET", "/", "")
	var list []struct {
		Name      string
		Path      string
		Connected bool
	}
	if err := json.Unmarshal([]byte(r.body), &list); err != nil || len(list) != 3 || list[0].Name != "shop" ||
		list[0].Path != "/shop/" || !list[0].Connected || list[2].Name != "offline" || list[2].Connected {
		t.Errorf("index: %d %s", r.status, r.body)
	}
	if r = do(t, ts, "GET", "/nope/books", ""); r.status != 404 || !strings.Contains(r.body, "FBRST142") {
		t.Errorf("unknown database: %d %s", r.status, r.body)
	}
	if r = do(t, ts, "GET", "/offline/books", ""); r.status != 503 || !strings.Contains(r.body, "FBRST143") || r.header.Get("Retry-After") == "" {
		t.Errorf("database not connected: %d %s", r.status, r.body)
	}
	if r = do(t, ts, "POST", "/", "{}"); r.status != 405 {
		t.Errorf("POST /: %d", r.status)
	}

	// readiness, one by one and together
	ctx := context.Background()
	if err := m.ReadyDB(ctx, "shop"); err != nil {
		t.Errorf("shop not ready: %v", err)
	}
	if err := m.Ready(ctx); err == nil || !strings.Contains(err.Error(), "offline") {
		t.Errorf("ready with offline down: %v", err)
	}
	if err := m.ReloadDB(ctx, "archive"); err != nil {
		t.Errorf("reload archive: %v", err)
	}

	// metrics: a db label on every database sample, process metrics once
	rec := httptest.NewRecorder()
	m.Metrics().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	text := rec.Body.String()
	for _, want := range []string{`firebirdrest_database_up{db="shop"} 1`, `firebirdrest_database_up{db="offline"} 0`,
		`firebirdrest_requests_total{db="archive",`, `firebirdrest_build_info{db="shop",`} {
		if !strings.Contains(text, want) {
			t.Errorf("metrics lack %s", want)
		}
	}
	if strings.Count(text, "\ngo_goroutines ") != 1 || strings.Count(text, "# TYPE firebirdrest_requests_total ") != 1 {
		t.Errorf("process metrics or families repeated:\n%s", text)
	}

	// audit records name the database
	var dbs []string
	for _, rec := range auditLines(t, audit) {
		dbs = append(dbs, rec["db"].(string))
	}
	if strings.Join(dbs, ",") != "shop,shop" {
		t.Errorf("audit records: %v", dbs)
	}
}

func TestMultipleDatabasesApply(t *testing.T) {
	uri := os.Getenv("FBREST_TEST_DB_URI")
	if uri == "" {
		t.Skip("FBREST_TEST_DB_URI not set")
	}
	conf := func(maxRows string, extra string) string {
		return "db-anon-role = \"web_anon\"\n[a]\ndb-uri = \"" + uri + "\"\ndb-max-rows = " + maxRows + "\n[b]\ndb-uri = \"" + uri + "\"\n" + extra
	}
	ts, m := startMulti(t, conf("1", ""))
	waitConnected(t, m, "a", "b")
	p := filepath.Join(t.TempDir(), "next.conf")
	os.WriteFile(p, []byte(conf("2", "[c]\ndb-uri = \""+uri+"\"\n")), 0o600)
	next, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	changed, restart, err := m.Apply(next)
	if err != nil || strings.Join(changed, ",") != "a.db-max-rows" || strings.Join(restart, ",") != "c (added)" {
		t.Errorf("apply: changed %v, restart %v, err %v", changed, restart, err)
	}
	var rows []any
	json.Unmarshal([]byte(do(t, ts, "GET", "/a/books?select=id", "").body), &rows)
	if len(rows) != 2 {
		t.Errorf("a after reload: %d rows", len(rows))
	}
	if r := do(t, ts, "GET", "/c/books", ""); r.status != http.StatusNotFound {
		t.Errorf("a database added by reload is served: %d", r.status)
	}
}

func TestWithLabel(t *testing.T) {
	for in, want := range map[string]string{
		`a 1`:            `a{db="x"} 1`,
		`a{} 1`:          `a{db="x"} 1`,
		`a{k="v"} 1`:     `a{db="x",k="v"} 1`,
		`a{k="v w"} 1.5`: `a{db="x",k="v w"} 1.5`,
	} {
		if got := withLabel(in, "db", "x"); got != want {
			t.Errorf("withLabel(%q) = %q, want %q", in, got, want)
		}
	}
}
