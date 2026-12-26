package serverkit

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/seed"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

const scopeLabel = "test"

func newScopeTestApp(t *testing.T) *App {
	t.Helper()

	return newTestApp(t, Config{Providers: []string{"aws"}, Host: "127.0.0.1", Ports: map[string]string{"aws": "0"}})
}

func writerLabels(g *snapshot.Gate) string {
	ws := g.Writers()
	out := make([]string, len(ws))

	for i, w := range ws {
		out[i] = w.Label
	}

	return strings.Join(out, ",")
}

// probe records the Gate's writers each time see runs.
type probe struct {
	gate *snapshot.Gate

	mu  sync.Mutex
	saw []string
}

func (p *probe) see() {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.saw = append(p.saw, writerLabels(p.gate))
}

func (p *probe) want(t *testing.T, want ...string) {
	t.Helper()

	p.mu.Lock()
	defer p.mu.Unlock()

	if strings.Join(p.saw, "|") != strings.Join(want, "|") {
		t.Fatalf("writers seen = %q, want %q", p.saw, want)
	}
}

// probeBody records the writers while the handler waits for request bytes.
type probeBody struct {
	io.Reader

	p *probe
}

func (b *probeBody) Read(buf []byte) (int, error) {
	b.p.see()

	return b.Reader.Read(buf)
}

func (*probeBody) Close() error { return nil }

func TestStateScopeForwardsWriterInterfaces(t *testing.T) {
	app := newScopeTestApp(t)
	rec := httptest.NewRecorder()

	h := app.wrapStateScope(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, isFlusher := w.(http.Flusher)
		_, isHijacker := w.(http.Hijacker)
		_, isReaderFrom := w.(io.ReaderFrom)

		u, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !isFlusher || !isHijacker || !isReaderFrom || !ok || u.Unwrap() != rec {
			t.Errorf("flusher %v, hijacker %v, readerFrom %v, unwrap %v", isFlusher, isHijacker, isReaderFrom, ok)
		}
	}), scopeLabel)

	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
}

// Every request runs in a write scope, with --persist or without it, and the
// scope parks while the handler waits for request bytes.
func TestStateScopeParksOnBodyRead(t *testing.T) {
	app := newScopeTestApp(t)
	p := &probe{gate: app.gate}

	h := app.wrapStateScope(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		p.see()

		if _, err := io.ReadAll(r.Body); err != nil {
			t.Error(err)
		}

		p.see()
	}), scopeLabel)

	req := httptest.NewRequest(http.MethodPut, "/", nil)
	req.Body = &probeBody{Reader: strings.NewReader("body"), p: p}

	h.ServeHTTP(httptest.NewRecorder(), req)

	// before the read, two reads (data, then EOF), after the read
	p.want(t, scopeLabel, "", "", scopeLabel)

	if got := writerLabels(app.gate); got != "" {
		t.Fatalf("writers after the request = %q, want none", got)
	}
}

func TestStateScopeParksAfter64KiB(t *testing.T) {
	app := newScopeTestApp(t)
	p := &probe{gate: app.gate}

	h := app.wrapStateScope(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(make([]byte, parkAfterBytes))
		p.see()
		_, _ = w.Write([]byte{0})
		p.see()
	}), scopeLabel)

	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	p.want(t, scopeLabel, "")
}

func TestStateScopeReadFromCountsLikeWrite(t *testing.T) {
	app := newScopeTestApp(t)
	p := &probe{gate: app.gate}

	h := app.wrapStateScope(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		rf, ok := w.(io.ReaderFrom)
		if !ok {
			t.Fatal("no io.ReaderFrom")
		}

		if _, err := rf.ReadFrom(bytes.NewReader(make([]byte, 100))); err != nil {
			t.Error(err)
		}

		p.see()

		if _, err := rf.ReadFrom(bytes.NewReader(make([]byte, parkAfterBytes))); err != nil {
			t.Error(err)
		}

		p.see()
	}), scopeLabel)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))

	p.want(t, scopeLabel, "")

	if rec.Body.Len() != parkAfterBytes+100 {
		t.Fatalf("body has %d bytes, want %d", rec.Body.Len(), parkAfterBytes+100)
	}
}

