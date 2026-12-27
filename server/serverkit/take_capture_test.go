package serverkit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
	databasedriver "github.com/stackshy/cloudemu/v2/services/database/driver"
)

// captureApp is an AWS App behind a server, with a clock that stands still, so
// a drain ends at once.
type captureApp struct {
	*App
	clock *config.FakeClock
	srv   *httptest.Server
	out   *lockedBuffer
}

func newCaptureApp(t *testing.T, set func(*Config)) *captureApp {
	t.Helper()

	c := &captureApp{clock: config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)), out: &lockedBuffer{}}

	cfg := persistConfig(filepath.Join(t.TempDir(), "state.json"))
	cfg.BaseOptions = append(cfg.BaseOptions, config.WithClock(c.clock))
	cfg.Out = c.out

	if set != nil {
		set(cfg)
	}

	c.App = newTestApp(t, *cfg)
	c.srv = httptest.NewServer(c.handlerFor(c.backends["aws"], c.seedFor("aws")))
	t.Cleanup(c.srv.Close)

	return c
}

// blockWriter puts a backend in place of AWS that blocks inside its write
// scope, and sends it one request. release lets the request end and waits for
// that. Admin endpoints work as before.
func (c *captureApp) blockWriter(t *testing.T) (release func()) {
	t.Helper()

	entered, unblock, done := make(chan struct{}), make(chan struct{}), make(chan struct{})

	c.current["aws"].Swap(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(entered)
		<-unblock
		w.WriteHeader(http.StatusOK)
	}))

	go func() {
		defer close(done)

		req, err := http.NewRequestWithContext(context.Background(), http.MethodPut, c.srv.URL+"/slow-bucket", http.NoBody)
		if err != nil {
			t.Error(err)

			return
		}

		resp, err := c.srv.Client().Do(req)
		if err != nil {
			t.Error(err)

			return
		}

		resp.Body.Close()
	}()

	<-entered

	release = sync.OnceFunc(func() {
		close(unblock)
		<-done
	})
	t.Cleanup(release)

	return release
}

func (c *captureApp) admin(t *testing.T, method, path string) (code int, retryAfter, body string) {
	t.Helper()

	rec := ttDo(t, c.srv.Config.Handler, method, path, "")

	return rec.Code, rec.Header().Get("Retry-After"), rec.Body.String()
}

// TestBusyWriterSkipsSaveNeverWritesPartly: while a request is halfway through
// a write no save happens, so the state file never holds half of it. The state
// stays dirty and the save after the request writes it.
func TestBusyWriterSkipsSaveNeverWritesPartly(t *testing.T) {
	c := newCaptureApp(t, nil)
	release := c.blockWriter(t)

	c.flusher.runSave()

	if _, err := os.Stat(c.cfg.StateFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a save ran while a writer was busy (stat: %v)", err)
	}

	if !c.flusher.dirty.Load() {
		t.Fatal("the skipped save left the state clean, so nothing would save it later")
	}

	release()
	c.flusher.runSave()

	if _, err := persisttest.ReadState(c.cfg.StateFile); err != nil {
		t.Fatalf("the save after the request: %v", err)
	}
}

// TestAdminSnapshotBusyReturns503: GET /_cloudemu/snapshot asks for a retry and
// names the busy writer.
func TestAdminSnapshotBusyReturns503(t *testing.T) {
	c := newCaptureApp(t, nil)
	release := c.blockWriter(t)

	code, retry, body := c.admin(t, http.MethodGet, "/_cloudemu/snapshot")
	if code != http.StatusServiceUnavailable || retry != "1" || !strings.Contains(body, "writers busy: aws") {
		t.Fatalf("snapshot with a busy writer = %d, Retry-After %q, %s; want 503, 1 and the writer", code, retry, body)
	}

	release()

	if code, _, body := c.admin(t, http.MethodGet, "/_cloudemu/snapshot"); code != http.StatusOK {
		t.Fatalf("snapshot after the writer ended = %d %s, want 200", code, body)
	}
}

