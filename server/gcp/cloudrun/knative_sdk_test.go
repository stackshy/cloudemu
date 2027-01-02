package cloudrun_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	runv1 "google.golang.org/api/run/v1"
	run "google.golang.org/api/run/v2"

	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

func v1Client(t *testing.T, url string) *runv1.APIService {
	t.Helper()

	svc, err := runv1.NewService(context.Background(), option.WithEndpoint(url), option.WithoutAuthentication())
	if err != nil {
		t.Fatalf("runv1.NewService: %v", err)
	}

	return svc
}

func knSpec(image string) *runv1.Service {
	return &runv1.Service{
		ApiVersion: "serving.knative.dev/v1",
		Kind:       "Service",
		Metadata:   &runv1.ObjectMeta{Name: "kn", Annotations: map[string]string{"run.googleapis.com/ingress": "internal"}},
		Spec: &runv1.ServiceSpec{Template: &runv1.RevisionTemplate{
			Metadata: &runv1.ObjectMeta{Annotations: map[string]string{"autoscaling.knative.dev/maxScale": "3"}},
			Spec: &runv1.RevisionSpec{Containers: []*runv1.Container{{
				Image: image,
				Env: []*runv1.EnvVar{{Name: "S", ValueFrom: &runv1.EnvVarSource{
					SecretKeyRef: &runv1.SecretKeySelector{Name: "sec", Key: "latest"},
				}}},
			}}},
		}},
	}
}

func TestSDKKnativeServiceLifecycle(t *testing.T) {
	v2, url := newRunWithURL(t)
	v1 := v1Client(t, url)
	ctx := context.Background()
	ns := "namespaces/" + project

	created, err := v1.Namespaces.Services.Create(ns, knSpec("img:v1")).Context(ctx).Do()
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	if created.Status.Url == "" || created.Status.ObservedGeneration != created.Metadata.Generation ||
		created.Spec.Template.Metadata.Annotations["autoscaling.knative.dev/maxScale"] != "3" {
		t.Fatalf("created = %+v", created)
	}

	got, err := v2.Projects.Locations.Services.Get(parent + "/services/kn").Context(ctx).Do()
	if err != nil || got.Ingress != "INGRESS_TRAFFIC_INTERNAL_ONLY" || got.Template.Scaling.MaxInstanceCount != 3 ||
		got.Template.Containers[0].Env[0].ValueSource.SecretKeyRef.Secret != "sec" {
		t.Fatalf("v2 view = %+v err=%v", got, err)
	}

	stale := knSpec("img:v2")
	stale.Metadata.ResourceVersion = "nope"
	_, err = v1.Namespaces.Services.ReplaceService(ns+"/services/kn", stale).Context(ctx).Do()
	wantAPIError(t, err, http.StatusConflict, "etag")

	if _, err = v1.Namespaces.Services.ReplaceService(ns+"/services/kn", knSpec("img:v2")).Context(ctx).Do(); err != nil {
		t.Fatalf("replace: %v", err)
	}

	revs, err := v1.Namespaces.Revisions.List(ns).LabelSelector("serving.knative.dev/service = kn").Context(ctx).Do()
	if err != nil || len(revs.Items) != 2 {
		t.Fatalf("revisions = %v err=%v", revs, err)
	}

	list, err := v1.Projects.Locations.Services.List(parent).Context(ctx).Do()
	if err == nil && len(list.Items) != 1 {
		t.Logf("unhinted v1 project list is owned by another service: %v", list)
	}

	policy := &runv1.SetIamPolicyRequest{Policy: &runv1.Policy{Bindings: []*runv1.Binding{
		{Role: "roles/run.invoker", Members: []string{"allUsers"}},
	}}}
	if _, err = v1.Projects.Locations.Services.SetIamPolicy(parent+"/services/kn", policy).Context(ctx).Do(); err != nil {
		t.Fatalf("setIamPolicy: %v", err)
	}

	if _, err = v1.Namespaces.Services.Delete(ns + "/services/kn").Context(ctx).Do(); err != nil {
		t.Fatalf("delete: %v", err)
	}

	_, err = v1.Namespaces.Services.Get(ns + "/services/kn").Context(ctx).Do()
	wantAPIError(t, err, http.StatusNotFound, "not found")
}

