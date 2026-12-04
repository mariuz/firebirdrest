//go:build !windows

package main

import (
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/mariuz/firebirdrest/internal/config"
)

func TestCheckReady(t *testing.T) {
	f := &fakeServer{}
	h := adminHandler(f, "a-token-of-sixteen-chars", false)
	ln, err := listenTCP("127.0.0.1:0", false)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h}
	go srv.Serve(ln)
	defer srv.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	cfg := &config.Config{AdminHost: "0.0.0.0", AdminPort: port}
	if got := checkReady(cfg); got != 0 {
		t.Errorf("ready: exit %d", got)
	}
	f.ready = errors.New("database down")
	if got := checkReady(cfg); got != 1 {
		t.Errorf("not ready: exit %d", got)
	}
	if got := checkReady(&config.Config{}); got != 2 {
		t.Errorf("no admin server: exit %d", got)
	}
	if got := checkReady(&config.Config{AdminHost: "127.0.0.1", AdminPort: freePort(t)}); got != 1 {
		t.Errorf("nothing listening: exit %d", got)
	}

	// over the admin Unix socket
	f.ready = nil
	dir, _ := os.MkdirTemp("", "fbr")
	defer os.RemoveAll(dir)
	sock := filepath.Join(dir, "admin.sock")
	uln, err := listenUnix(sock, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	usrv := &http.Server{Handler: h}
	go usrv.Serve(uln)
	defer usrv.Close()
	if got := checkReady(&config.Config{AdminUnixSocket: sock}); got != 0 {
		t.Errorf("socket: exit %d", got)
	}
}

func freePort(t *testing.T) int {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func TestReusePort(t *testing.T) {
	a, err := listenTCP("127.0.0.1:0", true)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	addr := "127.0.0.1:" + strconv.Itoa(a.Addr().(*net.TCPAddr).Port)
	b, err := listenTCP(addr, true)
	if err != nil {
		t.Fatalf("second listener on %s: %v", addr, err)
	}
	b.Close()
	if c, err := listenTCP(addr, false); err == nil {
		c.Close()
		t.Error("a listener without SO_REUSEPORT shared the port")
	}
}
