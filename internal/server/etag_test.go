package server

import (
	"strings"
	"testing"

	"github.com/mariuz/firebirdrest/internal/config"
)

func TestETagMatches(t *testing.T) {
	for _, c := range []struct {
		list, tag string
		want      bool
	}{
		{`W/"abc"`, `W/"abc"`, true},
		{`"abc"`, `W/"abc"`, true},
		{`"x", W/"abc"`, `W/"abc"`, true},
		{`*`, `W/"abc"`, true},
		{`"abd"`, `W/"abc"`, false},
		{`abc`, `W/"abc"`, false},
	} {
		if got := etagMatches(c.list, c.tag); got != c.want {
			t.Errorf("%q vs %q: got %v", c.list, c.tag, got)
		}
	}
}

func TestETag(t *testing.T) {
	ts := testServerWith(t, func(c *config.Config) { c.ETag = true })
	const path = "/books?select=id,title&order=id"
	r := do(t, ts, "GET", path, "")
	tag := r.header.Get("ETag")
	if r.status != 200 || !strings.HasPrefix(tag, `W/"`) {
		t.Fatalf("GET: %d, ETag %q", r.status, tag)
	}
	if again := do(t, ts, "GET", path, ""); again.header.Get("ETag") != tag || again.body != r.body {
		t.Errorf("a second GET has ETag %q, want %q", again.header.Get("ETag"), tag)
	}
	nm := do(t, ts, "GET", path, "", "If-None-Match", `"other", `+tag)
	if nm.status != 304 || nm.body != "" || nm.header.Get("ETag") != tag || nm.header.Get("Vary") == "" {
		t.Fatalf("If-None-Match: %d %q, headers %v", nm.status, nm.body, nm.header)
	}
	if cl := nm.header.Get("Content-Length"); cl != "" && cl != "0" {
		t.Errorf("304 with Content-Length %s", cl)
	}
	// another representation or other rows: another tag, and a full answer
	for _, c := range []struct{ path, accept string }{
		{path, "text/csv"},
		{path + "&limit=1", ""},
		{"/books?select=id&order=id", ""},
	} {
		h := []string{"If-None-Match", tag}
		if c.accept != "" {
			h = append(h, "Accept", c.accept)
		}
		o := do(t, ts, "GET", c.path, "", h...)
		if o.status != 200 && o.status != 206 || o.header.Get("ETag") == tag {
			t.Errorf("%s %s: %d, ETag %q", c.path, c.accept, o.status, o.header.Get("ETag"))
		}
	}
	// no ETag on HEAD, errors or writes
	if h := do(t, ts, "HEAD", path, ""); h.header.Get("ETag") != "" {
		t.Errorf("HEAD has ETag %q", h.header.Get("ETag"))
	}
	if e := do(t, ts, "GET", "/books?nope=eq.1", ""); e.status < 400 || e.header.Get("ETag") != "" {
		t.Errorf("error: %d, ETag %q", e.status, e.header.Get("ETag"))
	}
	// off
	off := testServerWith(t, nil)
	if r := do(t, off, "GET", path, ""); r.header.Get("ETag") != "" {
		t.Errorf("server-etag off: ETag %q", r.header.Get("ETag"))
	}
}

func TestETagFromSQL(t *testing.T) {
	b := newTxWriter()
	b.Header().Set("ETag", `"v42"`)
	b.Write([]byte(`[1]`))
	b.etag(`"v42"`)
	if b.status != 304 || b.body != nil || b.Header().Get("ETag") != `"v42"` {
		t.Errorf("got %d %v %q", b.status, b.body, b.Header().Get("ETag"))
	}
	b = newTxWriter()
	b.WriteHeader(201)
	b.etag("*")
	if b.status != 201 || b.Header().Get("ETag") != "" {
		t.Errorf("201: got %d, ETag %q", b.status, b.Header().Get("ETag"))
	}
}
