package cloudfunctions_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
	gcpprov "github.com/stackshy/cloudemu/v2/providers/gcp"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	rundrv "github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
	sdrv "github.com/stackshy/cloudemu/v2/services/serverless/driver"
	cloudfunctions "google.golang.org/api/cloudfunctions/v1"
	cloudfunctions2 "google.golang.org/api/cloudfunctions/v2"
	"google.golang.org/api/option"
	run "google.golang.org/api/run/v2"
)

func serveFunctionsAndRun(t *testing.T, cloud *gcpprov.Provider) (*cloudfunctions2.Service, *run.Service, *httptest.Server) {
	t.Helper()

	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{
		CloudFunctions: cloud.CloudFunctions,
		CloudRun:       cloud.CloudRun,
		Operations:     cloud.Operations,
		ResourceIAM:    cloud.ResourceIAM,
	}))
	t.Cleanup(ts.Close)

	opts := []option.ClientOption{option.WithEndpoint(ts.URL), option.WithoutAuthentication()}

	fns, err := cloudfunctions2.NewService(context.Background(), opts...)
	if err != nil {
		t.Fatalf("functions client: %v", err)
	}

	runs, err := run.NewService(context.Background(), opts...)
	if err != nil {
		t.Fatalf("run client: %v", err)
	}

	return fns, runs, ts
}

func userService(image string) *run.GoogleCloudRunV2Service {
	return &run.GoogleCloudRunV2Service{
		Template: &run.GoogleCloudRunV2RevisionTemplate{
			Containers: []*run.GoogleCloudRunV2Container{{Image: image}},
		},
	}
}

func TestSDKGen2LeavesOtherOwnersServiceAlone(t *testing.T) {
	fns, runs, _ := newFunctionsAndRun(t)
	ctx := context.Background()
	name := runParent + "/functions/api"
	service := runParent + "/services/api"

	if _, err := fns.Projects.Locations.Functions.Create(runParent, gen2Body()).FunctionId("api").Context(ctx).Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	if _, err := runs.Projects.Locations.Services.Delete(service).Context(ctx).Do(); err != nil {
		t.Fatalf("delete service: %v", err)
	}

	if _, err := runs.Projects.Locations.Services.Create(runParent, userService("gcr.io/demo/mine")).
		ServiceId("api").Context(ctx).Do(); err != nil {
		t.Fatalf("create own service: %v", err)
	}

	patch := &cloudfunctions2.Function{ServiceConfig: &cloudfunctions2.ServiceConfig{AvailableMemory: "1Gi"}}
	_, err := fns.Projects.Locations.Functions.Patch(name, patch).
		UpdateMask("service_config.available_memory").Context(ctx).Do()
	wantAPIError(t, err, http.StatusConflict)

	if _, err := fns.Projects.Locations.Functions.Delete(name).Context(ctx).Do(); err != nil {
		t.Fatalf("delete function: %v", err)
	}

	svc, err := runs.Projects.Locations.Services.Get(service).Context(ctx).Do()
	if err != nil || svc.Template.Containers[0].Image != "gcr.io/demo/mine" || len(svc.Annotations) != 0 {
		t.Fatalf("user's service = %+v, %v", svc, err)
	}
}

