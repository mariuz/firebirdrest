package config

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestReloaded(t *testing.T) {
	file := filepath.Join(t.TempDir(), "f.conf")
	write := func(s string) *Config {
		t.Helper()
		if err := os.WriteFile(file, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		c, err := Load(file)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	base := `db-uri = "u:p@localhost/db"
jwt-secret = "first-secret-first-secret-first-secret"
db-pool = 10
`
	old := write(base + "server-cors-allowed-origins = \"*\"\n")
	n := write(base + `server-cors-allowed-origins = "https://app.example"
jwt-secret = "second-secret-second-secret-second-secret"
db-max-rows = 50
db-pool = 20
server-port = 4000
`)
	got, changed, restart := old.Reloaded(n)
	if want := []string{"db-max-rows", "jwt-secret", "server-cors-allowed-origins"}; !slices.Equal(changed, want) {
		t.Errorf("changed %v, want %v", changed, want)
	}
	if want := []string{"db-pool", "server-port"}; !slices.Equal(restart, want) {
		t.Errorf("restart %v, want %v", restart, want)
	}
	if got.CORSOrigins != "https://app.example" || got.DBMaxRows != 50 || got.JWTSecret != n.JWTSecret {
		t.Errorf("reloadable settings not taken: %+v", got)
	}
	if got.DBPool != 10 || got.ServerPort != 3000 {
		t.Errorf("restart settings changed: pool %d, port %d", got.DBPool, got.ServerPort)
	}
	if old.CORSOrigins != "*" || old.DBMaxRows != 0 {
		t.Error("the old configuration was modified")
	}
	if _, changed, restart := got.Reloaded(n); len(changed) != 0 || !slices.Equal(restart, []string{"db-pool", "server-port"}) {
		t.Errorf("second reload: changed %v, restart %v", changed, restart)
	}
	if !Reloadable("jwt-secret") || Reloadable("db-uri") {
		t.Error("Reloadable")
	}
}

func TestReloadableKeysExist(t *testing.T) {
	for k := range reloadable {
		if _, ok := keys[k]; !ok {
			t.Errorf("reloadable %q is not a setting", k)
		}
	}
}
