// Command firebirdrest serves a RESTful API from an existing Firebird database.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // Prefer: timezone= works without a system time zone database

	"github.com/nakagami/firebirdsql"

	"github.com/mariuz/firebirdrest/internal/config"
	"github.com/mariuz/firebirdrest/internal/server"
)

func main() {
	showVersion := flag.Bool("version", false, "print version and exit")
	checkOnly := flag.Bool("check", false, "load the configuration, report problems and exit without connecting")
	dumpConfig := flag.Bool("dump-config", false, "print the settings in use as a config file (secrets hidden) and exit")
	dumpSchema := flag.Bool("dump-schema", false, "connect, print the schema cache as JSON and exit")
	ready := flag.Bool("ready", false, "ask the running server's admin endpoint whether it is ready; exit 0 if so, 1 if not")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: firebirdrest [config-file]\n\nSettings can also be given as FBREST_* environment variables.\n")
		flag.PrintDefaults()
	}
	flag.Parse()
	if server.Version == "dev" {
		// go install github.com/mariuz/firebirdrest/cmd/firebirdrest@v1.2.3
		if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
			server.Version = bi.Main.Version
		}
	}
	if *showVersion {
		fmt.Println("firebirdrest", server.Version)
		return
	}
	cfg, err := config.Load(flag.Arg(0))
	if err != nil {
		fmt.Fprintln(os.Stderr, "config error:", err)
		os.Exit(2)
	}
	if *ready {
		os.Exit(checkReady(cfg))
	}
	if *dumpConfig {
		fmt.Print(cfg.Dump())
		return
	}
	if *dumpSchema {
		out, err := dumpSchemas(context.Background(), cfg)
		if err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
		os.Stdout.Write(append(out, '\n'))
		return
	}
	if *checkOnly {
		if cfg.TLSCert != "" {
			certs, err := newCertStore(cfg.TLSCert, cfg.TLSKey)
			if err != nil {
				fmt.Fprintln(os.Stderr, "config error: server-tls-cert:", err)
				os.Exit(2)
			}
			if c := certs.cert.Load(); c.Leaf != nil {
				fmt.Printf("TLS certificate %q expires %s\n", c.Leaf.Subject.CommonName, c.Leaf.NotAfter.UTC().Format(time.RFC3339))
			}
		}
		for _, k := range config.UnusedDBEnv() {
			cfg.Warnings = append(cfg.Warnings, k+" sets nothing: no such setting for a database, or one of the whole server")
		}
		for _, w := range cfg.Warnings {
			fmt.Fprintln(os.Stderr, "warning:", w)
		}
		if len(cfg.Databases) > 0 {
			for _, d := range cfg.Databases {
				fmt.Printf("database %s: /%s/, db-uri %s\n", d.Name, d.Name, config.RedactURI(d.DBURI))
			}
			fmt.Printf("configuration ok: firebirdrest %s, %d databases, %d warning(s)\n", server.Version, len(cfg.Databases), len(cfg.Warnings))
			return
		}
		fmt.Printf("configuration ok: firebirdrest %s, db-uri %s, %d warning(s)\n", server.Version, config.RedactURI(cfg.DBURI), len(cfg.Warnings))
		return
	}

	level := new(slog.LevelVar) // SIGHUP may change it
	level.Set(logLevel(cfg.LogLevel))
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	log.Info("starting firebirdrest", "version", server.Version)
	for _, w := range cfg.Warnings {
		log.Warn("configuration", "warning", w)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var srv apiServer
	if len(cfg.Databases) > 0 {
		// each database connects on its own; the others are served meanwhile
		multi := server.NewMulti(ctx, cfg, log)
		log.Info("serving databases", "databases", strings.Join(multi.Names(), ","))
		srv = multi
	} else {
		for attempt := 1; ; attempt++ {
			s, err := server.New(ctx, cfg, log)
			if err == nil {
				srv = s
				break
			}
			wait := time.Duration(min(attempt, 10)) * time.Second
			log.Error("database not ready, retrying", "err", err, "in", wait)
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
		}
	}
	defer srv.Close()

	var certs *certStore
	if cfg.TLSCert != "" {
		if certs, err = newCertStore(cfg.TLSCert, cfg.TLSKey); err != nil {
			log.Error("TLS", "err", err)
			os.Exit(2)
		}
		log.Info("TLS certificate loaded", certs.describe()...)
		certs.warnExpiry(log)
	}

	// SIGUSR1 reloads the schema cache, SIGHUP the TLS certificate and the
	// schema cache (not available on Windows).
	reloadOnSignal(srv, certs, log, func() {
		// settings that apply without a restart
		c, err := config.Load(flag.Arg(0))
		if err != nil {
			log.Error("configuration reload failed, keeping the current settings", "err", err)
			return
		}
		changed, restart, err := srv.Apply(c)
		if err != nil {
			log.Error("configuration reload failed, keeping the current settings", "err", err)
			return
		}
		if l := logLevel(c.LogLevel); l != level.Level() {
			level.Set(l)
		}
		for _, w := range c.Warnings {
			log.Warn(w)
		}
		if len(changed) > 0 {
			log.Warn("settings reloaded", "changed", strings.Join(changed, ","))
		} else {
			log.Info("settings reloaded", "changed", "none")
		}
		if len(restart) > 0 {
			log.Warn("changed settings need a restart; keeping their current values", "settings", strings.Join(restart, ","))
		}
	})

	// POST_EVENT '<db-reload-event>' from the database also reloads it.
	if multi, ok := srv.(*server.Multi); ok {
		for _, d := range cfg.Databases {
			if d.DBReloadEvent != "" {
				name := d.Name
				go listenReload(ctx, d, func(ctx context.Context) error { return multi.ReloadDB(ctx, name) }, log.With("db", name))
			}
		}
	} else if cfg.DBReloadEvent != "" {
		go listenReload(ctx, cfg, srv.Reload, log)
	}

	if cfg.AdminPort > 0 || cfg.AdminUnixSocket != "" {
		admin := adminHandler(srv, cfg.AdminToken, cfg.AdminPprof)
		var aln net.Listener
		if cfg.AdminUnixSocket != "" {
			if aln, err = listenUnix(cfg.AdminUnixSocket, os.FileMode(cfg.AdminUnixSocketMode)); err != nil {
				log.Error("admin-server-unix-socket", "err", err)
				os.Exit(1)
			}
			log.Info("admin server listening", "socket", cfg.AdminUnixSocket, "mode", fmt.Sprintf("%o", cfg.AdminUnixSocketMode), "token", cfg.AdminToken != "")
		} else {
			addr := net.JoinHostPort(cfg.AdminHost, strconv.Itoa(cfg.AdminPort))
			if aln, err = listenTCP(addr, cfg.ReusePort); err != nil {
				log.Error("admin server", "err", err)
				os.Exit(1)
			}
			log.Info("admin server listening", "addr", addr, "token", cfg.AdminToken != "")
		}
		go func() {
			as := &http.Server{Handler: admin, ReadHeaderTimeout: 10 * time.Second,
				ReadTimeout: 30 * time.Second, WriteTimeout: 60 * time.Second, IdleTimeout: 120 * time.Second, MaxHeaderBytes: 64 << 10}
			if err := as.Serve(aln); err != nil {
				log.Error("admin server stopped", "err", err)
			}
		}()
	}

	addr := net.JoinHostPort(cfg.ServerHost, strconv.Itoa(cfg.ServerPort))
	timeout := time.Duration(cfg.ServerTimeout) * time.Second
	hs := &http.Server{Addr: addr, Handler: srv,
		ReadHeaderTimeout: 10 * time.Second,
		// a request may take server-request-timeout to arrive and as long again to
		// be answered; the handler also cancels its work at that deadline
		ReadTimeout:    timeout,
		WriteTimeout:   2 * timeout,
		IdleTimeout:    120 * time.Second,
		MaxHeaderBytes: 64 << 10,
	}
	if certs != nil {
		hs.TLSConfig = certs.tlsConfig()
	}
	// the server's own errors (mostly failed TLS handshakes from scanners and
	// plain-HTTP clients) go to the structured log, at debug level
	hs.ErrorLog = slog.NewLogLogger(log.Handler(), slog.LevelDebug)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		<-ctx.Done()
		log.Info("shutting down: finishing requests in flight")
		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := hs.Shutdown(sctx); err != nil {
			log.Warn("requests still running after 10s, closing anyway", "err", err)
		}
	}()
	var ln net.Listener
	if cfg.UnixSocket != "" {
		if ln, err = listenUnix(cfg.UnixSocket, os.FileMode(cfg.UnixSocketMode)); err != nil {
			log.Error("server-unix-socket", "err", err)
			os.Exit(1)
		}
		log.Info("listening", "socket", cfg.UnixSocket, "mode", fmt.Sprintf("%o", cfg.UnixSocketMode), "tls", certs != nil)
	} else {
		if ln, err = listenTCP(addr, cfg.ReusePort); err != nil {
			log.Error("server stopped", "err", err)
			os.Exit(1)
		}
		log.Info("listening", "addr", addr, "tls", certs != nil, "reuseport", cfg.ReusePort)
	}
	serve := func() error { return hs.Serve(ln) }
	if certs != nil {
		serve = func() error { return hs.ServeTLS(ln, "", "") } // the certificate comes from TLSConfig
	}
	if err := serve(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Error("server stopped", "err", err)
		os.Exit(1)
	}
	// Serve returns as soon as Shutdown starts: wait for the requests
	// in flight before the deferred srv.Close() closes their connections
	<-stopped
}

