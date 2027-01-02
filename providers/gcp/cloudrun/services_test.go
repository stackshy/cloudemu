package cloudrun

import (
	"context"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
)

func svcCfg() driver.ServiceConfig {
	return driver.ServiceConfig{
		Name:           "web",
		Location:       "us-central1",
		ServiceAccount: "web@demo.iam.gserviceaccount.com",
		Timeout:        "300s",
		Scaling:        &driver.ServiceScaling{MinInstanceCount: 1, MaxInstanceCount: 3},
		Containers:     []driver.Container{{Image: "gcr.io/demo/web:v1", Ports: []driver.ContainerPort{{ContainerPort: 8080}}}},
	}
}

func TestCreateServiceReconciles(t *testing.T) {
	m := newMock(t, nil)
	ctx := context.Background()

	svc, err := m.CreateService(ctx, svcCfg())
	if err != nil {
		t.Fatalf("CreateService: %v", err)
	}

	if svc.UID == "" || svc.Generation != 1 || svc.ObservedGeneration != 1 {
		t.Fatalf("unexpected service: %+v", svc)
	}

	if !strings.HasPrefix(svc.URI, "https://web-") || !strings.HasSuffix(svc.URI, ".us-central1.run.app") {
		t.Fatalf("uri = %q", svc.URI)
	}

	if !strings.HasPrefix(svc.LatestReadyRevision, "web-00001-") {
		t.Fatalf("latestReadyRevision = %q", svc.LatestReadyRevision)
	}

	if len(svc.Traffic) != 1 || svc.Traffic[0].Percent != 100 {
		t.Fatalf("traffic = %+v", svc.Traffic)
	}

	if svc.TerminalCondition == nil || svc.TerminalCondition.State != "CONDITION_SUCCEEDED" {
		t.Fatalf("terminalCondition = %+v", svc.TerminalCondition)
	}

	got, err := m.GetService(ctx, "web")
	if err != nil {
		t.Fatalf("GetService: %v", err)
	}

	if len(got.Containers) != 1 || len(got.Containers[0].Ports) != 1 || got.Containers[0].Ports[0].ContainerPort != 8080 {
		t.Fatalf("container ports lost on round-trip: %+v", got.Containers)
	}

	if _, err := m.CreateService(ctx, svcCfg()); !cerrors.IsAlreadyExists(err) {
		t.Fatalf("duplicate create err = %v, want AlreadyExists", err)
	}
}

func TestUpdateServiceMaterializesRevision(t *testing.T) {
	m := newMock(t, nil)
	ctx := context.Background()

	if _, err := m.CreateService(ctx, svcCfg()); err != nil {
		t.Fatalf("CreateService: %v", err)
	}

	cfg := svcCfg()
	cfg.Containers[0].Image = "gcr.io/demo/web:v2"

	svc, err := m.UpdateService(ctx, cfg)
	if err != nil {
		t.Fatalf("UpdateService: %v", err)
	}

	if svc.Generation != 2 || !strings.HasPrefix(svc.LatestReadyRevision, "web-00002-") {
		t.Fatalf("after update gen=%d rev=%q", svc.Generation, svc.LatestReadyRevision)
	}

	revs, err := m.ListRevisions(ctx, "web")
	if err != nil || len(revs) != 2 {
		t.Fatalf("ListRevisions: got %d err=%v", len(revs), err)
	}

	if _, err := m.UpdateService(ctx, driver.ServiceConfig{Name: "ghost"}); !cerrors.IsNotFound(err) {
		t.Fatalf("update missing err = %v, want NotFound", err)
	}
}

