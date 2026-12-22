package cloudrun_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	crdriver "github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
)

func call(t *testing.T, method, url, host, body string) (int, string) {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}

	if host != "" {
		req.Host = host
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}

	return resp.StatusCode, string(out)
}

// TestV1SharedPathsAreNotHijacked checks that a Run job or service whose name
// matches a Scheduler job or Metastore service changes nothing on their paths.
func TestV1SharedPathsAreNotHijacked(t *testing.T) {
	cloud := cloudemu.NewGCP()
	drivers := gcpserver.Drivers{CloudRun: cloud.CloudRun, Scheduler: cloud.Scheduler, Metastore: cloud.Metastore}
	full := httptest.NewServer(gcpserver.New(drivers))
	t.Cleanup(full.Close)

	without := drivers
	without.CloudRun = nil
	base := httptest.NewServer(gcpserver.New(without))
	t.Cleanup(base.Close)

	const (
		scope     = "/v1/projects/demo-project/locations/us-central1"
		elsewhere = "/v1/projects/other/locations/europe-west1"
	)

	ctx := context.Background()
	image := []crdriver.Container{{Image: "img"}}

	for _, name := range []string{"nightly", "runonly"} {
		if _, err := cloud.CloudRun.CreateJob(ctx, crdriver.JobConfig{
			Name: name, Project: "demo-project", Location: "us-central1", Containers: image,
		}); err != nil {
			t.Fatal(err)
		}

		if _, err := cloud.CloudRun.CreateService(ctx, crdriver.ServiceConfig{
			Name: name, Project: "demo-project", Location: "us-central1", Containers: image,
		}); err != nil {
			t.Fatal(err)
		}
	}

	if code, body := call(t, http.MethodPost, full.URL+scope+"/jobs", "",
		`{"name":"projects/demo-project/locations/us-central1/jobs/nightly","schedule":"0 1 * * *",`+
			`"httpTarget":{"uri":"http://example.invalid"}}`); code != http.StatusOK {
		t.Fatalf("scheduler create = %d %s", code, body)
	}

	if code, body := call(t, http.MethodPost, full.URL+scope+"/services?serviceId=nightly", "", `{}`); code != http.StatusOK {
		t.Fatalf("metastore create = %d %s", code, body)
	}

	var requests []string

	for _, verb := range []string{"pause", "resume", "run"} {
		requests = append(requests, scope+"/jobs/nightly:"+verb)
	}

	for _, verb := range []string{"restore", "exportMetadata", "queryMetadata", "alterLocation", "importMetadata"} {
		requests = append(requests, scope+"/services/nightly:"+verb, scope+"/services/runonly:"+verb)
	}

	for _, verb := range []string{"getIamPolicy", "setIamPolicy", "testIamPermissions"} {
		requests = append(requests,
			scope+"/services/nightly:"+verb, // Metastore keeps the collision
			elsewhere+"/services/runonly:"+verb,
			elsewhere+"/jobs/runonly:"+verb)
	}

	for _, path := range requests {
		wantCode, wantBody := call(t, http.MethodPost, base.URL+path, "", `{}`)

		code, body := call(t, http.MethodPost, full.URL+path, "", `{}`)
		if code != wantCode || (code >= http.StatusBadRequest && body != wantBody) {
			t.Errorf("%s = %d %s, without Cloud Run %d %s", path, code, body, wantCode, wantBody)
		}
	}

	const policy = `{"policy":{"bindings":[{"role":"roles/run.invoker","members":["allUsers"]}]}}`

	// Exact Run resources without a rival, and any hinted call, reach Cloud Run.
	for path, host := range map[string]string{
		scope + "/services/runonly:setIamPolicy": "",
		scope + "/jobs/nightly:setIamPolicy":     "",
		scope + "/services/nightly:setIamPolicy": "us-central1-run.googleapis.com",
	} {
		if code, body := call(t, http.MethodPost, full.URL+path, host, policy); code != http.StatusOK ||
			!strings.Contains(body, "allUsers") {
			t.Errorf("%s host %q = %d %s", path, host, code, body)
		}
	}

	// A Metastore host is never claimed.
	code, body := call(t, http.MethodPost, full.URL+scope+"/services/runonly:getIamPolicy", "metastore.googleapis.com", `{}`)
	if code == http.StatusOK {
		t.Errorf("metastore host claimed: %d %s", code, body)
	}
}
