package cloudrun_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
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
	cloud := cloudemu.NewGCP(config.WithGCPProjects(project, "other"))
	drivers := gcpserver.Drivers{
		CloudRun: cloud.CloudRun, Scheduler: cloud.Scheduler, Metastore: cloud.Metastore, ResourceIAM: cloud.ResourceIAM,
	}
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

	// Both servers share one Scheduler job. Only an ENABLED job can be paused,
	// so each call starts from an enabled one.
	enableJob := func() {
		t.Helper()

		if _, err := cloud.Scheduler.ResumeJob(ctx, "projects/demo-project/locations/us-central1/jobs/nightly"); err != nil {
			t.Fatal(err)
		}
	}

	for _, path := range requests {
		enableJob()

		wantCode, wantBody := call(t, http.MethodPost, base.URL+path, "", `{}`)

		enableJob()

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

// TestV1CreateRegion checks the region a v1 create records, and that unhinted
// IAM reaches a service whose create named none.
func TestV1CreateRegion(t *testing.T) {
	cloud := cloudemu.NewGCP(config.WithGCPProjects(project, "other"))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{
		CloudRun: cloud.CloudRun, Metastore: cloud.Metastore, ResourceIAM: cloud.ResourceIAM,
	}))
	t.Cleanup(ts.Close)

	const (
		create = "/apis/serving.knative.dev/v1/namespaces/demo-project/services"
		europe = "/v1/projects/demo-project/locations/europe-west1/services/"
		policy = `{"policy":{"bindings":[{"role":"roles/run.invoker","members":["allUsers"]}]}}`
	)

	for name, host := range map[string]string{"noregion": "", "regional": "europe-west1-run.googleapis.com", "clash": ""} {
		body := `{"apiVersion":"serving.knative.dev/v1","kind":"Service","metadata":{"name":"` + name + `"},"spec":{"template":{"spec":{"containers":[{"image":"img"}]}}}}`
		if code, out := call(t, http.MethodPost, ts.URL+create, host, body); code != http.StatusOK {
			t.Fatalf("create %s = %d %s", name, code, out)
		}
	}

	for name, want := range map[string]string{"noregion": "us-central1", "regional": "europe-west1"} {
		svc, err := cloud.CloudRun.GetService(context.Background(), name)
		if err != nil || svc.Location != want || svc.LocationDefaulted != (name == "noregion") {
			t.Fatalf("%s: %+v err=%v", name, svc, err)
		}

		if code, out := call(t, http.MethodPost, ts.URL+europe+name+":setIamPolicy", "", policy); code != http.StatusOK {
			t.Errorf("%s setIamPolicy = %d %s", name, code, out)
		}

		other := strings.Replace(europe, "demo-project", "other", 1)
		if code, out := call(t, http.MethodPost, ts.URL+other+name+":setIamPolicy", "", policy); code == http.StatusOK {
			t.Errorf("%s other project claimed: %s", name, out)
		}
	}

	// GCP-150: the policy above went to the service itself, not to the region the
	// path named, so it goes when the service is deleted.
	if code, out := call(t, http.MethodDelete, ts.URL+create+"/noregion", "", ""); code != http.StatusOK {
		t.Fatalf("delete noregion = %d %s", code, out)
	}

	if code, out := call(t, http.MethodPost, ts.URL+create, "",
		`{"apiVersion":"serving.knative.dev/v1","kind":"Service","metadata":{"name":"noregion"},"spec":{"template":{"spec":{"containers":[{"image":"img"}]}}}}`); code != http.StatusOK {
		t.Fatalf("recreate noregion = %d %s", code, out)
	}

	if code, out := call(t, http.MethodPost, ts.URL+europe+"noregion:getIamPolicy", "", `{}`); code != http.StatusOK ||
		strings.Contains(out, "allUsers") {
		t.Errorf("policy of the recreated noregion = %d %s, want an empty one", code, out)
	}

	// A stated region is exact.
	code, out := call(t, http.MethodPost,
		ts.URL+strings.Replace(europe, "europe-west1", "us-east1", 1)+"regional:getIamPolicy", "", `{}`)
	if code == http.StatusOK {
		t.Errorf("wrong region claimed: %s", out)
	}

	// Metastore still wins a collision, defaulted location or not.
	if code, out := call(t, http.MethodPost, ts.URL+strings.TrimSuffix(europe, "/")+"?serviceId=clash", "", `{}`); code != http.StatusOK {
		t.Fatalf("metastore create = %d %s", code, out)
	}

	if code, out := call(t, http.MethodPost, ts.URL+europe+"clash:setIamPolicy", "", policy); code != http.StatusMethodNotAllowed {
		t.Errorf("collision = %d %s", code, out)
	}
}

