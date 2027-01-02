package cloudfunctions_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	cloudfunctions "google.golang.org/api/cloudfunctions/v1"
	cloudfunctions2 "google.golang.org/api/cloudfunctions/v2"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	sdrv "github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

func newBothGenerations(t *testing.T) (*cloudfunctions.Service, *cloudfunctions2.Service) {
	t.Helper()

	return newBothGenerationsOf(t, cloudemu.NewGCP().CloudFunctions)
}

func newBothGenerationsOf(t *testing.T, fn sdrv.Serverless) (*cloudfunctions.Service, *cloudfunctions2.Service) {
	t.Helper()

	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{CloudFunctions: fn}))
	t.Cleanup(ts.Close)

	opts := []option.ClientOption{option.WithEndpoint(ts.URL), option.WithoutAuthentication()}

	v1, err := cloudfunctions.NewService(context.Background(), opts...)
	if err != nil {
		t.Fatalf("v1 client: %v", err)
	}

	v2, err := cloudfunctions2.NewService(context.Background(), opts...)
	if err != nil {
		t.Fatalf("v2 client: %v", err)
	}

	return v1, v2
}

// gen1Source and gen2Source are a source for functions whose code does not
// matter: the emulator does not read a repository.
func gen1Source() *cloudfunctions.SourceRepository {
	return &cloudfunctions.SourceRepository{Url: "https://source.developers.google.com/projects/demo/repos/r"}
}

func gen2Source() *cloudfunctions2.Source {
	return &cloudfunctions2.Source{RepoSource: &cloudfunctions2.RepoSource{RepoName: "r", BranchName: "main"}}
}

func createGen1(t *testing.T, v1 *cloudfunctions.Service, id string, fn *cloudfunctions.CloudFunction) {
	t.Helper()

	fn.Name, fn.Runtime, fn.EntryPoint = runParent+"/functions/"+id, "nodejs22", "h"

	if fn.SourceArchiveUrl == "" && fn.SourceUploadUrl == "" && fn.SourceRepository == nil {
		fn.SourceRepository = gen1Source()
	}

	if _, err := v1.Projects.Locations.Functions.Create(runParent, fn).Do(); err != nil {
		t.Fatalf("create %s: %v", id, err)
	}
}

// TestSDKV2GetReturnsGen1Function checks that the v2 API returns a 1st gen
// function as GEN_1. gcloud decides the generation of a function that way.
func TestSDKV2GetReturnsGen1Function(t *testing.T) {
	v1, v2 := newBothGenerations(t)

	createGen1(t, v1, "http-fn", &cloudfunctions.CloudFunction{
		HttpsTrigger:         &cloudfunctions.HttpsTrigger{},
		AvailableMemoryMb:    512,
		Timeout:              "90s",
		MaxInstances:         3,
		EnvironmentVariables: map[string]string{"A": "1"},
		Labels:               map[string]string{"team": "x"},
		SourceRepository: &cloudfunctions.SourceRepository{
			Url: "https://source.developers.google.com/projects/p/repos/r/moveable-aliases/main/paths/src/app",
		},
	})

	name := runParent + "/functions/http-fn"

	got, err := v2.Projects.Locations.Functions.Get(name).Do()
	if err != nil {
		t.Fatalf("v2 get: %v", err)
	}

	if got.Name != name || got.Environment != "GEN_1" || got.State != "ACTIVE" || got.Labels["team"] != "x" {
		t.Errorf("function = %+v", got)
	}

	if bc := got.BuildConfig; bc.Runtime != "nodejs22" || bc.EntryPoint != "h" {
		t.Errorf("buildConfig = %+v", bc)
	}

	wantRepo := cloudfunctions2.RepoSource{ProjectId: "p", RepoName: "r", BranchName: "main", Dir: "src/app"}
	if repo := got.BuildConfig.Source.RepoSource; repo == nil || repo.ProjectId != wantRepo.ProjectId ||
		repo.RepoName != wantRepo.RepoName || repo.BranchName != wantRepo.BranchName || repo.Dir != wantRepo.Dir {
		t.Errorf("repoSource = %+v, want %+v", repo, wantRepo)
	}

	sc := got.ServiceConfig
	if sc.AvailableMemory != "512M" || sc.TimeoutSeconds != 90 || sc.MaxInstanceCount != 3 ||
		sc.EnvironmentVariables["A"] != "1" || sc.Revision != "1" || sc.Uri == "" || sc.Uri != got.Url {
		t.Errorf("serviceConfig = %+v, url %q", sc, got.Url)
	}

	if _, err := v2.Projects.Locations.Functions.Get(name).Revision("1").Do(); err != nil {
		t.Errorf("get of the current revision: %v", err)
	}

	_, err = v2.Projects.Locations.Functions.Get(name).Revision("7").Do()
	wantAPIError(t, err, http.StatusNotFound)

	_, err = v2.Projects.Locations.Functions.Get("projects/demo/locations/europe-west1/functions/http-fn").Do()
	wantAPIError(t, err, http.StatusNotFound)
}

