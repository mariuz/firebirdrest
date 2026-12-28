package server

import (
	"os"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v5"

	"github.com/mariuz/firebirdrest/internal/config"
)

// FBREST_TEST_DB_URI_READ names a read-only copy of the test database whose
// book 1 is titled "Replica: ..." (see the CI workflow).
func TestReadReplica(t *testing.T) {
	read := os.Getenv("FBREST_TEST_DB_URI_READ")
	if read == "" {
		t.Skip("FBREST_TEST_DB_URI_READ not set")
	}
	ts := testServerWith(t, func(c *config.Config) { c.DBURIRead = read })
	s := serverOf(t, ts)
	r := do(t, ts, "GET", "/books?id=eq.1&select=title", "")
	if r.status != 200 || !strings.Contains(r.body, "Replica: ") {
		t.Fatalf("anonymous read: %d %s", r.status, r.body)
	}
	tok := token(t, jwt.MapClaims{"role": "web_user", "sub": "u1"})
	auth := []string{"Authorization", "Bearer " + tok}
	// an authenticated read, with claims set as context variables
	if r := do(t, ts, "GET", "/books?id=eq.1&select=title", "", auth...); r.status != 200 || !strings.Contains(r.body, "Replica: ") {
		t.Errorf("web_user read: %d %s", r.status, r.body)
	}
	// a read-only routine that sets response headers
	if r := do(t, ts, "GET", "/rpc/cached_titles?limit=1", ""); r.status != 200 || !strings.Contains(r.body, "Replica: ") ||
		r.header.Get("Cache-Control") != "public, max-age=300" {
		t.Errorf("GET /rpc on the replica: %d %s %v", r.status, r.body, r.header)
	}
	if r := do(t, ts, "HEAD", "/books?id=eq.1", "", "Prefer", "count=exact"); r.status != 200 {
		t.Errorf("HEAD: %d", r.status)
	}
	// writes go to the primary: the replica is read-only
	w := do(t, ts, "POST", "/authors", `{"name":"Replica test"}`, append(auth, "Prefer", "tx=rollback,return=representation")...)
	if w.status != 201 || !strings.Contains(w.body, "Replica test") {
		t.Errorf("write: %d %s", w.status, w.body)
	}
	m := metricsText(t, s)
	if !strings.Contains(m, `firebirdrest_db_pool_open_connections{role="WEB_ANON",db="read"}`) ||
		!strings.Contains(m, `firebirdrest_db_pool_open_connections{role="WEB_USER",db="primary"}`) ||
		!strings.Contains(m, "firebirdrest_db_replica_fallbacks_total 0") {
		t.Errorf("metrics:\n%s", m)
	}
}

func TestReadReplicaDown(t *testing.T) {
	uri := os.Getenv("FBREST_TEST_DB_URI")
	if uri == "" {
		t.Skip("FBREST_TEST_DB_URI not set")
	}
	// the same server with a database that doesn't exist: Firebird answers,
	// but can't open it (SQLSTATE 08001)
	missing := uri[:strings.LastIndex(uri, "/")+1] + "no-such-replica.fdb"
	for name, read := range map[string]string{
		"nothing listening":   "authenticator:authenticator@127.0.0.1:1/nowhere.fdb",
		"database not opened": missing,
	} {
		t.Run(name, func(t *testing.T) {
			ts := testServerWith(t, func(c *config.Config) { c.DBURIRead = read })
			for range 2 {
				r := do(t, ts, "GET", "/books?id=eq.1&select=title", "")
				if r.status != 200 || strings.Contains(r.body, "Replica: ") {
					t.Fatalf("read with the replica down: %d %s", r.status, r.body)
				}
			}
			if m := metricsText(t, serverOf(t, ts)); !strings.Contains(m, "firebirdrest_db_replica_fallbacks_total 2") {
				t.Errorf("fallbacks not counted:\n%s", m)
			}
		})
	}
}
