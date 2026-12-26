package cloudfunctions_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	cloudfunctions "google.golang.org/api/cloudfunctions/v1"
	cloudfunctions2 "google.golang.org/api/cloudfunctions/v2"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
	run "google.golang.org/api/run/v2"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

const runParent = "projects/demo/locations/us-central1"

func newFunctionsAndRun(t *testing.T) (*cloudfunctions2.Service, *run.Service, *httptest.Server) {
	t.Helper()

	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{
		CloudFunctions: cloud.CloudFunctions,
		CloudRun:       cloud.CloudRun,
		Operations:     cloud.Operations,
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

func gen2Body() *cloudfunctions2.Function {
	return &cloudfunctions2.Function{
		BuildConfig: &cloudfunctions2.BuildConfig{Runtime: "nodejs22", EntryPoint: "hello"},
	}
}

func wantAPIError(t *testing.T, err error, code int) {
	t.Helper()

	var apiErr *googleapi.Error
	if !errors.As(err, &apiErr) || apiErr.Code != code {
		t.Fatalf("err = %v, want HTTP %d", err, code)
	}
}

// TestSDKGen2FunctionDeploysCloudRunService checks that serviceConfig.service
// names a service the Cloud Run API serves, through the whole lifecycle.
func TestSDKGen2FunctionDeploysCloudRunService(t *testing.T) {
	fns, runs, ts := newFunctionsAndRun(t)
	ctx := context.Background()
	name := runParent + "/functions/My_Fn"

	body := gen2Body()
	body.ServiceConfig = &cloudfunctions2.ServiceConfig{
		EnvironmentVariables: map[string]string{"A": "1"},
		SecretEnvironmentVariables: []*cloudfunctions2.SecretEnvVar{
			{Key: "S", ProjectId: "demo", Secret: "tok", Version: "latest"},
		},
	}

	if _, err := fns.Projects.Locations.Functions.Create(runParent, body).FunctionId("My_Fn").Context(ctx).Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	got, err := fns.Projects.Locations.Functions.Get(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	sc := got.ServiceConfig
	if sc.Service != runParent+"/services/my-fn" || len(sc.SecretEnvironmentVariables) != 1 {
		t.Fatalf("serviceConfig = %+v", sc)
	}

	svc, err := runs.Projects.Locations.Services.Get(sc.Service).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Cloud Run service of the function: %v", err)
	}

	env := svc.Template.Containers[0].Env
	if svc.Uri != sc.Uri || !strings.HasSuffix(svc.LatestReadyRevision, sc.Revision) || len(env) != 2 {
		t.Fatalf("service = uri %q revision %q env %+v, function %+v", svc.Uri, svc.LatestReadyRevision, env, sc)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL, strings.NewReader("ping"))
	if err != nil {
		t.Fatal(err)
	}

	req.Host = strings.TrimPrefix(svc.Uri, "https://")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("invoke: %v", err)
	}

	defer resp.Body.Close()

	if out, _ := io.ReadAll(resp.Body); resp.StatusCode != http.StatusOK || string(out) != "ping" {
		t.Fatalf("invoke = %d %q", resp.StatusCode, out)
	}

	patch := &cloudfunctions2.Function{ServiceConfig: &cloudfunctions2.ServiceConfig{AvailableMemory: "2Gi"}}
	if _, err := fns.Projects.Locations.Functions.Patch(name, patch).
		UpdateMask("service_config.available_memory").Context(ctx).Do(); err != nil {
		t.Fatalf("Patch: %v", err)
	}

	patched, err := fns.Projects.Locations.Functions.Get(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get after patch: %v", err)
	}

	if patched.ServiceConfig.AvailableCpu != "1" || patched.ServiceConfig.Uri != sc.Uri ||
		patched.ServiceConfig.Revision == sc.Revision {
		t.Fatalf("after patch serviceConfig = %+v", patched.ServiceConfig)
	}

	if _, err := fns.Projects.Locations.Functions.Delete(name).Context(ctx).Do(); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	_, err = runs.Projects.Locations.Services.Get(sc.Service).Context(ctx).Do()
	wantAPIError(t, err, http.StatusNotFound)
}

func TestSDKGen2ServiceNameTaken(t *testing.T) {
	fns, runs, _ := newFunctionsAndRun(t)
	ctx := context.Background()

	_, err := runs.Projects.Locations.Services.Create(runParent, &run.GoogleCloudRunV2Service{
		Template: &run.GoogleCloudRunV2RevisionTemplate{
			Containers: []*run.GoogleCloudRunV2Container{{Image: "gcr.io/demo/x"}},
		},
	}).ServiceId("taken").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Create service: %v", err)
	}

	_, err = fns.Projects.Locations.Functions.Create(runParent, gen2Body()).FunctionId("taken").Context(ctx).Do()
	wantAPIError(t, err, http.StatusConflict)

	_, err = fns.Projects.Locations.Functions.Get(runParent + "/functions/taken").Context(ctx).Do()
	wantAPIError(t, err, http.StatusNotFound)
}