func TestDeleteServiceRemovesRevisions(t *testing.T) {
	m := newMock(t, nil)
	ctx := context.Background()

	if _, err := m.CreateService(ctx, svcCfg()); err != nil {
		t.Fatalf("CreateService: %v", err)
	}

	if err := m.DeleteService(ctx, "web"); err != nil {
		t.Fatalf("DeleteService: %v", err)
	}

	if _, err := m.GetService(ctx, "web"); !cerrors.IsNotFound(err) {
		t.Fatalf("GetService after delete err = %v, want NotFound", err)
	}

	if _, err := m.ListRevisions(ctx, "web"); !cerrors.IsNotFound(err) {
		t.Fatalf("ListRevisions after delete err = %v, want NotFound", err)
	}
}

func TestUpdateJobBumpsGeneration(t *testing.T) {
	m := newMock(t, nil)
	ctx := context.Background()

	if _, err := m.CreateJob(ctx, jobCfg()); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	cfg := jobCfg()
	cfg.MaxRetries = 7
	cfg.Timeout = "600s"

	job, err := m.UpdateJob(ctx, cfg)
	if err != nil {
		t.Fatalf("UpdateJob: %v", err)
	}

	if job.Generation != 2 || job.MaxRetries != 7 || job.Timeout != "600s" {
		t.Fatalf("after update: gen=%d maxRetries=%d timeout=%q", job.Generation, job.MaxRetries, job.Timeout)
	}

	if _, err := m.UpdateJob(ctx, driver.JobConfig{Name: "ghost"}); !cerrors.IsNotFound(err) {
		t.Fatalf("update missing err = %v, want NotFound", err)
	}
}

func TestListExecutionsFiltersByJob(t *testing.T) {
	m := newMock(t, nil)
	ctx := context.Background()

	if _, err := m.CreateJob(ctx, jobCfg()); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	if _, err := m.RunJob(ctx, "batch"); err != nil {
		t.Fatalf("RunJob: %v", err)
	}

	execs, err := m.ListExecutions(ctx, "batch")
	if err != nil || len(execs) != 1 {
		t.Fatalf("ListExecutions: got %d err=%v", len(execs), err)
	}

	if execs[0].JobName != "batch" {
		t.Fatalf("execution jobName = %q", execs[0].JobName)
	}

	if _, err := m.ListExecutions(ctx, "ghost"); !cerrors.IsNotFound(err) {
		t.Fatalf("ListExecutions missing job err = %v, want NotFound", err)
	}
}

func TestDefaultMaxInstanceCount(t *testing.T) {
	m := newMock(t, nil)
	ctx := context.Background()

	cfg := svcCfg()
	cfg.Scaling = nil

	svc, err := m.CreateService(ctx, cfg)
	requireNoError(t, err)

	if svc.Scaling == nil || svc.Scaling.MaxInstanceCount != 100 {
		t.Fatalf("service scaling = %+v, want maxInstanceCount=100", svc.Scaling)
	}

	got, err := m.GetService(ctx, "web")
	requireNoError(t, err)

	if got.Scaling == nil || got.Scaling.MaxInstanceCount != 100 {
		t.Fatalf("get service scaling = %+v, want maxInstanceCount=100", got.Scaling)
	}

	rev, err := m.GetRevision(ctx, got.LatestReadyRevision)
	requireNoError(t, err)

	if rev.Scaling == nil || rev.Scaling.MaxInstanceCount != 100 {
		t.Fatalf("revision scaling = %+v, want maxInstanceCount=100", rev.Scaling)
	}

	// Explicit maxInstanceCount is preserved; minInstanceCount alone gets default 100.
	minOnly := svcCfg()
	minOnly.Name = "min-only"
	minOnly.Scaling = &driver.ServiceScaling{MinInstanceCount: 2}

	s2, err := m.CreateService(ctx, minOnly)
	requireNoError(t, err)

	if s2.Scaling == nil || s2.Scaling.MinInstanceCount != 2 || s2.Scaling.MaxInstanceCount != 100 {
		t.Fatalf("min-only scaling = %+v, want min=2 max=100", s2.Scaling)
	}

	// minInstanceCount above the default maxInstanceCount is rejected.
	tooHigh := svcCfg()
	tooHigh.Name = "too-high"
	tooHigh.Scaling = &driver.ServiceScaling{MinInstanceCount: 150}
	_, err = m.CreateService(ctx, tooHigh)
	wantCode(t, err, cerrors.InvalidArgument, "maxInstanceCount")
}

