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
		BuildConfig: &cloudfunctions2.BuildConfig{Runtime: "nodejs22", EntryPoint: "hello", Source: gen2Source()},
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
		"no-runtime": {BuildConfig: &cloudfunctions2.BuildConfig{EntryPoint: "x", Source: gen2Source()}},
		"no-event-type": {
			BuildConfig:  &cloudfunctions2.BuildConfig{Runtime: "go126", Source: gen2Source()},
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
		{Name: runParent + "/functions/b", Runtime: "python312"},
		{Name: runParent + "/functions/c", Runtime: "python312", EventTrigger: &cloudfunctions.EventTrigger{}},
	} {
		body.SourceRepository = gen1Source()

		_, err := v1.Projects.Locations.Functions.Create(runParent, body).Context(ctx).Do()
		wantAPIError(t, err, http.StatusBadRequest)
	}
}

func TestSDKEventTriggerValidation(t *testing.T) {
	fns, _, ts := newFunctionsAndRun(t)
	v1 := v1Client(t, ts.URL)
	ctx := context.Background()

	v1Bad := map[string]*cloudfunctions.EventTrigger{
		"bogus":                {EventType: "bogus", Resource: "zzz"},
		"pubsub-bucket":        {EventType: "google.pubsub.topic.publish", Resource: "projects/_/buckets/b"},
		"storage-topic":        {EventType: "google.storage.object.finalize", Resource: "projects/demo/topics/t"},
		"storage-bare":         {EventType: "google.storage.object.finalize", Resource: "my-bucket"},
		"firestore-short":      {EventType: "providers/cloud.firestore/eventTypes/document.create", Resource: "docs/1"},
		"remoteconfig-topic":   {EventType: "google.firebase.remoteconfig.update", Resource: "projects/demo/topics/t"},
		"unknown-bad-resource": {EventType: "google.custom.thing.updated", Resource: "zzz"},
	}

	for name, et := range v1Bad {
		t.Run("v1/reject/"+name, func(t *testing.T) {
			_, err := v1.Projects.Locations.Functions.Create(runParent, &cloudfunctions.CloudFunction{
				SourceRepository: gen1Source(),
				Name:             runParent + "/functions/v1bad-" + name, Runtime: "nodejs22", EventTrigger: et,
			}).Context(ctx).Do()
			wantAPIError(t, err, http.StatusBadRequest)
		})
	}

	v1Good := map[string]*cloudfunctions.EventTrigger{
		"pubsub":               {EventType: "google.pubsub.topic.publish", Resource: "projects/demo/topics/t"},
		"pubsub-legacy":        {EventType: "providers/cloud.pubsub/eventTypes/topic.publish", Resource: "projects/demo/topics/t"},
		"storage":              {EventType: "google.storage.object.finalize", Resource: "projects/_/buckets/my-bucket"},
		"storage-project":      {EventType: "google.storage.object.delete", Resource: "projects/demo/buckets/my-bucket"},
		"storage-legacy":       {EventType: "providers/cloud.storage/eventTypes/object.change", Resource: "projects/_/buckets/my-bucket"},
		"remoteconfig":         {EventType: "google.firebase.remoteconfig.update", Resource: "projects/demo"},
		"well-formed-provider": {EventType: "providers/custom.svc/eventTypes/item.created", Resource: "projects/demo/items/1"},
		"well-formed-google":   {EventType: "google.custom.thing.updated", Resource: "projects/demo"},
	}

	for name, et := range v1Good {
		t.Run("v1/accept/"+name, func(t *testing.T) {
			if _, err := v1.Projects.Locations.Functions.Create(runParent, &cloudfunctions.CloudFunction{
				SourceRepository: gen1Source(),
				Name:             runParent + "/functions/v1ok-" + name, Runtime: "nodejs22", EventTrigger: et,
			}).Context(ctx).Do(); err != nil {
				t.Fatalf("Create %s: %v", name, err)
			}
		})
	}

	rcName := runParent + "/functions/v1ok-remoteconfig"
	t.Run("v1/patch/failure-policy-only", func(t *testing.T) {
		if _, err := v1.Projects.Locations.Functions.Patch(rcName, &cloudfunctions.CloudFunction{
			Name:         rcName,
			EventTrigger: &cloudfunctions.EventTrigger{FailurePolicy: &cloudfunctions.FailurePolicy{Retry: &cloudfunctions.Retry{}}},
		}).UpdateMask("eventTrigger.failurePolicy").Context(ctx).Do(); err != nil {
			t.Fatalf("Patch failurePolicy: %v", err)
		}

		got, err := v1.Projects.Locations.Functions.Get(rcName).Context(ctx).Do()
		if err != nil {
			t.Fatalf("Get after failurePolicy patch: %v", err)
		}

		if got.EventTrigger == nil ||
			got.EventTrigger.EventType != "google.firebase.remoteconfig.update" ||
			got.EventTrigger.Resource != "projects/demo" ||
			got.EventTrigger.FailurePolicy == nil ||
			got.EventTrigger.FailurePolicy.Retry == nil {
			t.Fatalf("eventTrigger after failurePolicy patch = %+v", got.EventTrigger)
		}
	})

	t.Run("v1/patch/https-function-keeps-trigger", func(t *testing.T) {
		name := runParent + "/functions/v1ok-https"
		if _, err := v1.Projects.Locations.Functions.Create(runParent, &cloudfunctions.CloudFunction{
			SourceRepository: gen1Source(),
			Name:             name, Runtime: "nodejs22", HttpsTrigger: &cloudfunctions.HttpsTrigger{},
		}).Context(ctx).Do(); err != nil {
			t.Fatalf("Create HTTPS function: %v", err)
		}

		patch := func(mask string, et *cloudfunctions.EventTrigger) error {
			_, err := v1.Projects.Locations.Functions.Patch(name, &cloudfunctions.CloudFunction{
				Name: name, EventTrigger: et,
			}).UpdateMask(mask).Context(ctx).Do()

			return err
		}

		retry := &cloudfunctions.FailurePolicy{Retry: &cloudfunctions.Retry{}}
		wantAPIError(t, patch("eventTrigger.failurePolicy", &cloudfunctions.EventTrigger{FailurePolicy: retry}),
			http.StatusBadRequest)
		wantAPIError(t, patch("eventTrigger.service", &cloudfunctions.EventTrigger{Service: "storage.googleapis.com"}),
			http.StatusBadRequest)

		for _, mask := range []string{"eventTrigger.failurePolicy", "eventTrigger.service"} {
			if err := patch(mask, nil); err != nil {
				t.Fatalf("clearing %s of an HTTPS function: %v", mask, err)
			}
		}

		got, err := v1.Projects.Locations.Functions.Get(name).Context(ctx).Do()
		if err != nil {
			t.Fatalf("Get: %v", err)
		}

		if got.HttpsTrigger == nil || got.EventTrigger != nil {
			t.Fatalf("httpsTrigger = %+v, eventTrigger = %+v; want only httpsTrigger", got.HttpsTrigger, got.EventTrigger)
		}
	})

	t.Run("v1/patch/full-remoteconfig", func(t *testing.T) {
		if _, err := v1.Projects.Locations.Functions.Patch(rcName, &cloudfunctions.CloudFunction{
			Name:         rcName,
			EventTrigger: &cloudfunctions.EventTrigger{EventType: "google.firebase.remoteconfig.update", Resource: "projects/demo"},
		}).UpdateMask("eventTrigger").Context(ctx).Do(); err != nil {
			t.Fatalf("Patch full remoteconfig eventTrigger: %v", err)
		}
	})

	t.Run("v1/patch/unmasked-trigger-ignored", func(t *testing.T) {
		if _, err := v1.Projects.Locations.Functions.Patch(rcName, &cloudfunctions.CloudFunction{
			Name:         rcName,
			Description:  "updated",
			EventTrigger: &cloudfunctions.EventTrigger{EventType: "bogus", Resource: "zzz"},
		}).UpdateMask("description").Context(ctx).Do(); err != nil {
			t.Fatalf("Patch description ignoring unmasked eventTrigger: %v", err)
		}
	})

	t.Run("v1/patch/masked-bad-event-type", func(t *testing.T) {
		_, err := v1.Projects.Locations.Functions.Patch(rcName, &cloudfunctions.CloudFunction{
			Name:         rcName,
			EventTrigger: &cloudfunctions.EventTrigger{EventType: "bogus"},
		}).UpdateMask("eventTrigger.eventType").Context(ctx).Do()
		wantAPIError(t, err, http.StatusBadRequest)
	})

	t.Run("v1/patch/masked-bad-resource", func(t *testing.T) {
		_, err := v1.Projects.Locations.Functions.Patch(rcName, &cloudfunctions.CloudFunction{
			Name:         rcName,
			EventTrigger: &cloudfunctions.EventTrigger{Resource: "projects/demo/topics/t"},
		}).UpdateMask("eventTrigger.resource").Context(ctx).Do()
		wantAPIError(t, err, http.StatusBadRequest)
	})

	v2Bad := map[string]*cloudfunctions2.EventTrigger{
		"bogus-topic": {EventType: "bogus", PubsubTopic: "zz"},
		"bogus-type":  {EventType: "bogus"},
		"storage-with-topic": {
			EventType:   "google.cloud.storage.object.v1.finalized",
			PubsubTopic: "projects/demo/topics/t",
		},
		"pubsub-bad-topic": {
			EventType:   "google.cloud.pubsub.topic.v1.messagePublished",
			PubsubTopic: "zz",
		},
		"storage-no-filters": {EventType: "google.cloud.storage.object.v1.finalized"},
		"storage-empty-bucket": {
			EventType:    "google.cloud.storage.object.v1.finalized",
			EventFilters: []*cloudfunctions2.EventFilter{{Attribute: "bucket", Value: ""}},
		},
		"audit-no-service": {EventType: "google.cloud.audit.log.v1.written"},
	}

	for name, et := range v2Bad {
		t.Run("v2/reject/"+name, func(t *testing.T) {
			_, err := fns.Projects.Locations.Functions.Create(runParent, &cloudfunctions2.Function{
				BuildConfig:  &cloudfunctions2.BuildConfig{Runtime: "nodejs22", EntryPoint: "h", Source: gen2Source()},
				EventTrigger: et,
			}).FunctionId("v2bad-" + name).Context(ctx).Do()
			wantAPIError(t, err, http.StatusBadRequest)
		})
	}

	v2Good := map[string]*cloudfunctions2.EventTrigger{
		"pubsub": {
			EventType:   "google.cloud.pubsub.topic.v1.messagePublished",
			PubsubTopic: "projects/demo/topics/t",
		},
		"storage": {
			EventType:    "google.cloud.storage.object.v1.finalized",
			EventFilters: []*cloudfunctions2.EventFilter{{Attribute: "bucket", Value: "my-bucket"}},
		},
		"custom-dns": {EventType: "com.example.order.v1.created"},
	}

	for name, et := range v2Good {
		t.Run("v2/accept/"+name, func(t *testing.T) {
			if _, err := fns.Projects.Locations.Functions.Create(runParent, &cloudfunctions2.Function{
				BuildConfig:  &cloudfunctions2.BuildConfig{Runtime: "nodejs22", EntryPoint: "h", Source: gen2Source()},
				EventTrigger: et,
			}).FunctionId("v2ok-" + name).Context(ctx).Do(); err != nil {
				t.Fatalf("Create %s: %v", name, err)
			}
		})
	}
}

