package serverkit

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
	"github.com/stackshy/cloudemu/v2/server/admin"
)

// waitFor polls cond until it is true or the deadline passes, returning whether
// it became true. It keeps the timing tests robust without fixed long sleeps.
func waitFor(cond func() bool, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}

		time.Sleep(2 * time.Millisecond)
	}

	return cond()
}

// TestFlusherScheduledSavesOnlyWhenDirty asserts the scheduled ticker saves on a
// tick only when state changed, and skips ticks while clean.
func TestFlusherScheduledSavesOnlyWhenDirty(t *testing.T) {
	var saves atomic.Int64

	save := func(_ context.Context, _ bool) error {
		saves.Add(1)

		return nil
	}

	f := newFlusher(StrategyScheduled, 10*time.Millisecond, false, save, config.RealClock{}, io.Discard, true, "state.json")
	f.Start()

	// Clean for several intervals: no save.
	time.Sleep(60 * time.Millisecond)

	if got := saves.Load(); got != 0 {
		t.Fatalf("clean scheduled flusher saved %d times, want 0", got)
	}

	f.markDirty()

	if !waitFor(func() bool { return saves.Load() >= 1 }, time.Second) {
		t.Fatal("dirty scheduled flusher never saved")
	}

	before := saves.Load()
	if err := f.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	// Stop performs one deterministic final save (non-manual).
	if got := saves.Load(); got != before+1 {
		t.Fatalf("Stop saves = %d, want %d (one final save)", got, before+1)
	}
}

// TestFlusherManualNeverSaves locks the manual contract: no periodic loop, and,
// unlike every other strategy, no final save on Stop (graceful shutdown).
func TestFlusherManualNeverSaves(t *testing.T) {
	var saves atomic.Int64

	save := func(_ context.Context, _ bool) error {
		saves.Add(1)

		return nil
	}

	f := newFlusher(StrategyManual, 10*time.Millisecond, false, save, config.RealClock{}, io.Discard, true, "state.json")
	f.Start()
	f.markDirty()
	time.Sleep(50 * time.Millisecond)

	if err := f.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	if got := saves.Load(); got != 0 {
		t.Fatalf("manual strategy saved %d times, want 0 (including on shutdown)", got)
	}
}

// TestFlusherOnShutdownSavesOnlyAtStop asserts on-shutdown runs no periodic loop
// but performs exactly one save at Stop.
func TestFlusherOnShutdownSavesOnlyAtStop(t *testing.T) {
	var saves atomic.Int64

	save := func(_ context.Context, _ bool) error {
		saves.Add(1)

		return nil
	}

	f := newFlusher(StrategyOnShutdown, 10*time.Millisecond, false, save, config.RealClock{}, io.Discard, true, "state.json")
	f.Start()
	f.markDirty()
	time.Sleep(50 * time.Millisecond)

	if got := saves.Load(); got != 0 {
		t.Fatalf("on-shutdown saved %d times while running, want 0", got)
	}

	if err := f.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	if got := saves.Load(); got != 1 {
		t.Fatalf("on-shutdown Stop saves = %d, want 1", got)
	}
}

// TestFlusherOnRequestCapFiresUnderContinuousWrites is the reviewer catch: a pure
// trailing-edge debounce would never fire under a sustained write loop, so the
// hard max-wait cap must force a save. Debounce is set huge so only the cap can
// fire.
func TestFlusherOnRequestCapFiresUnderContinuousWrites(t *testing.T) {
	var saves atomic.Int64

	save := func(_ context.Context, _ bool) error {
		saves.Add(1)

		return nil
	}

	f := newFlusher(StrategyOnRequest, 0, false, save, config.RealClock{}, io.Discard, true, "state.json")
	f.debounce = time.Hour            // never quiet under continuous writes
	f.maxWait = 40 * time.Millisecond // cap is the only thing that can fire
	f.Start()

	stop := make(chan struct{})
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
				f.markDirty()
				time.Sleep(2 * time.Millisecond)
			}
		}
	}()

	got := waitFor(func() bool { return saves.Load() >= 1 }, time.Second)
	close(stop)
	if err := f.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	if !got {
		t.Fatal("on-request cap never fired under a sustained write loop")
	}
}

