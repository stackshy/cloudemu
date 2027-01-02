package cloudrun_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"google.golang.org/api/googleapi"
	run "google.golang.org/api/run/v2"
)

// decodeOpResponse unmarshals an LRO's inlined response payload into v.
func decodeOpResponse(t *testing.T, op *run.GoogleLongrunningOperation, v any) {
	t.Helper()

	if !op.Done {
		t.Fatalf("operation %q not done", op.Name)
	}

	if len(op.Response) == 0 {
		t.Fatalf("operation %q has no response payload", op.Name)
	}

	if err := json.Unmarshal(op.Response, v); err != nil {
		t.Fatalf("decode op response: %v", err)
	}
}

func sdkService() *run.GoogleCloudRunV2Service {
	return &run.GoogleCloudRunV2Service{
		Description: "web frontend",
		Ingress:     "INGRESS_TRAFFIC_ALL",
		Template: &run.GoogleCloudRunV2RevisionTemplate{
			ServiceAccount: "web@demo-project.iam.gserviceaccount.com",
			Timeout:        "300s",
			Scaling:        &run.GoogleCloudRunV2RevisionScaling{MinInstanceCount: 1, MaxInstanceCount: 5},
			Containers: []*run.GoogleCloudRunV2Container{{
				Image: "gcr.io/demo/web:v1",
				Ports: []*run.GoogleCloudRunV2ContainerPort{{ContainerPort: 8080}},
			}},
		},
	}
}

// TestSDKServiceCreateGetListDelete covers the [BLOCKER] finding: the Services
// surface exists: create reconciles to a URL + ready revision + traffic, and
// Get/List/Delete work.
func TestSDKServiceCreateGetListDelete(t *testing.T) {
	svc := newRun(t, nil)
	ctx := context.Background()

	op, err := svc.Projects.Locations.Services.Create(parent, sdkService()).ServiceId("web").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Services.Create: %v", err)
	}

	var created run.GoogleCloudRunV2Service
	decodeOpResponse(t, op, &created)

	if created.Uri == "" || !strings.HasPrefix(created.Uri, "https://web-") {
		t.Errorf("uri = %q, want https://web-…run.app", created.Uri)
	}

	got, err := svc.Projects.Locations.Services.Get(parent + "/services/web").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Services.Get: %v", err)
	}

	if got.Uri == "" {
		t.Error("get: uri empty")
	}

	if !strings.Contains(got.LatestReadyRevision, "/services/web/revisions/web-00001-") {
		t.Errorf("latestReadyRevision = %q", got.LatestReadyRevision)
	}

	if got.LatestCreatedRevision != got.LatestReadyRevision {
		t.Errorf("latestCreated=%q latestReady=%q, want equal", got.LatestCreatedRevision, got.LatestReadyRevision)
	}

	if got.TerminalCondition == nil || got.TerminalCondition.Type != "Ready" ||
		got.TerminalCondition.State != "CONDITION_SUCCEEDED" {
		t.Errorf("terminalCondition = %+v", got.TerminalCondition)
	}

	if len(got.Traffic) != 1 || got.Traffic[0].Percent != 100 {
		t.Errorf("traffic = %+v, want 100%% latest", got.Traffic)
	}

	if len(got.TrafficStatuses) != 1 || got.TrafficStatuses[0].Revision == "" {
		t.Errorf("trafficStatuses = %+v", got.TrafficStatuses)
	}

	if got.Template.ServiceAccount != "web@demo-project.iam.gserviceaccount.com" || got.Template.Timeout != "300s" {
		t.Errorf("template round-trip lost fields: %+v", got.Template)
	}

	if len(got.Template.Containers) != 1 || len(got.Template.Containers[0].Ports) != 1 ||
		got.Template.Containers[0].Ports[0].ContainerPort != 8080 {
		t.Errorf("container ports lost on round-trip: %+v", got.Template.Containers)
	}

	list, err := svc.Projects.Locations.Services.List(parent).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Services.List: %v", err)
	}

	if len(list.Services) != 1 {
		t.Fatalf("list services = %d, want 1", len(list.Services))
	}

	delOp, err := svc.Projects.Locations.Services.Delete(parent + "/services/web").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Services.Delete: %v", err)
	}

	if !delOp.Done {
		t.Fatal("delete op not done")
	}

	if _, err := svc.Projects.Locations.Services.Get(parent + "/services/web").Context(ctx).Do(); err == nil {
		t.Fatal("get after delete: want error")
	}
}

