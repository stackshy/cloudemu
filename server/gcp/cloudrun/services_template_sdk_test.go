package cloudrun_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"google.golang.org/api/googleapi"
	run "google.golang.org/api/run/v2"
)

func templateService() *run.GoogleCloudRunV2Service {
	in := sdkService()
	in.Template.MaxInstanceRequestConcurrency = 40
	in.Template.SessionAffinity = true
	in.Template.ExecutionEnvironment = "EXECUTION_ENVIRONMENT_GEN2"
	in.Template.Timeout = "120s"
	in.Template.Containers[0].Resources = &run.GoogleCloudRunV2ResourceRequirements{
		Limits:          map[string]string{"cpu": "1", "memory": "512Mi"},
		CpuIdle:         true,
		StartupCpuBoost: true,
	}

	return in
}

func getWeb(t *testing.T, svc *run.Service) *run.GoogleCloudRunV2Service {
	t.Helper()

	got, err := svc.Projects.Locations.Services.Get(parent + "/services/web").Context(context.Background()).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	return got
}

func TestSDKServiceTemplateFieldsRoundTrip(t *testing.T) {
	svc := newRun(t, nil)
	createWebService(t, svc, templateService())

	got := getWeb(t, svc)
	tpl := got.Template

	if tpl.MaxInstanceRequestConcurrency != 40 {
		t.Errorf("maxInstanceRequestConcurrency = %d, want 40", tpl.MaxInstanceRequestConcurrency)
	}

	if !tpl.SessionAffinity {
		t.Error("sessionAffinity dropped")
	}

	if tpl.ExecutionEnvironment != "EXECUTION_ENVIRONMENT_GEN2" || tpl.Timeout != "120s" {
		t.Errorf("executionEnvironment/timeout = %q/%q", tpl.ExecutionEnvironment, tpl.Timeout)
	}

	if tpl.Scaling.MinInstanceCount != 1 || tpl.Scaling.MaxInstanceCount != 5 {
		t.Errorf("scaling = %+v", tpl.Scaling)
	}

	res := tpl.Containers[0].Resources
	if !res.CpuIdle || !res.StartupCpuBoost {
		t.Errorf("cpuIdle/startupCpuBoost dropped: %+v", res)
	}

	revs, err := svc.Projects.Locations.Services.Revisions.List(parent + "/services/web").Do()
	if err != nil || len(revs.Revisions) != 1 {
		t.Fatalf("revisions: %v %+v", err, revs)
	}

	if r := revs.Revisions[0]; r.MaxInstanceRequestConcurrency != 40 || !r.SessionAffinity {
		t.Errorf("revision concurrency/affinity = %d/%v", r.MaxInstanceRequestConcurrency, r.SessionAffinity)
	}

	// A full update changes concurrency in place and cuts a new revision.
	upd := templateService()
	upd.Template.MaxInstanceRequestConcurrency = 100
	upd.Template.SessionAffinity = false
	upd.Template.ForceSendFields = []string{"SessionAffinity"}

	if _, err := svc.Projects.Locations.Services.Patch(parent+"/services/web", upd).Do(); err != nil {
		t.Fatalf("Patch: %v", err)
	}

	got = getWeb(t, svc)
	if got.Template.MaxInstanceRequestConcurrency != 100 || got.Template.SessionAffinity {
		t.Errorf("after update concurrency/affinity = %d/%v",
			got.Template.MaxInstanceRequestConcurrency, got.Template.SessionAffinity)
	}

	if got.Generation != 2 {
		t.Errorf("generation = %d, want 2", got.Generation)
	}
}

func TestSDKServiceTemplateMaskedPatch(t *testing.T) {
	svc, base := newRunWithURL(t)
	createWebService(t, svc, templateService())

	rawPatch(t, base, parent+"/services/web", "template.maxInstanceRequestConcurrency",
		map[string]any{"template": map[string]any{"maxInstanceRequestConcurrency": 7}})

	got := getWeb(t, svc)
	if got.Template.MaxInstanceRequestConcurrency != 7 || !got.Template.SessionAffinity {
		t.Errorf("concurrency/affinity = %d/%v, want 7/true",
			got.Template.MaxInstanceRequestConcurrency, got.Template.SessionAffinity)
	}
}