func TestSDKKnativeJobLifecycle(t *testing.T) {
	_, url := newRunWithURL(t)
	v1 := v1Client(t, url)
	ctx := context.Background()
	ns := "namespaces/" + project

	job := &runv1.Job{
		ApiVersion: "run.googleapis.com/v1", Kind: "Job", Metadata: &runv1.ObjectMeta{Name: "kj"},
		Spec: &runv1.JobSpec{Template: &runv1.ExecutionTemplateSpec{Spec: &runv1.ExecutionSpec{
			TaskCount: 2,
			Template: &runv1.TaskTemplateSpec{Spec: &runv1.TaskSpec{
				Containers: []*runv1.Container{{Image: "busybox"}},
			}},
		}}},
	}

	if _, err := v1.Namespaces.Jobs.Create(ns, job).Context(ctx).Do(); err != nil {
		t.Fatalf("create: %v", err)
	}

	if _, err := v1.Namespaces.Jobs.ReplaceJob(ns+"/jobs/kj", job).Context(ctx).Do(); err != nil {
		t.Fatalf("replace: %v", err)
	}

	exec, err := v1.Namespaces.Jobs.Run(ns+"/jobs/kj", &runv1.RunJobRequest{}).Context(ctx).Do()
	if err != nil || exec.Status.SucceededCount != 2 {
		t.Fatalf("run = %+v err=%v", exec, err)
	}

	name := ns + "/executions/" + exec.Metadata.Name
	if _, err = v1.Namespaces.Executions.Cancel(name, &runv1.CancelExecutionRequest{}).Context(ctx).Do(); err != nil {
		t.Fatalf("cancel: %v", err)
	}

	tasks, err := v1.Namespaces.Tasks.List(ns).LabelSelector("run.googleapis.com/execution=" + exec.Metadata.Name).
		Context(ctx).Do()
	if err != nil || len(tasks.Items) != 2 {
		t.Fatalf("tasks = %v err=%v", tasks, err)
	}

	if _, err = v1.Namespaces.Executions.Delete(name).Context(ctx).Do(); err != nil {
		t.Fatalf("delete execution: %v", err)
	}

	if _, err = v1.Namespaces.Jobs.Delete(ns + "/jobs/kj").Context(ctx).Do(); err != nil {
		t.Fatalf("delete job: %v", err)
	}
}

func TestSDKOperationsAndEtag(t *testing.T) {
	v2, _ := newRunWithURL(t)
	ctx := context.Background()
	services := v2.Projects.Locations.Services

	op, err := services.Create(parent, sdkService()).ServiceId("web").Context(ctx).Do()
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	list, err := v2.Projects.Locations.Operations.List(parent).Context(ctx).Do()
	if err != nil || len(list.Operations) != 1 || list.Operations[0].Name != op.Name {
		t.Fatalf("operations = %v err=%v", list, err)
	}

	waited, err := v2.Projects.Locations.Operations.Wait(op.Name, &run.GoogleLongrunningWaitOperationRequest{}).Context(ctx).Do()
	if err != nil || !waited.Done {
		t.Fatalf("wait = %v err=%v", waited, err)
	}

	_, err = services.Delete(parent + "/services/web").Etag("stale").Context(ctx).Do()
	wantAPIError(t, err, http.StatusConflict, "etag")

	other, err := services.List("projects/" + project + "/locations/europe-west1").Context(ctx).Do()
	if err != nil || len(other.Services) != 0 {
		t.Fatalf("other region list = %v err=%v", other, err)
	}
}

func TestSDKTestIamPermissionsOnMissingService(t *testing.T) {
	v2, _ := newRunWithURL(t)

	resp, err := v2.Projects.Locations.Services.TestIamPermissions(parent+"/services/none",
		&run.GoogleIamV1TestIamPermissionsRequest{Permissions: []string{"run.services.get"}}).Context(context.Background()).Do()
	if err != nil || len(resp.Permissions) != 0 {
		t.Fatalf("resp = %v err=%v", resp, err)
	}
}

