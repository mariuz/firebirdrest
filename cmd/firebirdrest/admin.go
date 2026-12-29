package main

import (
	"context"
	"crypto/subtle"
	"errors"
	"net/http"
	"net/http/pprof"
	"time"

	"github.com/mariuz/firebirdrest/internal/server"
)

// adminServer is what the admin endpoints need from the API server.
type adminServer interface {
	Ready(context.Context) error
	Reload(context.Context) error
	Metrics() http.Handler
}

// dbAdmin is a server of several databases: /ready/<name> and
// /reload/<name> act on one.
type dbAdmin interface {
	ReadyDB(ctx context.Context, name string) error
	ReloadDB(ctx context.Context, name string) error
}

// adminHandler serves the admin port. /live and /ready are always open, so
// health checks and Kubernetes probes need no credentials; with a token,
// /reload, /metrics and /debug/pprof/ need "Authorization: Bearer <token>".
func adminHandler(srv adminServer, token string, withPprof bool) http.Handler {
	admin := http.NewServeMux()
	admin.HandleFunc("/live", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	ready := func(check func(context.Context) error) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			c, cancel := context.WithTimeout(r.Context(), 3*time.Second)
			defer cancel()
			if err := check(c); err != nil {
				// the reason (which database), for people; probes read the status
				status := http.StatusServiceUnavailable
				if errors.Is(err, server.ErrNoDatabase) {
					status = http.StatusNotFound
				}
				http.Error(w, err.Error(), status)
				return
			}
			w.WriteHeader(http.StatusOK)
		}
	}
	admin.HandleFunc("/ready", ready(srv.Ready))
	dbs, multi := srv.(dbAdmin)
	if multi {
		admin.HandleFunc("/ready/{db}", func(w http.ResponseWriter, r *http.Request) {
			name := r.PathValue("db")
			ready(func(c context.Context) error { return dbs.ReadyDB(c, name) })(w, r)
		})
	}
	guard := func(h http.Handler) http.Handler {
		if token == "" {
			return h
		}
		want := []byte("Bearer " + token)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) != 1 {
				w.Header().Set("WWW-Authenticate", `Bearer realm="firebirdrest admin"`)
				http.Error(w, "admin-server-token required", http.StatusUnauthorized)
				return
			}
			h.ServeHTTP(w, r)
		})
	}
	reload := func(do func(context.Context) error) http.Handler {
		return guard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			if err := do(r.Context()); err != nil {
				status := http.StatusInternalServerError
				if errors.Is(err, server.ErrNoDatabase) {
					status = http.StatusNotFound
				}
				http.Error(w, err.Error(), status)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}))
	}
	admin.Handle("/reload", reload(srv.Reload))
	if multi {
		admin.Handle("/reload/{db}", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			name := r.PathValue("db")
			reload(func(c context.Context) error { return dbs.ReloadDB(c, name) }).ServeHTTP(w, r)
		}))
	}
	admin.Handle("/metrics", guard(srv.Metrics()))
	if withPprof {
		admin.Handle("/debug/pprof/", guard(http.HandlerFunc(pprof.Index)))
		admin.Handle("/debug/pprof/cmdline", guard(http.HandlerFunc(pprof.Cmdline)))
		admin.Handle("/debug/pprof/profile", guard(http.HandlerFunc(pprof.Profile)))
		admin.Handle("/debug/pprof/symbol", guard(http.HandlerFunc(pprof.Symbol)))
		admin.Handle("/debug/pprof/trace", guard(http.HandlerFunc(pprof.Trace)))
	}
	return admin
}
