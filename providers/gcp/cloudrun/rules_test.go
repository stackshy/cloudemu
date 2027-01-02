package cloudrun

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
	secretsdriver "github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

func wantCode(t *testing.T, err error, code cerrors.Code, substr string) {
	t.Helper()

	var e *cerrors.Error
	if !errors.As(err, &e) || e.Code != code || !strings.Contains(e.Message, substr) {
		t.Fatalf("err = %v, want %v containing %q", err, code, substr)
	}
}

func TestServiceTemplateLimits(t *testing.T) {
	m := newMock(t, nil)
	ctx := context.Background()

	cases := []struct {
		name string
		edit func(*driver.ServiceConfig)
		want string
	}{
		{"cpu value", limits("3", "1Gi"), "CPU must be"},
		{"memory over cpu", limits("1", "8Gi"), "not supported"},
		{"memory under cpu", limits("4", "1Gi"), "not supported"},
		{"memory floor", limits("1", "64Mi"), "between 128Mi"},
		{"fractional concurrency", limits("500m", "512Mi"), ""},
		{"reserved env", func(c *driver.ServiceConfig) { c.Containers[0].Env = []driver.EnvVar{{Name: "PORT"}} }, "reserved env"},
		{"dup env", func(c *driver.ServiceConfig) {
			c.Containers[0].Env = []driver.EnvVar{{Name: "A"}, {Name: "A"}}
		}, "duplicate env"},
		{"scaling", func(c *driver.ServiceConfig) {
			c.Scaling = &driver.ServiceScaling{MinInstanceCount: 4, MaxInstanceCount: 2}
		}, "maxInstanceCount"},
		{"timeout", func(c *driver.ServiceConfig) { c.Timeout = "7200s" }, "3600"},
		{"revision prefix", func(c *driver.ServiceConfig) { c.Revision = "other-1" }, "prefixed"},
		{"traffic sum", func(c *driver.ServiceConfig) {
			c.Traffic = []driver.TrafficTarget{{Type: trafficTypeLatest, Percent: 50}}
		}, "add up to 100"},
		{"unknown revision", func(c *driver.ServiceConfig) {
			c.Traffic = []driver.TrafficTarget{{Type: trafficTypeRevision, Revision: "web-nope", Percent: 100}}
		}, "does not exist"},
		{"dup tag", func(c *driver.ServiceConfig) {
			c.Traffic = []driver.TrafficTarget{
				{Type: trafficTypeLatest, Percent: 100, Tag: "a"}, {Type: trafficTypeLatest, Tag: "a"},
			}
		}, "duplicate tag"},
		{"bad tag", func(c *driver.ServiceConfig) {
			c.Traffic = []driver.TrafficTarget{{Type: trafficTypeLatest, Percent: 100, Tag: "Bad_Tag"}}
		}, "lowercase"},
	}

	for _, tc := range cases {
		cfg := svcCfg()
		tc.edit(&cfg)

		_, err := m.CreateService(ctx, cfg)
		if tc.want == "" { // concurrency is defaulted to 1 for cpu < 1
			requireNoError(t, err)
			requireNoError(t, m.DeleteService(ctx, "web"))

			continue
		}

		wantCode(t, err, cerrors.InvalidArgument, tc.want)
	}

	cfg := svcCfg()
	cfg.MaxInstanceRequestConcurrency = 10
	cfg.Containers[0].Resources = &driver.ResourceRequirements{Limits: map[string]string{"cpu": "0.5"}}
	_, err := m.CreateService(ctx, cfg)
	wantCode(t, err, cerrors.InvalidArgument, "cpu < 1")
}

func limits(cpu, mem string) func(*driver.ServiceConfig) {
	return func(c *driver.ServiceConfig) {
		c.Containers[0].Resources = &driver.ResourceRequirements{Limits: map[string]string{"cpu": cpu, "memory": mem}}
	}
}

