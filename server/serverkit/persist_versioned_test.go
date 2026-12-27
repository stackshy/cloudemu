package serverkit

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/stackshy/cloudemu/v2/persist/persisttest"
)

// TestSaveAfterInstallWritesNewState: a reset and a restore build new services
// whose generations start again. SQS stands at the generation of the last save
// with another queue in it, and a save must still write it.
func TestSaveAfterInstallWritesNewState(t *testing.T) {
	file := filepath.Join(t.TempDir(), "state.json")
	app := newTestApp(t, *persistConfig(file))

	createQueue(t, app, "first")
	assertSavedQueue(t, app, file, "first")

	bundle, err := app.snapshot(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}

	var first bytes.Buffer
	if err := bundle(&first); err != nil {
		t.Fatal(err)
	}

	if _, err := app.Rebuild(); err != nil {
		t.Fatal(err)
	}

	createQueue(t, app, "other")
	assertSavedQueue(t, app, file, "other")

	if _, err := app.restore(&first); err != nil {
		t.Fatal(err)
	}

	assertSavedQueue(t, app, file, "first")
}

func createQueue(t *testing.T, app *App, name string) {
	t.Helper()

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", bytes.NewReader([]byte(`{"QueueName":"`+name+`"}`)))
	req.Header.Set("Content-Type", "application/x-amz-json-1.0")
	req.Header.Set("X-Amz-Target", "AmazonSQS.CreateQueue")

	rec := httptest.NewRecorder()
	if app.backends["aws"].ServeHTTP(rec, req); rec.Code != http.StatusOK {
		t.Fatalf("CreateQueue %s = %d: %s", name, rec.Code, rec.Body)
	}
}

// assertSavedQueue saves twice and expects the one queue in the state files.
func assertSavedQueue(t *testing.T, app *App, file, want string) {
	t.Helper()

	for range 2 {
		if err := app.saveState(t.Context(), true); err != nil {
			t.Fatal(err)
		}
	}

	saved, err := persisttest.ReadState(file)
	if err != nil {
		t.Fatal(err)
	}

	state := saved.Providers["aws@us-east-1"]["sqs"]
	for _, name := range []string{"first", "other"} {
		if got := bytes.Contains(state, []byte("/"+name+`"`)); got != (name == want) {
			t.Errorf("the saved state holds the queue %s: %v, want only %s", name, got, want)
		}
	}
}
