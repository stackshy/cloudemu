package gcp_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	binauthz "google.golang.org/api/binaryauthorization/v1"
	"google.golang.org/api/cloudtasks/v2"
	"google.golang.org/api/pubsub/v1"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
	gcpprovider "github.com/stackshy/cloudemu/v2/providers/gcp"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestRestoredResourcesKeepUnsetFieldsAbsent creates resources with the SDKs,
// each without its free-form field, and reads them before and after a restore.
// The answers are the same bytes. They are read without an SDK, which would
// hide the difference between null and an absent field.
func TestRestoredResourcesKeepUnsetFieldsAbsent(t *testing.T) {
	p := config.WithGCPProjects("p")
	src, dst := cloudemu.NewGCP(p), cloudemu.NewGCP(p)
	before := serveProvider(t, src)
	opts := sdkconfig.GCP(before.URL+"/", before.Client(), "")

	ps, err := pubsub.NewService(t.Context(), opts...)
	if err != nil {
		t.Fatal(err)
	}

	ct, err := cloudtasks.NewService(t.Context(), opts...)
	if err != nil {
		t.Fatal(err)
	}

	ba, err := binauthz.NewService(t.Context(), opts...)
	if err != nil {
		t.Fatal(err)
	}

	const (
		topic = "projects/p/topics/plain"
		loc   = "projects/p/locations/us-central1"
	)

	if _, err := ps.Projects.Topics.Create(topic, &pubsub.Topic{MessageRetentionDuration: "600s"}).Do(); err != nil {
		t.Fatalf("create topic: %v", err)
	}

	if _, err := ct.Projects.Locations.Queues.Create(loc, &cloudtasks.Queue{Name: loc + "/queues/plain"}).Do(); err != nil {
		t.Fatalf("create queue: %v", err)
	}

	if _, err := ba.Projects.Attestors.Create("projects/p", &binauthz.Attestor{
		UserOwnedGrafeasNote: &binauthz.UserOwnedGrafeasNote{NoteReference: "projects/p/notes/n"},
	}).AttestorId("plain").Do(); err != nil {
		t.Fatalf("create attestor: %v", err)
	}

	restoreInto(t, src, dst)

	after := serveProvider(t, dst)

	for _, path := range []string{
		"/v1/" + topic, "/v1/projects/p/topics", "/v2/" + loc + "/queues/plain", "/v1/projects/p/attestors/plain",
	} {
		wantCode, want := do(t, before, http.MethodGet, path, "")
		if wantCode != http.StatusOK {
			t.Fatalf("GET %s = %d %s", path, wantCode, want)
		}

		if code, got := do(t, after, http.MethodGet, path, ""); code != wantCode || got != want {
			t.Errorf("GET %s after the restore = %d %s, want %s", path, code, got, want)
		}
	}
}

func serveProvider(t *testing.T, p *gcpprovider.Provider) *httptest.Server {
	t.Helper()

	ts := httptest.NewServer(gcpserver.New(gcpserver.DriversFrom(p)))
	t.Cleanup(ts.Close)

	return ts
}

func restoreInto(t *testing.T, src, dst *gcpprovider.Provider) {
	t.Helper()

	from, err := src.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	to, err := dst.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	snap, err := persisttest.Save(t.Context(), from, persist.Options{})
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	if err := persisttest.Load(t.Context(), to, snap); err != nil {
		t.Fatalf("restore: %v", err)
	}
}