func TestUpdateJobAllowMissing(t *testing.T) {
	m := newMock(t, nil)
	ctx := context.Background()

	cfg := jobCfg()
	cfg.Name = "created-by-patch"
	cfg.AllowMissing = true

	job, err := m.UpdateJob(ctx, cfg)
	requireNoError(t, err)

	if job.Name != "created-by-patch" || job.Generation != 1 || job.MaxRetries != defaultMaxRetries || job.Timeout != defaultJobTimeout {
		t.Fatalf("created job = %+v", job)
	}

	got, err := m.GetJob(ctx, "created-by-patch")
	requireNoError(t, err)

	if got.UID != job.UID {
		t.Fatalf("persisted UID = %q, want %q", got.UID, job.UID)
	}

	// Patching an existing job with allowMissing=true updates in place.
	cfg.TaskCount = 4
	updated, err := m.UpdateJob(ctx, cfg)
	requireNoError(t, err)

	if updated.Generation != 2 || updated.TaskCount != 4 || updated.UID != job.UID {
		t.Fatalf("updated job = %+v", updated)
	}

	// validateOnly=true with allowMissing=true does not persist.
	dryRun := jobCfg()
	dryRun.Name = "dry-run-job"
	dryRun.AllowMissing = true
	dryRun.ValidateOnly = true
	_, err = m.UpdateJob(ctx, dryRun)
	requireNoError(t, err)

	if _, err := m.GetJob(ctx, "dry-run-job"); !cerrors.IsNotFound(err) {
		t.Fatalf("validateOnly allowMissing persisted job: %v", err)
	}
}

func TestUpdateByBareNameChecksManifestAgainstItsProject(t *testing.T) {
	ctx := context.Background()
	m := New(config.NewOptions(config.WithProjectID("home")))
	cfg := driver.ServiceConfig{
		Name: "web", Containers: []driver.Container{{Image: "i"}},
		Manifest: &driver.ServiceManifest{APIVersion: "serving.knative.dev/v1", Kind: "Service", Namespace: "home"},
	}

	_, err := m.CreateService(ctx, cfg)
	requireNoError(t, err)

	_, err = m.UpdateService(ctx, cfg)
	requireNoError(t, err)

	cfg.Name, cfg.AllowMissing = "other", true
	cfg.Manifest.Name = ""

	_, err = m.UpdateService(ctx, cfg)
	requireNoError(t, err)
}

func TestNestedTemplatePatchCutsRevision(t *testing.T) {
	ctx := context.Background()
	m := newMock(t, nil)
	cfg := driver.ServiceConfig{
		Name: "web", Containers: []driver.Container{{Image: "i"}},
		Scaling: &driver.ServiceScaling{MaxInstanceCount: 3},
	}

	before, err := m.CreateService(ctx, cfg)
	requireNoError(t, err)

	cfg.Scaling = &driver.ServiceScaling{MaxInstanceCount: 4}
	cfg.UpdateMask = []string{"template.scaling.maxInstanceCount"}

	after, err := m.UpdateService(ctx, cfg)
	requireNoError(t, err)

	if after.LatestCreatedRevision == before.LatestCreatedRevision {
		t.Fatalf("revision %s did not change", after.LatestCreatedRevision)
	}
}

func TestRevisionLogURINamesTheRegion(t *testing.T) {
	uri := revisionLogURI(&driver.Revision{Name: "r", Service: "s", Project: "p", Location: "europe-west1"})
	if !strings.Contains(uri, url.QueryEscape(`resource.labels.location="europe-west1"`)) {
		t.Fatalf("log URI %s does not filter by location", uri)
	}
}

