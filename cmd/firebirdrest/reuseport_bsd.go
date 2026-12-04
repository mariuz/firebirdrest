//go:build darwin || freebsd || netbsd || openbsd || dragonfly

package main

const soReusePort = 0x200 // SO_REUSEPORT
