package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPostgRESTSettings(t *testing.T) {
	t.Setenv("FBREST_DB_URI", "authenticator:s3cret@localhost/db.fdb")
	c, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if c.DBPoolAcquireTimeout != 10 || c.DBPoolMaxLifetime != 1800 || c.DBPoolMaxIdle != 300 ||
		c.DBTxEnd != "commit-allow-override" || c.UnixSocketMode != 0o660 || c.LogQuery || c.TraceHeader != "" {
		t.Errorf("defaults: %+v", c)
	}
	bad := map[string]string{
		"FBREST_DB_TX_END":                   "abort",
		"FBREST_SERVER_UNIX_SOCKET_MODE":     "999",
		"FBREST_SERVER_TRACE_HEADER":         "X Request",
		"FBREST_LOG_QUERY":                   "some",
		"FBREST_DB_POOL_ACQUISITION_TIMEOUT": "-1",
	}
	for env, v := range bad {
		t.Run(env, func(t *testing.T) {
			t.Setenv(env, v)
			if _, err := Load(""); err == nil {
				t.Errorf("%s=%s accepted", env, v)
			}
		})
	}
	t.Setenv("FBREST_SERVER_UNIX_SOCKET_MODE", "400")
	if _, err := Load(""); err == nil {
		t.Error("a socket the owner can't write accepted")
	}
	t.Setenv("FBREST_SERVER_UNIX_SOCKET_MODE", "0666")
	t.Setenv("FBREST_DB_TX_END", "rollback")
	t.Setenv("FBREST_LOG_QUERY", "main-query")
	t.Setenv("FBREST_SERVER_TRACE_HEADER", "X-Request-Id")
	if c, err = Load(""); err != nil {
		t.Fatal(err)
	}
	if c.UnixSocketMode != 0o666 || c.DBTxEnd != "rollback" || !c.LogQuery || c.TraceHeader != "X-Request-Id" {
		t.Errorf("set: %+v", c)
	}
	if !strings.Contains(strings.Join(c.Warnings, "\n"), "rolled back") {
		t.Errorf("no warning for db-tx-end = rollback: %q", c.Warnings)
	}
}

func TestDumpConfig(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "api.conf")
	os.WriteFile(file, []byte("db-uri = \"authenticator:s3cret@localhost/db.fdb\"\njwt-secret = \"averyveryverylongsecretofthirtytwochars\"\ndb-pool = 4\n"), 0o600)
	t.Setenv("FBREST_ADMIN_SERVER_TOKEN", "abcdefghijklmnopqrstu")
	t.Setenv("FBREST_DB_ANON_ROLE", "web_anon")
	c, err := Load(file)
	if err != nil {
		t.Fatal(err)
	}
	d := c.Dump()
	for _, want := range []string{
		`db-uri = "authenticator:***@localhost/db.fdb"`,
		`jwt-secret = "***"`,
		`admin-server-token = "***"`,
		`db-pool = "4"`,
		`db-anon-role = "web_anon"`,
		`db-safe-updates = "true"`,
		`db-pool-acquisition-timeout = "10"`,
		`db-tx-end = "commit-allow-override"`,
		`server-port = "3000"`,
	} {
		if !strings.Contains(d, want+"\n") {
			t.Errorf("dump lacks %s:\n%s", want, d)
		}
	}
	if strings.Contains(d, "s3cret") || strings.Contains(d, "averyvery") || strings.Contains(d, "abcdefgh") {
		t.Errorf("dump shows a secret:\n%s", d)
	}
	// every setting is listed once, and the dump loads back
	if n := strings.Count(d, "\n"); n != len(keys) {
		t.Errorf("dump has %d lines for %d settings", n, len(keys))
	}
	again := filepath.Join(dir, "dump.conf")
	os.WriteFile(again, []byte(strings.ReplaceAll(strings.ReplaceAll(d, `"***"`, `""`), "***", "x")), 0o600)
	t.Setenv("FBREST_ADMIN_SERVER_TOKEN", "")
	if _, err := Load(again); err != nil {
		t.Errorf("the dump doesn't load: %v", err)
	}
}