// apiServer is a Server, or a Multi serving several databases.
type apiServer interface {
	http.Handler
	adminServer
	Apply(*config.Config) (changed, restart []string, err error)
	Close()
}

// dumpSchemas is -dump-schema: the schema cache as JSON, or with several
// databases an object of them by name.
func dumpSchemas(ctx context.Context, cfg *config.Config) ([]byte, error) {
	if len(cfg.Databases) == 0 {
		return server.DumpSchema(ctx, cfg)
	}
	out := map[string]json.RawMessage{}
	for _, d := range cfg.Databases {
		b, err := server.DumpSchema(ctx, d)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", d.Name, err)
		}
		out[d.Name] = b
	}
	return json.MarshalIndent(out, "", "  ")
}

func listenReload(ctx context.Context, cfg *config.Config, reload func(context.Context) error, log *slog.Logger) {
	for ctx.Err() == nil {
		ev, err := firebirdsql.NewFBEvent(cfg.DBURI)
		if err == nil {
			_, err = ev.Subscribe([]string{cfg.DBReloadEvent}, func(e firebirdsql.Event) {
				log.Info("reload event received", "event", e.Name)
				if err := reload(context.Background()); err != nil {
					log.Error("schema reload failed", "err", err)
				}
			})
		}
		if err == nil {
			log.Info("listening for reload event", "event", cfg.DBReloadEvent)
			<-ctx.Done()
			ev.Close()
			return
		}
		log.Warn("cannot subscribe to reload event, retrying", "err", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(30 * time.Second):
		}
	}
}

