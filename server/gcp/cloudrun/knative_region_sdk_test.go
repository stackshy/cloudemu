package cloudrun_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/api/option"
	runv1 "google.golang.org/api/run/v1"

	"github.com/stackshy/cloudemu/v2"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
)

// hostTransport sends every request with the host name of a regional endpoint.
type hostTransport string

func (h hostTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Host = string(h)

	return http.DefaultTransport.RoundTrip(r)
}

func regionalV1Client(t *testing.T, url, region string) *runv1.NamespacesService {
	t.Helper()

	svc, err := runv1.NewService(t.Context(), option.WithEndpoint(url),
		option.WithHTTPClient(&http.Client{Transport: hostTransport(region + "-run.googleapis.com")}))
	if err != nil {
		t.Fatal(err)
	}

	return svc.Namespaces
}

func knJobBody() *runv1.Job {
	return &runv1.Job{
		ApiVersion: "run.googleapis.com/v1", Kind: "Job", Metadata: &runv1.ObjectMeta{Name: "jc"},
		Spec: &runv1.JobSpec{Template: &runv1.ExecutionTemplateSpec{Spec: &runv1.ExecutionSpec{
			Template: &runv1.TaskTemplateSpec{Spec: &runv1.TaskSpec{Containers: []*runv1.Container{{Image: "busybox"}}}},
		}}},
	}
}

// TestSDKRegionalEndpointServesItsRegionOnly creates a service and a job with no
// regional host, which puts them in us-central1. The endpoint of another region
// finds neither, whatever the call, and the one of us-central1 finds both.
func TestSDKRegionalEndpointServesItsRegionOnly(t *testing.T) {
	_, url := newRunWithURL(t)
	global := v1Client(t, url).Namespaces

	const (
		ns  = "namespaces/" + project
		svc = ns + "/services/kn"
		job = ns + "/jobs/jc"
	)

	created, err := global.Services.Create(ns, knSpec("img:v1")).Do()
	if err != nil {
		t.Fatal(err)
	}

	if _, err := global.Jobs.Create(ns, knJobBody()).Do(); err != nil {
		t.Fatal(err)
	}

	calls := func(c *runv1.NamespacesService) []struct {
		name string
		do   func() error
	} {
		return []struct {
			name string
			do   func() error
		}{
			{"get service", func() error { _, err := c.Services.Get(svc).Do(); return err }},
			{"get route", func() error { _, err := c.Routes.Get(ns + "/routes/kn").Do(); return err }},
			{"get revision", func() error {
				_, err := c.Revisions.Get(ns + "/revisions/" + created.Status.LatestReadyRevisionName).Do()
				return err
			}},
			{"dry run of delete revision", func() error {
				_, err := c.Revisions.Delete(ns + "/revisions/" + created.Status.LatestReadyRevisionName).DryRun("all").Do()
				return err
			}},
			{"replace service", func() error { _, err := c.Services.ReplaceService(svc, knSpec("img:v2")).Do(); return err }},
			{"get job", func() error { _, err := c.Jobs.Get(job).Do(); return err }},
			{"replace job", func() error { _, err := c.Jobs.ReplaceJob(job, knJobBody()).Do(); return err }},
			{"run job", func() error { _, err := c.Jobs.Run(job, &runv1.RunJobRequest{}).Do(); return err }},
			{"delete service", func() error { _, err := c.Services.Delete(svc).Do(); return err }},
			{"delete job", func() error { _, err := c.Jobs.Delete(job).Do(); return err }},
		}
	}

	for _, c := range calls(regionalV1Client(t, url, "europe-west1")) {
		t.Run(c.name, func(t *testing.T) { wantAPIError(t, c.do(), http.StatusNotFound, "not found") })
	}

	if s, err := global.Services.Get(svc).Do(); err != nil || s.Metadata.Generation != 1 {
		t.Errorf("service after the refused calls: %+v, %v", s, err)
	}

	if l, err := global.Executions.List(ns).Do(); err != nil || len(l.Items) != 0 {
		t.Errorf("executions after the refused calls: %+v, %v", l, err)
	}

	for _, c := range calls(regionalV1Client(t, url, "us-central1")) {
		if err := c.do(); err != nil {
			t.Errorf("%s from its own region: %v", c.name, err)
		}
	}
}

// taskNames records the names ListTasks is called with.
type taskNames struct {
	driver.CloudRun
	asked []string
}

func (n *taskNames) ListTasks(ctx context.Context, name string) ([]driver.Task, error) {
	n.asked = append(n.asked, name)

	return n.CloudRun.ListTasks(ctx, name)
}

