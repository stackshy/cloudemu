//go:build unix

package servetest

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync"
	"testing"
)

// AzureCLIProxy is an HTTP proxy on 127.0.0.1 for the az CLI. It sends every
// CONNECT tunnel to the Azure listener, whatever host az asked for, so az can
// never reach real Azure; any other request gets 405. It is the Go port of
// the kit's loopback-proxy.py.
type AzureCLIProxy struct {
	URL string // http://127.0.0.1:<port>, for HTTPS_PROXY

	target string
	ln     net.Listener
	ctx    context.Context // canceled when the proxy closes, so dials in flight end
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu     sync.Mutex
	hosts  []string
	conns  map[net.Conn]struct{}
	closed bool
}

// StartAzureCLIProxy starts a proxy whose tunnels all go to inst's Azure
// listener. The test's cleanup stops it and closes every tunnel.
func StartAzureCLIProxy(tb testing.TB, inst *Instance) *AzureCLIProxy {
	tb.Helper()

	u, err := url.Parse(inst.URL[Azure])
	if err != nil || u.Host == "" {
		tb.Fatalf("servetest: azure listener %q: %v", inst.URL[Azure], err)
	}

	return startProxy(tb, u.Host)
}

func startProxy(tb testing.TB, target string) *AzureCLIProxy {
	tb.Helper()

	ctx, cancel := context.WithCancel(context.Background())

	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", net.JoinHostPort(serveHost, Port(tb)))
	if err != nil {
		cancel()
		tb.Fatalf("servetest: azure CLI proxy: %v", err)
	}

	p := &AzureCLIProxy{
		URL: "http://" + ln.Addr().String(), target: target, ln: ln, ctx: ctx, cancel: cancel, conns: map[net.Conn]struct{}{},
	}

	p.wg.Add(1)

	go p.serve()

	tb.Cleanup(p.close)

	return p
}

// Hosts returns the hosts az opened tunnels to, in order.
func (p *AzureCLIProxy) Hosts() []string {
	p.mu.Lock()
	defer p.mu.Unlock()

	return append([]string(nil), p.hosts...)
}

func (p *AzureCLIProxy) serve() {
	defer p.wg.Done()

	for {
		c, err := p.ln.Accept()
		if err != nil {
			return
		}

		if !p.track(c) {
			_ = c.Close()

			return
		}

		p.wg.Add(1)

		go p.handle(c)
	}
}

// track records an open connection; it reports false once the proxy closes.
func (p *AzureCLIProxy) track(c net.Conn) bool {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.closed {
		return false
	}

	p.conns[c] = struct{}{}

	return true
}

func (p *AzureCLIProxy) untrack(c net.Conn) {
	p.mu.Lock()
	delete(p.conns, c)
	p.mu.Unlock()

	_ = c.Close()
}

func (p *AzureCLIProxy) handle(c net.Conn) {
	defer p.wg.Done()
	defer p.untrack(c)

	br := bufio.NewReader(c)

	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}

	if req.Method != http.MethodConnect {
		_, _ = io.WriteString(c, "HTTP/1.1 405 Method Not Allowed\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")

		return
	}

	p.mu.Lock()
	p.hosts = append(p.hosts, req.Host)
	p.mu.Unlock()

	up, err := (&net.Dialer{}).DialContext(p.ctx, "tcp", p.target)
	if err != nil {
		_, _ = io.WriteString(c, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")

		return
	}

	if !p.track(up) {
		_ = up.Close()

		return
	}
	defer p.untrack(up)

	if _, err := io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}

	pipe(c, br, up)
}

// pipe copies both ways until either side ends. Bytes the client sent after
// the CONNECT request that br already read go first.
func pipe(c net.Conn, br *bufio.Reader, up net.Conn) {
	done := make(chan struct{})

	go func() {
		defer close(done)

		_, _ = io.Copy(up, br)
		closeWrite(up)
	}()

	_, _ = io.Copy(c, up)
	closeWrite(c)

	<-done
}

// closeWrite half-closes a TCP connection so the other side sees the end.
func closeWrite(c net.Conn) {
	if tc, ok := c.(*net.TCPConn); ok {
		_ = tc.CloseWrite()

		return
	}

	_ = c.Close()
}

// close stops accepting, closes every open connection and waits for the
// handlers to end.
func (p *AzureCLIProxy) close() {
	p.cancel()

	p.mu.Lock()
	p.closed = true

	for c := range p.conns {
		_ = c.Close()
	}
	p.mu.Unlock()

	_ = p.ln.Close()

	p.wg.Wait()
}