// listenUnix listens on a Unix socket with the given permissions. A socket
// file left by an earlier run is removed first; any other file is not.
func listenUnix(path string, mode os.FileMode) (net.Listener, error) {
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("%s exists and is not a socket", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, mode); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

func logLevel(s string) slog.Level {
	switch s {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error", "crit":
		return slog.LevelError
	}
	return slog.LevelInfo
}

// listenTCP listens on addr, with SO_REUSEPORT when reuse is set so that
// several instances can share the port (a new one starts before the old one
// stops, and the kernel spreads connections over them).
func listenTCP(addr string, reuse bool) (net.Listener, error) {
	if !reuse {
		return net.Listen("tcp", addr)
	}
	lc := net.ListenConfig{Control: reusePort}
	return lc.Listen(context.Background(), "tcp", addr)
}

// checkReady asks the admin server's /ready endpoint, for -ready: a health
// check from the command line, for containers without curl. It returns the
// exit status: 0 ready, 1 not ready or unreachable, 2 no admin server.
func checkReady(cfg *config.Config) int {
	client := &http.Client{Timeout: 5 * time.Second}
	url := ""
	switch {
	case cfg.AdminUnixSocket != "":
		sock := cfg.AdminUnixSocket
		client.Transport = &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", sock)
		}}
		url = "http://admin/ready"
	case cfg.AdminPort > 0:
		host := cfg.AdminHost
		if ip := net.ParseIP(host); host == "" || ip != nil && ip.IsUnspecified() {
			host = "127.0.0.1" // listening on every address: ask the local one
		}
		url = "http://" + net.JoinHostPort(host, strconv.Itoa(cfg.AdminPort)) + "/ready"
	default:
		fmt.Fprintln(os.Stderr, "-ready needs the admin server: set admin-server-port or admin-server-unix-socket")
		return 2
	}
	resp, err := client.Get(url)
	if err != nil {
		fmt.Fprintln(os.Stderr, "not ready:", err)
		return 1
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintln(os.Stderr, "not ready:", resp.Status)
		return 1
	}
	fmt.Println("ready")
	return 0
}