func TestV1ReplaceKeepsWhatV1CannotSay(t *testing.T) {
	ctx := context.Background()
	m := newMock(t, nil)
	sshOn := true
	stored := driver.ServiceConfig{
		Name: "web",
		Settings: driver.ServiceSettings{
			BuildConfig: &driver.BuildConfig{FunctionTarget: "f"}, SSHEnabled: &sshOn,
			MultiRegionSettings: &driver.MultiRegionSettings{Regions: []string{"us-central1"}},
		},
		Template: driver.RevisionSettings{TaskSettings: driver.TaskSettings{Volumes: []driver.Volume{
			{Name: "cloudsql", EmptyDir: &driver.EmptyDirVolumeSource{Medium: "MEMORY"}},
			{Name: "db", CloudSQLInstance: &driver.CloudSQLInstance{Instances: []string{"p:r:i"}}},
		}}},
		Containers: []driver.Container{
			{Name: "app", Image: "i", Ports: []driver.ContainerPort{{ContainerPort: 80}},
				VolumeMounts: []driver.VolumeMount{{Name: "cloudsql", MountPath: "/tmp/x"}}},
			{Name: "side", Image: "i", VolumeMounts: []driver.VolumeMount{{Name: "db", MountPath: "/cloudsql"}}},
		},
	}

	before, err := m.CreateService(ctx, stored)
	requireNoError(t, err)

	// What a v1 read and replace sends: one volume named cloudsql, mounted in the first container.
	replace := stored
	replace.KnativeAPI = true
	replace.Settings = driver.ServiceSettings{}
	replace.Template.Volumes = []driver.Volume{
		stored.Template.Volumes[0],
		{Name: "cloudsql", CloudSQLInstance: &driver.CloudSQLInstance{Instances: []string{"p:r:i"}}},
	}
	replace.Containers = []driver.Container{stored.Containers[0], {Name: "side", Image: "i"}}
	replace.Containers[0].VolumeMounts = []driver.VolumeMount{
		{Name: "cloudsql", MountPath: "/tmp/x"}, {Name: "cloudsql", MountPath: "/cloudsql"},
	}

	after, err := m.UpdateService(ctx, replace)
	requireNoError(t, err)

	if !reflect.DeepEqual(after.Settings, before.Settings) {
		t.Errorf("settings = %+v, want %+v", after.Settings, before.Settings)
	}

	if !reflect.DeepEqual(after.Template, before.Template) {
		t.Errorf("volumes = %+v, want %+v", after.Template.Volumes, before.Template.Volumes)
	}

	for i := range before.Containers {
		if !reflect.DeepEqual(after.Containers[i].VolumeMounts, before.Containers[i].VolumeMounts) {
			t.Errorf("%s mounts = %+v, want %+v", before.Containers[i].Name,
				after.Containers[i].VolumeMounts, before.Containers[i].VolumeMounts)
		}
	}
}

func TestDisabledDefaultURIServesNoHost(t *testing.T) {
	ctx := context.Background()
	m := newMock(t, nil)

	svc, err := m.CreateService(ctx, driver.ServiceConfig{
		Name: "web", Containers: []driver.Container{{Image: "i"}},
		Settings: driver.ServiceSettings{DefaultURIDisabled: true},
	})
	requireNoError(t, err)

	_, err = m.FindServiceByHost(ctx, uriHost(svc.URI))
	wantCode(t, err, cerrors.NotFound, "no Cloud Run service")
}

func TestTriggerServiceStaysInItsProject(t *testing.T) {
	ctx := context.Background()
	m := New(config.NewOptions(config.WithProjectID("home")))

	for _, project := range []string{"home", "p2"} {
		_, err := m.CreateService(ctx, driver.ServiceConfig{
			Name: "dup", Project: project, Containers: []driver.Container{{Image: "i"}},
		})
		requireNoError(t, err)
	}

	svc, err := m.GetTriggerService(ctx, "p2", "", "dup")
	requireNoError(t, err)

	if svc.Project != "p2" {
		t.Errorf("project = %s, want p2", svc.Project)
	}

	_, err = m.GetTriggerService(ctx, "p2", "us-central1", "projects/home/locations/us-central1/services/dup")
	wantCode(t, err, cerrors.NotFound, "dup")
}