// TestV1ListsTasksByFullExecutionName covers two regions whose executions can
// share a name: a bare id would list one of them twice.
func TestV1ListsTasksByFullExecutionName(t *testing.T) {
	rec := &taskNames{CloudRun: cloudemu.NewGCP().CloudRun}
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{CloudRun: rec}))
	t.Cleanup(ts.Close)

	for _, region := range []string{"us-central1", "europe-west1"} {
		base := ts.URL + "/v2/projects/" + project + "/locations/" + region + "/jobs"

		if code, got := rawCall(t, http.MethodPost, base+"?jobId=batch", `{"template":{"template":{"containers":[{"image":"i"}]}}}`); code != http.StatusOK {
			t.Fatalf("create in %s = %d %s", region, code, got)
		}

		if code, got := rawCall(t, http.MethodPost, base+"/batch:run", `{}`); code != http.StatusOK {
			t.Fatalf("run in %s = %d %s", region, code, got)
		}
	}

	if code, got := rawCall(t, http.MethodGet, ts.URL+"/apis/run.googleapis.com/v1/namespaces/"+project+"/tasks", ""); code != http.StatusOK {
		t.Fatalf("list = %d %s", code, got)
	}

	if len(rec.asked) != 2 {
		t.Fatalf("ListTasks calls = %v, want one for each execution", rec.asked)
	}

	for _, name := range rec.asked {
		if !strings.HasPrefix(name, "projects/"+project+"/locations/") {
			t.Errorf("ListTasks(%q), want the full execution name", name)
		}
	}
}

// TestV1SecretAliasRoundTrip reads and replaces a service that mounts a secret
// of another project, which v1 names by an alias.
func TestV1SecretAliasRoundTrip(t *testing.T) {
	_, url := newRunWithURL(t)
	base := url + "/v2/" + parent + "/services"
	path := "projects/other/secrets/key"
	body := `{"template":{"volumes":[{"name":"sec","secret":{"secret":"` + path + `"}}],` +
		`"containers":[{"image":"i","volumeMounts":[{"name":"sec","mountPath":"/s"}]}]}}`

	if code, got := rawCall(t, http.MethodPost, base+"?serviceId=web", body); code != http.StatusOK {
		t.Fatalf("create = %d %s", code, got)
	}

	v1 := url + "/apis/serving.knative.dev/v1/namespaces/" + project + "/services/web"

	code, got := rawCall(t, http.MethodGet, v1, "")
	if code != http.StatusOK || !strings.Contains(got, `"secretName":"key"`) || !strings.Contains(got, `"key:`+path+`"`) {
		t.Fatalf("v1 get = %d %s", code, got)
	}

	if code, got = rawCall(t, http.MethodPut, v1, got); code != http.StatusOK {
		t.Fatalf("v1 replace = %d %s", code, got)
	}

	if code, got = rawCall(t, http.MethodGet, base+"/web", ""); code != http.StatusOK || !strings.Contains(got, path) {
		t.Fatalf("v2 get = %d %s", code, got)
	}
}

// A variable's secret keeps its name when a volume secret of another project
// has the same id.
func TestV1SecretAliasAvoidsVariableSecrets(t *testing.T) {
	_, url := newRunWithURL(t)
	base := url + "/v2/" + parent
	path := "projects/other/secrets/db"
	template := `{"volumes":[{"name":"sec","secret":{"secret":"` + path + `"}}],"containers":[{"image":"i",` +
		`"env":[{"name":"E","valueSource":{"secretKeyRef":{"secret":"db","version":"1"}}}],` +
		`"volumeMounts":[{"name":"sec","mountPath":"/s"}]}]}`

	for _, r := range []struct{ kind, id, body, v1 string }{
		{"services", "serviceId", `{"template":` + template + `}`, "/apis/serving.knative.dev/v1/namespaces/"},
		{"jobs", "jobId", `{"template":{"template":` + template + `}}`, "/apis/run.googleapis.com/v1/namespaces/"},
	} {
		if code, got := rawCall(t, http.MethodPost, base+"/"+r.kind+"?"+r.id+"=web", r.body); code != http.StatusOK {
			t.Fatalf("create %s = %d %s", r.kind, code, got)
		}

		v1 := url + r.v1 + project + "/" + r.kind + "/web"
		code, got := rawCall(t, http.MethodGet, v1, "")

		if code != http.StatusOK || !strings.Contains(got, `"db-2:`+path+`"`) {
			t.Fatalf("v1 get %s = %d %s", r.kind, code, got)
		}

		if code, got = rawCall(t, http.MethodPut, v1, got); code != http.StatusOK {
			t.Fatalf("v1 replace %s = %d %s", r.kind, code, got)
		}

		code, got = rawCall(t, http.MethodGet, base+"/"+r.kind+"/web", "")
		if code != http.StatusOK || !strings.Contains(got, `"secret":"db"`) || !strings.Contains(got, `"secret":"`+path+`"`) {
			t.Fatalf("v2 get %s = %d %s", r.kind, code, got)
		}
	}
}

