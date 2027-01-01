package cloudfunctions_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	cloudfunctions2 "google.golang.org/api/cloudfunctions/v2"
	"google.golang.org/api/option"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	gcpprovider "github.com/stackshy/cloudemu/v2/providers/gcp"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestUploadURLAfterRestore generates upload URLs, restores the provider into
// a fresh one and goes on there: both the source uploaded before and the one
// uploaded after the restore are deployed.
func TestUploadURLAfterRestore(t *testing.T) {
	const parent = "projects/p1/locations/us-central1"

	ctx := context.Background()
	eng := newRecordingEngine()
	src, dst := cloudemu.NewGCP(config.WithGCPProjects("p1")), cloudemu.NewGCP(config.WithGCPProjects("p1"), config.WithFunctionEngine(eng))

	serve := func(p *gcpprovider.Provider) (*httptest.Server, *cloudfunctions2.Service) {
		ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{CloudFunctions: p.CloudFunctions}))
		t.Cleanup(ts.Close)

		c, err := cloudfunctions2.NewService(ctx, option.WithEndpoint(ts.URL), option.WithoutAuthentication())
		if err != nil {
			t.Fatal(err)
		}

		return ts, c
	}

	before, c := serve(src)
	after, restored := serve(dst)
	urls := map[string]*cloudfunctions2.GenerateUploadUrlResponse{}

	for _, name := range []string{"uploaded-before", "uploaded-after"} {
		out, err := c.Projects.Locations.Functions.GenerateUploadUrl(parent, &cloudfunctions2.GenerateUploadUrlRequest{}).Do()
		if err != nil {
			t.Fatalf("GenerateUploadUrl: %v", err)
		}

		urls[name] = out
	}

	if code := put(t, urls["uploaded-before"].UploadUrl, []byte("zip before")); code != http.StatusOK {
		t.Fatalf("PUT before the restore = %d", code)
	}

	if err := snapshottest.Copy(ctx, src, dst); err != nil {
		t.Fatal(err)
	}

	// The restored server listens on another port than the URL names.
	moved := after.URL + urls["uploaded-after"].UploadUrl[len(before.URL):]
	if code := put(t, moved, []byte("zip after")); code != http.StatusOK {
		t.Fatalf("PUT after the restore = %d", code)
	}

	for name, want := range map[string]string{"uploaded-before": "zip before", "uploaded-after": "zip after"} {
		if _, err := restored.Projects.Locations.Functions.Create(parent, &cloudfunctions2.Function{
			BuildConfig: &cloudfunctions2.BuildConfig{
				Runtime: "nodejs22", EntryPoint: "handler",
				Source: &cloudfunctions2.Source{StorageSource: urls[name].StorageSource},
			},
		}).FunctionId(name).Do(); err != nil {
			t.Fatalf("Create %s: %v", name, err)
		}

		if got := string(eng.deployed[parent+"/functions/"+name]); got != want {
			t.Errorf("%s runs %q, want %q", name, got, want)
		}
	}
}
