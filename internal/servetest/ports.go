//go:build unix

package servetest

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const (
	lockDirName  = "cloudemu-servetest-ports"
	lockFileMode = 0o600
)

// Port returns a free TCP port on 127.0.0.1 for a server the test runs itself.
// With CLOUDEMU_PORT_BASE and CLOUDEMU_PORT_COUNT set it comes from that range
// and stays locked until the test ends, so parallel test processes never pick
// the same one.
func Port(tb testing.TB) string {
	tb.Helper()

	base, fixed := envInt(envPortBase)
	if !fixed {
		return freePort(tb)
	}

	count, ok := envInt(envPortCount)
	if !ok || count <= 0 {
		tb.Fatalf("servetest: %s needs a positive %s", envPortBase, envPortCount)
	}

	for p := base; p < base+count; p++ {
		port := strconv.Itoa(p)
		if lockPort(tb, port) {
			return port
		}
	}

	tb.Fatalf("servetest: no free port in %d..%d", base, base+count-1)

	return ""
}

func freePort(tb testing.TB) string {
	tb.Helper()

	var lc net.ListenConfig

	ln, err := lc.Listen(tb.Context(), "tcp", net.JoinHostPort(serveHost, "0"))
	if err != nil {
		tb.Fatalf("servetest: free port: %v", err)
	}

	defer ln.Close()

	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		tb.Fatalf("servetest: free port: %v", err)
	}

	return port
}

// lockPort takes the lock file of port when no live process holds it and the
// port can be bound, and removes the lock when the test ends.
func lockPort(tb testing.TB, port string) bool {
	tb.Helper()

	dir := filepath.Join(os.TempDir(), lockDirName)
	if err := os.MkdirAll(dir, dirMode); err != nil {
		tb.Fatalf("servetest: port locks: %v", err)
	}

	path := filepath.Join(dir, port+".lock")

	if !createLock(path) {
		if !staleLock(path) {
			return false
		}

		_ = os.Remove(path)

		if !createLock(path) {
			return false
		}
	}

	var lc net.ListenConfig

	ln, err := lc.Listen(tb.Context(), "tcp", net.JoinHostPort(serveHost, port))
	if err != nil {
		_ = os.Remove(path)

		return false
	}

	_ = ln.Close()

	tb.Cleanup(func() { _ = os.Remove(path) })

	return true
}

func createLock(path string) bool {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, lockFileMode)
	if err != nil {
		return false
	}

	_, err = f.WriteString(strconv.Itoa(os.Getpid()))

	return errors.Join(err, f.Close()) == nil
}

// staleLock reports whether the process that wrote the lock is gone.
func staleLock(path string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}

	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))

	return err != nil || !alive(pid)
}

// listenerOrder is every listener serve can start, in a fixed order.
func listenerOrder() []Cloud { return []Cloud{AWS, Azure, GCP, OCI, K8s, GCPGRPC} }

// allocatePorts picks one distinct port per listener the instance starts.
func (i *Instance) allocatePorts() {
	i.ports = map[Cloud]string{}
	used := map[string]bool{}

	for _, c := range listenerOrder() {
		if !i.wants(c) && (c != GCP || !i.wants(GCPGRPC)) {
			continue
		}

		p := Port(i.tb)
		for used[p] {
			p = Port(i.tb)
		}

		used[p] = true
		i.ports[c] = p
	}
}