// gcloud and the v1 Terraform resource send system-namespace metadata, which
// only the v2 API rejects.
func TestSDKKnativeAcceptsSystemMetadata(t *testing.T) {
	v2, url := newRunWithURL(t)
	v1 := v1Client(t, url)
	ctx := context.Background()
	ns := "namespaces/" + project

	const clientName = "run.googleapis.com/client-name"

	svc := knSpec("img:v1")
	svc.Metadata.Annotations[clientName] = "gcloud"
	svc.Spec.Template.Metadata.Annotations[clientName] = "gcloud"
	svc.Spec.Template.Metadata.Labels = map[string]string{"client.knative.dev/nonce": "abc"}

	created, err := v1.Namespaces.Services.Create(ns, svc).Context(ctx).Do()
	if err != nil {
		t.Fatalf("create service: %v", err)
	}

	if created.Metadata.Annotations[clientName] != "gcloud" ||
		created.Spec.Template.Metadata.Labels["client.knative.dev/nonce"] != "abc" {
		t.Fatalf("created = %+v, template = %+v", created.Metadata, created.Spec.Template.Metadata)
	}

	if _, err = v1.Namespaces.Services.ReplaceService(ns+"/services/kn", created).Context(ctx).Do(); err != nil {
		t.Fatalf("replace service: %v", err)
	}

	// A v2 patch keeps what v1 stored, but cannot add to it.
	services := v2.Projects.Locations.Services
	if _, err = services.Patch(parent+"/services/kn", &run.GoogleCloudRunV2Service{Description: "d"}).
		UpdateMask("description").Context(ctx).Do(); err != nil {
		t.Fatalf("v2 patch: %v", err)
	}

	_, err = services.Patch(parent+"/services/kn", &run.GoogleCloudRunV2Service{
		Annotations: map[string]string{clientName: "other"},
	}).UpdateMask("annotations").Context(ctx).Do()
	wantAPIError(t, err, http.StatusBadRequest, "reserved namespace")

	job := &runv1.Job{
		ApiVersion: "run.googleapis.com/v1", Kind: "Job",
		Metadata: &runv1.ObjectMeta{Name: "kj", Annotations: map[string]string{clientName: "gcloud"}},
		Spec: &runv1.JobSpec{Template: &runv1.ExecutionTemplateSpec{Spec: &runv1.ExecutionSpec{
			Template: &runv1.TaskTemplateSpec{Spec: &runv1.TaskSpec{Containers: []*runv1.Container{{Image: "busybox"}}}},
		}}},
	}

	if _, err = v1.Namespaces.Jobs.Create(ns, job).Context(ctx).Do(); err != nil {
		t.Fatalf("create job: %v", err)
	}

	if _, err = v1.Namespaces.Jobs.ReplaceJob(ns+"/jobs/kj", job).Context(ctx).Do(); err != nil {
		t.Fatalf("replace job: %v", err)
	}

	jobs := v2.Projects.Locations.Jobs

	v2Job, err := jobs.Get(parent + "/jobs/kj").Context(ctx).Do()
	if err != nil {
		t.Fatalf("v2 get job: %v", err)
	}

	if _, err = jobs.Patch(parent+"/jobs/kj", v2Job).Context(ctx).Do(); err != nil {
		t.Fatalf("v2 patch job: %v", err)
	}
}

// TestSDKKnativeTaskRunningState pins GCP-147: a v1 task carries its state in
// the run.googleapis.com/runningState label, and labelSelector finds tasks by it
// in the documented form and in the "in (...)" form gcloud sends.
func TestSDKKnativeTaskRunningState(t *testing.T) {
	v2, url := newRunWithURL(t)
	v1 := v1Client(t, url)
	ctx := context.Background()

	if _, err := v2.Projects.Locations.Jobs.Create(parent, jobWith(2, 0, "busybox")).JobId("batch").Context(ctx).Do(); err != nil {
		t.Fatal(err)
	}

	if _, err := v2.Projects.Locations.Jobs.Run(parent+"/jobs/batch", &run.GoogleCloudRunV2RunJobRequest{}).Context(ctx).Do(); err != nil {
		t.Fatal(err)
	}

	const state = "run.googleapis.com/runningState"

	for selector, want := range map[string]int{
		"":                                   2,
		state + "=Succeeded":                 2,
		state + "=Failed":                    0,
		state + " in (Succeeded)":            2,
		state + " in (Failed,Cancelled)":     0,
		state + " notin (Succeeded, Failed)": 0,
		state + " notIn (Failed)":            2,
		"run.googleapis.com/job = batch," + state + " in (Succeeded,Failed,Cancelled)":  2,
		"run.googleapis.com/job = absent," + state + " in (Succeeded,Failed,Cancelled)": 0,
	} {
		list, err := v1.Namespaces.Tasks.List("namespaces/" + project).LabelSelector(selector).Context(ctx).Do()
		if err != nil || len(list.Items) != want {
			t.Errorf("tasks for %q = %+v err=%v, want %d", selector, list, err, want)
			continue
		}

		for _, task := range list.Items {
			if got := task.Metadata.Labels[state]; got != "Succeeded" {
				t.Errorf("task %s label %s = %q, want Succeeded", task.Metadata.Name, state, got)
			}
		}
	}
}

