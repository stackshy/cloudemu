package outbound

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

func serve(t *testing.T, h http.HandlerFunc) string {
	t.Helper()

	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	return srv.URL
}

// TestDoParksScope: the scope of the caller is parked until the answer starts
// and while its body comes in, and runs again when Do returns.
func TestDoParksScope(t *testing.T) {
	gate := snapshot.NewGate(config.RealClock{})
	answer, finish := make(chan struct{}), make(chan struct{})
	entered := make(chan struct{})

	url := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		close(entered)
		<-answer

		_, _ = io.WriteString(w, "first ")
		_ = http.NewResponseController(w).Flush()

		<-finish

		_, _ = io.WriteString(w, "second")
	})

	ctx, exit := gate.EnterContext(t.Context(), "caller")
	defer exit()

	done := make(chan Response, 1)

	go func() {
		resp, err := New(time.Minute).Do(ctx, Request{URL: url})
		if err != nil {
			t.Error(err)
		}

		if w := gate.Writers(); len(w) != 1 {
			t.Errorf("writers after Do = %v, want the caller", w)
		}

		done <- resp
	}()

	<-entered

	if w := gate.Writers(); len(w) != 0 {
		t.Errorf("writers before the answer = %v, want none", w)
	}

	close(answer)
	time.Sleep(20 * time.Millisecond)

	if w := gate.Writers(); len(w) != 0 {
		t.Errorf("writers during the body = %v, want none", w)
	}

	close(finish)

	if resp := <-done; string(resp.Body) != "first second" || !resp.OK() {
		t.Errorf("answer = %+v", resp)
	}
}

// TestDoWaitsForPause: Do comes back only after the pause that began during it.
func TestDoWaitsForPause(t *testing.T) {
	gate := snapshot.NewGate(config.RealClock{})
	entered, answer := make(chan struct{}), make(chan struct{})

	url := serve(t, func(http.ResponseWriter, *http.Request) {
		close(entered)
		<-answer
	})

	ctx, exit := gate.EnterContext(t.Context(), "caller")
	defer exit()

	done := make(chan error, 1)

	go func() {
		_, err := New(time.Minute).Do(ctx, Request{URL: url})
		done <- err
	}()

	<-entered

	resume, err := gate.Pause(t.Context(), time.Second)
	if err != nil {
		t.Fatal(err)
	}

	close(answer)

	select {
	case <-done:
		t.Error("Do returned during a pause")
	case <-time.After(20 * time.Millisecond):
	}

	resume()

	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestDoSendsRequest(t *testing.T) {
	type sent struct {
		method, body string
		header       http.Header
	}

	got := make(chan sent, 1)
	url := serve(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got <- sent{r.Method, string(b), r.Header}

		w.Header().Set("Retry-After", "3")
		w.WriteHeader(http.StatusTooManyRequests)
	})

	h := Header{"x-amz-sns-rawdelivery": {"true"}}
	h.Set("content-type", "text/plain")
	h.SetBasicAuth("user", "pw")

	resp, err := New(time.Minute).Do(t.Context(), Request{Method: "PUT", URL: url, Header: h, Body: []byte("hello")})
	if err != nil {
		t.Fatal(err)
	}

	r := <-got
	if r.method != "PUT" || r.body != "hello" || r.header.Get("Content-Type") != "text/plain" ||
		r.header.Get("X-Amz-Sns-Rawdelivery") != "true" || r.header.Get("Authorization") != "Basic dXNlcjpwdw==" {
		t.Errorf("request = %+v", r)
	}

	if resp.OK() || !resp.Retryable() || resp.Header.Get("retry-after") != "3" {
		t.Errorf("answer = %+v, want a retryable 429 with Retry-After", resp)
	}
}

func TestDoRedirects(t *testing.T) {
	url := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			http.Redirect(w, r, "/next", http.StatusFound)
		}
	})

	for want, c := range map[int]Client{http.StatusOK: New(time.Minute), http.StatusFound: New(time.Minute, WithoutRedirects())} {
		if resp, err := c.Do(t.Context(), Request{URL: url}); err != nil || resp.Status != want {
			t.Errorf("status = %d, %v; want %d", resp.Status, err, want)
		}
	}
}

func TestDoCapsBody(t *testing.T) {
	url := serve(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, strings.Repeat("a", 100)) })

	resp, err := New(time.Minute, WithMaxResponseBytes(10)).Do(t.Context(), Request{URL: url})
	if err != nil || resp.BodyErr != nil || len(resp.Body) != 10 {
		t.Errorf("body = %q, %v, %v; want 10 bytes", resp.Body, resp.BodyErr, err)
	}
}

// TestDoErrors: no answer is an error; an answer that breaks off has its status
// and a BodyErr.
func TestDoErrors(t *testing.T) {
	url := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "100")
		_, _ = io.WriteString(w, "cut")
	})

	resp, err := New(time.Minute).Do(t.Context(), Request{URL: url})
	if err != nil || resp.Status != http.StatusOK || resp.BodyErr == nil || string(resp.Body) != "cut" {
		t.Errorf("cut answer = %+v, %v; want 200, the bytes and a BodyErr", resp, err)
	}

	slow := serve(t, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	if _, err := New(20*time.Millisecond).Do(t.Context(), Request{URL: slow}); err == nil {
		t.Error("no error after the timeout")
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if _, err := New(0).Do(ctx, Request{URL: url}); err == nil {
		t.Error("no error with a canceled ctx")
	}

	if _, err := New(0).Do(t.Context(), Request{URL: "http://bad url"}); err == nil {
		t.Error("no error for a bad URL")
	}
}

// TestDoSpeaksOnlyHTTP: a user's URL reaches an HTTP endpoint or nothing. No
// other scheme is read, also not when an endpoint redirects to it.
func TestDoSpeaksOnlyHTTP(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(path, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	targets := []string{"file://" + path, "gopher://127.0.0.1/", "ftp://127.0.0.1/", "//127.0.0.1/", path, "http://", ""}
	for _, target := range targets {
		if resp, err := New(time.Minute).Do(t.Context(), Request{URL: target}); err == nil {
			t.Errorf("%q answered %+v, want an error", target, resp)
		}
	}

	url := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "file://"+path)
		w.WriteHeader(http.StatusFound)
	})
	if resp, err := New(time.Minute).Do(t.Context(), Request{URL: url}); err == nil {
		t.Errorf("a redirect to a file answered %+v, want an error", resp)
	}
}