// TestSDKV2ListReturnsBothGenerations checks the v2 list and its environment
// filter, and the event triggers of 1st gen functions in it.
func TestSDKV2ListReturnsBothGenerations(t *testing.T) {
	v1, v2 := newBothGenerations(t)

	createGen1(t, v1, "a-topic", &cloudfunctions.CloudFunction{
		EventTrigger: &cloudfunctions.EventTrigger{
			EventType: "google.pubsub.topic.publish", Resource: "projects/demo/topics/t",
			FailurePolicy: &cloudfunctions.FailurePolicy{Retry: &cloudfunctions.Retry{}},
		},
	})
	createGen1(t, v1, "c-bucket", &cloudfunctions.CloudFunction{
		EventTrigger: &cloudfunctions.EventTrigger{
			EventType: "google.storage.object.finalize", Resource: "projects/_/buckets/b", Service: "storage.googleapis.com",
		},
	})

	if _, err := v2.Projects.Locations.Functions.Create(runParent, gen2Body()).FunctionId("b-gen2").Do(); err != nil {
		t.Fatalf("create gen2: %v", err)
	}

	for filter, want := range map[string][]string{
		"":                    {"a-topic", "b-gen2", "c-bucket"},
		`environment="GEN_1"`: {"a-topic", "c-bucket"},
		`environment="GEN_2"`: {"b-gen2"},
	} {
		list, err := v2.Projects.Locations.Functions.List(runParent).Filter(filter).Do()
		if err != nil {
			t.Fatalf("list %q: %v", filter, err)
		}

		var names []string
		for _, fn := range list.Functions {
			names = append(names, fn.Name[len(runParent+"/functions/"):])
		}

		if len(names) != len(want) {
			t.Errorf("list %q = %v, want %v", filter, names, want)
			continue
		}

		for i := range want {
			if names[i] != want[i] {
				t.Errorf("list %q = %v, want %v", filter, names, want)
			}
		}
	}

	topic, err := v2.Projects.Locations.Functions.Get(runParent + "/functions/a-topic").Do()
	if err != nil {
		t.Fatalf("get a-topic: %v", err)
	}

	if et := topic.EventTrigger; et == nil || et.PubsubTopic != "projects/demo/topics/t" || et.RetryPolicy != "RETRY_POLICY_RETRY" {
		t.Errorf("topic trigger = %+v", et)
	}

	bucket, err := v2.Projects.Locations.Functions.Get(runParent + "/functions/c-bucket").Do()
	if err != nil {
		t.Fatalf("get c-bucket: %v", err)
	}

	et := bucket.EventTrigger
	if et == nil || et.Service != "storage.googleapis.com" || et.RetryPolicy != "RETRY_POLICY_DO_NOT_RETRY" ||
		len(et.EventFilters) != 1 || et.EventFilters[0].Value != "projects/_/buckets/b" {
		t.Errorf("bucket trigger = %+v", et)
	}
}

// TestSDKV2Gen1TriggerByEventType checks that a Firestore document under a
// "topics" collection is not read as a Pub/Sub topic.
func TestSDKV2Gen1TriggerByEventType(t *testing.T) {
	v1, v2 := newBothGenerations(t)
	const document = "projects/demo/databases/(default)/documents/topics/{id}"

	createGen1(t, v1, "doc-fn", &cloudfunctions.CloudFunction{EventTrigger: &cloudfunctions.EventTrigger{
		EventType: "providers/cloud.firestore/eventTypes/document.write", Resource: document,
	}})

	got, err := v2.Projects.Locations.Functions.Get(runParent + "/functions/doc-fn").Do()
	if err != nil {
		t.Fatalf("v2 get: %v", err)
	}

	et := got.EventTrigger
	if et == nil || et.PubsubTopic != "" || len(et.EventFilters) != 1 || et.EventFilters[0].Value != document {
		t.Errorf("eventTrigger = %+v, want the document as a resource filter", et)
	}
}

// TestV2RepoSourceInvertRegex checks that invertRegex is stored. The REST
// client has no such field, so the requests are written out.
func TestV2RepoSourceInvertRegex(t *testing.T) {
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{CloudFunctions: cloudemu.NewGCP().CloudFunctions}))
	t.Cleanup(ts.Close)

	send := func(method, path, body string) string {
		t.Helper()

		req, err := http.NewRequestWithContext(context.Background(), method, ts.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}

		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()

		got, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("%s %s: status %d: %s %v", method, path, resp.StatusCode, got, err)
		}

		return string(got)
	}

	send(http.MethodPost, "/v2/"+runParent+"/functions?functionId=inv",
		`{"buildConfig":{"runtime":"python312","entryPoint":"Hello",`+
			`"source":{"repoSource":{"repoName":"r","branchName":"main","invertRegex":true}}}}`)

	if got := send(http.MethodGet, "/v2/"+runParent+"/functions/inv", ""); !strings.Contains(got, `"invertRegex":true`) {
		t.Errorf("function = %s, want invertRegex", got)
	}
}