func TestSDKGen2SurvivesRestartAndAdoptsService(t *testing.T) {
	ctx := context.Background()
	src := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	fns, _, ts := serveFunctionsAndRun(t, src)
	name := runParent + "/functions/kept"

	if _, err := fns.Projects.Locations.Functions.Create(runParent, gen2Body()).FunctionId("kept").Context(ctx).Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	v1 := v1Client(t, ts.URL)
	if _, err := v1.Projects.Locations.Functions.Create(runParent, &cloudfunctions.CloudFunction{
		SourceRepository: gen1Source(),
		Name:             runParent + "/functions/old", Runtime: "python312", HttpsTrigger: &cloudfunctions.HttpsTrigger{},
		Description: "kept too",
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("Create v1: %v", err)
	}

	dst := restored(t, src)

	fns, _, ts = serveFunctionsAndRun(t, dst)

	got, err := fns.Projects.Locations.Functions.Get(name).Context(ctx).Do()
	if err != nil || got.ServiceConfig.Service != runParent+"/services/kept" {
		t.Fatalf("gen2 after restart = %+v, %v", got, err)
	}

	old, err := v1Client(t, ts.URL).Projects.Locations.Functions.Get(runParent + "/functions/old").Context(ctx).Do()
	if err != nil || old.Description != "kept too" {
		t.Fatalf("gen1 after restart = %+v, %v", old, err)
	}

	// A function lost while its service remained is redeployed onto it.
	dst.CloudFunctions.SetRun(nil)

	if _, err := dst.CloudFunctions.DeleteGen2Function(ctx, name); err != nil {
		t.Fatalf("drop function: %v", err)
	}

	dst.CloudFunctions.SetRun(dst.CloudRun.Mock)

	body := gen2Body()
	body.ServiceConfig = &cloudfunctions2.ServiceConfig{EnvironmentVariables: map[string]string{"NEW": "1"}}

	if _, err := fns.Projects.Locations.Functions.Create(runParent, body).FunctionId("kept").Context(ctx).Do(); err != nil {
		t.Fatalf("redeploy: %v", err)
	}

	svc, err := dst.CloudRun.GetService(ctx, "kept")
	if err != nil || len(svc.Containers[0].Env) != 1 || svc.Containers[0].Env[0].Name != "NEW" {
		t.Fatalf("adopted service = %+v, %v", svc, err)
	}
}

func v1Client(t *testing.T, url string) *cloudfunctions.Service {
	t.Helper()

	v1, err := cloudfunctions.NewService(context.Background(), option.WithEndpoint(url), option.WithoutAuthentication())
	if err != nil {
		t.Fatalf("v1 client: %v", err)
	}

	return v1
}

func TestSDKV1ListFirstGenOnly(t *testing.T) {
	fns, _, ts := newFunctionsAndRun(t)
	ctx := context.Background()
	v1 := v1Client(t, ts.URL)
	west := "projects/demo/locations/europe-west1"

	if _, err := fns.Projects.Locations.Functions.Create(runParent, gen2Body()).FunctionId("second").Context(ctx).Do(); err != nil {
		t.Fatalf("Create gen2: %v", err)
	}

	for parent, id := range map[string]string{runParent: "here", west: "there"} {
		if _, err := v1.Projects.Locations.Functions.Create(parent, &cloudfunctions.CloudFunction{
			SourceRepository: gen1Source(),
			Name:             parent + "/functions/" + id, Runtime: "python312", HttpsTrigger: &cloudfunctions.HttpsTrigger{},
		}).Context(ctx).Do(); err != nil {
			t.Fatalf("Create %s: %v", id, err)
		}
	}

	all, err := v1.Projects.Locations.Functions.List("projects/demo/locations/-").Context(ctx).Do()
	if err != nil || len(all.Functions) != 2 || all.Functions[0].Name != runParent+"/functions/here" ||
		all.Functions[1].Name != west+"/functions/there" {
		t.Fatalf("list across locations = %+v, %v", all, err)
	}

	one, err := v1.Projects.Locations.Functions.List(west).Context(ctx).Do()
	if err != nil || len(one.Functions) != 1 {
		t.Fatalf("list of one location = %+v, %v", one, err)
	}

	query := url.Values{"filter": {`name="` + west + `/functions/there"`}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		ts.URL+"/v1/projects/demo/locations/-/functions?"+query.Encode(), http.NoBody)
	if err != nil {
		t.Fatal(err)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("filtered list: %v", err)
	}

	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "/functions/there") || strings.Contains(string(body), "/functions/here") {
		t.Fatalf("filtered list = %d %s", resp.StatusCode, body)
	}

	locs, err := v1.Projects.Locations.List("projects/demo").Context(ctx).Do()
	if err != nil || len(locs.Locations) == 0 || !strings.HasPrefix(locs.Locations[0].Name, "projects/demo/locations/") {
		t.Fatalf("locations = %+v, %v", locs, err)
	}
}