// TestTimeTravelSaveBusyReturns503: a named save answers like the snapshot
// endpoint and stores nothing.
func TestTimeTravelSaveBusyReturns503(t *testing.T) {
	c := newCaptureApp(t, nil)
	release := c.blockWriter(t)

	code, retry, body := c.admin(t, http.MethodPost, "/_cloudemu/snapshot/before")
	if code != http.StatusServiceUnavailable || retry != "1" || !strings.Contains(body, "writers busy: aws") {
		t.Fatalf("save with a busy writer = %d, Retry-After %q, %s; want 503, 1 and the writer", code, retry, body)
	}

	if saved := c.timetravel.List(); len(saved) != 0 {
		t.Fatalf("the refused save stored %v", saved)
	}

	release()

	if code, _, body := c.admin(t, http.MethodPost, "/_cloudemu/snapshot/before"); code != http.StatusOK {
		t.Fatalf("save after the writer ended = %d %s, want 200", code, body)
	}
}

// TestHealthCountsSkippedSaves: a skipped save is counted and is no failure.
func TestHealthCountsSkippedSaves(t *testing.T) {
	c := newCaptureApp(t, nil)

	if code, body := getHealth(t, c.srv.URL); code != http.StatusOK || body[healthSkippedSaves] != 0.0 {
		t.Fatalf("health before any save = %d %v, want 200 with skippedSaves 0", code, body)
	}

	c.blockWriter(t)
	c.flusher.runSave()
	c.flusher.runSave()

	if code, body := getHealth(t, c.srv.URL); code != http.StatusOK || body[healthSkippedSaves] != 2.0 || body[healthError] != nil {
		t.Fatalf("health after two skipped saves = %d %v, want 200 with skippedSaves 2 and no error", code, body)
	}
}

// TestLongSkipRunEscalatesTo503 (owner decision 5): when saves are skipped for
// 30 s in a row, serve logs one error and health is 503 naming the file, until
// a save succeeds.
func TestLongSkipRunEscalatesTo503(t *testing.T) {
	c := newCaptureApp(t, func(cfg *Config) {
		cfg.PersistStrategy, cfg.PersistInterval = StrategyScheduled, 5*time.Millisecond
	})
	release := c.blockWriter(t)
	skips := func() float64 {
		_, body := getHealth(t, c.srv.URL)
		n, _ := body[healthSkippedSaves].(float64)
		return n
	}

	c.markDirty()
	c.flusher.Start()
	t.Cleanup(func() { release(); _ = c.flusher.Stop(context.Background()) })

	for _, step := range []time.Duration{0, 29 * time.Second} {
		c.clock.Advance(step)

		before := skips()
		if !waitFor(func() bool { return skips() > before+1 }, 10*time.Second) {
			t.Fatalf("skippedSaves stays at %v while a writer is busy", before)
		}

		if code, body := getHealth(t, c.srv.URL); code != http.StatusOK {
			t.Fatalf("health within 30 s of the first skipped save = %d %v, want 200", code, body)
		}
	}

	c.clock.Advance(time.Second)

	if !waitFor(func() bool { code, _ := getHealth(t, c.srv.URL); return code == http.StatusServiceUnavailable }, 10*time.Second) {
		t.Fatal("health stays 200 with saves skipped for 30 s")
	}

	if _, body := getHealth(t, c.srv.URL); body[healthStateFile] != c.cfg.StateFile ||
		!strings.Contains(fmt.Sprint(body[healthError]), "writers busy: aws") {
		t.Fatalf("unhealthy body = %v, want the state file and the busy writer", body)
	}

	before := skips()
	waitFor(func() bool { return skips() > before+1 }, 10*time.Second)

	if n := strings.Count(c.out.String(), "error: state file "+c.cfg.StateFile+" not saved for 30s"); n != 1 {
		t.Fatalf("the run of skipped saves is logged %d times, want once:\n%s", n, c.out.String())
	}

	release()

	if !waitFor(func() bool { code, _ := getHealth(t, c.srv.URL); return code == http.StatusOK }, 10*time.Second) {
		t.Fatalf("health stays 503 after the writer ended:\n%s", c.out.String())
	}

	if _, err := persisttest.ReadState(c.cfg.StateFile); err != nil {
		t.Fatalf("health is 200 but the state is not saved: %v", err)
	}
}

