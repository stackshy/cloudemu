package serverkit

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	computev1 "google.golang.org/api/compute/v1"
	"google.golang.org/api/option"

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
	valid := bundled(t, &persist.Capture{Meta: persist.Meta{Name: "truncated"}})
	noBodies, damagedBody := brokenBodyFiles(t)

	cases := []struct {
		name    string
		content []byte
		mode    os.FileMode
		dir     bool
	}{
		{name: "missing body chunk", content: noBodies, mode: 0o600},
		{name: "damaged body chunk", content: damagedBody, mode: 0o600},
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
				!strings.Contains(err.Error(), path) ||
				!strings.Contains(err.Error(), "the file was not changed: move or delete it to start empty") {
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

// brokenBodyFiles returns two state files of a server with one S3 object: one
// without the bytes of the object, and one where they are other bytes.
func brokenBodyFiles(t *testing.T) (missing, damaged []byte) {
	t.Helper()

	app := newTestApp(t, Config{Providers: []string{"aws"}, Host: "127.0.0.1", Ports: map[string]string{"aws": "0"}})

	ctx := t.Context()
	if err := app.backend("aws").Seed.Storage.CreateBucket(ctx, "b"); err != nil {
		t.Fatal(err)
	}

	if err := app.backend("aws").Seed.Storage.PutObject(ctx, "b", "k", []byte("bytes"), "text/plain", nil); err != nil {
		t.Fatal(err)
	}

	export, err := bundleOf(app)
	if err != nil {
		t.Fatal(err)
	}

	encoded := []byte(base64.StdEncoding.EncodeToString([]byte("bytes")))
	if !bytes.Contains(export, encoded) {
		t.Fatal("the export does not hold the object's bytes")
	}

	damaged = bytes.Replace(export, encoded, []byte(base64.StdEncoding.EncodeToString([]byte("other"))), 1)

	var doc map[string]json.RawMessage
	if err := json.Unmarshal(export, &doc); err != nil {
		t.Fatal(err)
	}

	delete(doc, "bodies")

	if missing, err = json.Marshal(doc); err != nil {
		t.Fatal(err)
	}

	return missing, damaged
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
	if err := app.backend("aws").Seed.Storage.CreateBucket(ctx, "kept"); err != nil {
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

	if b, _ := app.backend("aws").Seed.Storage.ListBuckets(ctx); len(b) != 1 {
		t.Fatalf("buckets after a refused restore = %d, want the 1 live bucket", len(b))
	}
}

// schema5Network is a GCP network state as a schema 5 build saved it: its
// subnetwork has no leases for the IPs its instances and addresses hold.
const schema5Network = `{"schemaVersion":5,"providers":{"gcp":{"services":{"vpc":{"subnets":{"projects/p/subnetworks/old":` +
	`{"ID":"projects/p/subnetworks/old","CIDRBlock":"10.30.0.0/24"}}}}}}}`

// TestAdminRestoreRefusesSubnetsWithoutLeases: a schema 5 network is refused,
// not loaded with its IPs free to be handed out twice, and the live leases stay.
func TestAdminRestoreRefusesSubnetsWithoutLeases(t *testing.T) {
	app := newTestApp(t, Config{
		Providers: []string{"gcp"}, Host: "127.0.0.1", Ports: map[string]string{"gcp": "0"}, Admin: true,
	})

	srv := httptest.NewServer(app.handlerFor(app.backends["gcp"], nil))
	defer srv.Close()

	ctx := context.Background()

	svc, err := computev1.NewService(ctx,
		option.WithEndpoint(srv.URL+"/compute/v1/"), option.WithoutAuthentication(), option.WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := svc.Networks.Insert("p", &computev1.Network{
		Name: "net", ForceSendFields: []string{"AutoCreateSubnetworks"},
	}).Do(); err != nil {
		t.Fatal(err)
	}

	if _, err := svc.Subnetworks.Insert("p", "us-central1", &computev1.Subnetwork{
		Name: "live", Network: "global/networks/net", IpCidrRange: "10.1.0.0/24",
	}).Do(); err != nil {
		t.Fatal(err)
	}

	if _, err := svc.Addresses.Insert("p", "us-central1", &computev1.Address{
		Name: "ip", AddressType: "INTERNAL", Subnetwork: "regions/us-central1/subnetworks/live",
	}).Do(); err != nil {
		t.Fatal(err)
	}

	resp, err := http.Post(srv.URL+"/_cloudemu/snapshot", "application/json", strings.NewReader(schema5Network)) //nolint:noctx // test server
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "written by an older build (schema 5)") {
		t.Fatalf("restore = %d %s, want 400 naming the older build", resp.StatusCode, body)
	}

	subs, err := svc.Subnetworks.List("p", "us-central1").Do()
	if err != nil || len(subs.Items) != 1 || subs.Items[0].Name != "live" {
		t.Fatalf("subnetworks after a refused restore = %v, err %v, want only the live one", subs, err)
	}

	if _, err := svc.Subnetworks.Delete("p", "us-central1", "live").Do(); err == nil {
		t.Fatal("the live lease is gone after a refused restore")
	}
}

// TestReadFileErrorNamesFile: whatever is wrong with a state file, the error
// says which file, so serve's refusal to start points at it.
func TestReadFileErrorNamesFile(t *testing.T) {
	dir := t.TempDir()

	cases := map[string]func(path string) error{
		"directory":  func(path string) error { return os.Mkdir(path, 0o700) },
		"not json":   func(path string) error { return os.WriteFile(path, []byte("{ not json"), 0o600) },
		"truncated":  func(path string) error { return os.WriteFile(path, []byte(`{"schemaVersion": 5, "provi`), 0o600) },
		"blank":      func(path string) error { return os.WriteFile(path, []byte("\n"), 0o600) },
		"old schema": func(path string) error { return os.WriteFile(path, []byte(`{"schemaVersion": 4}`), 0o600) },
		"new schema": func(path string) error { return os.WriteFile(path, []byte(`{"schemaVersion": 99}`), 0o600) },
	}

	for name, write := range cases {
		path := filepath.Join(dir, strings.ReplaceAll(name, " ", "-")+".json")
		if err := write(path); err != nil {
			t.Fatal(err)
		}

		if _, err := New(persistConfig(path)); err == nil || !strings.Contains(err.Error(), path) {
			t.Errorf("%s: New error = %v, want one naming %s", name, err, path)
		}
	}
}

// TestSnapshotFileRoundTrip: a state file that was saved reads back, and one of
// an unknown format version is rejected.
func TestSnapshotFileRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "snapshot.json")
	app := newTestApp(t, *persistConfig(path))

	if err := app.backend("aws").Seed.Storage.CreateBucket(t.Context(), "b"); err != nil {
		t.Fatal(err)
	}

	if err := app.saveState(t.Context(), true); err != nil {
		t.Fatalf("saveState: %v", err)
	}

	got, err := readStateFile(path)
	if err != nil {
		t.Fatalf("readStateFile: %v", err)
	}

	if s3 := got.Providers["aws@us-east-1"]["s3"]; !bytes.Contains(s3, []byte(`"b"`)) {
		t.Fatalf("saved S3 state = %s, want the bucket", s3)
	}

	if err := os.WriteFile(path, []byte(`{"format":"cloudemu-snapshot","formatVersion":999}`), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := readStateFile(path); !errors.Is(err, persist.ErrFormat) {
		t.Fatalf("readStateFile(unknown format version) = %v, want ErrFormat", err)
	}
}
