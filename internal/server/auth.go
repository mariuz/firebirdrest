package server

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/golang-jwt/jwt/v5"

	"github.com/mariuz/firebirdrest/internal/query"
)

// authenticate validates the bearer token (if any) and selects the Firebird role.
func (s *Server) authenticate(rc *reqCtx) error {
	h := rc.r.Header.Get("Authorization")
	if h == "" {
		if s.conf().DBAnonRole == "" {
			return &query.Error{Status: 401, Code: "FBRST302",
				Message: "anonymous access is disabled", Hint: "send an Authorization: Bearer <JWT> header"}
		}
		rc.role, rc.anon = s.conf().DBAnonRole, true
		return nil
	}
	scheme, token, ok := strings.Cut(h, " ")
	if !ok || !strings.EqualFold(scheme, "bearer") || strings.TrimSpace(token) == "" {
		return jwtError("expected Authorization: Bearer <token>")
	}
	if !s.jwtv().enabled() {
		return &query.Error{Status: 500, Code: "FBRST300", Message: "server lacks JWT secret",
			Hint: "set jwt-secret or jwt-jwks-url"}
	}
	claims, err := s.jwtv().verify(strings.TrimSpace(token))
	if err != nil {
		switch {
		case errors.Is(err, jwt.ErrTokenExpired):
			return jwtError("JWT expired")
		case errors.Is(err, jwt.ErrTokenNotValidYet):
			return jwtError("JWT not valid yet")
		case errors.Is(err, jwt.ErrTokenInvalidAudience):
			return jwtError("JWT not in audience")
		case errors.Is(err, jwt.ErrTokenInvalidIssuer):
			return jwtError("JWT not from an accepted issuer")
		}
		return jwtError(err.Error())
	}
	rc.claims = claims // shared with the JWT cache: read only
	role := claimPath(claims, s.conf().JWTRoleClaim)
	if role == "" {
		if s.conf().DBAnonRole == "" {
			return jwtError(fmt.Sprintf("JWT has no %q claim and no anonymous role is configured", s.conf().JWTRoleClaim))
		}
		role = s.conf().DBAnonRole
	}
	if !roleName.MatchString(role) {
		return jwtError(fmt.Sprintf("invalid role name %q", role))
	}
	rc.role = role
	return nil
}

// claimPath reads the role from the claims along path, PostgREST's
// jwt-role-claim-key syntax: dotted keys ("app_metadata.role"), keys in
// double quotes for names with dots (."https://example.com/role"), and
// array indexes ("realm_access.roles[0]", negative from the end). A path
// that is itself the name of a claim is read as that claim.
func claimPath(c map[string]any, path string) string {
	if p := strings.TrimSpace(path); strings.HasPrefix(p, "$") {
		return jsonPathClaim(c, p)
	}
	if v, ok := c[strings.TrimPrefix(path, ".")].(string); ok {
		return v
	}
	var cur any = c
	rest := strings.TrimPrefix(strings.TrimSpace(path), ".")
	for rest != "" {
		var key string
		if strings.HasPrefix(rest, `"`) {
			end := strings.Index(rest[1:], `"`)
			if end < 0 {
				return ""
			}
			key, rest = rest[1:end+1], rest[end+2:]
		} else {
			end := strings.IndexAny(rest, ".[")
			if end < 0 {
				end = len(rest)
			}
			key, rest = rest[:end], rest[end:]
		}
		if key != "" {
			m, ok := cur.(map[string]any)
			if !ok {
				return ""
			}
			cur = m[key]
		}
		for strings.HasPrefix(rest, "[") {
			end := strings.Index(rest, "]")
			if end < 0 {
				return ""
			}
			if f := strings.TrimSpace(rest[1:end]); strings.HasPrefix(f, "?") {
				// PostgREST's older filter: [?(@ == "admin")], ^==, ==^, *==
				if cur = firstMatch(cur, f[1:]); cur == nil {
					return ""
				}
				rest = rest[end+1:]
				continue
			}
			i, err := strconv.Atoi(strings.TrimSpace(rest[1:end]))
			arr, ok := cur.([]any)
			if err != nil || !ok {
				return ""
			}
			if i < 0 {
				i += len(arr)
			}
			if i < 0 || i >= len(arr) {
				return ""
			}
			cur, rest = arr[i], rest[end+1:]
		}
		rest = strings.TrimPrefix(rest, ".")
	}
	s, _ := cur.(string)
	return s
}

func jwtError(msg string) error {
	return &query.Error{Status: 401, Code: "FBRST301", Message: msg}
}

