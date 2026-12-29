package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sync"
	"time"
)

// auditLog writes one JSON line per audited request (audit-log). The file is
// opened for appending and reopened on SIGHUP, so logrotate can move it.
type auditLog struct {
	mu   sync.Mutex
	w    io.Writer
	f    *os.File // nil for stdout and stderr
	dest string
}

func openAuditLog(dest string) (*auditLog, error) {
	switch dest {
	case "":
		return nil, nil
	case "stdout":
		return &auditLog{w: os.Stdout, dest: dest}, nil
	case "stderr":
		return &auditLog{w: os.Stderr, dest: dest}, nil
	}
	f, err := os.OpenFile(dest, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o640)
	if err != nil {
		return nil, fmt.Errorf("audit-log: %w", err)
	}
	return &auditLog{w: f, f: f, dest: dest}, nil
}

// write appends one record. Each record is a single write, so lines from
// concurrent requests never interleave.
func (a *auditLog) write(rec *auditRecord) error {
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	a.mu.Lock()
	defer a.mu.Unlock()
	_, err = a.w.Write(b)
	return err
}

// reopen opens the file again in place, under the lock that writes take, so
// a write never meets a closed file. On failure the old file stays in use.
func (a *auditLog) reopen() error {
	if a.f == nil {
		return nil
	}
	f, err := os.OpenFile(a.dest, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o640)
	if err != nil {
		return fmt.Errorf("audit-log: %w", err)
	}
	a.mu.Lock()
	old := a.f
	a.w, a.f = f, f
	a.mu.Unlock()
	old.Close()
	return nil
}

func (a *auditLog) close() {
	if a == nil || a.f == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.f.Close()
}

// auditRecord is one line of the audit log.
type auditRecord struct {
	Time     string         `json:"time"`
	Event    string         `json:"event"`        // write, read or denied
	DB       string         `json:"db,omitempty"` // the database, when several are served
	Method   string         `json:"method"`
	Path     string         `json:"path"`
	Query    string         `json:"query,omitempty"`
	Status   int            `json:"status"`
	Error    string         `json:"error,omitempty"` // the error code of a failed request
	Role     string         `json:"role,omitempty"`
	Anon     bool           `json:"anonymous,omitempty"`
	Claims   map[string]any `json:"claims,omitempty"`
	ClientIP string         `json:"client_ip"`
	Rows     *int64         `json:"rows,omitempty"` // rows a write changed
	Tx       string         `json:"tx,omitempty"`   // commit or rollback, for a write that ran
	TookMS   float64        `json:"took_ms"`
	TraceID  string         `json:"trace_id,omitempty"`
	Header   string         `json:"trace_header,omitempty"` // the server-trace-header value
}

// auditSlot lets handle report the request context back to ServeHTTP.
type auditSlot struct{ rc *reqCtx }

type auditKey struct{}

func withAuditSlot(r *http.Request) (*http.Request, *auditSlot) {
	slot := &auditSlot{}
	return r.WithContext(context.WithValue(r.Context(), auditKey{}, slot)), slot
}

func auditSlotFrom(ctx context.Context) *auditSlot {
	slot, _ := ctx.Value(auditKey{}).(*auditSlot)
	return slot
}

// auditEvent says whether a request is audited, and as what: every write
// (and every call of a procedure or function by POST), every request refused
// for want of credentials or privileges, and with audit-log-reads the reads.
func auditEvent(method string, status int, reads bool) string {
	switch {
	case method == http.MethodOptions:
		return ""
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return "denied"
	case method == http.MethodPost || method == http.MethodPut || method == http.MethodPatch || method == http.MethodDelete:
		return "write"
	case reads:
		return "read"
	}
	return ""
}

// audit writes the record of a finished request, if it is audited.
func (s *Server) audit(r *http.Request, slot *auditSlot, status int, errCode string, start time.Time, traceID, traceVal string) {
	a := s.auditl.Load()
	if a == nil {
		return
	}
	cfg := s.conf()
	ev := auditEvent(r.Method, status, cfg.AuditLogReads)
	if ev == "" {
		return
	}
	rec := &auditRecord{
		Time:     start.UTC().Format(time.RFC3339Nano),
		Event:    ev,
		DB:       cfg.Name,
		Method:   r.Method,
		Path:     r.URL.Path,
		Query:    r.URL.RawQuery,
		Status:   status,
		Error:    errCode,
		ClientIP: clientIP(r, cfg.ClientIPHeader),
		TookMS:   float64(time.Since(start).Microseconds()) / 1000,
		TraceID:  traceID,
		Header:   traceVal,
	}
	if rc := slot.rc; rc != nil {
		rec.Role, rec.Anon = rc.role, rc.anon
		for _, k := range cfg.AuditLogClaims {
			if v, ok := rc.claims[k]; ok {
				if rec.Claims == nil {
					rec.Claims = map[string]any{}
				}
				rec.Claims[k] = v
			}
		}
		if rc.wrote {
			n := rc.rows
			rec.Rows = &n
		}
		if ev != "read" {
			rec.Tx = rc.txOutcome
		}
	}
	err := a.write(rec)
	if errors.Is(err, os.ErrClosed) { // reopened meanwhile (SIGHUP): write to the new file
		if a = s.auditl.Load(); a != nil {
			err = a.write(rec)
		}
	}
	if err != nil {
		s.m.auditErrors.Add(1)
		if now := time.Now().Unix(); now-s.auditWarned.Swap(now) >= 60 {
			s.log.Error("cannot write the audit log", "audit-log", a.dest, "err", err)
		}
	}
}

// applyAudit opens audit-log dest, on every SIGHUP: the same file is reopened
// in place (logrotate may have moved it); a new destination replaces it.
func (s *Server) applyAudit(dest string) error {
	if cur := s.auditl.Load(); cur != nil && cur.dest == dest {
		return cur.reopen()
	}
	a, err := openAuditLog(dest)
	if err != nil {
		return err
	}
	s.setAudit(a)
	return nil
}

// setAudit starts writing to a (nil = no audit log) and closes the previous
// file; a write that meets the closed file retries on the new one.
func (s *Server) setAudit(a *auditLog) {
	s.auditl.Swap(a).close()
}
