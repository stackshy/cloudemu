package cloudfunctions_test

import (
	"context"
	"strings"
	"testing"

	functionsv2 "cloud.google.com/go/functions/apiv2"
	v2pb "cloud.google.com/go/functions/apiv2/functionspb"
	cloudfunctions "google.golang.org/api/cloudfunctions/v1"
	"google.golang.org/api/option"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	"github.com/stackshy/cloudemu/v2"
	gcpprov "github.com/stackshy/cloudemu/v2/providers/gcp"
)

func gapicClient(t *testing.T, p *gcpprov.Provider) *functionsv2.FunctionClient {
	t.Helper()

	_, _, ts := serveFunctionsAndRun(t, p)

	c, err := functionsv2.NewFunctionRESTClient(context.Background(),
		option.WithEndpoint(ts.URL), option.WithoutAuthentication(), option.WithHTTPClient(ts.Client()))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = c.Close() })

	return c
}

// TestGen2AfterRestore creates a function, restores the provider into a new
// one and goes on there: the function is the same, a patch deploys the next
// revision of the same service, and the create can still be polled.
func TestGen2AfterRestore(t *testing.T) {
	const name = gapicParent + "/functions/kept"

	ctx := context.Background()
	src := cloudemu.NewGCP()
	c := gapicClient(t, src)

	op, err := c.CreateFunction(ctx, &v2pb.CreateFunctionRequest{
		Parent: gapicParent, FunctionId: "kept",
		Function: &v2pb.Function{BuildConfig: &v2pb.BuildConfig{Runtime: "go121", EntryPoint: "Hello"}},
	})
	if err != nil {
		t.Fatalf("CreateFunction: %v", err)
	}

	created, err := op.Wait(ctx)
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}

	c = gapicClient(t, restored(t, src))

	got, err := c.GetFunction(ctx, &v2pb.GetFunctionRequest{Name: name})
	if err != nil {
		t.Fatalf("GetFunction: %v", err)
	}

	if got.String() != created.String() {
		t.Errorf("after the restore\n%v, want\n%v", got, created)
	}

	upd, err := c.UpdateFunction(ctx, &v2pb.UpdateFunctionRequest{
		Function:   &v2pb.Function{Name: name, ServiceConfig: &v2pb.ServiceConfig{MaxInstanceCount: 5}},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"service_config.max_instance_count"}},
	})
	if err != nil {
		t.Fatalf("UpdateFunction: %v", err)
	}

	patched, err := upd.Wait(ctx)
	if err != nil {
		t.Fatalf("Wait for the update: %v", err)
	}

	if sc, old := patched.GetServiceConfig(), created.GetServiceConfig(); sc.GetMaxInstanceCount() != 5 || sc.GetUri() != old.GetUri() ||
		!strings.HasPrefix(sc.GetRevision(), "kept-00002-") {
		t.Errorf("patched serviceConfig = %v, was %v", sc, old)
	}

	// The client's longrunning GetOperation.
	resumed, err := c.CreateFunctionOperation(op.Name()).Wait(ctx)
	if err != nil {
		t.Fatalf("poll of the create after the restore: %v", err)
	}

	if resumed.String() != created.String() {
		t.Errorf("the create reports\n%v, want the function as it was created\n%v", resumed, created)
	}
}

// TestGen1VersionAfterRestore: versionId goes on from the saved one.
func TestGen1VersionAfterRestore(t *testing.T) {
	const name = runParent + "/functions/old"

	ctx := context.Background()
	src := cloudemu.NewGCP()
	_, _, ts := serveFunctionsAndRun(t, src)
	fns := v1Client(t, ts.URL).Projects.Locations.Functions

	if _, err := fns.Create(runParent, &cloudfunctions.CloudFunction{
		Name: name, Runtime: "go121", HttpsTrigger: &cloudfunctions.HttpsTrigger{},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	patch := &cloudfunctions.CloudFunction{Description: "again"}
	if _, err := fns.Patch(name, patch).UpdateMask("description").Context(ctx).Do(); err != nil {
		t.Fatalf("Patch: %v", err)
	}

	_, _, ts = serveFunctionsAndRun(t, restored(t, src))
	fns = v1Client(t, ts.URL).Projects.Locations.Functions

	if _, err := fns.Patch(name, patch).UpdateMask("description").Context(ctx).Do(); err != nil {
		t.Fatalf("Patch after the restore: %v", err)
	}

	got, err := fns.Get(name).Context(ctx).Do()
	if err != nil || got.VersionId != 3 || got.Description != "again" {
		t.Errorf("function = %+v, %v; want versionId 3", got, err)
	}
}
