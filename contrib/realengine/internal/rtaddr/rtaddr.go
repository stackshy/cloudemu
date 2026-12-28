// Package rtaddr decides where an engine listens and which address its clients
// are told.
package rtaddr

import (
	"context"
	"net"
	"strconv"
)

const loopback = "127.0.0.1"

// Listen is the address an engine listens on.
type Listen struct{ host string }

// New returns the Listen of host as the server's --host flag takes it. An empty
// or loopback host is 127.0.0.1.
func New(host string) Listen {
	if ip := net.ParseIP(host); host == "" || host == "localhost" || (ip != nil && ip.IsLoopback()) {
		host = loopback
	}

	return Listen{host: host}
}

// Loopback reports whether only this machine can connect.
func (l Listen) Loopback() bool { return l.host == loopback }

// All reports whether the engine listens on every address.
func (l Listen) All() bool {
	ip := net.ParseIP(l.host)

	return ip != nil && ip.IsUnspecified()
}

// Host is the host to listen on.
func (l Listen) Host() string { return l.host }

// CheckFree reports whether port is free where clients look for the engine. On
// macOS a server can listen on every address while another one holds the port on
// 127.0.0.1, and clients then reach the other one.
func (l Listen) CheckFree(port int) error {
	var cfg net.ListenConfig

	for _, host := range []string{loopback, l.Endpoint()} {
		ln, err := cfg.Listen(context.Background(), "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
		if err != nil {
			return err
		}

		if err := ln.Close(); err != nil {
			return err
		}
	}

	return nil
}

// Endpoint is the address clients are told. An engine that listens everywhere
// names 127.0.0.1, which also reaches the published port of a container.
func (l Listen) Endpoint() string {
	if l.All() {
		return loopback
	}

	return l.host
}
