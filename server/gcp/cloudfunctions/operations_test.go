package cloudfunctions_test

import (
	"context"
	"net/http"
	"slices"
	"testing"

	functionsv2 "cloud.google.com/go/functions/apiv2"
	v2pb "cloud.google.com/go/functions/apiv2/functionspb"
	"cloud.google.com/go/longrunning/autogen/longrunningpb"
	cloudfunctions2 "google.golang.org/api/cloudfunctions/v2"
	"google.golang.org/api/iterator"
	"google.golang.org/api/option"
)

// TestGapicGen2OperationResume pins GCF-04: a functions/apiv2 client that
// resumes CreateFunction by operation name polls the stored operation and gets
// the Function back, while resuming a name that was never minted fails with
// 404 instead of a fabricated done operation.
func TestGapicGen2OperationResume(t *testing.T) {
	ctx := context.Background()

	c, err := functionsv2.NewFunctionRESTClient(ctx, gapicOptions(t)...)
	if err != nil {
		t.Fatalf("NewFunctionRESTClient: %v", err)
	}

	t.Cleanup(func() { _ = c.Close() })

	op, err := c.CreateFunction(ctx, &v2pb.CreateFunctionRequest{
		Parent:     gapicParent,
		FunctionId: "resumed",
		Function: &v2pb.Function{
			BuildConfig: &v2pb.BuildConfig{Runtime: "python312", EntryPoint: "Hello"},
		},
	})
	if err != nil {
		t.Fatalf("CreateFunction: %v", err)
	}

	fn, err := c.CreateFunctionOperation(op.Name()).Wait(ctx)
	if err != nil {
		t.Fatalf("resumed Wait(%s): %v", op.Name(), err)
	}

	if fn.GetName() != gapicParent+"/functions/resumed" {
		t.Fatalf("resumed Wait returned %q", fn.GetName())
	}

	_, err = c.CreateFunctionOperation(gapicParent + "/operations/cf2-nope").Wait(ctx)
	assertNotFound(t, "unknown op Wait", err)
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
		Function: &v2pb.Function{BuildConfig: &v2pb.BuildConfig{Runtime: "python312", EntryPoint: "Hello"}},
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