// TestOnRequestRetriesSkippedSave: with on-request a skipped save is tried
// again without another request.
func TestOnRequestRetriesSkippedSave(t *testing.T) {
	var tries atomic.Int64

	f := newFlusher(StrategyOnRequest, 0, true, func(context.Context, bool) error {
		if tries.Add(1) == 1 {
			return &snapshot.BusyError{}
		}

		return nil
	}, config.RealClock{}, &lockedBuffer{}, true, "state.json")
	f.debounce, f.retry = time.Millisecond, 20*time.Millisecond

	f.Start()
	f.markDirty()

	if !waitFor(func() bool { return tries.Load() == 2 }, 5*time.Second) {
		t.Fatalf("%d saves, want the skipped one and its retry", tries.Load())
	}

	if err := f.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// watchdogClock ends the first freeze limit once entered is closed, and no
// other one.
type watchdogClock struct {
	*config.FakeClock
	entered chan struct{}
	limits  atomic.Int64
}

func (c *watchdogClock) After(d time.Duration) <-chan time.Time {
	if d != freezeLimit {
		return c.FakeClock.After(d)
	}

	if c.limits.Add(1) > 1 {
		return nil
	}

	ch := make(chan time.Time, 1)

	go func() {
		<-c.entered
		c.Advance(d)
		ch <- c.Now()
	}()

	return ch
}

// stuckService blocks in Snapshot until release is closed.
type stuckService struct {
	calls   atomic.Int64
	entered chan struct{}
	release chan struct{}
}

func (s *stuckService) Snapshot(context.Context, snapshot.Options) (snapshot.Frozen, error) {
	if s.calls.Add(1) == 1 {
		close(s.entered)
	}

	<-s.release

	return snapshot.Encoded(struct{}{})
}

func (*stuckService) Restore(context.Context, snapshot.Segment) error { return nil }

// TestFreezeWatchdogResumesWriters: a service that does not hand over its state
// does not stop the writers for longer than the limit. The error names it, no
// second freeze starts while the first one runs, and captures work again once
// it returned.
func TestFreezeWatchdogResumesWriters(t *testing.T) {
	svc := &stuckService{entered: make(chan struct{}), release: make(chan struct{})}
	clock := &watchdogClock{FakeClock: config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)), entered: svc.entered}

	cfg := persistConfig(filepath.Join(t.TempDir(), "state.json"))
	cfg.BaseOptions = append(cfg.BaseOptions, config.WithClock(clock))
	app := newTestApp(t, *cfg)
	app.snapTargets["broken"] = persist.Services{"stuck": svc}

	for range 2 {
		var stuck *persist.StuckError
		if _, err := bundleOf(app); !errors.As(err, &stuck) || stuck.Service != "broken/stuck" {
			t.Fatalf("snapshot with a stuck service = %v, want a StuckError naming broken/stuck", err)
		}

		// The writers go on: a scope starts without waiting.
		_, exit := app.gate.EnterContext(t.Context(), "after the watchdog")
		exit()
	}

	if n := svc.calls.Load(); n != 1 {
		t.Fatalf("Snapshot was called %d times while the first call was stuck, want 1", n)
	}

	stuck := app.stuck.Load()

	close(svc.release)
	<-stuck.Done

	if _, err := bundleOf(app); err != nil {
		t.Fatalf("snapshot after the service answered: %v", err)
	}
}

