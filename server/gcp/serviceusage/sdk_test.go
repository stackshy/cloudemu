package serviceusage_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"google.golang.org/api/cloudresourcemanager/v1"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
	"google.golang.org/api/serviceusage/v1"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/gcp"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

const (
	project   = "projects/demo-project"
	served    = "container.googleapis.com"
	notServed = "cloudbuild.googleapis.com"
	ghost     = "nope.googleapis.com"
)

// client serves p and returns the real serviceusage/v1 client for it.
func client(t *testing.T, p *gcp.Provider) (svc *serviceusage.Service, url string) {
	t.Helper()

	ts := httptest.NewServer(gcpserver.NewFromProvider(p))
	t.Cleanup(ts.Close)

	svc, err := serviceusage.NewService(t.Context(), option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	return svc, ts.URL
}

func newProvider() *gcp.Provider { return cloudemu.NewGCP(config.WithProjectID("demo-project")) }

func serviceState(t *testing.T, svc *serviceusage.Service, name string) string {
	t.Helper()

	s, err := svc.Services.Get(name).Context(t.Context()).Do()
	if err != nil {
		t.Fatal(err)
	}

	return s.State
}

// TestGetService: an API CloudEmu serves is enabled in a new project, which is
// what gcloud checks before it creates a cluster.
func TestGetService(t *testing.T) {
	svc, _ := client(t, newProvider())

	s, err := svc.Services.Get(project + "/services/" + served).Context(t.Context()).Do()
	if err != nil {
		t.Fatal(err)
	}

	if s.State != "ENABLED" || s.Name != "projects/123456789012/services/"+served || s.Parent != "projects/123456789012" ||
		s.Config.Name != served || s.Config.Title != "Kubernetes Engine API" {
		t.Errorf("service = %+v, config %+v", s, s.Config)
	}
}

// TestEnableDisableAndPoll drives a service through its states. Each operation
// is done, and a poll by its name answers the same.
func TestEnableDisableAndPoll(t *testing.T) {
	svc, _ := client(t, newProvider())
	name := project + "/services/" + notServed

	poll := func(op *serviceusage.Operation, err error, wantType string) {
		t.Helper()

		if err != nil || !op.Done || op.Error != nil {
			t.Fatalf("operation = %+v, %v; want it done", op, err)
		}

		var typed struct {
			Type string `json:"@type"`
		}
		if err := json.Unmarshal(op.Response, &typed); err != nil || !strings.HasSuffix(typed.Type, ".v1."+wantType) {
			t.Errorf("response = %s, want a %s", op.Response, wantType)
		}

		got, err := svc.Operations.Get(op.Name).Context(t.Context()).Do()
		if err != nil {
			t.Fatal(err)
		}

		if string(got.Response) != string(op.Response) || string(got.Metadata) != string(op.Metadata) {
			t.Errorf("poll = %s %s, want %s %s", got.Response, got.Metadata, op.Response, op.Metadata)
		}
	}

	op, err := svc.Services.Enable(name, &serviceusage.EnableServiceRequest{}).Context(t.Context()).Do()
	poll(op, err, "EnableServiceResponse")

	if got := serviceState(t, svc, name); got != "ENABLED" {
		t.Errorf("after enable = %s", got)
	}

	// A second enable changes nothing and has the operation Google calls noop.
	op, err = svc.Services.Enable(name, &serviceusage.EnableServiceRequest{}).Context(t.Context()).Do()
	if err != nil || op.Name != "operations/noop.DONE_OPERATION" || !op.Done {
		t.Fatalf("second enable = %+v, %v", op, err)
	}

	if op, err = svc.Operations.Get(op.Name).Context(t.Context()).Do(); err != nil || !op.Done {
		t.Errorf("poll of the no-op = %+v, %v", op, err)
	}

	op, err = svc.Services.Disable(name, &serviceusage.DisableServiceRequest{DisableDependentServices: true}).Context(t.Context()).Do()
	poll(op, err, "DisableServiceResponse")

	if got := serviceState(t, svc, name); got != "DISABLED" {
		t.Errorf("after disable = %s", got)
	}

	op, err = svc.Services.BatchEnable(project, &serviceusage.BatchEnableServicesRequest{
		ServiceIds: []string{notServed, served},
	}).Context(t.Context()).Do()
	poll(op, err, "BatchEnableServicesResponse")

	batch, err := svc.Services.BatchGet(project).Names(name, project+"/services/"+served).Context(t.Context()).Do()
	if err != nil || len(batch.Services) != 2 || batch.Services[0].State != "ENABLED" {
		t.Errorf("batchGet = %+v, %v", batch, err)
	}
}

func TestListServices(t *testing.T) {
	svc, _ := client(t, newProvider())

	var enabled []string

	pages := 0

	err := svc.Services.List(project).Filter("state:ENABLED").PageSize(20).Pages(t.Context(), func(p *serviceusage.ListServicesResponse) error {
		pages++

		for _, s := range p.Services {
			enabled = append(enabled, s.Config.Name)
		}

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	if pages < 2 || !slices.Contains(enabled, served) || slices.Contains(enabled, notServed) {
		t.Errorf("%d pages of enabled services: %v", pages, enabled)
	}
}

// TestCreatedProject: a created project has the APIs CloudEmu serves enabled,
// answers with its own number, takes it in names, and shares no state with
// another project.
func TestCreatedProject(t *testing.T) {
	svc, url := client(t, newProvider())

	crm, err := cloudresourcemanager.NewService(t.Context(), option.WithEndpoint(url), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	if _, err := crm.Projects.Create(&cloudresourcemanager.Project{ProjectId: "made-project"}).Context(t.Context()).Do(); err != nil {
		t.Fatal(err)
	}

	p, err := crm.Projects.Get("made-project").Context(t.Context()).Do()
	if err != nil {
		t.Fatal(err)
	}

	if got := serviceState(t, svc, "projects/made-project/services/"+served); got != "ENABLED" {
		t.Errorf("%s in a new project = %s, want ENABLED", served, got)
	}

	if _, err := svc.Services.Enable("projects/made-project/services/"+notServed, &serviceusage.EnableServiceRequest{}).
		Context(t.Context()).Do(); err != nil {
		t.Fatal(err)
	}

	byNumber := "projects/" + strconv.FormatInt(p.ProjectNumber, 10) + "/services/" + notServed

	s, err := svc.Services.Get(byNumber).Context(t.Context()).Do()
	if err != nil || s.Name != byNumber || s.State != "ENABLED" {
		t.Errorf("by number = %+v, %v", s, err)
	}

	if got := serviceState(t, svc, project+"/services/"+notServed); got != "DISABLED" {
		t.Errorf("other project = %s, want DISABLED", got)
	}
}

// TestProjectMustExist: every call in a project nobody created, or in a deleted
// one, is a 403 that names the project.
func TestProjectMustExist(t *testing.T) {
	svc, url := client(t, newProvider())
	ctx := t.Context()

	crm, err := cloudresourcemanager.NewService(ctx, option.WithEndpoint(url), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	if _, err := crm.Projects.Create(&cloudresourcemanager.Project{ProjectId: "deleted-project"}).Context(ctx).Do(); err != nil {
		t.Fatal(err)
	}

	if _, err := crm.Projects.Delete("deleted-project").Context(ctx).Do(); err != nil {
		t.Fatal(err)
	}

	calls := map[string]func(project string) error{
		"get": func(p string) error {
			_, err := svc.Services.Get(p + "/services/" + served).Context(ctx).Do()
			return err
		},
		"list": func(p string) error {
			_, err := svc.Services.List(p).Context(ctx).Do()
			return err
		},
		"batch get": func(p string) error {
			_, err := svc.Services.BatchGet(p).Names(p + "/services/" + served).Context(ctx).Do()
			return err
		},
		"enable": func(p string) error {
			_, err := svc.Services.Enable(p+"/services/"+served, &serviceusage.EnableServiceRequest{}).Context(ctx).Do()
			return err
		},
		"batch enable": func(p string) error {
			_, err := svc.Services.BatchEnable(p, &serviceusage.BatchEnableServicesRequest{ServiceIds: []string{served}}).Context(ctx).Do()
			return err
		},
		"disable": func(p string) error {
			_, err := svc.Services.Disable(p+"/services/"+served, &serviceusage.DisableServiceRequest{}).Context(ctx).Do()
			return err
		},
	}

	for name, call := range calls {
		for id, want := range map[string]string{
			"never-created":   "Permission denied on resource project never-created.",
			"deleted-project": "has been deleted.",
		} {
			err := call("projects/" + id)

			var gerr *googleapi.Error
			if !errors.As(err, &gerr) || gerr.Code != http.StatusForbidden || !strings.Contains(gerr.Body, want) {
				t.Errorf("%s in %s = %v, want 403 with %q", name, id, err, want)
			}
		}
	}
}

func TestErrors(t *testing.T) {
	svc, url := client(t, newProvider())
	ctx := t.Context()

	tests := map[string]struct {
		call     func() error
		wantCode int
		wantBody string
	}{
		"get unknown": {
			call:     func() error { _, err := svc.Services.Get(project + "/services/" + ghost).Context(ctx).Do(); return err },
			wantCode: http.StatusForbidden, wantBody: "SERVICE_CONFIG_NOT_FOUND_OR_PERMISSION_DENIED",
		},
		"enable unknown": {
			call: func() error {
				_, err := svc.Services.Enable(project+"/services/"+ghost, &serviceusage.EnableServiceRequest{}).Context(ctx).Do()
				return err
			},
			wantCode: http.StatusForbidden, wantBody: "Not found or permission denied for service(s): " + ghost,
		},
		"disable disabled": {
			call: func() error {
				_, err := svc.Services.Disable(project+"/services/"+notServed, &serviceusage.DisableServiceRequest{}).Context(ctx).Do()
				return err
			},
			wantCode: http.StatusBadRequest, wantBody: "FAILED_PRECONDITION",
		},
		"batch enable nothing": {
			call: func() error {
				_, err := svc.Services.BatchEnable(project, &serviceusage.BatchEnableServicesRequest{}).Context(ctx).Do()
				return err
			},
			wantCode: http.StatusBadRequest, wantBody: "INVALID_ARGUMENT",
		},
		"batch get other project": {
			call: func() error {
				_, err := svc.Services.BatchGet(project).Names("projects/other/services/" + served).Context(ctx).Do()
				return err
			},
			wantCode: http.StatusBadRequest, wantBody: "INVALID_ARGUMENT",
		},
		"list filter": {
			call:     func() error { _, err := svc.Services.List(project).Filter("name:x").Context(ctx).Do(); return err },
			wantCode: http.StatusBadRequest, wantBody: "INVALID_ARGUMENT",
		},
		"unknown operation": {
			call:     func() error { _, err := svc.Operations.Get("operations/acat.p2-1-x").Context(ctx).Do(); return err },
			wantCode: http.StatusNotFound, wantBody: "NOT_FOUND",
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var gerr *googleapi.Error
			if err := tt.call(); !errors.As(err, &gerr) || gerr.Code != tt.wantCode || !strings.Contains(gerr.Body, tt.wantBody) {
				t.Errorf("error = %v, want %d with %s", err, tt.wantCode, tt.wantBody)
			}
		})
	}

	// What the API does not have, and what the client cannot send.
	services := url + "/v1/" + project + "/services"
	for _, tt := range []struct {
		method, url, body string
		want              int
	}{
		{http.MethodGet, services + "?pageSize=x", "", http.StatusBadRequest},
		{http.MethodPost, services + ":batchEnable", "{", http.StatusBadRequest},
		{http.MethodPost, services + "/" + served + ":enable", "{", http.StatusBadRequest},
		{http.MethodPost, services + "/" + served + ":disable", "{", http.StatusBadRequest},
		{http.MethodPost, services + "/" + served + ":rename", "", http.StatusNotImplemented},
		{http.MethodDelete, services + "/" + served, "", http.StatusNotImplemented},
	} {
		req, err := http.NewRequestWithContext(ctx, tt.method, tt.url, strings.NewReader(tt.body))
		if err != nil {
			t.Fatal(err)
		}

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}

		if resp.Body.Close(); resp.StatusCode != tt.want {
			t.Errorf("%s %s = %d, want %d", tt.method, tt.url, resp.StatusCode, tt.want)
		}
	}
}