// A same-named service that appears in the default project while the update is
// under way must not become its target.
func TestUpdateWritesTheServiceItChecked(t *testing.T) {
	ctx := context.Background()
	m := New(config.NewOptions(config.WithProjectID("home")))
	cfg := driver.ServiceConfig{Name: "web", Project: "p2", Containers: []driver.Container{{Image: "i"}}}

	_, err := m.CreateService(ctx, cfg)
	requireNoError(t, err)

	// The lookup of a project number runs between the choice of the target and the write.
	m.SetProjectNumbers(func(id string) string {
		_, createErr := m.CreateService(ctx, driver.ServiceConfig{Name: "web", Containers: cfg.Containers})
		if createErr != nil && !cerrors.IsAlreadyExists(createErr) {
			t.Errorf("create: %v", createErr)
		}

		return map[string]string{"p2": "123"}[id]
	})

	cfg.Project, cfg.Description = "", "new"
	cfg.Manifest = &driver.ServiceManifest{APIVersion: manifestAPIVersion, Kind: manifestKind, Namespace: "123"}

	got, err := m.UpdateService(ctx, cfg)
	requireNoError(t, err)

	if got.Project != "p2" {
		t.Errorf("updated the service of %s, want p2", got.Project)
	}
}

func TestV1ReplaceKeepsTargetsSourceAndClient(t *testing.T) {
	ctx := context.Background()
	m := newMock(t, nil)
	cfg := driver.ServiceConfig{
		Name: "web", Client: "c", ClientVersion: "1",
		Scaling:    &driver.ServiceScaling{CPUUtilization: ptr(0.5), ConcurrencyUtilization: ptr(0.7)},
		Template:   driver.RevisionSettings{Client: "tc", ClientVersion: "2"},
		Containers: []driver.Container{{Name: "app", Image: "i", SourceCode: &driver.SourceCode{Bucket: "b"}}},
	}

	before, err := m.CreateService(ctx, cfg)
	requireNoError(t, err)

	cfg.KnativeAPI, cfg.Client, cfg.ClientVersion, cfg.Scaling = true, "", "", nil
	cfg.Template = driver.RevisionSettings{}
	cfg.Containers = []driver.Container{{Name: "app", Image: "i"}}

	after, err := m.UpdateService(ctx, cfg)
	requireNoError(t, err)

	if !reflect.DeepEqual(after.Scaling, before.Scaling) || !reflect.DeepEqual(after.Containers, before.Containers) {
		t.Errorf("scaling = %+v, containers = %+v", after.Scaling, after.Containers)
	}

	if after.Client != "c" || after.ClientVersion != "1" || after.Template.Client != "tc" || after.Template.ClientVersion != "2" {
		t.Errorf("client = %s %s, template client = %+v", after.Client, after.ClientVersion, after.Template)
	}

	if after.LatestCreatedRevision != before.LatestCreatedRevision {
		t.Errorf("an unchanged replace cut revision %s", after.LatestCreatedRevision)
	}
}

