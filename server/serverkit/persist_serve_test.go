package serverkit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/persist"
)

// persistConfig is an AWS-only config that restores from and saves to path.
func persistConfig(path string) *Config {
	return &Config{
		Providers: []string{"aws"},
		Host:      "127.0.0.1",
		Ports:     map[string]string{"aws": "0"},
		Admin:     true,
		Persist:   true,
		StateFile: path,
		Out:       io.Discard,
	}
}

// TestStartRefusesUnreadableStateFile: a state file serve cannot read stops
// the start with an error naming it, and the file keeps its bytes. Starting
// empty instead would save over the user's state at the next save.
func TestStartRefusesUnreadableStateFile(t *testing.T) {
	snap := persist.Snapshot{Format: persist.Format, FormatVersion: persist.FormatVersion, Meta: &persist.Meta{Name: "truncated"}}

	valid, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name    string
		content []byte
		mode    os.FileMode
		dir     bool
	}{
		{name: "invalid JSON", content: []byte("{ not json"), mode: 0o600},
		{name: "truncated", content: valid[:len(valid)/2], mode: 0o600},
		{name: "schema 4", content: []byte(`{"schemaVersion": 4, "providers": {}}`), mode: 0o600},
		{name: "a directory", dir: true},
		{name: "mode 000", content: valid, mode: 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.mode == 0 && !tc.dir && os.Geteuid() == 0 {
				t.Skip("root reads a mode 000 file")
			}

			path := filepath.Join(t.TempDir(), "state.json")

			write := func() error { return writeMode(path, tc.content, tc.mode) }
			if tc.dir {
				write = func() error { return os.Mkdir(path, 0o700) }
			}

			if err := write(); err != nil {
				t.Fatal(err)
			}

			if _, err := New(persistConfig(path)); err == nil ||
				!strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "the file was not changed") {
				t.Fatalf("New error = %v, want one naming %s and saying it was not changed", err, path)
			}

			if tc.dir {
				if fi, err := os.Stat(path); err != nil || !fi.IsDir() {
					t.Fatalf("the state directory changed: %v", err)
				}

				return
			}

			if err := os.Chmod(path, 0o600); err != nil {
				t.Fatal(err)
			}

			if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, tc.content) {
				t.Fatalf("the unreadable state file changed: %q, %v", got, err)
			}
		})
	}
}

// writeMode writes content to path and sets mode, whatever the umask.
func writeMode(path string, content []byte, mode os.FileMode) error {
	if err := os.WriteFile(path, content, 0o600); err != nil {
		return err
	}

	return os.Chmod(path, mode)
}

// TestStartWithMissingOrEmptyStateFile: a first run (no file) and an empty
// file start empty.
func TestStartWithMissingOrEmptyStateFile(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.json")

	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{filepath.Join(dir, "missing.json"), empty} {
		if _, err := New(persistConfig(path)); err != nil {
			t.Fatalf("New(%s) = %v, want an empty start", filepath.Base(path), err)
		}
	}
}

// schema5Body is the start of a state file the last schema 5 build saved.
const schema5Body = `{"schemaVersion":5,"providers":{"aws":{"services":{}}}}`

// TestNewFailsOnOlderBuildStateFile: --persist with a state file of an older
// build fails New with an error that names the file, and leaves it unchanged.
func TestNewFailsOnOlderBuildStateFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(path, []byte(schema5Body), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := New(persistConfig(path))
	if !errors.Is(err, persist.ErrOlderBuild) || !strings.Contains(err.Error(), "state file "+path+": written by an older build") {
		t.Fatalf("New = %v, want the older-build error naming %s", err, path)
	}

	if got, _ := os.ReadFile(path); string(got) != schema5Body {
		t.Fatal("New changed the state file")
	}
}

// TestAdminRestoreRefusesOlderBuild: POST /_cloudemu/snapshot with a document
// of an older build answers 400 naming the older build, and the live state is
// kept: the format is checked before the wipe.
func TestAdminRestoreRefusesOlderBuild(t *testing.T) {
	app := newTestApp(t, Config{
		Providers: []string{"aws"}, Host: "127.0.0.1", Ports: map[string]string{"aws": "0"}, Admin: true,
	})

	ctx := context.Background()
	if err := app.targets["aws"].Storage.CreateBucket(ctx, "kept"); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(app.handlerFor(app.backends["aws"], nil))
	defer srv.Close()

	resp, err := http.Post(srv.URL+"/_cloudemu/snapshot", "application/json", strings.NewReader(schema5Body)) //nolint:noctx // test server
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "written by an older build (schema 5)") {
		t.Fatalf("restore = %d %s, want 400 naming the older build", resp.StatusCode, body)
	}

	if b, _ := app.targets["aws"].Storage.ListBuckets(ctx); len(b) != 1 {
		t.Fatalf("buckets after a refused restore = %d, want the 1 live bucket", len(b))
	}
}