func TestSDKGen2RunSideEffects(t *testing.T) {
	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	fns, runs, ts := serveFunctionsAndRun(t, cloud)
	ctx := context.Background()
	long := "f" + strings.Repeat("a", 62)

	if _, err := fns.Projects.Locations.Functions.Create(runParent, gen2Body()).FunctionId(long).Context(ctx).Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	_, err := fns.Projects.Locations.Functions.Create(runParent, gen2Body()).FunctionId(long + "a").Context(ctx).Do()
	wantAPIError(t, err, http.StatusBadRequest)

	service := runParent + "/services/" + long
	if _, err := runs.Projects.Locations.Services.Patch(service, userService("gcr.io/demo/new")).Context(ctx).Do(); err != nil {
		t.Fatalf("maskless patch: %v", err)
	}

	svc, err := runs.Projects.Locations.Services.Get(service).Context(ctx).Do()
	if err != nil || svc.Annotations["cloudfunctions.googleapis.com/function-id"] != long {
		t.Fatalf("annotations after patch = %+v, %v", svc.Annotations, err)
	}

	binding := &run.GoogleIamV1SetIamPolicyRequest{Policy: &run.GoogleIamV1Policy{
		Bindings: []*run.GoogleIamV1Binding{{Role: "roles/run.invoker", Members: []string{"allUsers"}}},
	}}
	if _, err := runs.Projects.Locations.Services.SetIamPolicy(service, binding).Context(ctx).Do(); err != nil {
		t.Fatalf("set policy: %v", err)
	}

	var seen *sdrv.HTTPRequest

	cloud.CloudFunctions.RegisterHandler(long, func(ctx context.Context, body []byte) ([]byte, error) {
		seen, _ = sdrv.HTTPRequestFrom(ctx)

		return body, nil
	})

	req, err := http.NewRequestWithContext(ctx, http.MethodPut, ts.URL+"/items/7?q=a", strings.NewReader("body"))
	if err != nil {
		t.Fatal(err)
	}

	req.Host = strings.TrimPrefix(svc.Uri, "https://")
	req.Header.Set("X-Trace", "abc")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("invoke: %v", err)
	}

	defer resp.Body.Close()

	out, _ := io.ReadAll(resp.Body)
	if string(out) != "body" || seen == nil || seen.Method != http.MethodPut || seen.Path != "/items/7" ||
		seen.RawQuery != "q=a" || http.Header(seen.Headers).Get("X-Trace") != "abc" {
		t.Fatalf("invoke = %d %q, request %+v", resp.StatusCode, out, seen)
	}

	name := runParent + "/functions/" + long
	if _, err := fns.Projects.Locations.Functions.Delete(name).Context(ctx).Do(); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	if _, err := fns.Projects.Locations.Functions.Create(runParent, gen2Body()).FunctionId(long).Context(ctx).Do(); err != nil {
		t.Fatalf("recreate: %v", err)
	}

	policy, err := runs.Projects.Locations.Services.GetIamPolicy(service).Context(ctx).Do()
	if err != nil || len(policy.Bindings) != 0 {
		t.Fatalf("policy after recreate = %+v, %v", policy, err)
	}
}