// TestSDKKnativeManifestIdentity pins GCP-158: a v1 service manifest must have
// the documented apiVersion and kind, the namespace of the request's project (by
// ID or number) and, on replace, the name of the service it replaces.
func TestSDKKnativeManifestIdentity(t *testing.T) {
	cloud := cloudemu.NewGCP(config.WithGCPProjects(project))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{CloudRun: cloud.CloudRun}))
	t.Cleanup(ts.Close)

	services := v1Client(t, ts.URL).Namespaces.Services
	ctx := context.Background()
	ns := "namespaces/" + project
	number := cloud.ResourceManager.NumberForID(project)

	bad := []struct {
		name, want string
		edit       func(*runv1.Service)
	}{
		{"kind", `"Service"`, func(s *runv1.Service) { s.Kind = "Pod" }},
		{"no kind", "kind", func(s *runv1.Service) { s.Kind = "" }},
		{"apiVersion", `"serving.knative.dev/v1"`, func(s *runv1.Service) { s.ApiVersion = "v1" }},
		{"no apiVersion", "apiVersion", func(s *runv1.Service) { s.ApiVersion = "" }},
		{"namespace", `"otherproj"`, func(s *runv1.Service) { s.Metadata.Namespace = "otherproj" }},
		{"foreign number", "metadata.namespace", func(s *runv1.Service) { s.Metadata.Namespace = number + "1" }},
	}

	for _, tt := range bad {
		m := knSpec("img:v1")
		tt.edit(m)

		_, err := services.Create(ns, m).Context(ctx).Do()
		if !isAPIError(err, http.StatusBadRequest, tt.want) {
			t.Errorf("create with bad %s: err = %v, want 400 naming %s", tt.name, err, tt.want)
		}
	}

	if svcs, err := cloud.CloudRun.ListServices(ctx); err != nil || len(svcs) != 0 {
		t.Fatalf("services after rejected creates = %v err=%v", svcs, err)
	}

	valid := knSpec("img:v1")
	valid.Metadata.Namespace = project

	if _, err := services.Create(ns, valid).Context(ctx).Do(); err != nil {
		t.Fatalf("create with the project ID as namespace: %v", err)
	}

	bad = append(bad, struct {
		name, want string
		edit       func(*runv1.Service)
	}{"name", `"another-name"`, func(s *runv1.Service) { s.Metadata.Name = "another-name" }})

	for _, tt := range bad {
		m := knSpec("img:v2")
		tt.edit(m)

		_, err := services.ReplaceService(ns+"/services/kn", m).Context(ctx).Do()
		if !isAPIError(err, http.StatusBadRequest, tt.want) {
			t.Errorf("replace with bad %s: err = %v, want 400 naming %s", tt.name, err, tt.want)
		}
	}

	valid = knSpec("img:v2")
	valid.Metadata.Namespace = number

	got, err := services.ReplaceService(ns+"/services/kn", valid).Context(ctx).Do()
	if err != nil || got.Metadata.Generation != 2 {
		t.Fatalf("replace with the project number as namespace = %+v err=%v, want generation 2", got, err)
	}
}

// TestSDKKnativeNamespaceByNumber reads a service made under the project ID
// through the namespace of the project number.
func TestSDKKnativeNamespaceByNumber(t *testing.T) {
	cloud := cloudemu.NewGCP(config.WithGCPProjects(project))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{CloudRun: cloud.CloudRun, ResourceManager: cloud.ResourceManager}))
	t.Cleanup(ts.Close)

	services := v1Client(t, ts.URL).Namespaces.Services
	ctx := context.Background()

	if _, err := services.Create("namespaces/"+project, knSpec("img:v1")).Context(ctx).Do(); err != nil {
		t.Fatalf("create: %v", err)
	}

	list, err := services.List("namespaces/" + cloud.ResourceManager.NumberForID(project)).Context(ctx).Do()
	if err != nil || len(list.Items) != 1 {
		t.Fatalf("list by number = %+v, err = %v, want one service", list, err)
	}
}
