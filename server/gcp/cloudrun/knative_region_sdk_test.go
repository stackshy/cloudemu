package cloudrun_test

import (
	"net/http"
	"testing"

	"google.golang.org/api/option"
	runv1 "google.golang.org/api/run/v1"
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
