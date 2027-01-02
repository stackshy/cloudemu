package serverkit

import (
	"bytes"
	"context"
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

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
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

	cases := []struct {
		name    string
		content []byte
		mode    os.FileMode
		dir     bool
		hint    string // when starting empty is no help
	}{
		{name: "invalid JSON", content: []byte("{ not json"), mode: 0o600},
		{name: "truncated", content: valid[:len(valid)/2], mode: 0o600},
		{name: "schema 4", content: []byte(`{"schemaVersion": 4, "providers": {}}`), mode: 0o600},
		{name: "a directory", dir: true},
		{name: "mode 000", content: valid, mode: 0, hint: "must be able to write to the directory "},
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

			hint := "move or delete it and " + path + ".d to start empty"
			if tc.hint != "" {
				hint = tc.hint
			}

			if _, err := New(persistConfig(path)); err == nil ||
				!strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "nothing was changed: ") ||
				!strings.Contains(err.Error(), hint) {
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

// TestStartErrorSaysWhatHelps: the advice to delete the state is only for a
// state that cannot be read. It names the real data directory, and never comes
// for the state of a running server or one the user may not reach.
func TestStartErrorSaysWhatHelps(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	inUse := filepath.Join(dir, "used.json")

	d, err := persist.OpenStateDir(inUse)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = d.Close() })

	damaged, link := filepath.Join(dir, "damaged.json"), filepath.Join(t.TempDir(), "lnk.json")
	if err := errors.Join(os.WriteFile(damaged, []byte("{"), 0o600), os.Symlink(damaged, link)); err != nil {
		t.Fatal(err)
	}

	locked := filepath.Join(dir, "locked")
	if err := os.Mkdir(locked, 0o500); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, path, want string
		empty            bool // the error says how to start empty
	}{
		{name: "in use", path: inUse, want: "nothing was changed: stop the other server or use another --state-file"},
		{name: "a link", path: link, want: "move or delete it and " + damaged + ".d to start empty", empty: true},
		{name: "no write permission", path: filepath.Join(locked, "state.json"), want: "must be able to write to the directory " + locked + " "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "no write permission" && os.Geteuid() == 0 {
				t.Skip("root writes to every directory")
			}

			_, err := New(persistConfig(tc.path))
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "delete") != tc.empty {
				t.Fatalf("New error = %v, want %q, and advice to delete the state: %v", err, tc.want, tc.empty)
			}
		})
	}
}

// TestStartRefusesDamagedBody: a saved state whose object lost its bytes, or
// has other bytes, stops the start and stays as it is.
func TestStartRefusesDamagedBody(t *testing.T) {
	for name, damage := range map[string]func(body string) error{
		"missing": os.Remove,
		"damaged": func(body string) error { return os.WriteFile(body, []byte("other"), 0o600) },
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "state.json")
			body := saveOneObject(t, path)

			if err := damage(body); err != nil {
				t.Fatal(err)
			}

			before, _ := os.ReadFile(body)

			if _, err := New(persistConfig(path)); !errors.Is(err, persist.ErrDamaged) || !strings.Contains(err.Error(), path) {
				t.Fatalf("New = %v, want ErrDamaged naming %s", err, path)
			}

			if after, _ := os.ReadFile(body); !bytes.Equal(before, after) {
				t.Fatalf("the refused start changed the body: %q", after)
			}
		})
	}
}

// saveOneObject saves the state of a server with one S3 object to path and
// returns the file with the object's bytes.
func saveOneObject(t *testing.T, path string) (body string) {
	t.Helper()

	app, ctx := newTestApp(t, *persistConfig(path)), t.Context()
	s3 := app.backend("aws").Seed.Storage

	if err := errors.Join(s3.CreateBucket(ctx, "b"), s3.PutObject(ctx, "b", "k", []byte("bytes"), "text/plain", nil),
		app.saveState(ctx, true), app.state.Close()); err != nil {
		t.Fatal(err)
	}

	files, err := filepath.Glob(filepath.Join(persist.StateDataDir(path), "bodies", "sha256", "*", "*"))
	if err != nil || len(files) != 1 {
		t.Fatalf("body files = %v (%v), want one", files, err)
	}

	return files[0]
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
		BaseOptions: []config.Option{config.WithGCPProjects("p")},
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
	if err != nil || len(subs.Items) != 2 || subs.Items[0].Name != "default" || subs.Items[1].Name != "live" {
		t.Fatalf("subnetworks after a refused restore = %v, err %v, want only the default and the live one", subs, err)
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

	got, err := persisttest.ReadState(path)
	if err != nil {
		t.Fatalf("ReadState: %v", err)
	}

	if s3 := got.Providers["aws@us-east-1"]["s3"]; !bytes.Contains(s3, []byte(`"b"`)) {
		t.Fatalf("saved S3 state = %s, want the bucket", s3)
	}

	if err := os.WriteFile(path, []byte(`{"format":"cloudemu-state","formatVersion":999}`), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := app.state.Close(); err != nil {
		t.Fatal(err)
	}

	if _, err := New(persistConfig(path)); !errors.Is(err, persist.ErrFormat) {
		t.Fatalf("New on an unknown format version = %v, want ErrFormat", err)
	}
}

// A managed group can be present in Compute without a saved registration in
// Load Balancing. Starting with --persist must restore both sides.
func TestPersistRestoresManagedInstanceGroupName(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	ctx := scope.WithProject(t.Context(), "p")
	state := &persist.Capture{Providers: map[string]persist.Segments{
		"gcp": {
			"gce": []byte(`{"migs":{"p/us-central1-a/web":{"project":"p","zone":"us-central1-a","name":"web","targetSize":2}}}`),
			"lb":  []byte(`{}`),
		},
	}}
	if err := persisttest.WriteState(ctx, path, state); err != nil {
		t.Fatal(err)
	}

	app := newTestApp(t, Config{
		Providers: []string{"gcp"}, Host: "127.0.0.1", Ports: map[string]string{"gcp": "0"},
		Persist: true, StateFile: path, BaseOptions: []config.Option{config.WithGCPProjects("p")},
	})
	if err := app.validate(ctx); err != nil {
		t.Fatal(err)
	}

	services := app.snapTargets["gcp"]
	lb := services["lb"].(lbdriver.GCPComputeResourceStore)
	group, err := lb.GetGCPResource(ctx, lbdriver.GCPInstanceGroupCollection, "us-central1-a", "web")
	if err != nil || group.Body["size"] != 2 {
		t.Fatalf("restored instance group = %+v, %v, want size 2", group, err)
	}

	gce := services["gce"].(computedriver.GCPInstanceGroupManagers)
	if err := gce.DeleteInstanceGroupManagerGCP(ctx, "p", "us-central1-a", "web"); err != nil {
		t.Fatalf("delete restored manager: %v", err)
	}
}
