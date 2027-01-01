package cloudrun_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
	run "google.golang.org/api/run/v2"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
	gcpprovider "github.com/stackshy/cloudemu/v2/providers/gcp"
	"github.com/stackshy/cloudemu/v2/server"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	cloudrunsrv "github.com/stackshy/cloudemu/v2/server/gcp/cloudrun"
)

// TestOperationPollReplaysOrIs404 pins GRUN-01: polling a create operation
// returns the stored operation with its typed Service response, and a name
// that was never minted is 404, both for the standalone handlers and the full
// server.
func TestOperationPollReplaysOrIs404(t *testing.T) {
	tests := []struct {
		name    string
		handler func(*gcpprovider.Provider) http.Handler
	}{
		{name: "standalone handler", handler: func(c *gcpprovider.Provider) http.Handler {
			return server.MustNew(servetest.OpenGates("gcp"), cloudrunsrv.New(c.CloudRun), cloudrunsrv.NewOperations(c.Operations, c.CloudRun))
		}},
		{name: "full server", handler: func(c *gcpprovider.Provider) http.Handler {
			return gcpserver.NewFromProvider(c)
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ts := httptest.NewServer(tt.handler(cloudemu.NewGCP(config.WithGCPProjects("demo-project"), config.WithContainerEngine(nil))))
			t.Cleanup(ts.Close)

			svc, err := run.NewService(context.Background(), option.WithEndpoint(ts.URL), option.WithoutAuthentication())
			if err != nil {
				t.Fatalf("run.NewService: %v", err)
			}

			ctx := context.Background()

			op, err := svc.Projects.Locations.Services.Create(parent, sdkService()).ServiceId("polled").Context(ctx).Do()
			if err != nil {
				t.Fatalf("Services.Create: %v", err)
			}

			got, err := svc.Projects.Locations.Operations.Get(op.Name).Context(ctx).Do()
			if err != nil {
				t.Fatalf("Operations.Get(%s): %v", op.Name, err)
			}

			var resp struct {
				Type string `json:"@type"`
				Name string `json:"name"`
			}

			if !got.Done || json.Unmarshal(got.Response, &resp) != nil ||
				resp.Type != "type.googleapis.com/google.cloud.run.v2.Service" || resp.Name != parent+"/services/polled" {
				t.Fatalf("poll = done:%v response:%s, want the typed Service", got.Done, got.Response)
			}

			if _, err := svc.Projects.Locations.Operations.Delete(op.Name).Context(ctx).Do(); err != nil {
				t.Fatalf("Operations.Delete(%s): %v", op.Name, err)
			}

			_, err = svc.Projects.Locations.Operations.Get(op.Name).Context(ctx).Do()

			var apiErr *googleapi.Error
			if !errors.As(err, &apiErr) || apiErr.Code != http.StatusNotFound {
				t.Fatalf("deleted op: err=%v, want 404", err)
			}

			_, err = svc.Projects.Locations.Operations.Get(parent + "/operations/nope").Context(ctx).Do()
			if !errors.As(err, &apiErr) || apiErr.Code != http.StatusNotFound {
				t.Fatalf("unknown op: err=%v, want 404", err)
			}
		})
	}
}

// TestRunOperationsAfterRestore: operations are polled and listed, in creation
// order, from a server on the restored state.
func TestRunOperationsAfterRestore(t *testing.T) {
	src := cloudemu.NewGCP(config.WithGCPProjects("demo-project"), config.WithContainerEngine(nil))
	services := runServices(t, src)

	var names []string

	for _, id := range []string{"one", "two"} {
		op, err := services.Services.Create(parent, sdkService()).ServiceId(id).Context(t.Context()).Do()
		if err != nil {
			t.Fatalf("Services.Create: %v", err)
		}

		names = append(names, op.Name)
	}

	ops := runServices(t, restored(t, src)).Operations

	list, err := ops.List(parent).Context(t.Context()).Do()
	if err != nil || len(list.Operations) != 2 || list.Operations[0].Name != names[0] || list.Operations[1].Name != names[1] {
		t.Fatalf("Operations.List = %+v, %v; want %v", list, err, names)
	}

	got, err := ops.Get(names[1]).Context(t.Context()).Do()
	if err != nil || !got.Done || !strings.Contains(string(got.Response), parent+"/services/two") {
		t.Fatalf("Operations.Get = %+v, %v", got, err)
	}
}

func runServices(t *testing.T, p *gcpprovider.Provider) *run.ProjectsLocationsService {
	t.Helper()

	ts := httptest.NewServer(gcpserver.NewFromProvider(p))
	t.Cleanup(ts.Close)

	svc, err := run.NewService(t.Context(), option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatalf("run.NewService: %v", err)
	}

	return svc.Projects.Locations
}

// restored returns a new provider with the state of src.
func restored(t *testing.T, src *gcpprovider.Provider) *gcpprovider.Provider {
	t.Helper()

	dst := cloudemu.NewGCP(config.WithGCPProjects("demo-project"))

	from, err := src.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	to, err := dst.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	snap, err := persisttest.Export(t.Context(), map[string]persist.Services{"gcp": from}, persist.Options{})
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	if err := persisttest.Restore(t.Context(), snap, map[string]persist.Services{"gcp": to}); err != nil {
		t.Fatalf("restore: %v", err)
	}

	return dst
}

// TestOperationsListFilter pins GCP-149: operations.list honors the documented
// filters done:true and done:false, and rejects any other.
func TestOperationsListFilter(t *testing.T) {
	svc := newRun(t, nil)
	ctx := context.Background()
	ops := svc.Projects.Locations.Operations

	for _, id := range []string{"one", "two"} {
		if _, err := svc.Projects.Locations.Services.Create(parent, sdkService()).ServiceId(id).Context(ctx).Do(); err != nil {
			t.Fatal(err)
		}
	}

	// Every operation completes at once, so none is ongoing.
	for filter, want := range map[string]int{"": 2, "done:true": 2, "done:false": 0} {
		list, err := ops.List(parent).Filter(filter).Context(ctx).Do()
		if err != nil || len(list.Operations) != want {
			t.Errorf("filter %q = %+v err=%v, want %d operations", filter, list, err, want)
		}
	}

	page, err := ops.List(parent).Filter("done:true").PageSize(1).Context(ctx).Do()
	if err != nil || len(page.Operations) != 1 || page.NextPageToken == "" {
		t.Errorf("first filtered page = %+v err=%v, want 1 operation and a token", page, err)
	}

	for _, filter := range []string{"done:maybe", "name:one"} {
		if _, err := ops.List(parent).Filter(filter).Context(ctx).Do(); !isAPIError(err, http.StatusBadRequest, filter) {
			t.Errorf("filter %q: err = %v, want 400 naming it", filter, err)
		}
	}
}
