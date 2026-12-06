package server

import (
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/mariuz/firebirdrest/internal/config"
	"github.com/mariuz/firebirdrest/internal/schema"
)

func TestStatementTimeout(t *testing.T) {
	ts := testServerWith(t, func(c *config.Config) {
		c.DBStatementTimeout = 300 * time.Millisecond
		c.DBRoleStatementTimeouts = map[string]time.Duration{"WEB_USER": 0}
	})
	if schema.MajorVersion(serverOf(t, ts).catalog.Load().Version) < 4 {
		t.Skip("statement timeouts need Firebird 4+")
	}
	start := time.Now()
	r := do(t, ts, "GET", "/rpc/spin?n=100000000", "")
	if r.status != 504 || !strings.Contains(r.body, `"HY008"`) || !strings.Contains(r.body, "db-statement-timeout") {
		t.Fatalf("anonymous spin: %d %s", r.status, r.body)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("the timeout took %v", took)
	}
	// the connection keeps working after a cancelled statement
	if r := do(t, ts, "GET", "/books?select=id&limit=1", ""); r.status != 200 {
		t.Fatalf("after a timeout: %d %s", r.status, r.body)
	}
	// web_user has no limit: a statement longer than 300 ms finishes
	tok := token(t, jwt.MapClaims{"role": "web_user"})
	if r := do(t, ts, "GET", "/rpc/spin?n=5000000", "", "Authorization", "Bearer "+tok); r.status != 200 || r.body != "5000000" {
		t.Fatalf("web_user spin: %d %s", r.status, r.body)
	}
}
