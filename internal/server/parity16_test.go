package server

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/mariuz/firebirdrest/internal/config"
	"github.com/mariuz/firebirdrest/internal/schema"
)

func TestJSONPathClaim(t *testing.T) {
	var claims map[string]any
	json.Unmarshal([]byte(`{
		"role": "web_user",
		"https://example.com/role": "editor",
		"app_metadata": {"role": "admin", "roles": ["first", "second"]},
		"realm_access": {"roles": ["offline_access", "app_reader", "web_user", "uma_authorization"]},
		"matrix": [["a", "b"], ["c"]]
	}`), &claims)
	for path, want := range map[string]string{
		"$.role":                                       "web_user",
		"$.app_metadata.role":                          "admin",
		"$.app_metadata.roles[1]":                      "second",
		"$.app_metadata.roles[-1]":                     "second",
		`$."https://example.com/role"`:                 "editor",
		`$['https://example.com/role']`:                "editor",
		`$["app_metadata"]["role"]`:                    "admin",
		"$.matrix[0][1]":                               "b",
		`$.realm_access.roles[?@ == "web_user"]`:       "web_user",
		`$.realm_access.roles[?(@ == "web_user")]`:     "web_user",
		`$.realm_access.roles[?@ != "offline_access"]`: "app_reader",
		`$.realm_access.roles[?search(@, "^app_")]`:    "app_reader",
		`$.realm_access.roles[?search(@, "user")]`:     "web_user",
		`$.realm_access.roles[?match(@, "web_.*")]`:    "web_user",
		`$.realm_access.roles[?match(@, "web")]`:       "", // match is anchored
		`$.realm_access.roles[?(@ ^== "app")]`:         "app_reader",
		`$.realm_access.roles[?(@ ==^ "_user")]`:       "web_user",
		`$.realm_access.roles[?(@ *== "authoriz")]`:    "uma_authorization",
		`$.realm_access.roles[?@ == "nobody"]`:         "",
		`$.realm_access.roles[?search(@, "(")]`:        "", // invalid regex
		"$.realm_access.roles":                         "",
		"$.missing.role":                               "",
		"$":                                            "",
		"$role":                                        "",
		// PostgREST's older syntax keeps working, filters included
		`realm_access.roles[?(@ ^== "app")]`:      "app_reader",
		`.realm_access.roles[?(@ == "web_user")]`: "web_user",
	} {
		if got := claimPath(claims, path); got != want {
			t.Errorf("%s: %q, want %q", path, got, want)
		}
	}
}

func TestParseOffset(t *testing.T) {
	for in, want := range map[string]string{
		"05:00": "+05:00", "-4": "-04:00", "+5": "+05:00", "+05:30": "+05:30", "0530": "+05:30",
		"-09:30": "-09:30", "14:00": "+14:00", "0": "+00:00",
	} {
		name, loc, ok := parseOffset(in)
		if !ok || name != want || loc.String() != want {
			t.Errorf("%s: %q %v %v", in, name, loc, ok)
		}
	}
	for _, bad := range []string{"", "+", "25", "14:30", "5:7", "05:60", "abc", "05:00:00", "+-5", "123"} {
		if _, _, ok := parseOffset(bad); ok {
			t.Errorf("%q accepted", bad)
		}
	}
	p := parsePrefer([]string{"timezone=-4"})
	if p.timezone != "-04:00" || p.loc == nil || len(p.invalid) != 0 || p.applied[0] != "timezone=-4" {
		t.Errorf("prefer: %+v", p)
	}
}

func TestResponseHeaders16(t *testing.T) {
	ts := testServerWith(t, func(c *config.Config) { c.ServerTiming = true; c.CORSOrigins = "https://app.example" })
	r := do(t, ts, "GET", "/books?select=id,title&order=id", "")
	if r.status != 200 || r.header.Get("Content-Length") != strconv.Itoa(len(r.body)) {
		t.Errorf("Content-Length %q for %d bytes", r.header.Get("Content-Length"), len(r.body))
	}
	if v := r.header.Get("Vary"); !strings.Contains(v, "Accept") || !strings.Contains(v, "Prefer") || !strings.Contains(v, "Authorization") {
		t.Errorf("Vary: %q", v)
	}
	get := r.body
	r = do(t, ts, "HEAD", "/books?select=id,title&order=id", "")
	// a streamed read's length isn't known without running the GET: no header then
	if cl := r.header.Get("Content-Length"); r.status != 200 || r.body != "" || cl != "" && cl != strconv.Itoa(len(get)) {
		t.Errorf("HEAD: %d %q %q", r.status, r.header.Get("Content-Length"), r.body)
	}
	r = do(t, ts, "GET", "/nothing", "", "Origin", "https://app.example")
	if r.header.Get("Proxy-Status") != "FirebirdREST; error=FBRST205" || r.header.Get("Content-Length") != strconv.Itoa(len(r.body)) {
		t.Errorf("error headers: %v", r.header)
	}
	if !strings.Contains(r.header.Get("Server-Timing"), "jwt;dur=") {
		t.Errorf("no Server-Timing on an error: %v", r.header)
	}
	if vs := r.header.Values("Vary"); len(vs) != 1 || !strings.HasSuffix(vs[0], ", Origin") {
		t.Errorf("CORS Vary lost: %q", vs)
	}
	if r := do(t, ts, "GET", "/", ""); r.header.Get("Content-Length") != strconv.Itoa(len(r.body)) {
		t.Errorf("OpenAPI Content-Length %q for %d bytes", r.header.Get("Content-Length"), len(r.body))
	}

	// a time zone offset (Firebird 4+ has time zones)
	r = do(t, ts, "GET", "/books?select=id&limit=1", "", "Prefer", "timezone=-4")
	if schema.MajorVersion(serverOf(t, ts).catalog.Load().Version) >= 4 && !strings.Contains(r.header.Get("Preference-Applied"), "timezone=-4") {
		t.Errorf("offset not applied: %d %v %s", r.status, r.header, r.body)
	}
}

func TestClientErrorVerbosity(t *testing.T) {
	path := "/books?select=title,missing(*)"
	ts := testServer(t)
	verbose := do(t, ts, "GET", path, "")
	var v map[string]any
	json.Unmarshal([]byte(verbose.body), &v)
	if v["hint"] == nil && v["details"] == nil {
		t.Fatalf("expected a hint or details to compare: %s", verbose.body)
	}
	ts = testServerWith(t, func(c *config.Config) { c.ClientErrorVerbosity = "minimal" })
	minimal := do(t, ts, "GET", path, "")
	var m map[string]any
	json.Unmarshal([]byte(minimal.body), &m)
	if minimal.status != verbose.status || m["code"] != v["code"] || m["message"] != v["message"] || m["hint"] != nil || m["details"] != nil {
		t.Errorf("minimal: %d %s (verbose %s)", minimal.status, minimal.body, verbose.body)
	}
}