func TestSDKServiceTemplateDefaults(t *testing.T) {
	cases := []struct {
		name string
		cpu  string
		want int64
	}{
		{"no limits", "", 80},
		{"one cpu", "1", 80},
		{"two cpu", "2000m", 80},
		{"fractional cpu", "500m", 1},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := newRun(t, nil)
			in := sdkService()
			in.Template.Timeout = ""
			in.Template.Scaling = nil

			if tc.cpu != "" {
				in.Template.Containers[0].Resources = &run.GoogleCloudRunV2ResourceRequirements{
					Limits: map[string]string{"cpu": tc.cpu},
				}
			}

			createWebService(t, svc, in)

			got := getWeb(t, svc)
			if got.Template.MaxInstanceRequestConcurrency != tc.want {
				t.Errorf("concurrency = %d, want %d", got.Template.MaxInstanceRequestConcurrency, tc.want)
			}

			if got.Template.Timeout != "300s" {
				t.Errorf("timeout = %q, want 300s", got.Template.Timeout)
			}

			if got.Template.Scaling == nil || got.Template.Scaling.MaxInstanceCount != 100 {
				t.Errorf("scaling = %+v, want maxInstanceCount=100", got.Template.Scaling)
			}
		})
	}
}

func TestSDKServiceConcurrencyValidation(t *testing.T) {
	svc := newRun(t, nil)
	in := sdkService()
	in.Template.MaxInstanceRequestConcurrency = 5000

	_, err := svc.Projects.Locations.Services.Create(parent, in).ServiceId("web").Do()

	var gerr *googleapi.Error
	if !errors.As(err, &gerr) || gerr.Code != http.StatusBadRequest {
		t.Fatalf("err = %v, want 400", err)
	}

	list, lerr := svc.Projects.Locations.Services.List(parent).Do()
	if lerr != nil || len(list.Services) != 0 {
		t.Fatalf("rejected create persisted: %v %+v", lerr, list)
	}
}

func TestSDKServiceValidateOnlyCreate(t *testing.T) {
	svc := newRun(t, nil)

	op, err := svc.Projects.Locations.Services.Create(parent, templateService()).
		ServiceId("web").ValidateOnly(true).Do()
	if err != nil {
		t.Fatalf("Create validateOnly: %v", err)
	}

	var got run.GoogleCloudRunV2Service

	decodeOpResponse(t, op, &got)

	if got.Template.MaxInstanceRequestConcurrency != 40 {
		t.Errorf("response concurrency = %d, want 40", got.Template.MaxInstanceRequestConcurrency)
	}

	// GCP-157: nothing serves traffic yet, so there is no URL to list.
	if len(got.Urls) != 0 {
		t.Errorf("urls = %q, want none", got.Urls)
	}

	list, err := svc.Projects.Locations.Services.List(parent).Do()
	if err != nil || len(list.Services) != 0 {
		t.Fatalf("validateOnly create persisted: %v %+v", err, list)
	}

	// A real create with the same id still works.
	createWebService(t, svc, templateService())
}

func TestSDKServiceValidateOnlyPatch(t *testing.T) {
	svc := newRun(t, nil)
	createWebService(t, svc, templateService())

	upd := templateService()
	upd.Template.MaxInstanceRequestConcurrency = 200
	upd.Template.Containers[0].Image = "gcr.io/demo/web:v9"

	op, err := svc.Projects.Locations.Services.Patch(parent+"/services/web", upd).ValidateOnly(true).Do()
	if err != nil {
		t.Fatalf("Patch validateOnly: %v", err)
	}

	var resp run.GoogleCloudRunV2Service

	decodeOpResponse(t, op, &resp)

	if resp.Template.MaxInstanceRequestConcurrency != 200 {
		t.Errorf("response concurrency = %d, want 200", resp.Template.MaxInstanceRequestConcurrency)
	}

	got := getWeb(t, svc)
	if len(resp.Urls) != 1 || resp.Urls[0] != got.Uri || got.Uri == "" {
		t.Errorf("urls = %q, want the uri %q of the running service", resp.Urls, got.Uri)
	}

	if got.Generation != 1 || got.Template.MaxInstanceRequestConcurrency != 40 ||
		got.Template.Containers[0].Image != "gcr.io/demo/web:v1" {
		t.Errorf("validateOnly patch mutated service: gen=%d conc=%d image=%s",
			got.Generation, got.Template.MaxInstanceRequestConcurrency, got.Template.Containers[0].Image)
	}

	revs, _ := svc.Projects.Locations.Services.Revisions.List(parent + "/services/web").Do()
	if len(revs.Revisions) != 1 {
		t.Errorf("revisions = %d, want 1", len(revs.Revisions))
	}
}