func TestStateScopeParksAfterFlush(t *testing.T) {
	app := newScopeTestApp(t)
	p := &probe{gate: app.gate}

	h := app.wrapStateScope(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		p.see()
		w.(http.Flusher).Flush()
		p.see()
	}), scopeLabel)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))

	p.want(t, scopeLabel, "")

	if !rec.Flushed {
		t.Fatal("Flush did not reach the writer below")
	}
}

func TestStateScopeParksOnHijack(t *testing.T) {
	app := newScopeTestApp(t)
	p := &probe{gate: app.gate}

	srv := httptest.NewServer(app.wrapStateScope(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)

			return
		}

		defer conn.Close()

		p.see()

		_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\nok")
		_ = buf.Flush()
	}), scopeLabel))
	defer srv.Close()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}

	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}

	defer resp.Body.Close()

	if b, _ := io.ReadAll(resp.Body); string(b) != "ok" {
		t.Fatalf("body = %q, want ok", b)
	}

	p.want(t, "")
}

// The listener chain every cloud and the Kubernetes data plane use has the
// scope without --persist; only the dirty hint needs --persist.
func TestStateScopeInstalledWithoutPersist(t *testing.T) {
	app := newScopeTestApp(t)
	if app.flusher != nil {
		t.Fatal("precondition: a flusher without --persist")
	}

	p := &probe{gate: app.gate}
	h := app.wrapListener(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { p.see() }), providerAWS)

	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	p.want(t, providerAWS)
}

func TestStateScopeHintsWithPersist(t *testing.T) {
	app := newPersistTestApp(t, []string{"aws"}, map[string]string{"aws": "0"})
	app.flusher.dirty.Store(false)

	h := app.wrapStateScope(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		if app.flusher.dirty.Load() {
			t.Error("dirty before the scope ended")
		}
	}), scopeLabel)

	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))

	if !app.flusher.dirty.Load() {
		t.Fatal("the scope's exit did not mark state dirty under --persist")
	}
}

// A handler that changes state and then panics still leaves its scope and
// marks the change: net/http recovers the connection and unwinds past the
// wrapper, so the exit must be deferred.
func TestStateScopeMarksDirtyOnPanic(t *testing.T) {
	app := newPersistTestApp(t, []string{"aws"}, map[string]string{"aws": "0"})
	app.flusher.dirty.Store(false)

	h := app.wrapStateScope(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("boom after mutation")
	}), scopeLabel)

	func() {
		defer func() { _ = recover() }()

		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	}()

	if !app.flusher.dirty.Load() {
		t.Fatal("the scope did not mark state dirty when the handler panicked")
	}

	if got := writerLabels(app.gate); got != "" {
		t.Fatalf("writers after the panic = %q, want none", got)
	}
}

