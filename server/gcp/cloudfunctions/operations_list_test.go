package cloudfunctions_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	functionsv2 "cloud.google.com/go/functions/apiv2"
	v2pb "cloud.google.com/go/functions/apiv2/functionspb"
	"cloud.google.com/go/longrunning/autogen/longrunningpb"
	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	cloudfunctions2 "google.golang.org/api/cloudfunctions/v2"
	"google.golang.org/api/iterator"
	"google.golang.org/api/option"
	locationpb "google.golang.org/genproto/googleapis/cloud/location"
)

func gapicBuild() *v2pb.BuildConfig {
	return &v2pb.BuildConfig{
		Runtime: "python312", EntryPoint: "Hello",
		Source: &v2pb.Source{Source: &v2pb.Source_RepoSource{RepoSource: &v2pb.RepoSource{RepoName: "r"}}},
	}
}

// TestSDKGen2OperationsList checks that the v2 operations list returns the
// operations of a location. Cloud Run serves the same path: a client that names
// neither API sees the operations of both, one that names its API only its own.
func TestSDKGen2OperationsList(t *testing.T) {
	fns, runs, ts := newFunctionsAndRun(t)
	ctx := context.Background()

	created, err := fns.Projects.Locations.Functions.Create(runParent, gen2Body()).FunctionId("fn").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	service, err := runs.Projects.Locations.Services.Create(runParent, userService("i")).ServiceId("svc").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Create service: %v", err)
	}

	deleted, err := fns.Projects.Locations.Functions.Delete(runParent + "/functions/fn").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Delete: %v", err)
	}

	for host, want := range map[string][]string{
		"":                                {created.Name, deleted.Name, service.Name},
		"/cloudfunctions.googleapis.com/": {created.Name, deleted.Name},
		"/run.googleapis.com/":            {service.Name},
	} {
		c, err := cloudfunctions2.NewService(ctx, option.WithEndpoint(ts.URL+host), option.WithoutAuthentication())
		if err != nil {
			t.Fatal(err)
		}

		var got []string

		err = c.Projects.Locations.Operations.List(runParent).PageSize(1).Pages(ctx,
			func(page *cloudfunctions2.ListOperationsResponse) error {
				for _, op := range page.Operations {
					got = append(got, op.Name)
				}

				return nil
			})
		if err != nil {
			t.Fatalf("host %q: list: %v", host, err)
		}

		slices.Sort(got)
		slices.Sort(want)

		if !slices.Equal(got, want) {
			t.Errorf("host %q: operations = %v, want %v", host, got, want)
		}
	}

	list := fns.Projects.Locations.Operations

	filtered, err := list.List(runParent).Filter(`metadata.verb="delete"`).Context(ctx).Do()
	if err != nil || len(filtered.Operations) != 1 || filtered.Operations[0].Name != deleted.Name {
		t.Errorf("filtered list = %+v, %v", filtered, err)
	}

	other, err := list.List("projects/demo/locations/europe-west1").Context(ctx).Do()
	if err != nil || len(other.Operations) != 0 {
		t.Errorf("list of another location = %+v, %v", other, err)
	}

	_, err = list.List(runParent).PageToken("bogus").Context(ctx).Do()
	wantAPIError(t, err, http.StatusBadRequest)
}

// TestGapicGen2OperationsList reads the list with the client whose decoder
// resolves the types of the response and metadata.
func TestGapicGen2OperationsList(t *testing.T) {
	ctx := context.Background()

	c, err := functionsv2.NewFunctionRESTClient(ctx, gapicOptions(t)...)
	if err != nil {
		t.Fatalf("NewFunctionRESTClient: %v", err)
	}

	t.Cleanup(func() { _ = c.Close() })

	op, err := c.CreateFunction(ctx, &v2pb.CreateFunctionRequest{
		Parent: gapicParent, FunctionId: "listed",
		Function: &v2pb.Function{BuildConfig: gapicBuild()},
	})
	if err != nil {
		t.Fatalf("CreateFunction: %v", err)
	}

	it := c.ListOperations(ctx, &longrunningpb.ListOperationsRequest{Name: gapicParent})

	got, err := it.Next()
	if err != nil || got.GetName() != op.Name() || !got.GetDone() {
		t.Fatalf("first operation = %v, %v, want %s", got, err, op.Name())
	}

	if _, err := it.Next(); err != iterator.Done {
		t.Fatalf("second operation: %v, want Done", err)
	}
}

