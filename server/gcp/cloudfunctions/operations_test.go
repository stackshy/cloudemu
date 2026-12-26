package cloudfunctions_test

import (
	"context"
	"strings"
	"testing"

	functionsv2 "cloud.google.com/go/functions/apiv2"
	v2pb "cloud.google.com/go/functions/apiv2/functionspb"
	cloudfunctions "google.golang.org/api/cloudfunctions/v1"
	cloudfunctions2 "google.golang.org/api/cloudfunctions/v2"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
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
			BuildConfig: &v2pb.BuildConfig{Runtime: "go121", EntryPoint: "Hello"},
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

// TestFunctionsOperationsAfterRestore: the operations of both generations are
// polled from a server on the restored state, with the same answer.
func TestFunctionsOperationsAfterRestore(t *testing.T) {
	ctx := context.Background()
	src := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	fns, _, ts := serveFunctionsAndRun(t, src)

	gen1, err := v1Client(t, ts.URL).Projects.Locations.Functions.Create(runParent, &cloudfunctions.CloudFunction{
		Name: runParent + "/functions/old", Runtime: "go121", HttpsTrigger: &cloudfunctions.HttpsTrigger{}, Description: "first",
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Create v1: %v", err)
	}

	gen2, err := fns.Projects.Locations.Functions.Create(runParent, gen2Body()).FunctionId("new").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Create v2: %v", err)
	}

	del, err := fns.Projects.Locations.Functions.Delete(runParent + "/functions/new").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Delete v2: %v", err)
	}

	fns, _, ts = serveFunctionsAndRun(t, restored(t, src))
	v1 := v1Client(t, ts.URL)

	got1, err := v1.Operations.Get(gen1.Name).Context(ctx).Do()
	if err != nil || string(got1.Response) != string(gen1.Response) || !strings.Contains(string(got1.Response), "first") {
		t.Errorf("v1 poll = %+v, %v; want %s", got1, err, gen1.Response)
	}

	for _, want := range []*cloudfunctions2.Operation{gen2, del} {
		got, err := fns.Projects.Locations.Operations.Get(want.Name).Context(ctx).Do()
		if err != nil || string(got.Response) != string(want.Response) || string(got.Metadata) != string(want.Metadata) ||
			!strings.Contains(string(got.Metadata), `"stages"`) {
			t.Errorf("v2 poll of %s = %+v, %v; want %+v", want.Name, got, err, want)
		}
	}
}
