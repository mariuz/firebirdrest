package server

import (
	"slices"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v5"

	"github.com/mariuz/firebirdrest/internal/config"
)

func TestApplyConfig(t *testing.T) {
	ts := testServerWith(t, nil)
	s := serverOf(t, ts)
	oldTok := token(t, jwt.MapClaims{"role": "web_user"})
	if r := do(t, ts, "GET", "/books?select=id&limit=1", "", "Authorization", "Bearer "+oldTok); r.status != 200 {
		t.Fatalf("before: %d %s", r.status, r.body)
	}
	const secret = "a-new-secret-a-new-secret-a-new-secret"
	t.Setenv("FBREST_DB_URI", "other:other@nowhere/db")
	t.Setenv("FBREST_JWT_SECRET", secret)
	t.Setenv("FBREST_DB_ANON_ROLE", "web_anon")
	t.Setenv("FBREST_DB_MAX_ROWS", "2")
	t.Setenv("FBREST_SERVER_CORS_ALLOWED_ORIGINS", "https://app.example")
	t.Setenv("FBREST_SERVER_RATE_LIMIT", "1")
	t.Setenv("FBREST_SERVER_RATE_BURST", "1")
	n, err := config.Load("")
	if err != nil {
		t.Fatal(err)
	}
	changed, restart, err := s.Apply(n)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"jwt-secret", "db-max-rows", "server-cors-allowed-origins", "server-rate-limit"} {
		if !slices.Contains(changed, k) {
			t.Errorf("%s not in changed %v", k, changed)
		}
	}
	if !slices.Contains(restart, "db-uri") || s.conf().DBURI == "other:other@nowhere/db" {
		t.Errorf("db-uri was taken: restart %v", restart)
	}
	// old keys are refused, new ones accepted
	if r := do(t, ts, "GET", "/books?select=id", "", "Authorization", "Bearer "+oldTok); r.status != 401 {
		t.Errorf("old token: %d %s", r.status, r.body)
	}
	tok, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"role": "web_user"}).SignedString([]byte(secret))
	r := do(t, ts, "GET", "/books?select=id&order=id", "", "Authorization", "Bearer "+tok, "Origin", "https://app.example")
	if r.status != 200 || strings.Count(r.body, `"id"`) != 2 {
		t.Errorf("new token, db-max-rows 2: %d %s", r.status, r.body)
	}
	if got := r.header.Get("Access-Control-Allow-Origin"); got != "https://app.example" {
		t.Errorf("CORS origin %q", got)
	}
	// the rate limit (1/s, burst 1) applies from now on
	limited := false
	for range 5 {
		if do(t, ts, "GET", "/books?select=id", "", "Authorization", "Bearer "+tok).status == 429 {
			limited = true
		}
	}
	if !limited {
		t.Error("the new rate limit did not apply")
	}
}