// TestSDKServicePatchCreatesRevision covers the [BLOCKER] finding's patch verb:
// updating a service materializes a new revision and bumps generation.
func TestSDKServicePatchCreatesRevision(t *testing.T) {
	svc := newRun(t, nil)
	ctx := context.Background()

	if _, err := svc.Projects.Locations.Services.Create(parent, sdkService()).
		ServiceId("web").Context(ctx).Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	updated := sdkService()
	updated.Template.Containers[0].Image = "gcr.io/demo/web:v2"

	op, err := svc.Projects.Locations.Services.Patch(parent+"/services/web", updated).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Patch: %v", err)
	}

	if !op.Done {
		t.Fatal("patch op not done")
	}

	got, err := svc.Projects.Locations.Services.Get(parent + "/services/web").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.Generation != 2 {
		t.Errorf("generation = %d, want 2", got.Generation)
	}

	if !strings.Contains(got.LatestReadyRevision, "/revisions/web-00002-") {
		t.Errorf("latestReadyRevision = %q, want web-00002-…", got.LatestReadyRevision)
	}

	if got.Template.Containers[0].Image != "gcr.io/demo/web:v2" {
		t.Errorf("image = %q, want v2", got.Template.Containers[0].Image)
	}
}

// TestSDKServiceRevisions covers the [BLOCKER] finding's revisions surface:
// list/get/delete of the revisions a service materializes.
func TestSDKServiceRevisions(t *testing.T) {
	svc := newRun(t, nil)
	ctx := context.Background()

	if _, err := svc.Projects.Locations.Services.Create(parent, sdkService()).
		ServiceId("web").Context(ctx).Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	updated := sdkService()
	updated.Template.Containers[0].Image = "gcr.io/demo/web:v2"
	if _, err := svc.Projects.Locations.Services.Patch(parent+"/services/web", updated).Context(ctx).Do(); err != nil {
		t.Fatalf("Patch: %v", err)
	}

	list, err := svc.Projects.Locations.Services.Revisions.List(parent + "/services/web").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Revisions.List: %v", err)
	}

	if len(list.Revisions) != 2 {
		t.Fatalf("revisions = %d, want 2", len(list.Revisions))
	}

	first := list.Revisions[0].Name

	rev, err := svc.Projects.Locations.Services.Revisions.Get(first).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Revisions.Get: %v", err)
	}

	if rev.Service == "" || !strings.HasSuffix(rev.Service, "/services/web") {
		t.Errorf("revision.service = %q", rev.Service)
	}

	delOp, err := svc.Projects.Locations.Services.Revisions.Delete(first).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Revisions.Delete: %v", err)
	}

	if !delOp.Done {
		t.Fatal("revision delete op not done")
	}

	after, err := svc.Projects.Locations.Services.Revisions.List(parent + "/services/web").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Revisions.List after delete: %v", err)
	}

	if len(after.Revisions) != 1 {
		t.Fatalf("revisions after delete = %d, want 1", len(after.Revisions))
	}
}

// TestSDKServiceEnvOrderStable covers BUG1: container env is an ordered list, so
// [A,B,C] round-trips in declaration order (stably across repeated GETs) rather
// than being re-shuffled through a map (which caused a perpetual Terraform diff).
func TestSDKServiceEnvOrderStable(t *testing.T) {
	svc := newRun(t, nil)
	ctx := context.Background()

	in := sdkService()
	in.Template.Containers[0].Env = []*run.GoogleCloudRunV2EnvVar{
		{Name: "A", Value: "1"},
		{Name: "B", Value: "2"},
		{Name: "C", Value: "3"},
	}

	if _, err := svc.Projects.Locations.Services.Create(parent, in).ServiceId("web").Context(ctx).Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	want := []string{"A", "B", "C"}

	for range 2 {
		got, err := svc.Projects.Locations.Services.Get(parent + "/services/web").Context(ctx).Do()
		if err != nil {
			t.Fatalf("Get: %v", err)
		}

		env := got.Template.Containers[0].Env
		if len(env) != len(want) {
			t.Fatalf("env len = %d, want %d: %+v", len(env), len(want), env)
		}

		for i, name := range want {
			if env[i].Name != name {
				t.Fatalf("env[%d].Name = %q, want %q (order not preserved): %+v", i, env[i].Name, name, env)
			}
		}
	}
}

