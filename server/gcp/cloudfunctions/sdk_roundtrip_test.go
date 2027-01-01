package cloudfunctions_test

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/api/cloudfunctions/v1"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

func newGCPSDKService(t *testing.T) *cloudfunctions.Service {
	t.Helper()

	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	srv := gcpserver.New(gcpserver.Drivers{CloudFunctions: cloud.CloudFunctions, ResourceIAM: cloud.ResourceIAM})

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	svc, err := cloudfunctions.NewService(context.Background(),
		option.WithEndpoint(ts.URL),
		option.WithoutAuthentication(),
	)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	return svc
}

func TestSDKCloudFunctionsCreateGetListDelete(t *testing.T) {
	svc := newGCPSDKService(t)
	ctx := context.Background()

	parent := "projects/demo/locations/us-central1"

	op, err := svc.Projects.Locations.Functions.Create(parent, &cloudfunctions.CloudFunction{
		SourceRepository:  gen1Source(),
		Name:              parent + "/functions/hello",
		Runtime:           "python312",
		EntryPoint:        "Hello",
		AvailableMemoryMb: 128,
		Timeout:           "60s",
		HttpsTrigger:      &cloudfunctions.HttpsTrigger{},
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	if !op.Done {
		t.Fatal("Create operation not done")
	}

	got, err := svc.Projects.Locations.Functions.Get(parent + "/functions/hello").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.Runtime != "python312" {
		t.Fatalf("Runtime = %q, want python312", got.Runtime)
	}

	if got.EntryPoint != "Hello" {
		t.Fatalf("EntryPoint = %q, want Hello", got.EntryPoint)
	}

	if got.AvailableMemoryMb != 128 {
		t.Fatalf("AvailableMemoryMb = %d, want 128", got.AvailableMemoryMb)
	}

	if !strings.HasSuffix(got.Name, "/functions/hello") {
		t.Fatalf("Name = %q, want suffix /functions/hello", got.Name)
	}

	// The HTTPS trigger URL must be advertised (clients invoke via it).
	if got.HttpsTrigger == nil || got.HttpsTrigger.Url == "" {
		t.Fatalf("httpsTrigger.url missing: %+v", got.HttpsTrigger)
	}

	// generateUploadUrl (first step of a source deploy) must return a URL.
	up, err := svc.Projects.Locations.Functions.GenerateUploadUrl(parent,
		&cloudfunctions.GenerateUploadUrlRequest{}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("GenerateUploadUrl: %v", err)
	}

	if up.UploadUrl == "" {
		t.Fatal("GenerateUploadUrl returned no uploadUrl")
	}

	listResp, err := svc.Projects.Locations.Functions.List(parent).Context(ctx).Do()
	if err != nil {
		t.Fatalf("List: %v", err)
	}

	if len(listResp.Functions) != 1 {
		t.Fatalf("listed %d functions, want 1", len(listResp.Functions))
	}

	delOp, err := svc.Projects.Locations.Functions.Delete(parent + "/functions/hello").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Delete: %v", err)
	}

	if !delOp.Done {
		t.Fatal("Delete operation not done")
	}

	if _, err := svc.Projects.Locations.Functions.Get(parent + "/functions/hello").
		Context(ctx).Do(); err == nil {
		t.Fatal("post-delete Get returned nil error, want NotFound")
	}
}

// TestSDKCloudFunctionsCreateDefaults verifies that a create which omits
// availableMemoryMb and timeout reads back the values real gen1 Cloud Functions
// assigns by default (256MB, 60s) rather than a missing field, which would show
// up as drift on a Terraform refresh.
func TestSDKCloudFunctionsCreateDefaults(t *testing.T) {
	svc := newGCPSDKService(t)
	ctx := context.Background()

	parent := "projects/demo/locations/us-central1"

	op, err := svc.Projects.Locations.Functions.Create(parent, &cloudfunctions.CloudFunction{
		SourceRepository: gen1Source(),
		Name:             parent + "/functions/defaults",
		Runtime:          "python312",
		EntryPoint:       "Hello",
		HttpsTrigger:     &cloudfunctions.HttpsTrigger{},
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	if !op.Done {
		t.Fatal("Create operation not done")
	}

	got, err := svc.Projects.Locations.Functions.Get(parent + "/functions/defaults").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.AvailableMemoryMb != 256 {
		t.Fatalf("AvailableMemoryMb = %d, want default 256", got.AvailableMemoryMb)
	}

	if got.Timeout != "60s" {
		t.Fatalf("Timeout = %q, want default 60s", got.Timeout)
	}

	if got.Status != "ACTIVE" {
		t.Fatalf("Status = %q, want ACTIVE", got.Status)
	}
}

func TestSDKCloudFunctionsCall(t *testing.T) {
	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	srv := gcpserver.New(gcpserver.Drivers{CloudFunctions: cloud.CloudFunctions, ResourceIAM: cloud.ResourceIAM})

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	svc, err := cloudfunctions.NewService(context.Background(),
		option.WithEndpoint(ts.URL),
		option.WithoutAuthentication(),
	)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	parent := "projects/demo/locations/us-central1"

	if _, err := svc.Projects.Locations.Functions.Create(parent, &cloudfunctions.CloudFunction{
		SourceRepository: gen1Source(),
		Name:             parent + "/functions/echo",
		Runtime:          "python312",
		HttpsTrigger:     &cloudfunctions.HttpsTrigger{},
	}).Context(context.Background()).Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	cloud.CloudFunctions.RegisterHandler("echo", func(_ context.Context, payload []byte) ([]byte, error) {
		return []byte("got:" + string(payload)), nil
	})

	resp, err := svc.Projects.Locations.Functions.Call(
		parent+"/functions/echo",
		&cloudfunctions.CallFunctionRequest{Data: "hello"},
	).Context(context.Background()).Do()
	if err != nil {
		t.Fatalf("Call: %v", err)
	}

	if resp.Result != "got:hello" {
		t.Fatalf("Result = %q, want got:hello", resp.Result)
	}

	if resp.Error != "" {
		t.Fatalf("Error = %q, want empty", resp.Error)
	}
}