func TestContainerFieldRules(t *testing.T) {
	m := newMock(t, nil)
	ctx := context.Background()

	port := func(ports ...driver.ContainerPort) driver.Container {
		return driver.Container{Image: "i", Ports: ports}
	}
	env := func(vars ...driver.EnvVar) driver.Container { return driver.Container{Image: "i", Env: vars} }
	limit := func(kv ...string) driver.Container {
		l := map[string]string{}
		for i := 0; i < len(kv); i += 2 {
			l[kv[i]] = kv[i+1]
		}

		return driver.Container{Image: "i", Resources: &driver.ResourceRequirements{Limits: l}}
	}

	for name, tc := range map[string]struct {
		container driver.Container
		want      string // "" accepts the container
	}{
		"two ports":         {port(driver.ContainerPort{ContainerPort: 8080}, driver.ContainerPort{ContainerPort: 9090}), "single port"},
		"port zero":         {port(driver.ContainerPort{}), "containerPort: 0"},
		"port too high":     {port(driver.ContainerPort{ContainerPort: 65536}), "containerPort: 65536"},
		"port name":         {port(driver.ContainerPort{Name: "ftp", ContainerPort: 21}), `"ftp"`},
		"unnamed env":       {env(driver.EnvVar{Name: "A"}, driver.EnvVar{Value: "x"}), "env[1].name"},
		"value and secret":  {env(driver.EnvVar{Name: "X", Value: "v", Secret: "s", SecretVersion: "1"}), "only one of value and valueSource"},
		"limit key":         {limit("disk", "5"), `"disk" is not supported`},
		"cpu text":          {limit("cpu", "abc"), `"abc"`},
		"cpu empty":         {limit("cpu", ""), "limits.cpu"},
		"cpu infinite":      {limit("cpu", "inf"), `"inf"`},
		"cpu milli text":    {limit("cpu", "xm"), `"xm"`},
		"4 cpu, no memory":  {limit("cpu", "4"), "at least 2048Mi"},
		"8 cpu, no memory":  {limit("cpu", "8000m"), "at least 4096Mi"},
		"highest port":      {port(driver.ContainerPort{Name: "http1", ContainerPort: 65535}), ""},
		"h2c":               {port(driver.ContainerPort{Name: "h2c", ContainerPort: 1}), ""},
		"empty value":       {env(driver.EnvVar{Name: "A"}, driver.EnvVar{Name: "S", Secret: "s", SecretVersion: "1"}), ""},
		"2 cpu, no memory":  {limit("cpu", "2"), ""},
		"4 cpu, 2Gi memory": {limit("cpu", "4", "memory", "2Gi", "nvidia.com/gpu", "1"), ""},
	} {
		t.Run(name, func(t *testing.T) {
			cs := []driver.Container{tc.container}
			_, svcErr := m.CreateService(ctx, driver.ServiceConfig{Name: "s", Containers: cs, ValidateOnly: true})
			_, jobErr := m.CreateJob(ctx, driver.JobConfig{Name: "j", Containers: cs, ValidateOnly: true})

			for _, err := range []error{svcErr, jobErr} {
				if tc.want == "" {
					requireNoError(t, err)
				} else {
					wantCode(t, err, cerrors.InvalidArgument, tc.want)
				}
			}
		})
	}
}

// TestUnsetPortDefaults covers a container port that names only its protocol, on
// every call that stores containers.
func TestUnsetPortDefaults(t *testing.T) {
	m := newMock(t, nil)
	ctx := context.Background()

	cs := []driver.Container{{Image: "i", Ports: []driver.ContainerPort{{Name: "h2c", Unset: true}}}}
	want := driver.ContainerPort{Name: "h2c", ContainerPort: 8080}
	check := func(call string, got []driver.Container, err error) {
		t.Helper()
		requireNoError(t, err)

		if len(got) != 1 || len(got[0].Ports) != 1 || got[0].Ports[0] != want {
			t.Errorf("%s: containers = %+v, want port %+v", call, got, want)
		}
	}

	svc, err := m.CreateService(ctx, driver.ServiceConfig{Name: "s", Containers: cs})
	requireNoError(t, err)
	check("create service", svc.Containers, err)

	revision := svc.LatestReadyRevision

	for call, mask := range map[string][]string{"replace service": nil, "patch service": {"template.containers"}} {
		svc, err = m.UpdateService(ctx, driver.ServiceConfig{Name: "s", Containers: cs, UpdateMask: mask})
		requireNoError(t, err)
		check(call, svc.Containers, err)

		if svc.LatestReadyRevision != revision {
			t.Errorf("%s: an unchanged template cut revision %s", call, svc.LatestReadyRevision)
		}
	}

	job, err := m.CreateJob(ctx, driver.JobConfig{Name: "j", Containers: cs})
	requireNoError(t, err)
	check("create job", job.Containers, err)

	job, err = m.UpdateJob(ctx, driver.JobConfig{Name: "j", Containers: cs})
	requireNoError(t, err)
	check("update job", job.Containers, err)

	job, err = m.UpdateJob(ctx, driver.JobConfig{Name: "j2", Containers: cs, AllowMissing: true})
	requireNoError(t, err)
	check("update missing job", job.Containers, err)

	if !cs[0].Ports[0].Unset {
		t.Error("the caller's containers were changed")
	}
}