func TestSDKDeployValidation(t *testing.T) {
	fns, _, ts := newFunctionsAndRun(t)
	ctx := context.Background()

	for name, body := range map[string]*cloudfunctions2.Function{
		"no-build":   {},
		"no-runtime": {BuildConfig: &cloudfunctions2.BuildConfig{EntryPoint: "x"}},
		"no-event-type": {
			BuildConfig:  &cloudfunctions2.BuildConfig{Runtime: "go126"},
			EventTrigger: &cloudfunctions2.EventTrigger{PubsubTopic: "projects/demo/topics/t"},
		},
	} {
		_, err := fns.Projects.Locations.Functions.Create(runParent, body).FunctionId(name).Context(ctx).Do()
		wantAPIError(t, err, http.StatusBadRequest)
	}

	v1, err := cloudfunctions.NewService(ctx, option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatalf("v1 client: %v", err)
	}

	for _, body := range []*cloudfunctions.CloudFunction{
		{Name: runParent + "/functions/a", HttpsTrigger: &cloudfunctions.HttpsTrigger{}},
		{Name: runParent + "/functions/b", Runtime: "go121"},
		{Name: runParent + "/functions/c", Runtime: "go121", EventTrigger: &cloudfunctions.EventTrigger{}},
	} {
		_, err := v1.Projects.Locations.Functions.Create(runParent, body).Context(ctx).Do()
		wantAPIError(t, err, http.StatusBadRequest)
	}
}

func TestSDKGen2ListFilterAndRuntimes(t *testing.T) {
	fns, _, ts := newFunctionsAndRun(t)
	ctx := context.Background()

	for id, team := range map[string]string{"one": "red", "two": "blue"} {
		body := gen2Body()
		body.Labels = map[string]string{"team": team}

		if _, err := fns.Projects.Locations.Functions.Create(runParent, body).FunctionId(id).Context(ctx).Do(); err != nil {
			t.Fatalf("Create %s: %v", id, err)
		}
	}

	list, err := fns.Projects.Locations.Functions.List(runParent).Filter(`labels.team="blue"`).Context(ctx).Do()
	if err != nil || len(list.Functions) != 1 || !strings.HasSuffix(list.Functions[0].Name, "/two") {
		t.Fatalf("filtered list = %+v, %v", list, err)
	}

	all, err := fns.Projects.Locations.Functions.List("projects/demo/locations/-").Context(ctx).Do()
	if err != nil || len(all.Functions) != 2 {
		t.Fatalf("list across locations = %+v, %v", all, err)
	}

	_, err = fns.Projects.Locations.Functions.List(runParent).Filter(`name=`).Context(ctx).Do()
	wantAPIError(t, err, http.StatusBadRequest)

	rts, err := fns.Projects.Locations.Runtimes.List(runParent).
		Filter(`name="nodejs22" AND environment="GEN_2"`).Context(ctx).Do()
	if err != nil || len(rts.Runtimes) != 1 || rts.Runtimes[0].DisplayName != "Node.js 22" {
		t.Fatalf("runtimes = %+v, %v", rts, err)
	}

	for _, path := range []string{
		"/v2beta/" + runParent + "/functions/one",
		"/v2alpha/" + runParent + "/runtimes",
		"/v1beta/" + runParent + "/functions",
		"/v1beta2/" + runParent + "/functions",
	} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+path, http.NoBody)
		if err != nil {
			t.Fatal(err)
		}

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}

		resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s = %d", path, resp.StatusCode)
		}
	}
}