func TestPostgREST16Settings(t *testing.T) {
	t.Setenv("FBREST_DB_URI", "u:p@localhost/db.fdb")
	c, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if c.ClientErrorVerbosity != "verbose" || c.ReusePort || c.AdminUnixSocket != "" || c.AdminUnixSocketMode != 0o660 {
		t.Errorf("defaults: %+v", c)
	}
	for _, v := range []string{"true", "all", "on"} {
		t.Setenv("FBREST_LOG_QUERY", v)
		if c, err := Load(""); err != nil || !c.LogQuery {
			t.Errorf("log-query = %s: %v %v", v, c.LogQuery, err)
		}
	}
	for _, v := range []string{"false", "disabled", ""} {
		t.Setenv("FBREST_LOG_QUERY", v)
		if c, err := Load(""); err != nil || c.LogQuery {
			t.Errorf("log-query = %q: %v %v", v, c.LogQuery, err)
		}
	}
	t.Setenv("FBREST_CLIENT_ERROR_VERBOSITY", "MINIMAL")
	t.Setenv("FBREST_SERVER_REUSEPORT", "true")
	t.Setenv("FBREST_ADMIN_SERVER_UNIX_SOCKET", "/run/fbr/admin.sock")
	t.Setenv("FBREST_ADMIN_SERVER_UNIX_SOCKET_MODE", "600")
	if c, err = Load(""); err != nil {
		t.Fatal(err)
	}
	if c.ClientErrorVerbosity != "minimal" || !c.ReusePort || c.AdminUnixSocket != "/run/fbr/admin.sock" || c.AdminUnixSocketMode != 0o600 {
		t.Errorf("set: %+v", c)
	}
	for env, v := range map[string]string{
		"FBREST_CLIENT_ERROR_VERBOSITY":        "terse",
		"FBREST_ADMIN_SERVER_UNIX_SOCKET_MODE": "1777",
		"FBREST_SERVER_UNIX_SOCKET":            "/run/fbr/admin.sock",
		"FBREST_ADMIN_SERVER_PORT":             "3000",
	} {
		t.Run(env, func(t *testing.T) {
			t.Setenv(env, v)
			if _, err := Load(""); err == nil {
				t.Errorf("%s=%s accepted", env, v)
			}
		})
	}
}

func TestStatementTimeoutSettings(t *testing.T) {
	t.Setenv("FBREST_DB_URI", "u:p@localhost/db")
	t.Setenv("FBREST_DB_STATEMENT_TIMEOUT", "2.5")
	t.Setenv("FBREST_DB_ROLE_STATEMENT_TIMEOUT", "web_anon=1, Reports=120 ,web_user=0")
	c, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	for role, want := range map[string]time.Duration{"web_anon": time.Second, "REPORTS": 120 * time.Second, "web_user": 0, "other": 2500 * time.Millisecond} {
		if got := c.StatementTimeout(role); got != want {
			t.Errorf("%s: got %v, want %v", role, got, want)
		}
	}
	for _, bad := range []string{"web_anon", "web anon=1", "web_anon=-1", "web_anon=x"} {
		t.Setenv("FBREST_DB_ROLE_STATEMENT_TIMEOUT", bad)
		if _, err := Load(""); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
	t.Setenv("FBREST_DB_ROLE_STATEMENT_TIMEOUT", "")
	t.Setenv("FBREST_DB_STATEMENT_TIMEOUT", "-1")
	if _, err := Load(""); err == nil {
		t.Error("negative timeout: no error")
	}
}

func TestReadReplicaSettings(t *testing.T) {
	pf := filepath.Join(t.TempDir(), "pw")
	os.WriteFile(pf, []byte("s3cret\n"), 0o600)
	t.Setenv("FBREST_DB_URI", "authenticator@primary/db")
	t.Setenv("FBREST_DB_PASSWORD_FILE", pf)
	t.Setenv("FBREST_DB_URI_READ", "authenticator@replica/db")
	c, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if c.DBURIRead != "authenticator:s3cret@replica/db" {
		t.Errorf("db-uri-read %q", c.DBURIRead)
	}
	if strings.Contains(c.Dump(), "s3cret") {
		t.Error("-dump-config shows the password")
	}
	t.Setenv("FBREST_DB_URI_READ", "reader:other@replica/db") // its own password
	if c, err = Load(""); err != nil || c.DBURIRead != "reader:other@replica/db" {
		t.Errorf("own password: %q %v", c.DBURIRead, err)
	}
}