// jsonPathClaim reads the role with the RFC 9535 JSONPath subset PostgREST 16
// takes for jwt-role-claim-key: $.a.b, $."a.b" or $['a.b'], [n] (negative
// from the end), and a filter picking the first matching element of an
// array: [?@ == "admin"], [?(@ != "x")], [?search(@, "^app_")],
// [?match(@, "app_.*")], and the older ^== (starts with), ==^ (ends with)
// and *== (contains).
func jsonPathClaim(c map[string]any, path string) string {
	var cur any = c
	rest := strings.TrimSpace(path[1:])
	for rest != "" {
		switch {
		case strings.HasPrefix(rest, ".") && len(rest) > 1 && rest[1] == '"':
			end := strings.Index(rest[2:], `"`)
			if end < 0 {
				return ""
			}
			m, ok := cur.(map[string]any)
			if !ok {
				return ""
			}
			cur, rest = m[rest[2:end+2]], rest[end+3:]
		case strings.HasPrefix(rest, "."):
			end := strings.IndexAny(rest[1:], ".[")
			if end < 0 {
				end = len(rest) - 1
			}
			m, ok := cur.(map[string]any)
			if !ok || end == 0 {
				return ""
			}
			cur, rest = m[rest[1:end+1]], rest[end+1:]
		case strings.HasPrefix(rest, "[") && len(rest) > 1 && (rest[1] == '\'' || rest[1] == '"'):
			q := rest[1]
			end := strings.IndexByte(rest[2:], q)
			if end < 0 || !strings.HasPrefix(rest[end+3:], "]") {
				return ""
			}
			m, ok := cur.(map[string]any)
			if !ok {
				return ""
			}
			cur, rest = m[rest[2:end+2]], rest[end+4:]
		case strings.HasPrefix(rest, "[?"):
			end := filterEnd(rest)
			if end < 0 {
				return ""
			}
			if cur = firstMatch(cur, rest[2:end]); cur == nil {
				return ""
			}
			rest = rest[end+1:]
		case strings.HasPrefix(rest, "["):
			end := strings.Index(rest, "]")
			if end < 0 {
				return ""
			}
			i, err := strconv.Atoi(strings.TrimSpace(rest[1:end]))
			arr, ok := cur.([]any)
			if err != nil || !ok {
				return ""
			}
			if i < 0 {
				i += len(arr)
			}
			if i < 0 || i >= len(arr) {
				return ""
			}
			cur, rest = arr[i], rest[end+1:]
		default:
			return ""
		}
	}
	s, _ := cur.(string)
	return s
}

// filterEnd finds the "]" closing a filter, skipping quoted strings.
func filterEnd(s string) int {
	var quote byte
	for i := 2; i < len(s); i++ {
		switch {
		case quote != 0:
			if s[i] == '\\' {
				i++
			} else if s[i] == quote {
				quote = 0
			}
		case s[i] == '"' || s[i] == '\'':
			quote = s[i]
		case s[i] == ']':
			return i
		}
	}
	return -1
}

var filterCmp = regexp.MustCompile(`^@\s*(==|!=|\^==|==\^|\*==)\s*("(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*')$`)
var filterFn = regexp.MustCompile(`^(search|match)\(\s*@\s*,\s*("(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*')\s*\)$`)

// firstMatch returns the first string element of an array that satisfies
// the filter expression, or nil.
func firstMatch(v any, expr string) any {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	expr = strings.TrimSpace(expr)
	for strings.HasPrefix(expr, "(") && strings.HasSuffix(expr, ")") && !filterFn.MatchString(expr) {
		expr = strings.TrimSpace(expr[1 : len(expr)-1])
	}
	var test func(string) bool
	if m := filterCmp.FindStringSubmatch(expr); m != nil {
		lit := unquoteLit(m[2])
		switch m[1] {
		case "==":
			test = func(s string) bool { return s == lit }
		case "!=":
			test = func(s string) bool { return s != lit }
		case "^==":
			test = func(s string) bool { return strings.HasPrefix(s, lit) }
		case "==^":
			test = func(s string) bool { return strings.HasSuffix(s, lit) }
		case "*==":
			test = func(s string) bool { return strings.Contains(s, lit) }
		}
	} else if m := filterFn.FindStringSubmatch(expr); m != nil {
		pattern := unquoteLit(m[2])
		if m[1] == "match" {
			pattern = "^(?:" + pattern + ")$" // match is anchored, search is not
		}
		re, err := regexp.Compile(pattern)
		if err != nil {
			return nil
		}
		test = re.MatchString
	} else {
		return nil
	}
	for _, e := range arr {
		if s, ok := e.(string); ok && test(s) {
			return s
		}
	}
	return nil
}

// unquoteLit reads a JSONPath string literal in single or double quotes.
func unquoteLit(q string) string {
	body := q[1 : len(q)-1]
	var sb strings.Builder
	for i := 0; i < len(body); i++ {
		if body[i] == '\\' && i+1 < len(body) {
			i++
		}
		sb.WriteByte(body[i])
	}
	return sb.String()
}
