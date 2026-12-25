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

func TestServiceCPUValidation(t *testing.T) {
	m := newMock(t, nil)
	ctx := context.Background()

	for _, bad := range []string{"lots", "banana", "", "0", "-1", "0.07", "0.0796", "1.5", "1.0001", "3", "NaN", "+Inf", "1.5m"} {
		t.Run("reject/"+bad, func(t *testing.T) {
			sm := newMock(t, nil)
			cfg := svcCfg()
			cfg.Containers[0].Resources = &driver.ResourceRequirements{Limits: map[string]string{"cpu": bad, "memory": "512Mi"}}
			_, err := sm.CreateService(ctx, cfg)
			wantCode(t, err, cerrors.InvalidArgument, "CPU must be")
		})
	}

	for _, good := range []struct{ cpu, mem string }{
		{"0.08", "512Mi"},
		{"0.1666", "512Mi"},
		{"0.9996", "512Mi"},
		{"0.5", "512Mi"},
		{"500m", "512Mi"},
		{"1", "512Mi"},
		{"1000m", "512Mi"},
		{"2", "1Gi"},
		{"4", "2Gi"},
		{"6", "4Gi"},
		{"8", "4Gi"},
	} {
		t.Run("accept/"+good.cpu, func(t *testing.T) {
			cfg := svcCfg()
			cfg.Name = "cpu-" + strings.ReplaceAll(good.cpu, ".", "-")
			cfg.Containers[0].Resources = &driver.ResourceRequirements{Limits: map[string]string{"cpu": good.cpu, "memory": good.mem}}
			if _, err := m.CreateService(ctx, cfg); err != nil {
				t.Fatalf("CreateService cpu=%q mem=%q: %v", good.cpu, good.mem, err)
			}
		})
	}
}

func limits(cpu, mem string) func(*driver.ServiceConfig) {
	return func(c *driver.ServiceConfig) {
		c.Containers[0].Resources = &driver.ResourceRequirements{Limits: map[string]string{"cpu": cpu, "memory": mem}}
	}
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

	if !errors.Is(err, driver.ErrAborted) {
		t.Fatalf("stale etag err = %v", err)
	}

	_, err = m.DeleteServiceWithOptions(ctx, "web", driver.DeleteOptions{Etag: "stale"})
	if !errors.Is(err, driver.ErrAborted) {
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