// TestSDKGen2ServiceNameTakenInAnotherRegion checks that a service of another
// region does not stop a function of its name, and is left alone.
func TestSDKGen2ServiceNameTakenInAnotherRegion(t *testing.T) {
	fns, runs, _ := newFunctionsAndRun(t)
	ctx := context.Background()
	west := "projects/demo/locations/europe-west1"
	name := runParent + "/functions/shared"

	if _, err := runs.Projects.Locations.Services.Create(west, userService("gcr.io/demo/w")).
		ServiceId("shared").Context(ctx).Do(); err != nil {
		t.Fatalf("create service elsewhere: %v", err)
	}

	if _, err := fns.Projects.Locations.Functions.Create(runParent, gen2Body()).FunctionId("shared").Context(ctx).Do(); err != nil {
		t.Fatalf("create: %v", err)
	}

	patch := &cloudfunctions2.Function{ServiceConfig: &cloudfunctions2.ServiceConfig{AvailableMemory: "1Gi"}}
	if _, err := fns.Projects.Locations.Functions.Patch(name, patch).
		UpdateMask("serviceConfig.availableMemory").Context(ctx).Do(); err != nil {
		t.Fatalf("patch: %v", err)
	}

	fn, err := fns.Projects.Locations.Functions.Get(name).Context(ctx).Do()
	if err != nil || fn.ServiceConfig.Service == runParent+"/services/shared" {
		t.Fatalf("get = %+v, %v", fn, err)
	}

	own, err := runs.Projects.Locations.Services.Get(fn.ServiceConfig.Service).Context(ctx).Do()
	if err != nil || own.Uri != fn.ServiceConfig.Uri || own.Generation != 2 ||
		own.Template.Containers[0].Resources.Limits["memory"] != "1Gi" {
		t.Fatalf("service of the function = %+v, %v", own, err)
	}

	if _, err := fns.Projects.Locations.Functions.Delete(name).Context(ctx).Do(); err != nil {
		t.Fatalf("delete: %v", err)
	}

	_, err = runs.Projects.Locations.Services.Get(fn.ServiceConfig.Service).Context(ctx).Do()
	wantAPIError(t, err, http.StatusNotFound)

	svc, err := runs.Projects.Locations.Services.Get(west + "/services/shared").Context(ctx).Do()
	if err != nil || svc.Template.Containers[0].Image != "gcr.io/demo/w" {
		t.Fatalf("other region's service = %+v, %v", svc, err)
	}
}

// competingRunCreate claims the plain service name after the function looked
// it up but before its create. This reproduces two regional deploys racing.
type competingRunCreate struct {
	rundrv.CloudRun
	location string
}

func (r competingRunCreate) CreateService(ctx context.Context, cfg rundrv.ServiceConfig) (*rundrv.Service, error) {
	if cfg.Name == "shared" {
		other := cfg
		other.Location = r.location
		other.Annotations = nil

		if _, err := r.CloudRun.CreateService(ctx, other); err != nil {
			return nil, err
		}
	}

	return r.CloudRun.CreateService(ctx, cfg)
}

func TestSDKGen2ServiceClaimDuringCreate(t *testing.T) {
	for _, location := range []string{"europe-west1", "us-central1"} {
		t.Run(location, func(t *testing.T) {
			cloud := cloudemu.NewGCP(config.WithGCPProjects("demo"))
			cloud.CloudFunctions.SetRun(competingRunCreate{CloudRun: cloud.CloudRun, location: location})
			ts := httptest.NewServer(gcpserver.NewFromProvider(cloud))
			t.Cleanup(ts.Close)

			client, err := cloudfunctions2.NewService(t.Context(), option.WithEndpoint(ts.URL), option.WithoutAuthentication())
			if err != nil {
				t.Fatal(err)
			}

			fns := client.Projects.Locations.Functions
			_, err = fns.Create(runParent, gen2Body()).FunctionId("shared").Do()
			if location == "us-central1" {
				wantAPIError(t, err, http.StatusConflict)
			} else {
				if err != nil {
					t.Fatalf("create after another region claimed the service name: %v", err)
				}

				got, err := fns.Get(runParent + "/functions/shared").Do()
				if err != nil || !strings.HasPrefix(got.ServiceConfig.Service, runParent+"/services/shared-") {
					t.Fatalf("get = %+v, %v", got, err)
				}
			}

			svc, err := cloud.CloudRun.GetService(t.Context(), "shared")
			if err != nil || svc.Location != location || len(svc.Annotations) != 0 {
				t.Fatalf("competing service = %+v, %v", svc, err)
			}
		})
	}
}

// restored returns a new provider with the state of src.
func restored(t *testing.T, src *gcpprov.Provider) *gcpprov.Provider {
	t.Helper()

	dst := cloudemu.NewGCP(config.WithGCPProjects("demo"))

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
