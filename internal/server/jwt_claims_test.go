package server

import (
	"io"
	"log/slog"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"github.com/mariuz/firebirdrest/internal/config"
)

// How claims of odd values or types are judged (golang-jwt v5.4.0 and later).
func TestJWTClaimValues(t *testing.T) {
	const secret = "0123456789abcdef0123456789abcdef"
	for _, c := range []struct {
		aud    string // jwt-aud
		claims jwt.MapClaims
		ok     bool
	}{
		{"", jwt.MapClaims{"role": "web_user"}, true},
		{"", jwt.MapClaims{"role": "web_user", "exp": 0}, false},  // 1970: expired, not "no expiry"
		{"", jwt.MapClaims{"role": "web_user", "aud": 123}, true}, // aud unchecked without jwt-aud
		{"api", jwt.MapClaims{"role": "web_user", "aud": 123}, false},
		{"api", jwt.MapClaims{"role": "web_user", "aud": []any{"x", "api"}}, true},
	} {
		v, err := newJWTVerifier(&config.Config{JWTSecret: secret, JWTAudience: c.aud},
			slog.New(slog.NewTextHandler(io.Discard, nil)), newMetrics())
		if err != nil {
			t.Fatal(err)
		}
		tok, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, c.claims).SignedString([]byte(secret))
		if _, err := v.verify(tok); (err == nil) != c.ok {
			t.Errorf("jwt-aud=%q %v: err=%v, want ok=%v", c.aud, c.claims, err, c.ok)
		}
	}
}