// TestSDKServiceContainerPortName covers BUG2: a container port's optional name
// (e.g. "h2c" to enable HTTP/2 cleartext) round-trips instead of being dropped.
func TestSDKServiceContainerPortName(t *testing.T) {
	svc := newRun(t, nil)
	ctx := context.Background()

	in := sdkService()
	in.Template.Containers[0].Ports = []*run.GoogleCloudRunV2ContainerPort{{Name: "h2c", ContainerPort: 8080}}

	if _, err := svc.Projects.Locations.Services.Create(parent, in).ServiceId("web").Context(ctx).Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	got, err := svc.Projects.Locations.Services.Get(parent + "/services/web").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	ports := got.Template.Containers[0].Ports
	if len(ports) != 1 || ports[0].Name != "h2c" || ports[0].ContainerPort != 8080 {
		t.Fatalf("port name/number not preserved: %+v", ports)
	}
}

// TestSDKServiceIam covers the service IAM surface (getIamPolicy/setIamPolicy).
func TestSDKServiceIam(t *testing.T) {
	svc := newRun(t, nil)
	ctx := context.Background()

	if _, err := svc.Projects.Locations.Services.Create(parent, sdkService()).
		ServiceId("web").Context(ctx).Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	resource := parent + "/services/web"
	set := &run.GoogleIamV1SetIamPolicyRequest{Policy: &run.GoogleIamV1Policy{
		Bindings: []*run.GoogleIamV1Binding{{
			Role:    "roles/run.invoker",
			Members: []string{"allUsers"},
		}},
	}}
	if _, err := svc.Projects.Locations.Services.SetIamPolicy(resource, set).Context(ctx).Do(); err != nil {
		t.Fatalf("SetIamPolicy: %v", err)
	}

	pol, err := svc.Projects.Locations.Services.GetIamPolicy(resource).Context(ctx).Do()
	if err != nil {
		t.Fatalf("GetIamPolicy: %v", err)
	}

	if len(pol.Bindings) != 1 || pol.Bindings[0].Members[0] != "allUsers" {
		t.Fatalf("policy = %+v", pol.Bindings)
	}

	// Every set mints a new etag, even with the same number of bindings, and
	// the etag it replaced is then stale (409 ABORTED).
	set.Policy.Etag = pol.Etag
	set.Policy.Bindings[0].Members = []string{"user:a@example.com"}

	next, err := svc.Projects.Locations.Services.SetIamPolicy(resource, set).Context(ctx).Do()
	if err != nil {
		t.Fatalf("SetIamPolicy with etag: %v", err)
	}

	if next.Etag == pol.Etag {
		t.Fatalf("etag %q did not change on set", next.Etag)
	}

	_, err = svc.Projects.Locations.Services.SetIamPolicy(resource, set).Context(ctx).Do()

	var gerr *googleapi.Error
	if !errors.As(err, &gerr) || gerr.Code != http.StatusConflict {
		t.Fatalf("stale etag: want 409, got %v", err)
	}
}

// TestSDKServicesListPagination covers pageSize/pageToken over the services list.
func TestSDKServicesListPagination(t *testing.T) {
	svc := newRun(t, nil)
	ctx := context.Background()

	for _, id := range []string{"a", "b"} {
		if _, err := svc.Projects.Locations.Services.Create(parent, sdkService()).
			ServiceId(id).Context(ctx).Do(); err != nil {
			t.Fatalf("Create %s: %v", id, err)
		}
	}

	page1, err := svc.Projects.Locations.Services.List(parent).PageSize(1).Context(ctx).Do()
	if err != nil {
		t.Fatalf("List page1: %v", err)
	}

	if len(page1.Services) != 1 || page1.NextPageToken == "" {
		t.Fatalf("page1 services=%d token=%q", len(page1.Services), page1.NextPageToken)
	}

	page2, err := svc.Projects.Locations.Services.List(parent).
		PageSize(1).PageToken(page1.NextPageToken).Context(ctx).Do()
	if err != nil {
		t.Fatalf("List page2: %v", err)
	}

	if len(page2.Services) != 1 || page2.NextPageToken != "" {
		t.Fatalf("page2 services=%d token=%q", len(page2.Services), page2.NextPageToken)
	}
}