func TestStateScopeGRPCUnaryEntersAndExits(t *testing.T) {
	app := newPersistTestApp(t, []string{"gcp"}, map[string]string{"gcp": "0"})
	app.flusher.dirty.Store(false)

	p := &probe{gate: app.gate}
	info := &grpc.UnaryServerInfo{FullMethod: "/google.bigtable.admin.v2.BigtableTableAdmin/CreateTable"}

	_, err := app.scopeUnary(t.Context(), nil, info, func(context.Context, any) (any, error) {
		p.see()

		return struct{}{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}

	p.want(t, "grpc "+info.FullMethod)

	if got := writerLabels(app.gate); got != "" {
		t.Fatalf("writers after the call = %q, want none", got)
	}

	if !app.flusher.dirty.Load() {
		t.Fatal("a gRPC call did not mark state dirty under --persist")
	}
}

// fakeServerStream records the writers while a message is received or sent.
type fakeServerStream struct {
	grpc.ServerStream

	ctx context.Context
	p   *probe
}

func (s *fakeServerStream) Context() context.Context     { return s.ctx }
func (s *fakeServerStream) SetHeader(metadata.MD) error  { return nil }
func (s *fakeServerStream) SendHeader(metadata.MD) error { return nil }
func (s *fakeServerStream) SetTrailer(metadata.MD)       {}
func (s *fakeServerStream) RecvMsg(any) error            { s.p.see(); return nil }
func (s *fakeServerStream) SendMsg(any) error            { s.p.see(); return nil }

// A stream parks while it waits for a message, and for good from its first
// sent message on.
func TestStateScopeGRPCStreamParks(t *testing.T) {
	app := newScopeTestApp(t)
	p := &probe{gate: app.gate}
	info := &grpc.StreamServerInfo{FullMethod: "/grpc.health.v1.Health/Watch"}
	label := "grpc " + info.FullMethod

	err := app.scopeStream(nil, &fakeServerStream{ctx: t.Context(), p: p}, info, func(_ any, ss grpc.ServerStream) error {
		p.see()

		if err := ss.RecvMsg(nil); err != nil {
			return err
		}

		p.see()

		if err := ss.SendMsg(nil); err != nil {
			return err
		}

		p.see()

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	p.want(t, label, "", label, "", "")
}

// tickProbe records the writers while it ticks.
type tickProbe struct{ p *probe }

func (tp tickProbe) Tick(context.Context, time.Time) bool { tp.p.see(); return false }

func TestStateScopeTicksRunInScope(t *testing.T) {
	gate := snapshot.NewGate(config.RealClock{})
	p := &probe{gate: gate}
	s := newScheduler(config.RealClock{}, gate, nil)

	s.add(time.Millisecond, func() []config.Tickable { return []config.Tickable{tickProbe{p: p}} })
	s.start()

	waitTick(t, "a tick", func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()

		return len(p.saw) > 0
	})
	s.stop()

	p.mu.Lock()
	first := p.saw[0]
	p.mu.Unlock()

	if want := fmt.Sprintf("tick %T", tickProbe{}); first != want {
		t.Fatalf("writers during a tick = %q, want %q", first, want)
	}
}

// probeBucket records the writers while seed creates a bucket.
type probeBucket struct {
	storagedriver.Bucket

	p *probe
}

func (b probeBucket) CreateBucket(ctx context.Context, name string) error {
	b.p.see()

	return b.Bucket.CreateBucket(ctx, name)
}

func TestStateScopeSeedRunsInScope(t *testing.T) {
	app := newScopeTestApp(t)
	p := &probe{gate: app.gate}

	app.rebuildMu.Lock()
	aws := app.backend(providerAWS)
	aws.Seed = &seed.Target{Storage: probeBucket{Bucket: aws.Seed.Storage, p: p}}
	app.rebuildMu.Unlock()

	if _, err := app.seedFor(providerAWS)(t.Context(), []byte(`{"buckets":[{"name":"seeded"}]}`)); err != nil {
		t.Fatal(err)
	}

	p.want(t, "seed "+providerAWS)
}

// Many requests at once, each reading a body, streaming past the threshold
// and flushing, leave no writer behind.
func TestStateScopeConcurrentRequests(t *testing.T) {
	app := newScopeTestApp(t)

	srv := httptest.NewServer(app.wrapStateScope(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = w.Write(make([]byte, parkAfterBytes+1))
		w.(http.Flusher).Flush()
	}), scopeLabel))
	defer srv.Close()

	var wg sync.WaitGroup

	for range 64 {
		wg.Go(func() {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL, strings.NewReader("payload"))
			if err != nil {
				t.Error(err)

				return
			}

			resp, err := srv.Client().Do(req)
			if err != nil {
				t.Error(err)

				return
			}

			_, _ = io.Copy(io.Discard, bufio.NewReader(resp.Body))
			resp.Body.Close()
		})
	}

	wg.Wait()

	if got := writerLabels(app.gate); got != "" {
		t.Fatalf("writers after every request = %q, want none", got)
	}
}
