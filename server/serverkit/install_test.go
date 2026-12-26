package serverkit

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/persist"
)

// waitUntil polls cond for up to five seconds.
func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()

	for deadline := time.Now().Add(5 * time.Second); !cond(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting until %s", what)
		}
	}
}

// currentSet returns the provider set that serves.
func (a *App) currentSet() *providerSet {
	a.rebuildMu.Lock()
	defer a.rebuildMu.Unlock()

	return a.providerSet
}

// newHeldAWS is an AWS app whose engine holds the create of the instance
// "old", which has started when newHeldAWS returns. created closes when the
// create is answered.
func newHeldAWS(t *testing.T, timeout time.Duration) (app *App, engine *keptDatabases, srv *httptest.Server, created chan struct{}) {
	t.Helper()

	engine = newKeptDatabases("old")
	app = newTestApp(t, Config{
		Providers: []string{"aws"}, Host: "127.0.0.1", Ports: map[string]string{"aws": "0"}, Admin: true,
		Engines: Engines{Database: engine}, ShutdownTimeout: timeout,
	})

	srv = httptest.NewServer(app.handlerFor(app.backends["aws"], nil))
	t.Cleanup(srv.Close)

	created = make(chan struct{})

	go func() {
		defer close(created)

		createDBInstance(t, rdsClientFor(t, srv.URL), "old")
	}()

	<-engine.entered

	return app, engine, srv, created
}

// TestEngineCallDoesNotHoldScope: a request inside an engine call holds up no
// install, but the install empties the engine only after that call ended.
func TestEngineCallDoesNotHoldScope(t *testing.T) {
	app, engine, srv, created := newHeldAWS(t, 0)

	if w := app.gate.Writers(); len(w) != 0 {
		t.Fatalf("writers during the engine call = %v, want none", w)
	}

	old := app.currentSet()
	answered := make(chan struct{})

	go func() {
		defer close(answered)

		if code, body := postAdmin(t, srv, "reset", nil); code != http.StatusOK || strings.Contains(body, "warnings") {
			t.Errorf("reset = %d %s, want 200 without warnings", code, body)
		}
	}()

	waitUntil(t, "the fresh set is in place", func() bool { return app.currentSet() != old })
	time.Sleep(50 * time.Millisecond)

	if n := engine.resetCount(); n != 0 {
		t.Fatal("the engine was emptied while a call of the old set still ran")
	}

	close(engine.release)
	<-answered
	<-created

	if n := engine.resetCount(); n != 1 || engine.holds("old") {
		t.Fatalf("ResetEngine ran %d times, old database kept: %v; want once and gone", n, engine.holds("old"))
	}
}

// TestInstallDeadlineResumesWriters: an engine call that never ends holds the
// writers for the shutdown timeout, not for good. The answer lists it, the log
// counts it, and the engine keeps its data.
func TestInstallDeadlineResumesWriters(t *testing.T) {
	app, engine, srv, created := newHeldAWS(t, 200*time.Millisecond)

	start := time.Now()
	code, body := postAdmin(t, srv, "reset", nil)

	if took := time.Since(start); took < 200*time.Millisecond {
		t.Errorf("the reset took %v, want it to wait for the shutdown timeout", took)
	}

	if code != http.StatusOK || !strings.Contains(body, `"warnings":["the engines were not emptied: engine calls still running`) {
		t.Fatalf("reset = %d %s, want 200 with the engine call as a warning", code, body)
	}

	if app.installWarnings != 1 || engine.resetCount() != 0 {
		t.Fatalf("%d warnings counted and %d engine resets, want 1 and 0", app.installWarnings, engine.resetCount())
	}

	createDBInstance(t, rdsClientFor(t, srv.URL), "after")

	if !engine.holds("after") {
		t.Fatal("a create after the deadline did not reach the engine")
	}

	close(engine.release)
	<-created
}

// TestInstallWithBusyWriterChangesNothing: a writer that neither ends nor
// parks makes reset and restore answer 503 with Retry-After, and the state
// stays. A FakeClock ends the drain at once.
func TestInstallWithBusyWriterChangesNothing(t *testing.T) {
	app := newTestApp(t, Config{
		Providers: []string{"aws"}, Host: "127.0.0.1", Ports: map[string]string{"aws": "0"}, Admin: true,
		BaseOptions: []config.Option{config.WithClock(config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)))},
	})
	srv := httptest.NewServer(app.handlerFor(app.backends["aws"], app.seedFor("aws")))
	defer srv.Close()

	if code, body := postAdmin(t, srv, "seed", []byte(`{"buckets":[{"name":"kept"}]}`)); code != http.StatusOK {
		t.Fatalf("seed = %d %s", code, body)
	}

	empty, err := json.Marshal(persist.Snapshot{Format: persist.Format, FormatVersion: persist.FormatVersion})
	if err != nil {
		t.Fatal(err)
	}

	if code, body := postAdmin(t, srv, "snapshot/cp", nil); code != http.StatusOK {
		t.Fatalf("save = %d %s", code, body)
	}

	_, exit := app.gate.EnterContext(t.Context(), "slow writer")

	for endpoint, body := range map[string][]byte{"reset": nil, "snapshot": empty, "snapshot/cp/rewind": nil} {
		if code, answer := postAdmin(t, srv, endpoint, body); code != http.StatusServiceUnavailable || !strings.Contains(answer, "slow writer") {
			t.Errorf("%s with a busy writer = %d %s, want 503 naming it", endpoint, code, answer)
		}
	}

	exit()

	if b, err := app.seedTargets()["aws"].Storage.ListBuckets(t.Context()); err != nil || len(b) != 1 {
		t.Fatalf("buckets = %v, %v; want the one from before", b, err)
	}

	if code, body := postAdmin(t, srv, "reset", nil); code != http.StatusOK {
		t.Fatalf("reset after the writer ended = %d %s", code, body)
	}
}