// TestSDKErrorMessagesHaveNoCodePrefix covers a real-user e2e finding: a
// NotFound/AlreadyExists error's wire message must be the plain human text,
// never cloudemu's internal code-name ("NotFound: ", "AlreadyExists: ")
// baked in, no real Cloud Run response ever leaks that internal taxonomy.
func TestSDKErrorMessagesHaveNoCodePrefix(t *testing.T) {
	svc := newRun(t, nil)
	ctx := context.Background()

	_, err := svc.Projects.Locations.Services.Get(parent + "/services/nope").Context(ctx).Do()

	var gerr *googleapi.Error
	if !errors.As(err, &gerr) || gerr.Code != 404 {
		t.Fatalf("Get(missing): got %v, want 404", err)
	}

	if strings.HasPrefix(gerr.Message, "NotFound:") {
		t.Errorf("message = %q, leaks internal code-name prefix", gerr.Message)
	}

	if _, err := svc.Projects.Locations.Services.Create(parent, sdkService()).
		ServiceId("web").Context(ctx).Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	_, err = svc.Projects.Locations.Services.Create(parent, sdkService()).ServiceId("web").Context(ctx).Do()

	gerr = nil
	if !errors.As(err, &gerr) || gerr.Code != 409 {
		t.Fatalf("duplicate Create: got %v, want 409", err)
	}

	if strings.HasPrefix(gerr.Message, "AlreadyExists:") {
		t.Errorf("message = %q, leaks internal code-name prefix", gerr.Message)
	}
}

// TestSDKRevisionDeleteBlockedWhileServingOrLatest covers a real-user e2e
// finding: real Cloud Run refuses to delete a revision that is able to
// receive traffic, is the only revision of its service, or is the service's
// latest revision. Deleting any of those would leave the service's own
// latestReadyRevision/latestCreatedRevision/trafficStatuses pointers dangling
// at a revision GetRevision then 404s on. See
// https://docs.cloud.google.com/run/docs/managing/revisions.
func TestSDKRevisionDeleteBlockedWhileServingOrLatest(t *testing.T) {
	svc := newRun(t, nil)
	ctx := context.Background()

	op, err := svc.Projects.Locations.Services.Create(parent, sdkService()).ServiceId("web").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	var created run.GoogleCloudRunV2Service
	decodeOpResponse(t, op, &created)

	// The sole revision: it is the only revision, the latest revision, AND
	// serving 100% of traffic. Any one of those alone must block the delete.
	_, err = svc.Projects.Locations.Services.Revisions.Delete(created.LatestReadyRevision).Context(ctx).Do()

	var gerr *googleapi.Error
	if !errors.As(err, &gerr) || gerr.Code != 400 {
		t.Fatalf("delete sole revision: got %v, want 400 FAILED_PRECONDITION", err)
	}

	got, err := svc.Projects.Locations.Services.Get(parent + "/services/web").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.LatestReadyRevision != created.LatestReadyRevision {
		t.Fatalf("service's latestReadyRevision changed after a blocked delete: %q", got.LatestReadyRevision)
	}

	if _, err := svc.Projects.Locations.Services.Revisions.Get(created.LatestReadyRevision).Context(ctx).Do(); err != nil {
		t.Fatalf("revision still resolvable after blocked delete: %v", err)
	}

	// Deploy a second revision: the first revision is now neither latest nor
	// serving traffic, so deleting it must still succeed exactly as before.
	updated := sdkService()
	updated.Template.Containers[0].Image = "gcr.io/demo/web:v2"

	if _, err := svc.Projects.Locations.Services.Patch(parent+"/services/web", updated).Context(ctx).Do(); err != nil {
		t.Fatalf("Patch: %v", err)
	}

	if _, err := svc.Projects.Locations.Services.Revisions.Delete(created.LatestReadyRevision).
		Context(ctx).Do(); err != nil {
		t.Fatalf("delete superseded, non-serving revision: got %v, want success", err)
	}

	// The new latest revision, now the service's only remaining revision and
	// serving 100% of traffic, must itself be blocked.
	got, err = svc.Projects.Locations.Services.Get(parent + "/services/web").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	_, err = svc.Projects.Locations.Services.Revisions.Delete(got.LatestReadyRevision).Context(ctx).Do()

	gerr = nil
	if !errors.As(err, &gerr) || gerr.Code != 400 {
		t.Fatalf("delete new latest/sole revision: got %v, want 400 FAILED_PRECONDITION", err)
	}
}