func TestSDKRuntimeValidation(t *testing.T) {
	fns, _, ts := newFunctionsAndRun(t)
	v1 := v1Client(t, ts.URL)
	ctx := context.Background()

	for _, rt := range []string{"cobol99", "nodejs10", "nodejs24"} {
		t.Run("v1/create/reject/"+rt, func(t *testing.T) {
			_, err := v1.Projects.Locations.Functions.Create(runParent, &cloudfunctions.CloudFunction{
				SourceRepository: gen1Source(),
				Name:             runParent + "/functions/bad-" + rt, Runtime: rt, HttpsTrigger: &cloudfunctions.HttpsTrigger{},
			}).Context(ctx).Do()
			wantAPIError(t, err, http.StatusBadRequest)
		})
	}

	v1Name := runParent + "/functions/ok-v1"
	if _, err := v1.Projects.Locations.Functions.Create(runParent, &cloudfunctions.CloudFunction{
		SourceRepository: gen1Source(),
		Name:             v1Name, Runtime: "nodejs22", HttpsTrigger: &cloudfunctions.HttpsTrigger{},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("Create v1 nodejs22: %v", err)
	}

	for _, rt := range []string{"cobol99", "nodejs10", "nodejs24"} {
		t.Run("v1/patch/reject/"+rt, func(t *testing.T) {
			_, err := v1.Projects.Locations.Functions.Patch(v1Name, &cloudfunctions.CloudFunction{
				Name: v1Name, Runtime: rt,
			}).UpdateMask("runtime").Context(ctx).Do()
			wantAPIError(t, err, http.StatusBadRequest)
		})
	}

	for _, rt := range []string{"cobol99", "nodejs10"} {
		t.Run("v2/create/reject/"+rt, func(t *testing.T) {
			_, err := fns.Projects.Locations.Functions.Create(runParent, &cloudfunctions2.Function{
				BuildConfig: &cloudfunctions2.BuildConfig{Runtime: rt, EntryPoint: "h", Source: gen2Source()},
			}).FunctionId("bad-v2-" + rt).Context(ctx).Do()
			wantAPIError(t, err, http.StatusBadRequest)
		})
	}

	if _, err := fns.Projects.Locations.Functions.Create(runParent, &cloudfunctions2.Function{
		BuildConfig: &cloudfunctions2.BuildConfig{Runtime: "nodejs24", EntryPoint: "h", Source: gen2Source()},
	}).FunctionId("ok-v2-nodejs24").Context(ctx).Do(); err != nil {
		t.Fatalf("Create v2 nodejs24: %v", err)
	}

	v2Name := runParent + "/functions/ok-v2-nodejs24"
	for _, rt := range []string{"cobol99", "nodejs10"} {
		t.Run("v2/patch/reject/"+rt, func(t *testing.T) {
			_, err := fns.Projects.Locations.Functions.Patch(v2Name, &cloudfunctions2.Function{
				BuildConfig: &cloudfunctions2.BuildConfig{Runtime: rt},
			}).UpdateMask("buildConfig.runtime").Context(ctx).Do()
			wantAPIError(t, err, http.StatusBadRequest)
		})
	}
}

func TestSDKGen2AvailableCPUValidation(t *testing.T) {
	fns, _, _ := newFunctionsAndRun(t)
	ctx := context.Background()

	for _, bad := range []string{"lots", "0.0796", "1.5", "3"} {
		t.Run("create/reject/"+bad, func(t *testing.T) {
			body := gen2Body()
			body.ServiceConfig = &cloudfunctions2.ServiceConfig{AvailableCpu: bad}
			_, err := fns.Projects.Locations.Functions.Create(runParent, body).FunctionId("cpu-bad").Context(ctx).Do()
			wantAPIError(t, err, http.StatusBadRequest)
		})
	}

	ok := gen2Body()
	ok.ServiceConfig = &cloudfunctions2.ServiceConfig{AvailableCpu: "0.5", AvailableMemory: "512M"}
	if _, err := fns.Projects.Locations.Functions.Create(runParent, ok).FunctionId("cpu-ok").Context(ctx).Do(); err != nil {
		t.Fatalf("Create cpu=0.5: %v", err)
	}

	patch := func(cpu string) error {
		_, err := fns.Projects.Locations.Functions.Patch(runParent+"/functions/cpu-ok", &cloudfunctions2.Function{
			ServiceConfig: &cloudfunctions2.ServiceConfig{AvailableCpu: cpu},
		}).UpdateMask("serviceConfig.availableCpu").Context(ctx).Do()

		return err
	}

	for _, bad := range []string{"lots", "0.0796"} {
		wantAPIError(t, patch(bad), http.StatusBadRequest)
	}

	if err := patch("0.08"); err != nil {
		t.Fatalf("Patch cpu=0.08: %v", err)
	}
}

func TestSDKPaginationValidation(t *testing.T) {
	fns, _, ts := newFunctionsAndRun(t)
	v1 := v1Client(t, ts.URL)
	ctx := context.Background()

	for _, id := range []string{"p1", "p2", "p3"} {
		if _, err := v1.Projects.Locations.Functions.Create(runParent, &cloudfunctions.CloudFunction{
			SourceRepository: gen1Source(),
			Name:             runParent + "/functions/" + id, Runtime: "python312", HttpsTrigger: &cloudfunctions.HttpsTrigger{},
		}).Context(ctx).Do(); err != nil {
			t.Fatalf("Create v1 %s: %v", id, err)
		}

		if _, err := fns.Projects.Locations.Functions.Create(runParent, gen2Body()).FunctionId("g" + id).Context(ctx).Do(); err != nil {
			t.Fatalf("Create v2 %s: %v", id, err)
		}
	}

	badQueries := []string{
		"/v1/" + runParent + "/functions?pageToken=%40%40bad",
		"/v1/" + runParent + "/functions?pageToken=LTE=", // base64("-1")
		"/v1/" + runParent + "/functions?pageSize=-1",
		"/v1/" + runParent + "/functions?pageSize=abc",
		"/v1/" + runParent + "/functions?pageSize=2147483648",
		"/v2/" + runParent + "/functions?pageToken=%40%40bad",
		"/v2/" + runParent + "/functions?pageSize=-1",
		"/v2/" + runParent + "/functions?pageSize=abc",
		"/v1/projects/demo/locations?pageToken=%40%40bad",
		"/v1/projects/demo/locations?pageSize=-1",
		"/v1/projects/demo/locations?pageSize=abc",
	}

	for _, q := range badQueries {
		t.Run("reject"+q, func(t *testing.T) {
			resp, err := http.Get(ts.URL + q) //nolint:noctx // test helper
			if err != nil {
				t.Fatalf("GET %s: %v", q, err)
			}
			resp.Body.Close()

			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("GET %s = %d, want 400", q, resp.StatusCode)
			}
		})
	}

	p1, err := v1.Projects.Locations.Functions.List(runParent).PageSize(2).Context(ctx).Do()
	if err != nil || len(p1.Functions) != 2 || p1.NextPageToken == "" {
		t.Fatalf("v1 page 1 = %d items token=%q err=%v, want 2 items + token", len(p1.Functions), p1.NextPageToken, err)
	}

	p2, err := v1.Projects.Locations.Functions.List(runParent).PageSize(2).PageToken(p1.NextPageToken).Context(ctx).Do()
	if err != nil || len(p2.Functions) != 1 || p2.NextPageToken != "" {
		t.Fatalf("v1 page 2 = %d items token=%q err=%v, want 1 item + empty token", len(p2.Functions), p2.NextPageToken, err)
	}

	gp1, err := fns.Projects.Locations.Functions.List(runParent).PageSize(2).Context(ctx).Do()
	if err != nil || len(gp1.Functions) != 2 || gp1.NextPageToken == "" {
		t.Fatalf("v2 page 1 = %d items token=%q err=%v, want 2 items + token", len(gp1.Functions), gp1.NextPageToken, err)
	}

	locs, err := v1.Projects.Locations.List("projects/demo").PageSize(2).Context(ctx).Do()
	if err != nil || len(locs.Locations) != 2 || locs.NextPageToken == "" {
		t.Fatalf("locations page 1 = %d items token=%q err=%v, want 2 items + token", len(locs.Locations), locs.NextPageToken, err)
	}

	locs2, err := v1.Projects.Locations.List("projects/demo").PageSize(2).PageToken(locs.NextPageToken).Context(ctx).Do()
	if err != nil || len(locs2.Locations) != 2 || locs2.Locations[0].LocationId == locs.Locations[0].LocationId {
		t.Fatalf("locations page 2 = %+v err=%v, want next 2 distinct locations", locs2, err)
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