func TestListPageSize(t *testing.T) {
	m := newMock(t, nil)

	for requested, want := range map[int]int{0: 100, 1: 1, 5000: 5000} {
		if got, err := m.ListPageSize(requested); err != nil || got != want {
			t.Errorf("ListPageSize(%d) = %d, %v; want %d", requested, got, err, want)
		}
	}

	_, err := m.ListPageSize(-1)
	wantCode(t, err, cerrors.InvalidArgument, "page_size: must not be negative, got -1.")
}

func TestRevisionNameAndEtagAndAllowMissing(t *testing.T) {
	m := newMock(t, nil)
	ctx := context.Background()

	cfg := svcCfg()
	cfg.Revision = "web-v1"
	cfg.AllowMissing = true

	svc, err := m.UpdateService(ctx, cfg)
	requireNoError(t, err)

	if svc.LatestReadyRevision != "web-v1" {
		t.Fatalf("revision = %q", svc.LatestReadyRevision)
	}

	changed := cfg
	changed.Containers = []driver.Container{{Image: "gcr.io/demo/web:v2"}}
	_, err = m.UpdateService(ctx, changed)
	wantCode(t, err, cerrors.AlreadyExists, "different configuration")

	changed.Revision = "web-v2"
	changed.Etag = `"stale"`
	_, err = m.UpdateService(ctx, changed)

	if cerrors.GetCode(err) != cerrors.Aborted {
		t.Fatalf("stale etag err = %v", err)
	}

	_, err = m.DeleteServiceWithOptions(ctx, "web", driver.DeleteOptions{Etag: "stale"})
	if cerrors.GetCode(err) != cerrors.Aborted {
		t.Fatalf("stale delete etag err = %v", err)
	}

	changed.Etag = svc.Etag
	changed.Traffic = []driver.TrafficTarget{
		{Type: trafficTypeRevision, Revision: "web-v1", Percent: 100}, {Type: trafficTypeRevision, Revision: "web-v2", Tag: "new"},
	}
	_, err = m.UpdateService(ctx, changed)
	requireNoError(t, err)
	wantCode(t, m.DeleteRevision(ctx, "web-v2"), cerrors.FailedPrecondition, "latest")
}

func TestJobDefaultsAndRetries(t *testing.T) {
	eng := &fakeEngine{handle: "h", statuses: []config.ContainerStatus{{Name: "worker", State: "exited", ExitCode: 1}}}
	m := newMock(t, eng)
	ctx := context.Background()

	job, err := m.CreateJob(ctx, jobCfg())
	requireNoError(t, err)

	if job.MaxRetries != defaultMaxRetries || job.Timeout != defaultJobTimeout {
		t.Fatalf("defaults = %d %q", job.MaxRetries, job.Timeout)
	}

	exec, err := m.RunJob(ctx, "batch")
	requireNoError(t, err)

	if len(eng.ranSpecs) != defaultMaxRetries+1 || exec.Tasks[0].Retried != defaultMaxRetries {
		t.Fatalf("runs=%d retried=%d", len(eng.ranSpecs), exec.Tasks[0].Retried)
	}

	cfg := jobCfg()
	cfg.Name, cfg.MaxRetries = "over", maxMaxRetries+1
	_, err = m.CreateJob(ctx, cfg)
	wantCode(t, err, cerrors.InvalidArgument, "maxRetries")
}