// TestSDKCreateWithoutIDGeneratesOne pins GCP-131: serviceId and jobId are
// optional, and the server generates a unique id for a create without one.
func TestSDKCreateWithoutIDGeneratesOne(t *testing.T) {
	svc, url := newRunWithURL(t)
	ctx := context.Background()
	services, jobs := svc.Projects.Locations.Services, svc.Projects.Locations.Jobs
	seen := map[string]bool{}

	for range 2 {
		op, err := services.Create(parent, sdkService()).Context(ctx).Do()
		if err != nil {
			t.Fatalf("create service without an id: %v", err)
		}

		var s run.GoogleCloudRunV2Service
		decodeOpResponse(t, op, &s)

		if _, err = services.Get(s.Name).Context(ctx).Do(); err != nil {
			t.Fatalf("get generated service %q: %v", s.Name, err)
		}

		if op, err = jobs.Create(parent, sdkJob()).Context(ctx).Do(); err != nil {
			t.Fatalf("create job without an id: %v", err)
		}

		var j run.GoogleCloudRunV2Job
		decodeOpResponse(t, op, &j)

		if _, err = jobs.Get(j.Name).Context(ctx).Do(); err != nil {
			t.Fatalf("get generated job %q: %v", j.Name, err)
		}

		seen[s.Name], seen[j.Name] = true, true
	}

	if len(seen) != 4 {
		t.Fatalf("generated names = %v, want 4 different ones", seen)
	}

	unnamed := knSpec("img:v1")
	unnamed.Metadata.Name = ""

	created, err := v1Client(t, url).Namespaces.Services.Create("namespaces/"+project, unnamed).Context(ctx).Do()
	if err != nil || created.Metadata.Name == "" {
		t.Fatalf("v1 create without metadata.name = %+v err=%v, want a generated name", created, err)
	}
}

// TestSDKForceNewRevision pins GCP-133: forceNewRevision cuts a revision from an
// unchanged template; without it an unchanged template cuts none.
func TestSDKForceNewRevision(t *testing.T) {
	svc := newRun(t, nil)
	ctx := context.Background()
	services := svc.Projects.Locations.Services
	name := parent + "/services/web"

	if _, err := services.Create(parent, sdkService()).ServiceId("web").Context(ctx).Do(); err != nil {
		t.Fatal(err)
	}

	for _, step := range []struct {
		what string
		call *run.ProjectsLocationsServicesPatchCall
		want int
	}{
		{"unchanged", services.Patch(name, sdkService()), 1},
		{"validateOnly", services.Patch(name, sdkService()).ForceNewRevision(true).ValidateOnly(true), 1},
		{"forced", services.Patch(name, sdkService()).ForceNewRevision(true), 2},
		{"forced with a mask", services.Patch(name, &run.GoogleCloudRunV2Service{Description: "d"}).
			UpdateMask("description").ForceNewRevision(true), 3},
	} {
		if _, err := step.call.Context(ctx).Do(); err != nil {
			t.Fatalf("%s patch: %v", step.what, err)
		}

		revs, err := services.Revisions.List(name).Context(ctx).Do()
		if err != nil || len(revs.Revisions) != step.want {
			t.Fatalf("after %s patch: %d revisions err=%v, want %d", step.what, len(revs.Revisions), err, step.want)
		}
	}
}