// A v1 client reads back the aliases it sent, for a variable as for a volume,
// and a replace keeps the secrets they stand for.
func TestV1SecretAliasOfVariableReadsBack(t *testing.T) {
	_, url := newRunWithURL(t)
	path, mounted := "projects/other/secrets/db", "projects/other/secrets/tls"
	template := `"metadata":{"annotations":{"run.googleapis.com/secrets":"my-db:` + path + `,my-tls:` + mounted + `"}},` +
		`"spec":{`
	containers := `"containers":[{"image":"i","env":[{"name":"E","valueFrom":{"secretKeyRef":{"name":"my-db","key":"1"}}}],` +
		`"volumeMounts":[{"name":"sec","mountPath":"/s"}]}],"volumes":[{"name":"sec","secret":{"secretName":"my-tls"}}]`

	for _, r := range []struct{ kind, v1, body string }{
		{
			"services", "/apis/serving.knative.dev/v1/namespaces/",
			`{"apiVersion":"serving.knative.dev/v1","kind":"Service","metadata":{"name":"web"},` +
				`"spec":{"template":{` + template + containers + `}}}}`,
		},
		{
			"jobs", "/apis/run.googleapis.com/v1/namespaces/",
			`{"apiVersion":"run.googleapis.com/v1","kind":"Job","metadata":{"name":"web"},` +
				`"spec":{"template":{` + template + `"template":{"spec":{` + containers + `}}}}}}`,
		},
	} {
		collection := url + r.v1 + project + "/" + r.kind
		if code, got := rawCall(t, http.MethodPost, collection, r.body); code != http.StatusOK {
			t.Fatalf("v1 create %s = %d %s", r.kind, code, got)
		}

		read := func() string {
			code, got := rawCall(t, http.MethodGet, collection+"/web", "")
			if code != http.StatusOK || !strings.Contains(got, `"name":"my-db"`) || !strings.Contains(got, `"secretName":"my-tls"`) ||
				!strings.Contains(got, `"my-db:`+path+`,my-tls:`+mounted+`"`) {
				t.Fatalf("v1 get %s = %d %s", r.kind, code, got)
			}

			return got
		}

		if code, got := rawCall(t, http.MethodPut, collection+"/web", read()); code != http.StatusOK {
			t.Fatalf("v1 replace %s = %d %s", r.kind, code, got)
		}

		read()

		code, got := rawCall(t, http.MethodGet, url+"/v2/"+parent+"/"+r.kind+"/web", "")
		if code != http.StatusOK || !strings.Contains(got, `"secret":"`+path+`"`) || !strings.Contains(got, `"secret":"`+mounted+`"`) {
			t.Fatalf("v2 get %s = %d %s", r.kind, code, got)
		}
	}
}

// An unchanged v1 read and replace cuts no revision, whether the secrets
// annotation is generated on the read or comes back in another order.
func TestV1UnchangedReplaceWithSecretAliasesKeepsRevision(t *testing.T) {
	_, url := newRunWithURL(t)
	services := url + "/v2/" + parent + "/services"
	v1 := url + "/apis/serving.knative.dev/v1/namespaces/" + project + "/services"
	env := func(name, secret string) string {
		return `{"name":"` + name + `","valueSource":{"secretKeyRef":{"secret":"` + secret + `","version":"1"}}}`
	}
	containers := `"containers":[{"image":"i","env":[` + env("A", "projects/other/secrets/db") + `]}]`
	unsorted := `{"apiVersion":"serving.knative.dev/v1","kind":"Service","metadata":{"name":"unsorted"},` +
		`"spec":{"template":{"metadata":{"name":"unsorted-one","annotations":{"run.googleapis.com/secrets":` +
		`"z:projects/other/secrets/z,a:projects/other/secrets/a"}},"spec":{"containers":[{"image":"i","env":[` +
		`{"name":"Z","valueFrom":{"secretKeyRef":{"name":"z","key":"1"}}},` +
		`{"name":"A","valueFrom":{"secretKeyRef":{"name":"a","key":"1"}}}]}]}}}}`

	for _, tt := range []struct{ name, collection, body string }{
		{"generated", services + "?serviceId=generated", `{"template":{` + containers + `}}`},
		{"named", services + "?serviceId=named", `{"template":{"revision":"named-one",` + containers + `}}`},
		{"unsorted", v1, unsorted},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if code, got := rawCall(t, http.MethodPost, tt.collection, tt.body); code != http.StatusOK {
				t.Fatalf("create = %d %s", code, got)
			}

			before, _ := getJSON(t, services+"/"+tt.name)

			_, read := rawCall(t, http.MethodGet, v1+"/"+tt.name, "")
			if code, got := rawCall(t, http.MethodPut, v1+"/"+tt.name, read); code != http.StatusOK {
				t.Fatalf("v1 replace = %d %s", code, got)
			}

			after, _ := getJSON(t, services+"/"+tt.name)
			if before["latestCreatedRevision"] != after["latestCreatedRevision"] {
				t.Errorf("latest revision %v became %v", before["latestCreatedRevision"], after["latestCreatedRevision"])
			}
		})
	}
}