// TestTakeCaptureUnderWriters: captures taken while requests write, scopes park
// and resets swap the providers are each complete and free of races.
func TestTakeCaptureUnderWriters(t *testing.T) {
	cfg := persistConfig(filepath.Join(t.TempDir(), "state.json"))
	app := newTestApp(t, *cfg)
	h := app.handlerFor(app.backends["aws"], app.seedFor("aws"))

	ctx, cancel := context.WithCancel(t.Context())

	var wg sync.WaitGroup

	for w := range 4 {
		wg.Go(func() {
			for i := 0; ctx.Err() == nil; i++ {
				path := fmt.Sprintf("/capture-%d-%d", w, i%20)
				ttDo(t, h, http.MethodPut, path, "")
				ttDo(t, h, http.MethodPut, path+"/key", "body")
			}
		})
	}

	wg.Go(func() {
		for ctx.Err() == nil {
			scoped, exit := app.gate.EnterContext(ctx, "parks")
			snapshot.Park(scoped)()
			exit()
		}
	})

	wg.Go(func() {
		for ctx.Err() == nil {
			if _, err := app.Rebuild(); err != nil {
				t.Error(err)

				return
			}

			time.Sleep(20 * time.Millisecond)
		}
	})

	for range 30 {
		data, err := bundleOf(app)
		if err != nil {
			t.Error(err)

			break
		}

		if _, err := persist.ReadBundle(bytes.NewReader(data)); err != nil {
			t.Error(err)

			break
		}
	}

	cancel()
	wg.Wait()
}

const (
	pauseItems   = 100_000
	pauseObjects = 50_000
	pauseBudget  = 50 * time.Millisecond
)

// BenchmarkPauseDuration measures how long writers wait for one capture of
// 100,000 DynamoDB items and 50,000 S3 objects. The p99 must stay under 50 ms;
// run it with -benchtime 1000x.
func BenchmarkPauseDuration(b *testing.B) {
	app, err := New(persistConfig(filepath.Join(b.TempDir(), "state.json")))
	if err != nil {
		b.Fatal(err)
	}

	fillForPause(b, app)

	took := make([]time.Duration, 0, b.N)

	b.ResetTimer()

	for range b.N {
		start := time.Now()

		if _, err := app.takeCapture(b.Context(), persist.Options{IncludeBodies: true}); err != nil {
			b.Fatal(err)
		}

		took = append(took, time.Since(start))
	}

	b.StopTimer()
	slices.Sort(took)

	p99 := took[len(took)*99/100]
	b.ReportMetric(float64(took[len(took)/2].Microseconds()), "p50-us")
	b.ReportMetric(float64(p99.Microseconds()), "p99-us")

	if p99 > pauseBudget {
		b.Errorf("p99 pause %s (median %s), want at most %s", p99, took[len(took)/2], pauseBudget)
	}
}

// fillForPause stores the items and objects through the providers' own API.
func fillForPause(b *testing.B, app *App) {
	b.Helper()

	ctx := b.Context()
	p := app.awsMux.LiveProviders()[config.NewOptions().Region]

	if err := p.DynamoDB.CreateTable(ctx, databasedriver.TableConfig{Name: "pause", PartitionKey: "id"}); err != nil {
		b.Fatal(err)
	}

	for i := range pauseItems {
		if err := p.DynamoDB.PutItem(ctx, "pause", map[string]any{"id": fmt.Sprintf("item-%06d", i), "n": json.Number("1")}); err != nil {
			b.Fatal(err)
		}
	}

	if err := p.S3.CreateBucket(ctx, "pause"); err != nil {
		b.Fatal(err)
	}

	for i := range pauseObjects {
		if err := p.S3.PutObject(ctx, "pause", fmt.Sprintf("object-%06d", i), []byte("body"), "text/plain", nil); err != nil {
			b.Fatal(err)
		}
	}
}