// TestSDKDeleteResponseTimes pins GCP-144: the resource a delete returns carries
// its deletion time and the later time it is gone for good; a read has neither.
func TestSDKDeleteResponseTimes(t *testing.T) {
	svc := newRun(t, nil)
	ctx := context.Background()
	services, jobs := svc.Projects.Locations.Services, svc.Projects.Locations.Jobs

	if _, err := services.Create(parent, sdkService()).ServiceId("web").Context(ctx).Do(); err != nil {
		t.Fatal(err)
	}

	first, err := services.Get(parent + "/services/web").Context(ctx).Do()
	if err != nil || first.DeleteTime != "" || first.ExpireTime != "" {
		t.Fatalf("live service = %+v err=%v, want no deletion times", first, err)
	}

	if _, err = services.Patch(first.Name, sdkService()).ForceNewRevision(true).Context(ctx).Do(); err != nil {
		t.Fatal(err)
	}

	// A second template change leaves the first revision deletable.
	changed := sdkService()
	changed.Template.Containers[0].Image = "gcr.io/demo/web:v2"

	if _, err = services.Patch(first.Name, changed).Context(ctx).Do(); err != nil {
		t.Fatal(err)
	}

	if _, err = jobs.Create(parent, sdkJob()).JobId("batch").Context(ctx).Do(); err != nil {
		t.Fatal(err)
	}

	op, err := jobs.Run(parent+"/jobs/batch", &run.GoogleCloudRunV2RunJobRequest{}).Context(ctx).Do()
	if err != nil {
		t.Fatal(err)
	}

	var exec run.GoogleCloudRunV2Execution
	decodeOpResponse(t, op, &exec)

	for _, del := range []struct {
		name string
		call func(validateOnly bool) (*run.GoogleLongrunningOperation, error)
	}{
		{"revision", func(v bool) (*run.GoogleLongrunningOperation, error) {
			return services.Revisions.Delete(first.LatestReadyRevision).ValidateOnly(v).Context(ctx).Do()
		}},
		{"service", func(v bool) (*run.GoogleLongrunningOperation, error) {
			return services.Delete(first.Name).ValidateOnly(v).Context(ctx).Do()
		}},
		{"execution", func(v bool) (*run.GoogleLongrunningOperation, error) {
			return jobs.Executions.Delete(exec.Name).ValidateOnly(v).Context(ctx).Do()
		}},
		{"job", func(v bool) (*run.GoogleLongrunningOperation, error) {
			return jobs.Delete(parent + "/jobs/batch").ValidateOnly(v).Context(ctx).Do()
		}},
	} {
		for _, validateOnly := range []bool{true, false} {
			op, err := del.call(validateOnly)
			if err != nil {
				t.Fatalf("delete %s: %v", del.name, err)
			}

			var got struct{ DeleteTime, ExpireTime time.Time }
			decodeOpResponse(t, op, &got)

			if validateOnly {
				if !got.DeleteTime.IsZero() || !got.ExpireTime.IsZero() {
					t.Errorf("validate-only delete of %s = %+v, want no deletion times", del.name, got)
				}
			} else if got.DeleteTime.IsZero() || !got.ExpireTime.After(got.DeleteTime) {
				t.Errorf("deleted %s = %+v, want a deleteTime and a later expireTime", del.name, got)
			}
		}
	}
}

// TestSDKRevisionLogURIAndObservedGeneration pins GCP-146: a revision reports the
// generation it serves and where its logs are.
func TestSDKRevisionLogURIAndObservedGeneration(t *testing.T) {
	svc := newRun(t, nil)
	revisions := svc.Projects.Locations.Services.Revisions

	createWebService(t, svc, sdkService())

	list, err := revisions.List(parent + "/services/web").Do()
	if err != nil || len(list.Revisions) != 1 {
		t.Fatalf("revisions = %+v err=%v, want 1", list, err)
	}

	got, err := revisions.Get(list.Revisions[0].Name).Do()
	if err != nil {
		t.Fatal(err)
	}

	for _, rev := range []*run.GoogleCloudRunV2Revision{list.Revisions[0], got} {
		if rev.ObservedGeneration != rev.Generation || rev.ObservedGeneration == 0 {
			t.Errorf("observedGeneration = %d, want the generation %d", rev.ObservedGeneration, rev.Generation)
		}

		for _, want := range []string{"https://console.cloud.google.com/logs/", "project=" + project, "/service_name/web/", lastSeg(rev.Name)} {
			if !strings.Contains(rev.LogUri, want) {
				t.Errorf("logUri = %q, want it to contain %q", rev.LogUri, want)
			}
		}
	}
}