func TestV1ReplaceKeepsJobSettings(t *testing.T) {
	ctx := context.Background()
	m := newMock(t, nil)
	cfg := driver.JobConfig{
		Name:              "j",
		Settings:          driver.JobSettings{Client: "c", ClientVersion: "1", StartExecutionToken: "t"},
		ExecutionTemplate: driver.ExecutionSettings{Client: "ec", ClientVersion: "2"},
		Containers:        []driver.Container{{Name: "app", Image: "i", SourceCode: &driver.SourceCode{Bucket: "b"}}},
	}

	before, err := m.CreateJob(ctx, cfg)
	requireNoError(t, err)

	cfg.KnativeAPI, cfg.Settings, cfg.ExecutionTemplate = true, driver.JobSettings{}, driver.ExecutionSettings{}
	cfg.Containers = []driver.Container{{Name: "app", Image: "i"}}

	after, err := m.UpdateJob(ctx, cfg)
	requireNoError(t, err)

	if !reflect.DeepEqual(after.Settings, before.Settings) || !reflect.DeepEqual(after.ExecutionTemplate, before.ExecutionTemplate) {
		t.Errorf("settings = %+v, execution template = %+v", after.Settings, after.ExecutionTemplate)
	}

	if !reflect.DeepEqual(after.Containers, before.Containers) {
		t.Errorf("containers = %+v, want %+v", after.Containers, before.Containers)
	}
}

// A v1 replace that renames the container keeps its Cloud SQL connection.
func TestV1ReplaceKeepsCloudSQLOfRenamedContainer(t *testing.T) {
	ctx := context.Background()
	m := newMock(t, nil)
	sql := &driver.CloudSQLInstance{Instances: []string{"p:r:i"}}
	volumes := func(name string) driver.TaskSettings {
		return driver.TaskSettings{Volumes: []driver.Volume{{Name: name, CloudSQLInstance: sql}}}
	}
	container := func(name, volume string) []driver.Container {
		return []driver.Container{{Name: name, Image: "i",
			VolumeMounts: []driver.VolumeMount{{Name: volume, MountPath: cloudSQLMountPath}}}}
	}
	want := container("new", "db")[0].VolumeMounts

	svc := driver.ServiceConfig{
		Name: "web", Template: driver.RevisionSettings{TaskSettings: volumes("db")}, Containers: container("old", "db"),
	}
	_, err := m.CreateService(ctx, svc)
	requireNoError(t, err)

	svc.KnativeAPI, svc.Template.TaskSettings, svc.Containers = true, volumes("cloudsql"), container("new", "cloudsql")
	updated, err := m.UpdateService(ctx, svc)
	requireNoError(t, err)

	job := driver.JobConfig{Name: "j", Task: volumes("db"), Containers: container("old", "db")}
	_, err = m.CreateJob(ctx, job)
	requireNoError(t, err)

	job.KnativeAPI, job.Task, job.Containers = true, volumes("cloudsql"), container("new", "cloudsql")
	replaced, err := m.UpdateJob(ctx, job)
	requireNoError(t, err)

	for _, got := range [][]driver.Container{updated.Containers, replaced.Containers} {
		if !reflect.DeepEqual(got[0].VolumeMounts, want) {
			t.Errorf("mounts = %+v, want %+v", got[0].VolumeMounts, want)
		}
	}
}

func TestProbesUseTheDefaultIngressPort(t *testing.T) {
	svc, err := newMock(t, nil).CreateService(context.Background(), driver.ServiceConfig{
		Name: "web", Containers: []driver.Container{{Image: "i", StartupProbe: &driver.Probe{HTTPGet: &driver.HTTPGetAction{}}}},
	})
	requireNoError(t, err)

	if port := svc.Containers[0].StartupProbe.HTTPGet.Port; port != defaultPort {
		t.Errorf("probe port = %d, want %d", port, defaultPort)
	}
}

func TestBinaryAuthorizationMaskSwitchesTheChoice(t *testing.T) {
	ctx := context.Background()
	m := newMock(t, nil)
	cfg := driver.ServiceConfig{
		Name: "web", Containers: []driver.Container{{Image: "i"}},
		Settings: driver.ServiceSettings{BinaryAuthorization: &driver.BinaryAuthorization{UseDefault: ptr(true)}},
	}

	_, err := m.CreateService(ctx, cfg)
	requireNoError(t, err)

	for _, choice := range []struct {
		mask string
		want driver.BinaryAuthorization
	}{
		{"binaryAuthorization.policy", driver.BinaryAuthorization{Policy: "p"}},
		{"binaryAuthorization.useDefault", driver.BinaryAuthorization{UseDefault: ptr(true)}},
	} {
		cfg.Settings.BinaryAuthorization, cfg.UpdateMask = &choice.want, []string{choice.mask}

		got, err := m.UpdateService(ctx, cfg)
		requireNoError(t, err)

		if !reflect.DeepEqual(got.Settings.BinaryAuthorization, &choice.want) {
			t.Errorf("%s: got %+v", choice.mask, got.Settings.BinaryAuthorization)
		}
	}
}

