package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeConf(t *testing.T, text string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "firebirdrest.conf")
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDatabases(t *testing.T) {
	p := writeConf(t, `
jwt-secret = "a-shared-secret-that-is-long-enough-1234"
db-anon-role = "web_anon"
db-max-rows = 100
server-port = 4000
log-level = "warn"

[sales]
db-uri = "rest:pw@db1/sales.fdb"
db-max-rows = 500

[hr]
db-uri = "rest:pw@db2/hr.fdb"
db-anon-role = ""
`)
	t.Setenv("FBREST_HR__DB_POOL", "3")
	t.Setenv("FBREST_DB_POOL", "7")
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Databases) != 2 || c.Databases[0].Name != "sales" || c.Databases[1].Name != "hr" {
		t.Fatalf("databases: %+v", c.Databases)
	}
	sales, hr := c.Database("sales"), c.Database("hr")
	if sales.BasePath != "/sales" || sales.DBURI != "rest:pw@db1/sales.fdb" || sales.DBMaxRows != 500 || sales.DBAnonRole != "web_anon" ||
		sales.DBPool != 7 || sales.JWTSecret == "" {
		t.Errorf("sales: %+v", sales)
	}
	if hr.DBMaxRows != 100 || hr.DBAnonRole != "" || hr.DBPool != 3 {
		t.Errorf("hr: max-rows %d, anon %q, pool %d", hr.DBMaxRows, hr.DBAnonRole, hr.DBPool)
	}
	if c.ServerPort != 4000 || sales.ServerPort != 4000 || hr.LogLevel != "warn" {
		t.Errorf("process settings: %d %d %q", c.ServerPort, sales.ServerPort, hr.LogLevel)
	}
	d := c.Dump()
	if !strings.Contains(d, "\n[sales]\n") || !strings.Contains(d, `db-uri = "rest:***@db1/sales.fdb"`) ||
		strings.Contains(d, "pw@") || strings.Count(d, "\nserver-port =") != 1 {
		t.Errorf("dump:\n%s", d)
	}
}

func TestDatabasesFromEnvironment(t *testing.T) {
	t.Setenv("FBREST_SALES__DB_URI", "rest:pw@db1/sales.fdb")
	t.Setenv("FBREST_HR__DB_URI", "rest:pw@db2/hr.fdb")
	t.Setenv("FBREST_HR__DB_MAX_ROWS", "9")
	t.Setenv("FBREST_DB_ANON_ROLE", "web_anon")
	c, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Databases) != 2 || c.Databases[0].Name != "hr" || c.Databases[1].Name != "sales" {
		t.Fatalf("databases: %+v", c.Databases)
	}
	if hr := c.Database("hr"); hr.DBMaxRows != 9 || hr.DBAnonRole != "web_anon" {
		t.Errorf("hr: %+v", hr)
	}
}

func TestDatabasesErrors(t *testing.T) {
	for _, c := range []struct{ conf, want string }{
		{"db-uri = \"a@b/c\"\n[sales]\ndb-uri = \"a@b/d\"\n", "outside the [database] sections"},
		{"[sales]\ndb-max-rows = 5\n", "db-uri (FBREST_SALES__DB_URI) is required in [sales]"},
		{"[sales]\ndb-uri = \"a@b/c\"\nserver-port = 1\n", "server-port applies to the whole server"},
		{"[Sales]\n", "database name \"Sales\""},
		{"[a__b]\n", "database name"},
		{"[sales]\ndb-uri = \"a@b/c\"\n[sales]\n", "[sales] appears twice"},
		{"[sales]\ndb-uri = \"a@b/c\"\ndb-pool = x\n", "[sales] FBREST_DB_POOL must be an integer"},
	} {
		_, err := Load(writeConf(t, c.conf))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: %v, want %q", c.conf, err, c.want)
		}
	}
}

func TestDatabasesWarnings(t *testing.T) {
	c, err := Load(writeConf(t, "[a]\ndb-uri = \"x@h/a\"\n[b]\ndb-uri = \"x@h/b\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	// the same advice for both databases is given once
	n := 0
	for _, w := range c.Warnings {
		if strings.HasPrefix(w, "[a, b] ") && strings.Contains(w, "every request will be refused") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("warnings: %q", c.Warnings)
	}
	t.Setenv("FBREST_A__SERVER_PORT", "1")
	t.Setenv("FBREST_A__NO_SUCH", "1")
	if u := UnusedDBEnv(); len(u) != 2 {
		t.Errorf("unused: %v", u)
	}
}