// TestSDKGen2LocationsList checks the v2 list of the regions a function can be
// deployed in, and the generations each supports.
func TestSDKGen2LocationsList(t *testing.T) {
	ts := httptest.NewServer(gcpserver.NewFromProvider(cloudemu.NewGCP(config.WithGCPProjects("demo"))))
	t.Cleanup(ts.Close)

	ctx := context.Background()

	for _, host := range []string{"", "/cloudfunctions.googleapis.com/"} {
		c, err := cloudfunctions2.NewService(ctx, option.WithEndpoint(ts.URL+host), option.WithoutAuthentication())
		if err != nil {
			t.Fatal(err)
		}

		var ids []string

		err = c.Projects.Locations.List("projects/demo").PageSize(4).Pages(ctx,
			func(page *cloudfunctions2.ListLocationsResponse) error {
				for _, l := range page.Locations {
					ids = append(ids, l.LocationId)

					if l.Name != "projects/demo/locations/"+l.LocationId || len(l.Metadata) == 0 {
						t.Errorf("location = %+v", l)
					}
				}

				return nil
			})
		if err != nil {
			t.Fatalf("host %q: list: %v", host, err)
		}

		if !slices.Contains(ids, "us-central1") || !slices.Contains(ids, "europe-west1") {
			t.Errorf("host %q: locations = %v", host, ids)
		}
	}
}

// TestGapicGen2LocationsList reads the locations with the FunctionClient, whose
// decoder resolves the type of their metadata.
func TestGapicGen2LocationsList(t *testing.T) {
	ctx := context.Background()

	c, err := functionsv2.NewFunctionRESTClient(ctx, gapicOptions(t)...)
	if err != nil {
		t.Fatalf("NewFunctionRESTClient: %v", err)
	}

	t.Cleanup(func() { _ = c.Close() })

	it := c.ListLocations(ctx, &locationpb.ListLocationsRequest{Name: "projects/demo", Filter: `locationId="europe-west1"`})

	got, err := it.Next()
	if err != nil || got.GetLocationId() != "europe-west1" {
		t.Fatalf("location = %v, %v", got, err)
	}

	var meta v2pb.LocationMetadata
	if err := got.GetMetadata().UnmarshalTo(&meta); err != nil {
		t.Fatalf("metadata: %v", err)
	}

	if want := []v2pb.Environment{v2pb.Environment_GEN_1, v2pb.Environment_GEN_2}; !slices.Equal(meta.GetEnvironments(), want) {
		t.Errorf("environments = %v, want %v", meta.GetEnvironments(), want)
	}

	if _, err := it.Next(); err != iterator.Done {
		t.Errorf("second location: %v, want Done", err)
	}
}

// TestOperationsListLeftToLogging checks that without Cloud Run a list that
// names no API stays with Cloud Logging.
func TestOperationsListLeftToLogging(t *testing.T) {
	cloud := cloudemu.NewGCP()
	srv := gcpserver.New(gcpserver.Drivers{
		CloudFunctions: cloud.CloudFunctions, CloudLogging: cloud.CloudLogging, Operations: cloud.Operations,
	})
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	fns, err := cloudfunctions2.NewService(context.Background(),
		option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	_, err = fns.Projects.Locations.Functions.Create(runParent, &cloudfunctions2.Function{
		BuildConfig: &cloudfunctions2.BuildConfig{Runtime: "python312", EntryPoint: "Hello", Source: gen2Source()},
	}).FunctionId("fn").Do()
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	for host, want := range map[string]int{"": 0, "/cloudfunctions.googleapis.com/": 1} {
		c, err := cloudfunctions2.NewService(context.Background(),
			option.WithEndpoint(ts.URL+host), option.WithoutAuthentication())
		if err != nil {
			t.Fatal(err)
		}

		got, err := c.Projects.Locations.Operations.List(runParent).Do()
		if err != nil {
			t.Fatalf("host %q: list: %v", host, err)
		}

		if len(got.Operations) != want {
			t.Errorf("host %q: %d operations, want %d", host, len(got.Operations), want)
		}
	}
}