// TestFlusherSingleFlightAndFinalIsNewest proves two invariants at once:
//   - single-flight: a save slower than the tick interval never overlaps itself.
//   - final-write-wins: after the loop drains, the deterministic final save is
//     the last one to run and observes the newest state version, so no stale tick
//     can rename over it.
//
// Run under -race, it also exercises the markDirty/save concurrency.
func TestFlusherSingleFlightAndFinalIsNewest(t *testing.T) {
	var (
		version  atomic.Int64
		inFlight atomic.Int32
		mu       sync.Mutex
		saved    []int64
	)

	save := func(_ context.Context, _ bool) error {
		if n := inFlight.Add(1); n > 1 {
			t.Errorf("single-flight violated: %d concurrent saves", n)
		}

		v := version.Load()
		time.Sleep(12 * time.Millisecond) // slower than the 4ms interval
		mu.Lock()
		saved = append(saved, v)
		mu.Unlock()
		inFlight.Add(-1)

		return nil
	}

	f := newFlusher(StrategyScheduled, 4*time.Millisecond, false, save, config.RealClock{}, io.Discard, true, "state.json")
	f.Start()

	for range 20 {
		version.Add(1)
		f.markDirty()
		time.Sleep(3 * time.Millisecond)
	}

	final := version.Load()
	if err := f.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()

	if len(saved) == 0 {
		t.Fatal("no saves recorded")
	}

	if last := saved[len(saved)-1]; last != final {
		t.Fatalf("final save observed version %d, want newest %d", last, final)
	}
}

// TestFlusherReDirtiesOnSaveError asserts a failed save re-marks state dirty so
// the next tick retries rather than silently dropping the change.
func TestFlusherReDirtiesOnSaveError(t *testing.T) {
	var (
		attempts atomic.Int64
		fail     atomic.Bool
	)

	fail.Store(true)

	save := func(_ context.Context, _ bool) error {
		attempts.Add(1)
		if fail.Load() {
			return context.DeadlineExceeded
		}

		return nil
	}

	f := newFlusher(StrategyScheduled, 8*time.Millisecond, false, save, config.RealClock{}, io.Discard, true, "state.json")
	f.Start()
	f.markDirty()

	// First attempt fails and re-dirties; a later tick retries. Then let it
	// succeed and confirm the flag clears (no unbounded retries).
	if !waitFor(func() bool { return attempts.Load() >= 2 }, time.Second) {
		t.Fatal("failed save did not retry (dirty not re-set)")
	}

	fail.Store(false)

	if !waitFor(func() bool { return !f.dirty.Load() }, time.Second) {
		t.Fatal("dirty flag never cleared after a successful save")
	}

	if err := f.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

// lockedBuffer is an io.Writer the flusher and the test share.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.String()
}

// getHealth returns the status and body of /_cloudemu/health.
func getHealth(t *testing.T, base string) (int, map[string]any) {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, base+admin.Prefix+"health", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	var body map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}

	return resp.StatusCode, body
}

// TestFailedSaveIsLoud (owner decision 5): while the state directory is
// read-only every failed save logs an error naming the file and health is 503
// naming it; once the directory is writable the next save succeeds and health
// is 200 again. A final save that fails on stop is returned, so serve exits
// non-zero.
func TestFailedSaveIsLoud(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into a read-only directory")
	}

	ctx := context.Background()
	dir := t.TempDir()
	stateFile := filepath.Join(dir, "state.json")
	out := &lockedBuffer{}

	cfg := persistConfig(stateFile)
	cfg.PersistStrategy = StrategyScheduled
	cfg.PersistInterval = 10 * time.Millisecond
	cfg.Out = out
	cfg.Quiet = true
	app := newTestApp(t, *cfg)

	srv := httptest.NewServer(app.handlerFor(app.backends["aws"], app.seedFor("aws")))
	t.Cleanup(srv.Close)

	var stop sync.Once

	stopFlusher := func() error {
		var err error

		stop.Do(func() { err = app.flusher.Stop(ctx) })

		return err
	}

	app.flusher.Start()
	t.Cleanup(func() { _ = stopFlusher() })

	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	if _, err := s3ClientFor(t, srv.URL).CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String("loud-save")}); err != nil {
		t.Fatalf("CreateBucket: %v", err)
	}

	logLine := "error: save state file " + stateFile + ": "
	if !waitFor(func() bool { return strings.Count(out.String(), logLine) >= 3 }, 5*time.Second) {
		t.Fatalf("failed saves did not each log an error naming the file:\n%s", out.String())
	}

	if code, body := getHealth(t, srv.URL); code != http.StatusServiceUnavailable ||
		body["status"] != "unhealthy" || body["stateFile"] != stateFile || body["error"] == nil {
		t.Fatalf("health while saves fail = %d %v, want 503 naming %s with the error", code, body, stateFile)
	}

	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}

	if !waitFor(func() bool { code, _ := getHealth(t, srv.URL); return code == http.StatusOK }, 5*time.Second) {
		t.Fatalf("health stayed unhealthy after the directory became writable:\n%s", out.String())
	}

	if _, err := persisttest.ReadState(stateFile); err != nil {
		t.Fatalf("health is 200 but the state file is not saved: %v", err)
	}

	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}

	// A final save with nothing to write cannot fail.
	if _, err := s3ClientFor(t, srv.URL).CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String("lost-save")}); err != nil {
		t.Fatalf("CreateBucket: %v", err)
	}

	if err := stopFlusher(); err == nil || !strings.Contains(err.Error(), stateFile) {
		t.Fatalf("Stop with a failed final save = %v, want an error naming %s", err, stateFile)
	}
}
