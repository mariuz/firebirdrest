package server

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
)

func TestPrivilegedLogin(t *testing.T) {
	uri := os.Getenv("FBREST_TEST_DB_URI")
	if uri == "" {
		t.Skip("FBREST_TEST_DB_URI not set")
	}
	_, rest, _ := strings.Cut(uri, "@")
	for _, c := range []struct{ uri, want string }{
		{uri, ""},
		{"SYSDBA:masterkey@" + rest, "SYSDBA"},
	} {
		db, err := sql.Open("firebirdsql", c.uri)
		if err != nil {
			t.Fatal(err)
		}
		var version string
		if err := db.QueryRow(`SELECT RDB$GET_CONTEXT('SYSTEM', 'ENGINE_VERSION') FROM RDB$DATABASE`).Scan(&version); err != nil {
			t.Fatal(err)
		}
		if got := privilegedLogin(context.Background(), db, version); got != c.want {
			t.Errorf("%s: got %q, want %q", strings.SplitN(c.uri, ":", 2)[0], got, c.want)
		}
		db.Close()
	}
}