// A v1 replace that gives the stored Cloud SQL volume's name to another volume
// keeps both, for services and jobs.
func TestV1ReplaceRenamesCollidingCloudSQLVolume(t *testing.T) {
	ctx := context.Background()
	m := newMock(t, nil)
	sql := &driver.CloudSQLInstance{Instances: []string{"p:r:i"}}
	container := func(mounts ...driver.VolumeMount) []driver.Container {
		return []driver.Container{{Name: "app", Image: "i", VolumeMounts: mounts}}
	}
	stored := driver.TaskSettings{Volumes: []driver.Volume{{Name: "db", CloudSQLInstance: sql}}}
	requested := driver.TaskSettings{Volumes: []driver.Volume{
		{Name: "db", EmptyDir: &driver.EmptyDirVolumeSource{Medium: "MEMORY"}},
		{Name: "cloudsql", CloudSQLInstance: sql},
	}}
	before := container(driver.VolumeMount{Name: "db", MountPath: cloudSQLMountPath})
	after := func() []driver.Container {
		return container(driver.VolumeMount{Name: "db", MountPath: "/scratch"},
			driver.VolumeMount{Name: "cloudsql", MountPath: cloudSQLMountPath})
	}
	want := container(driver.VolumeMount{Name: "db", MountPath: "/scratch"},
		driver.VolumeMount{Name: "db-sql", MountPath: cloudSQLMountPath})[0].VolumeMounts

	svc := driver.ServiceConfig{Name: "web", Template: driver.RevisionSettings{TaskSettings: stored}, Containers: before}
	_, err := m.CreateService(ctx, svc)
	requireNoError(t, err)

	svc.KnativeAPI, svc.Template.TaskSettings, svc.Containers = true, requested, after()
	updated, err := m.UpdateService(ctx, svc)
	requireNoError(t, err)

	job := driver.JobConfig{Name: "j", Task: stored, Containers: before}
	_, err = m.CreateJob(ctx, job)
	requireNoError(t, err)

	job.KnativeAPI, job.Task, job.Containers = true, requested, after()
	replaced, err := m.UpdateJob(ctx, job)
	requireNoError(t, err)

	for _, got := range [][]driver.Container{updated.Containers, replaced.Containers} {
		if !reflect.DeepEqual(got[0].VolumeMounts, want) {
			t.Errorf("mounts = %+v, want %+v", got[0].VolumeMounts, want)
		}
	}
}

// A write with a value that could not be read is refused, and stores nothing.
func TestUnreadableValueRefused(t *testing.T) {
	ctx := context.Background()
	m := newMock(t, nil)
	bad := []driver.UnreadableValue{{Field: "f", Value: "abc", Want: "an integer"}}

	_, err := m.CreateService(ctx, driver.ServiceConfig{
		Name: "web", Containers: []driver.Container{{Image: "i"}}, Unreadable: bad,
	})
	wantCode(t, err, cerrors.InvalidArgument, "f: Invalid value")

	_, err = m.CreateJob(ctx, driver.JobConfig{Name: "j", Containers: []driver.Container{{Image: "i"}}, Unreadable: bad})
	wantCode(t, err, cerrors.InvalidArgument, "f: Invalid value")

	_, err = m.GetService(ctx, "web")
	wantCode(t, err, cerrors.NotFound, "web")
}
