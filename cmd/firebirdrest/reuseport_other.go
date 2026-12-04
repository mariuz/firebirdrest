//go:build !(linux || darwin || freebsd || netbsd || openbsd || dragonfly)

package main

import (
	"errors"
	"syscall"
)

// reusePort: this system has no SO_REUSEPORT.
func reusePort(network, address string, c syscall.RawConn) error {
	return errors.New("server-reuseport is not available on this system")
}