func requireNoError(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestCPUIsSummedAcrossContainers(t *testing.T) {
	m := newMock(t, nil)
	ctx := context.Background()
	side := driver.Container{Name: "side", Image: "img", Resources: &driver.ResourceRequirements{
		Limits: map[string]string{"cpu": "0.25"},
	}}

	cfg := svcCfg()
	cfg.Containers = append(cfg.Containers, side)

	svc, err := m.CreateService(ctx, cfg)
	requireNoError(t, err)

	if svc.MaxInstanceRequestConcurrency != defaultConcurrency {
		t.Fatalf("concurrency = %d", svc.MaxInstanceRequestConcurrency)
	}

	busy := false
	cfg.Name, cfg.MaxInstanceRequestConcurrency = "small", 1
	cfg.Containers = []driver.Container{side}
	cfg.Containers[0].Resources = &driver.ResourceRequirements{Limits: map[string]string{"cpu": "0.5"}, CPUIdle: &busy}
	_, err = m.CreateService(ctx, cfg)
	wantCode(t, err, cerrors.InvalidArgument, "cpuIdle")

	job := jobCfg()
	job.Containers = append(job.Containers, side)
	_, err = m.CreateJob(ctx, job)
	requireNoError(t, err)

	job.Name, job.Containers = "tiny", []driver.Container{side}
	_, err = m.CreateJob(ctx, job)
	wantCode(t, err, cerrors.InvalidArgument, "at least 1 CPU")
}

func TestReservedEnvPerKind(t *testing.T) {
	m := newMock(t, nil)
	ctx := context.Background()

	job := jobCfg()
	job.Containers[0].Env = []driver.EnvVar{{Name: "PORT", Value: "1"}} // reserved for services only
	_, err := m.CreateJob(ctx, job)
	requireNoError(t, err)

	job.Name = "other"
	job.Containers[0].Env = []driver.EnvVar{{Name: envTaskAttempt, Value: "1"}}
	_, err = m.CreateJob(ctx, job)
	wantCode(t, err, cerrors.InvalidArgument, "reserved env")
}

type fakeSecrets map[string]string

func (f fakeSecrets) GetSecretValue(_ context.Context, name, version string) (*secretsdriver.SecretVersion, error) {
	v, ok := f[name+"@"+version]
	if !ok {
		return nil, cerrors.New(cerrors.NotFound, "no such version")
	}

	return &secretsdriver.SecretVersion{Value: []byte(v), VersionID: version}, nil
}

func TestEngineReceivesContractAndSecretEnv(t *testing.T) {
	eng := &fakeEngine{handle: "h", statuses: []config.ContainerStatus{{Name: "worker", State: "exited", ExitCode: 1}}}
	m := newMock(t, eng)
	m.SetSecretSource(fakeSecrets{"s@": "latest-value", "s@2": "pinned"})
	ctx := context.Background()

	cfg := jobCfg()
	cfg.MaxRetries = 1
	cfg.Containers[0].Env = []driver.EnvVar{
		{Name: "A", Secret: "s", SecretVersion: "latest"},
		{Name: "B", Secret: "projects/demo/secrets/s", SecretVersion: "2"},
	}
	_, err := m.CreateJob(ctx, cfg)
	requireNoError(t, err)

	exec, err := m.RunJob(ctx, "batch")
	requireNoError(t, err)

	env := eng.ranSpecs[1].Containers[0].Env
	want := map[string]string{
		"A": "latest-value", "B": "pinned", envJob: "batch", envExecution: exec.Name,
		envTaskIndex: "0", envTaskAttempt: "1", envTaskCount: "1",
	}

	for k, v := range want {
		if env[k] != v {
			t.Errorf("env[%s] = %q, want %q", k, env[k], v)
		}
	}

	if exec.Containers[0].Env[0].Value != "" {
		t.Error("secret value leaked into the execution")
	}

	cfg.Name = "missing"
	cfg.Containers[0].Env = []driver.EnvVar{{Name: "A", Secret: "none", SecretVersion: "latest"}}
	_, err = m.CreateJob(ctx, cfg)
	requireNoError(t, err)

	exec, err = m.RunJob(ctx, "missing")
	requireNoError(t, err)

	if exec.FailedCount != 1 || !strings.Contains(exec.Conditions[0].Message, `secret "none"`) {
		t.Fatalf("missing secret: %+v", exec.Conditions)
	}
}

func TestLabelsAndAnnotationsValidation(t *testing.T) {
	m := newMock(t, nil)
	ctx := context.Background()

	tooMany := make(map[string]string, 65)
	for i := range 65 {
		tooMany[string(rune('a'+i/26))+string(rune('a'+i%26))] = "v"
	}

	svcCases := map[string]struct {
		edit func(*driver.ServiceConfig)
		want string
	}{
		"reserved label run": {func(c *driver.ServiceConfig) {
			c.Labels = map[string]string{"run.googleapis.com/x": "y"}
		}, "reserved namespace"},
		"reserved label cloud": {func(c *driver.ServiceConfig) {
			c.Labels = map[string]string{"cloud.googleapis.com/location": "us-central1"}
		}, "reserved namespace"},
		"reserved label serving": {func(c *driver.ServiceConfig) {
			c.TemplateLabels = map[string]string{"serving.knative.dev/x": "y"}
		}, "reserved namespace"},
		"reserved label autoscaling": {func(c *driver.ServiceConfig) {
			c.TemplateLabels = map[string]string{"autoscaling.knative.dev/x": "y"}
		}, "reserved namespace"},
		"bad label key": {func(c *driver.ServiceConfig) {
			c.Labels = map[string]string{"BAD KEY!": "ok"}
		}, "invalid label key"},
		"bad label value": {func(c *driver.ServiceConfig) {
			c.Labels = map[string]string{"ok": "UPPER case!"}
		}, "invalid label value"},
		"too many labels": {func(c *driver.ServiceConfig) {
			c.Labels = tooMany
		}, "at most 64"},
		"reserved annotation serving": {func(c *driver.ServiceConfig) {
			c.Annotations = map[string]string{"serving.knative.dev/x": "y"}
		}, "reserved namespace"},
		"reserved annotation autoscaling": {func(c *driver.ServiceConfig) {
			c.TemplateAnnotations = map[string]string{"autoscaling.knative.dev/maxScale": "10"}
		}, "reserved namespace"},
		"bad annotation key": {func(c *driver.ServiceConfig) {
			c.Annotations = map[string]string{"BAD KEY!": "v"}
		}, "invalid annotation key"},
		"valid labels and annotations": {func(c *driver.ServiceConfig) {
			c.Labels = map[string]string{"env": "prod", "empty": "", "app-1": "web_2"}
			c.Annotations = map[string]string{
				"example.com/note": "Hello World!", "cloudfunctions.googleapis.com/function-id": "my-fn",
				"sub.run.googleapis.com/x": "y",
			}
			c.TemplateLabels = map[string]string{"team": "core"}
			c.TemplateAnnotations = map[string]string{"custom-note": "any value"}
		}, ""},
	}

	for name, tc := range svcCases {
		t.Run("service/"+name, func(t *testing.T) {
			cfg := svcCfg()
			cfg.ValidateOnly = true
			tc.edit(&cfg)

			_, err := m.CreateService(ctx, cfg)
			if tc.want == "" {
				requireNoError(t, err)
				return
			}

			wantCode(t, err, cerrors.InvalidArgument, tc.want)
		})
	}

	// Job create and patch enforce the same rules.
	job := jobCfg()
	job.Labels = map[string]string{"run.googleapis.com/x": "y"}
	_, err := m.CreateJob(ctx, job)
	wantCode(t, err, cerrors.InvalidArgument, "reserved namespace")

	job.Labels = nil
	job.Annotations = map[string]string{"serving.knative.dev/x": "y"}
	_, err = m.CreateJob(ctx, job)
	wantCode(t, err, cerrors.InvalidArgument, "reserved namespace")

	job.Annotations = nil
	_, err = m.CreateJob(ctx, job)
	requireNoError(t, err)

	job.Labels = map[string]string{"BAD KEY!": "v"}
	_, err = m.UpdateJob(ctx, job)
	wantCode(t, err, cerrors.InvalidArgument, "invalid label key")

	job.Labels = map[string]string{"env": "dev"}
	job.Annotations = map[string]string{"example.com/note": "ok"}
	_, err = m.UpdateJob(ctx, job)
	requireNoError(t, err)

	// Service patch enforces the same rules without persisting.
	svc := svcCfg()
	_, err = m.CreateService(ctx, svc)
	requireNoError(t, err)

	svc.Labels = map[string]string{"BAD": "v"}
	_, err = m.UpdateService(ctx, svc)
	wantCode(t, err, cerrors.InvalidArgument, "invalid label key")
}

func TestServiceDescriptionLimit(t *testing.T) {
	m := newMock(t, nil)
	ctx := context.Background()

	exact := svcCfg()
	exact.Description = strings.Repeat("d", 512)
	_, err := m.CreateService(ctx, exact)
	requireNoError(t, err)

	over := svcCfg()
	over.Name = "over"
	over.Description = strings.Repeat("d", 513)
	_, err = m.CreateService(ctx, over)
	wantCode(t, err, cerrors.InvalidArgument, "512")

	// Multi-byte runes count as characters, not bytes.
	unicodeOK := svcCfg()
	unicodeOK.Name = "uni-ok"
	unicodeOK.Description = strings.Repeat("é", 512)
	_, err = m.CreateService(ctx, unicodeOK)
	requireNoError(t, err)

	exact.Description = strings.Repeat("d", 513)
	_, err = m.UpdateService(ctx, exact)
	wantCode(t, err, cerrors.InvalidArgument, "512")
}

// TestEnumsLeaveTheCallersConfigAlone checks the enum rules of the Go API: a bad
// value is refused, and clearing an UNSPECIFIED one does not write to the
// caller's slices and pointers.
func TestEnumsLeaveTheCallersConfigAlone(t *testing.T) {
	m := newMock(t, nil)
	ctx := context.Background()

	cfg := svcCfg()
	cfg.Traffic = []driver.TrafficTarget{{Type: "TRAFFIC_TARGET_ALLOCATION_TYPE_UNSPECIFIED", Percent: 100}}
	cfg.VPCAccess = &driver.VpcAccess{Egress: "VPC_EGRESS_UNSPECIFIED"}

	svc, err := m.CreateService(ctx, cfg)
	requireNoError(t, err)

	if svc.VPCAccess.Egress != "" || cfg.VPCAccess.Egress == "" || cfg.Traffic[0].Type == "" {
		t.Fatalf("stored egress %q, caller's egress %q and traffic %+v", svc.VPCAccess.Egress, cfg.VPCAccess.Egress, cfg.Traffic)
	}

	job := jobCfg()
	job.LaunchStage = "SOON"
	_, err = m.CreateJob(ctx, job)
	wantCode(t, err, cerrors.InvalidArgument, `(type.googleapis.com/google.api.LaunchStage), "SOON"`)
}

// A full name finds a resource in its own region only. A bare id finds it in any.
func TestFullNameOfAnotherRegion(t *testing.T) {
	m := newMock(t, nil)
	ctx := t.Context()

	svc, err := m.CreateService(ctx, svcCfg())
	requireNoError(t, err)

	job := jobCfg()
	job.Location = "us-central1"
	_, err = m.CreateJob(ctx, job)
	requireNoError(t, err)

	revisions, err := m.ListRevisions(ctx, svc.Name)
	requireNoError(t, err)

	revision := revisions[0].Name

	const own, foreign = "projects/mock-project/locations/us-central1/", "projects/mock-project/locations/us-east1/"

	cfg := svcCfg()
	cfg.Name = foreign + "services/web"
	job.Name = foreign + "jobs/batch"

	refused := map[string]func() error{
		"get service":    func() error { _, err := m.GetService(ctx, cfg.Name); return err },
		"update service": func() error { _, err := m.UpdateService(ctx, cfg); return err },
		"delete service": func() error { _, err := m.DeleteServiceWithOptions(ctx, cfg.Name, driver.DeleteOptions{}); return err },
		"get revision":   func() error { _, err := m.GetRevision(ctx, foreign+"services/web/revisions/"+revision); return err },
		"get job":        func() error { _, err := m.GetJob(ctx, job.Name); return err },
		"update job":     func() error { _, err := m.UpdateJob(ctx, job); return err },
		"run job":        func() error { _, err := m.RunJobWithOptions(ctx, job.Name, driver.RunOptions{}); return err },
		"delete job":     func() error { _, err := m.DeleteJobWithOptions(ctx, job.Name, driver.DeleteOptions{}); return err },
	}
	for name, call := range refused {
		if err := call(); !cerrors.IsNotFound(err) {
			t.Errorf("%s of another region = %v, want NotFound", name, err)
		}
	}

	for _, name := range []string{"web", own + "services/web"} {
		_, err := m.GetService(ctx, name)
		requireNoError(t, err)
	}

	_, err = m.GetJob(ctx, own+"jobs/batch")
	requireNoError(t, err)
}

// A resource made without a region is in the default one, or in the one its full
// name says.
func TestRegionOfResourceMadeWithoutOne(t *testing.T) {
	m := newMock(t, nil)
	ctx := t.Context()

	const central, europe = "projects/mock-project/locations/us-central1/", "projects/mock-project/locations/europe-west1/"

	for id, name := range map[string]string{"bare": "bare", "full": europe + "jobs/full"} {
		job := jobCfg()
		job.Name, job.Location = name, ""
		_, err := m.CreateJob(ctx, job)
		requireNoError(t, err)

		svc := svcCfg()
		svc.Name, svc.Location = strings.Replace(name, "/jobs/", "/services/", 1), ""
		_, err = m.CreateService(ctx, svc)
		requireNoError(t, err)

		own, foreign := central, europe
		if id == "full" {
			own, foreign = europe, central
		}

		_, err = m.GetJob(ctx, own+"jobs/"+id)
		requireNoError(t, err)
		_, err = m.GetService(ctx, own+"services/"+id)
		requireNoError(t, err)

		if _, err = m.GetJob(ctx, foreign+"jobs/"+id); !cerrors.IsNotFound(err) {
			t.Errorf("job %s of another region: %v", id, err)
		}

		if _, err = m.DeleteServiceWithOptions(ctx, foreign+"services/"+id, driver.DeleteOptions{}); !cerrors.IsNotFound(err) {
			t.Errorf("service %s of another region: %v", id, err)
		}
	}
}

// TestWriteRefusesWildcardLocation keeps "-" out of the store: it is a wildcard
// of list calls only.
func TestWriteRefusesWildcardLocation(t *testing.T) {
	m := newMock(t, nil)
	ctx := t.Context()

	job := jobCfg()
	job.Name, job.Location, job.AllowMissing = "projects/p/locations/-/jobs/ghost", "", true
	_, err := m.UpdateJob(ctx, job)
	wantCode(t, err, cerrors.InvalidArgument, `"-" wildcard`)

	svc := svcCfg()
	svc.Location = "-"
	_, err = m.CreateService(ctx, svc)
	wantCode(t, err, cerrors.InvalidArgument, `"-" wildcard`)
}

// TestUpdateMaskStar replaces every field, as the server's "*" does.
func TestUpdateMaskStar(t *testing.T) {
	m := newMock(t, nil)
	ctx := t.Context()

	cfg := svcCfg()
	cfg.Description = "before"
	_, err := m.CreateService(ctx, cfg)
	requireNoError(t, err)

	cfg.Description, cfg.UpdateMask = "after", []string{"*"}
	got, err := m.UpdateService(ctx, cfg)
	requireNoError(t, err)

	if got.Description != "after" {
		t.Errorf("description = %q, want after", got.Description)
	}
}

// TestFindServiceByTagHost resolves the host of a traffic tag in the provider.
func TestFindServiceByTagHost(t *testing.T) {
	m := newMock(t, nil)
	ctx := t.Context()

	cfg := svcCfg()
	cfg.Traffic = []driver.TrafficTarget{{Type: "TRAFFIC_TARGET_ALLOCATION_TYPE_LATEST", Percent: 100, Tag: "blue"}}
	svc, err := m.CreateService(ctx, cfg)
	requireNoError(t, err)

	got, err := m.FindServiceByHost(ctx, "blue---"+uriHost(svc.URI))
	requireNoError(t, err)

	if got.Name != svc.Name {
		t.Errorf("service = %q, want %q", got.Name, svc.Name)
	}
}