// TestV1RegionalServices covers one service name in two regions and another
// project: a regional host addresses its own, and a host without a region sees
// only its project.
func TestV1RegionalServices(t *testing.T) {
	cloud := cloudemu.NewGCP(config.WithGCPProjects(project))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{CloudRun: cloud.CloudRun}))
	t.Cleanup(ts.Close)

	const (
		services = "/apis/serving.knative.dev/v1/namespaces/demo-project/services"
		jobs     = "/apis/run.googleapis.com/v1/namespaces/demo-project/jobs"
		europe   = "europe-west1-run.googleapis.com"
		central  = "us-central1-run.googleapis.com"
	)

	for host, image := range map[string]string{europe: "img-eu", central: "img-us"} {
		spec := `"spec":{"containers":[{"image":"` + image + `"}]}`
		if code, out := call(t, http.MethodPost, ts.URL+services, host,
			`{"apiVersion":"serving.knative.dev/v1","kind":"Service","metadata":{"name":"web"},"spec":{"template":{`+spec+`}}}`); code != http.StatusOK {
			t.Fatalf("create service on %s = %d %s", host, code, out)
		}

		if code, out := call(t, http.MethodPost, ts.URL+jobs, host,
			`{"metadata":{"name":"batch"},"spec":{"template":{"spec":{"template":{`+spec+`}}}}}`); code != http.StatusOK {
			t.Fatalf("create job on %s = %d %s", host, code, out)
		}
	}

	for host, image := range map[string]string{europe: "img-eu", central: "img-us", "": "img-us"} {
		for _, path := range []string{services + "/web", jobs + "/batch"} {
			if code, out := call(t, http.MethodGet, ts.URL+path, host, ""); code != http.StatusOK || !strings.Contains(out, image) {
				t.Errorf("get %s on %q = %d %s, want %s", path, host, code, out, image)
			}
		}
	}

	if code, out := call(t, http.MethodPost, ts.URL+jobs+"/batch:run", europe, `{}`); code != http.StatusOK ||
		!strings.Contains(out, "img-eu") {
		t.Errorf("run = %d %s", code, out)
	}

	elsewhere := strings.Replace(services, "demo-project", "other", 1)
	if code, _ := call(t, http.MethodGet, ts.URL+elsewhere+"/web", "", ""); code != http.StatusNotFound {
		t.Errorf("get in another project = %d, want 404", code)
	}

	if _, out := call(t, http.MethodGet, ts.URL+elsewhere, "", ""); strings.Contains(out, "web") {
		t.Errorf("list in another project = %s", out)
	}

	if code, out := call(t, http.MethodDelete, ts.URL+services+"/web", europe, ""); code != http.StatusOK {
		t.Fatalf("delete = %d %s", code, out)
	}

	if code, _ := call(t, http.MethodGet, ts.URL+services+"/web", europe, ""); code != http.StatusNotFound {
		t.Errorf("get after delete = %d, want 404", code)
	}

	if code, _ := call(t, http.MethodGet, ts.URL+services+"/web", central, ""); code != http.StatusOK {
		t.Errorf("other region after delete = %d, want 200", code)
	}
}
