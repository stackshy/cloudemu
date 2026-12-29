//go:build unix

package servetest

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
)

// TestAzureCLIProxy checks the proxy sends every CONNECT tunnel to its
// target, whatever host the client names, refuses any other method, and
// records the hosts asked for.
func TestAzureCLIProxy(t *testing.T) {
	p := startProxy(t, startEcho(t))

	for _, host := range []string{"management.azure.com:443", "login.microsoftonline.com:443"} {
		if got := tunnel(t, p.URL, host, "ping"); got != "PING" {
			t.Fatalf("tunnel to %s answered %q, want the target's PING", host, got)
		}
	}

	if got := p.Hosts(); !slices.Equal(got, []string{"management.azure.com:443", "login.microsoftonline.com:443"}) {
		t.Fatalf("Hosts() = %v", got)
	}

	resp, err := (&http.Client{Transport: &http.Transport{Proxy: nil}}).Get(p.URL + "/anything")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()

	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET through the proxy = %d, want 405", resp.StatusCode)
	}

	if len(p.Hosts()) != 2 {
		t.Fatalf("a refused request was recorded: %v", p.Hosts())
	}
}

// TestAzureCLIProxyConcurrent opens tunnels in parallel and closes the proxy
// with some still open, under -race.
func TestAzureCLIProxyConcurrent(t *testing.T) {
	p := startProxy(t, startEcho(t))

	var wg sync.WaitGroup

	for range 8 {
		wg.Go(func() {
			if got := tunnel(t, p.URL, "x.blob.core.windows.net:443", "abc"); got != "ABC" {
				t.Errorf("tunnel answered %q", got)
			}
		})
	}

	wg.Wait()

	open, err := net.Dial("tcp", strings.TrimPrefix(p.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer open.Close()

	p.close()

	if len(p.Hosts()) != 8 {
		t.Fatalf("Hosts() has %d entries, want 8", len(p.Hosts()))
	}
}

// tunnel opens a CONNECT tunnel through proxyURL to host, sends msg and
// returns the line the target answers.
func tunnel(t *testing.T, proxyURL, host, msg string) string {
	t.Helper()

	c, err := net.Dial("tcp", strings.TrimPrefix(proxyURL, "http://"))
	if err != nil {
		t.Error(err)
		return ""
	}
	defer c.Close()

	if _, err := io.WriteString(c, "CONNECT "+host+" HTTP/1.1\r\nHost: "+host+"\r\n\r\n"); err != nil {
		t.Error(err)
		return ""
	}

	br := bufio.NewReader(c)

	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Errorf("CONNECT %s: %v %v", host, resp, err)
		return ""
	}

	if _, err := io.WriteString(c, msg+"\n"); err != nil {
		t.Error(err)
		return ""
	}

	line, err := br.ReadString('\n')
	if err != nil {
		t.Error(err)
		return ""
	}

	return strings.TrimSpace(line)
}

// startEcho starts an upper-casing echo server and returns its address. Its
// cleanup is registered before the proxy's, so the proxy closes its tunnels
// first and the echo handlers can end.
func startEcho(t *testing.T) string {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup

	wg.Go(func() { echoUpper(ln) })

	t.Cleanup(func() {
		_ = ln.Close()

		wg.Wait()
	})

	return ln.Addr().String()
}

// echoUpper answers each line of each connection in upper case until ln
// closes.
func echoUpper(ln net.Listener) {
	var wg sync.WaitGroup
	defer wg.Wait()

	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}

		wg.Go(func() {
			defer c.Close()

			br := bufio.NewReader(c)

			for {
				line, err := br.ReadString('\n')
				if err != nil {
					return
				}

				if _, err := io.WriteString(c, strings.ToUpper(line)); err != nil {
					return
				}
			}
		})
	}
}