// TestSDKIamPolicyGoesWithItsResource pins GCP-150: a service or job recreated
// under the name of a deleted one starts with no IAM policy, whichever API
// deleted it. A validateOnly delete keeps the policy.
func TestSDKIamPolicyGoesWithItsResource(t *testing.T) {
	svc, url := newRunWithURL(t)
	services, jobs := svc.Projects.Locations.Services, svc.Projects.Locations.Jobs

	set := &run.GoogleIamV1SetIamPolicyRequest{Policy: &run.GoogleIamV1Policy{
		Bindings: []*run.GoogleIamV1Binding{{Role: "roles/run.invoker", Members: []string{"allUsers"}}},
	}}

	kinds := []struct {
		resource, v1 string
		create       func() error
		set          func() error
		remove       func(validateOnly bool) error
		bindings     func() (int, error)
	}{
		{
			resource: "service", v1: "/apis/serving.knative.dev/v1/namespaces/" + project + "/services/web",
			create: func() error { _, err := services.Create(parent, sdkService()).ServiceId("web").Do(); return err },
			set:    func() error { _, err := services.SetIamPolicy(parent+"/services/web", set).Do(); return err },
			remove: func(dry bool) error {
				_, err := services.Delete(parent + "/services/web").ValidateOnly(dry).Do()
				return err
			},
			bindings: func() (int, error) {
				p, err := services.GetIamPolicy(parent + "/services/web").Do()
				if err != nil {
					return 0, err
				}

				return len(p.Bindings), nil
			},
		},
		{
			resource: "job", v1: "/apis/run.googleapis.com/v1/namespaces/" + project + "/jobs/batch",
			create: func() error { _, err := jobs.Create(parent, sdkJob()).JobId("batch").Do(); return err },
			set:    func() error { _, err := jobs.SetIamPolicy(parent+"/jobs/batch", set).Do(); return err },
			remove: func(dry bool) error { _, err := jobs.Delete(parent + "/jobs/batch").ValidateOnly(dry).Do(); return err },
			bindings: func() (int, error) {
				p, err := jobs.GetIamPolicy(parent + "/jobs/batch").Do()
				if err != nil {
					return 0, err
				}

				return len(p.Bindings), nil
			},
		},
	}

	for _, k := range kinds {
		removeV1 := func(query string) error {
			if code, body := rawCall(t, http.MethodDelete, url+k.v1+query, ""); code != http.StatusOK {
				return errors.New(body)
			}

			return nil
		}

		for _, api := range []struct {
			name        string
			dry, remove func() error
		}{
			{"v2", func() error { return k.remove(true) }, func() error { return k.remove(false) }},
			{"v1", func() error { return removeV1("?dryRun=all") }, func() error { return removeV1("") }},
		} {
			t.Run(k.resource+" deleted by "+api.name, func(t *testing.T) {
				for _, step := range []func() error{k.create, k.set, api.dry} {
					if err := step(); err != nil {
						t.Fatal(err)
					}
				}

				if n, err := k.bindings(); err != nil || n != 1 {
					t.Fatalf("bindings after a dry run delete = %d err=%v, want 1", n, err)
				}

				for _, step := range []func() error{api.remove, k.create} {
					if err := step(); err != nil {
						t.Fatal(err)
					}
				}

				if n, err := k.bindings(); err != nil || n != 0 {
					t.Errorf("bindings of the recreated %s = %d err=%v, want 0", k.resource, n, err)
				}

				if err := k.remove(false); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

// TestSDKListServicesRejectsWildcardLocation pins GCP-155: a v2 services list
// names one region, unlike the v1 list and the lists below a service.
func TestSDKListServicesRejectsWildcardLocation(t *testing.T) {
	svc, url := newRunWithURL(t)
	services := svc.Projects.Locations.Services

	createWebService(t, svc, sdkService())

	_, err := services.List("projects/" + project + "/locations/-").Do()
	wantInvalidArgument(t, err, `cannot be the "-" wildcard`)

	list, err := services.List(parent).Do()
	if err != nil || len(list.Services) != 1 {
		t.Fatalf("list of one region = %+v err=%v, want 1 service", list, err)
	}

	list, err = services.List("projects/" + project + "/locations/europe-west1").Do()
	if err != nil || len(list.Services) != 0 {
		t.Fatalf("list of another region = %+v err=%v, want none", list, err)
	}

	code, body := call(t, http.MethodGet, url+"/v1/projects/"+project+"/locations/-/services", "run.googleapis.com", "")
	if code != http.StatusOK || !strings.Contains(body, `"name":"web"`) {
		t.Errorf("v1 list of every region = %d %s, want web", code, body)
	}
}
