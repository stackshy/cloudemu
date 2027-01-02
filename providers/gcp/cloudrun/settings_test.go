package cloudrun

import (
	"context"
	"reflect"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
)

func ptr[T any](v T) *T { return &v }

// settingsCfg is a service with volumes of three kinds, probes and a sidecar.
func settingsCfg() driver.ServiceConfig {
	return driver.ServiceConfig{
		Name: "web",
		Settings: driver.ServiceSettings{
			BinaryAuthorization: &driver.BinaryAuthorization{UseDefault: ptr(true)},
			BuildConfig:         &driver.BuildConfig{EnvironmentVariables: map[string]string{"A": "1"}},
			MultiRegionSettings: &driver.MultiRegionSettings{Regions: []string{"us-central1"}},
		},
		ManualInstances: ptr(2),
		Scaling:         &driver.ServiceScaling{CPUUtilization: ptr(0.5)},
		Template: driver.RevisionSettings{
			TaskSettings: driver.TaskSettings{
				NodeSelector: &driver.NodeSelector{Accelerator: "gpu"},
				Volumes: []driver.Volume{
					{Name: "mem", EmptyDir: &driver.EmptyDirVolumeSource{Medium: "MEMORY"}},
					{Name: "sec", Secret: &driver.SecretVolumeSource{Secret: "s", Items: []driver.VersionToPath{{Path: "p", Version: "latest"}}}},
					{Name: "sql", CloudSQLInstance: &driver.CloudSQLInstance{Instances: []string{"p:r:i"}}},
					{Name: "gcs", GCS: &driver.GCSVolumeSource{Bucket: "b", MountOptions: []string{"o"}}},
				},
			},
			ServiceMesh: &driver.ServiceMesh{Mesh: "m"},
		},
		Containers: []driver.Container{
			{
				Name: "app", Image: "i", DependsOn: []string{"side"}, SandboxLauncher: ptr(true),
				SourceCode:   &driver.SourceCode{Bucket: "b"},
				VolumeMounts: []driver.VolumeMount{{Name: "mem", MountPath: "/c"}, {Name: "sql"}},
				StartupProbe: &driver.Probe{HTTPGet: &driver.HTTPGetAction{HTTPHeaders: []driver.HTTPHeader{{Name: "X"}}}},
			},
			{Name: "side", Image: "i"},
		},
	}
}

func TestSettingsValidation(t *testing.T) {
	ctx := context.Background()

	mount := func(c *driver.ServiceConfig, m driver.VolumeMount) {
		c.Containers[0].VolumeMounts = []driver.VolumeMount{m}
	}
	probe := func(p driver.Probe) func(*driver.ServiceConfig) {
		return func(c *driver.ServiceConfig) {
			p.TCPSocket = &driver.TCPSocketAction{Port: 80}
			c.Containers[0].StartupProbe = &p
		}
	}

	for _, tt := range []struct {
		name, want string // want is "" for a valid config
		edit       func(*driver.ServiceConfig)
	}{
		{"complete", "", func(*driver.ServiceConfig) {}},
		{"cloud sql mount path", "", func(c *driver.ServiceConfig) { mount(c, driver.VolumeMount{Name: "sql", MountPath: "/cloudsql"}) }},
		{"probe period equal to its timeout", "", probe(driver.Probe{TimeoutSeconds: 240, PeriodSeconds: 240})},
		{"one load target disabled", "", func(c *driver.ServiceConfig) { c.Scaling.ConcurrencyUtilization = ptr(0.0) }},
		{"breakglass with a policy", "", func(c *driver.ServiceConfig) {
			c.Settings.BinaryAuthorization = &driver.BinaryAuthorization{Policy: "p", BreakglassJustification: "b"}
		}},
		{"volume without a name", "template.volumes[0].name", func(c *driver.ServiceConfig) { c.Template.Volumes[0].Name = "" }},
		{"duplicate volume", `duplicate volume name "mem"`, func(c *driver.ServiceConfig) { c.Template.Volumes[1].Name = "mem" }},
		{"two sources", `volume "mem" must have only one source`, func(c *driver.ServiceConfig) {
			c.Template.Volumes[0].NFS = &driver.NFSVolumeSource{}
		}},
		{"secret without a name", "template.volumes[1].secret.secret", func(c *driver.ServiceConfig) { c.Template.Volumes[1].Secret.Secret = "" }},
		{"secret item without a path", "secret.items[0].path", func(c *driver.ServiceConfig) { c.Template.Volumes[1].Secret.Items[0].Path = "" }},
		{"absolute secret item path", "must be a relative path", func(c *driver.ServiceConfig) { c.Template.Volumes[1].Secret.Items[0].Path = "/p" }},
		{"secret item without a version", "secret.items[0].version", func(c *driver.ServiceConfig) {
			c.Template.Volumes[1].Secret.Items[0].Version = ""
		}},
		{"policy and default set to false", "only one of useDefault and policy", func(c *driver.ServiceConfig) {
			c.Settings.BinaryAuthorization = &driver.BinaryAuthorization{UseDefault: ptr(false), Policy: "p"}
		}},
		{"file mode", "secret.defaultMode", func(c *driver.ServiceConfig) { c.Template.Volumes[1].Secret.DefaultMode = 0o1000 }},
		{"medium", `volumes[0].empty_dir.medium`, func(c *driver.ServiceConfig) { c.Template.Volumes[0].EmptyDir.Medium = "TAPE" }},
		{"unknown volume", `volumeMounts[0].name: "nope"`, func(c *driver.ServiceConfig) { mount(c, driver.VolumeMount{Name: "nope", MountPath: "/x"}) }},
		{"mount without a path", "volumeMounts[0].mountPath: is required", func(c *driver.ServiceConfig) { mount(c, driver.VolumeMount{Name: "mem"}) }},
		{"colon in a mount path", "must not contain ':'", func(c *driver.ServiceConfig) { mount(c, driver.VolumeMount{Name: "mem", MountPath: "/a:b"}) }},
		{"cloud sql elsewhere", "must be mounted at /cloudsql", func(c *driver.ServiceConfig) { mount(c, driver.VolumeMount{Name: "sql", MountPath: "/db"}) }},
		{"sub path of a secret", "volumeMounts[0].subPath", func(c *driver.ServiceConfig) {
			mount(c, driver.VolumeMount{Name: "sec", MountPath: "/s", SubPath: "x"})
		}},
		{"dependency", `dependsOn: "nope"`, func(c *driver.ServiceConfig) { c.Containers[0].DependsOn = []string{"nope"} }},
		{"probe without an action", "exactly one of httpGet", func(c *driver.ServiceConfig) { c.Containers[0].StartupProbe = &driver.Probe{} }},
		{"probe with two actions", "exactly one of httpGet", func(c *driver.ServiceConfig) { c.Containers[0].StartupProbe.GRPC = &driver.GRPCAction{} }},
		{"probe port", "startupProbe.httpGet.port", func(c *driver.ServiceConfig) { c.Containers[0].StartupProbe.HTTPGet.Port = 70000 }},
		{"probe header", "httpHeaders[0].name", func(c *driver.ServiceConfig) { c.Containers[0].StartupProbe.HTTPGet.HTTPHeaders[0].Name = "" }},
		{"startup period", "startupProbe.periodSeconds: must be between 1 and 240", probe(driver.Probe{PeriodSeconds: 241})},
		{"startup delay", "startupProbe.initialDelaySeconds", probe(driver.Probe{InitialDelaySeconds: -1})},
		{"timeout above period", "startupProbe.timeoutSeconds", probe(driver.Probe{TimeoutSeconds: 11})},
		{"threshold", "startupProbe.failureThreshold", probe(driver.Probe{FailureThreshold: -1})},
		{"scaling mode", "service.scaling.scaling_mode", func(c *driver.ServiceConfig) { c.ScalingMode = "X" }},
		{"negative maximum", "scaling.maxInstanceCount", func(c *driver.ServiceConfig) { c.MaxInstances = -1 }},
		{"negative manual count", "scaling.manualInstanceCount", func(c *driver.ServiceConfig) { c.ManualInstances = ptr(-1) }},
		{"cpu target", "template.scaling.cpuUtilization", func(c *driver.ServiceConfig) { c.Scaling.CPUUtilization = ptr(0.95) }},
		{"no load target", "cannot both be disabled", func(c *driver.ServiceConfig) {
			c.Scaling.CPUUtilization, c.Scaling.ConcurrencyUtilization = ptr(0.0), ptr(0.0)
		}},
		{"revocation action", "encryption_key_revocation_action", func(c *driver.ServiceConfig) { c.Template.EncryptionKeyRevocationAction = "X" }},
		{"shutdown duration", "encryptionKeyShutdownDuration", func(c *driver.ServiceConfig) { c.Template.EncryptionKeyShutdownDuration = "60s" }},
		{"policy and default", "only one of useDefault and policy", func(c *driver.ServiceConfig) { c.Settings.BinaryAuthorization.Policy = "p" }},
		{"breakglass alone", "breakglassJustification", func(c *driver.ServiceConfig) {
			c.Settings.BinaryAuthorization = &driver.BinaryAuthorization{UseDefault: ptr(false), BreakglassJustification: "b"}
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := settingsCfg()
			tt.edit(&cfg)

			m := newMock(t, nil)

			_, err := m.CreateService(ctx, cfg)
			if tt.want == "" {
				requireNoError(t, err)
				return
			}

			wantCode(t, err, cerrors.InvalidArgument, tt.want)
		})
	}

	_, err := newMock(t, nil).CreateJob(ctx, driver.JobConfig{
		Name: "j", Containers: []driver.Container{{Image: "i"}},
		Settings: driver.JobSettings{StartExecutionToken: "a", RunExecutionToken: "b"},
	})
	wantCode(t, err, cerrors.InvalidArgument, "must set only one of them")

	// A job's task template follows the same rules under its own path.
	_, err = newMock(t, nil).CreateJob(ctx, driver.JobConfig{Name: "j", Containers: []driver.Container{
		{Image: "i", VolumeMounts: []driver.VolumeMount{{Name: "v", MountPath: "/v"}}},
	}})
	wantCode(t, err, cerrors.InvalidArgument, "template.template.containers[0].volumeMounts[0].name")

	_, err = newMock(t, nil).CreateJob(ctx, driver.JobConfig{
		Name: "j", Containers: []driver.Container{{Image: "i"}},
		ExecutionTemplate: driver.ExecutionSettings{Labels: map[string]string{"run.googleapis.com/x": "y"}},
	})
	wantCode(t, err, cerrors.InvalidArgument, "template.labels")
}

// TestSettingsAreCopied changes everything a caller holds, before and after a
// create, and expects the stored service to stay as it was.
func TestSettingsAreCopied(t *testing.T) {
	ctx := context.Background()
	m := newMock(t, nil)
	cfg := settingsCfg()

	created, err := m.CreateService(ctx, cfg)
	requireNoError(t, err)

	want, err := m.GetService(ctx, "web")
	requireNoError(t, err)

	if cfg.Containers[0].StartupProbe.PeriodSeconds != 0 {
		t.Error("the probe defaults were written into the caller's config")
	}

	wreck(reflect.ValueOf(&cfg.Settings).Elem())
	wreck(reflect.ValueOf(&cfg.Template).Elem())
	wreck(reflect.ValueOf(cfg.Containers))
	wreck(reflect.ValueOf(created).Elem())

	got, err := m.GetService(ctx, "web")
	requireNoError(t, err)

	if !reflect.DeepEqual(got, want) {
		t.Errorf("stored service changed:\n got %+v\nwant %+v", got, want)
	}
}

// wreck zeroes every value reachable from v through pointers, slices and maps.
func wreck(v reflect.Value) {
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			wreck(v.Elem())
		}
	case reflect.Slice:
		for i := range v.Len() {
			wreck(v.Index(i))
		}
	case reflect.Map:
		v.Clear()
	case reflect.Struct:
		for i := range v.NumField() {
			if v.Field(i).CanSet() {
				wreck(v.Field(i))
			}
		}
	default:
		v.SetZero()
	}
}

func TestSettingsSurviveASnapshot(t *testing.T) {
	ctx := context.Background()
	src, dst := newMock(t, nil), newMock(t, nil)
	cfg := settingsCfg()

	svc, err := src.CreateService(ctx, cfg)
	requireNoError(t, err)

	job, err := src.CreateJob(ctx, driver.JobConfig{
		Name: "j", Containers: cfg.Containers, Task: cfg.Template.TaskSettings,
		Settings:          driver.JobSettings{Client: "c", BinaryAuthorization: cfg.Settings.BinaryAuthorization},
		ExecutionTemplate: driver.ExecutionSettings{Labels: map[string]string{"a": "b"}},
	})
	requireNoError(t, err)

	raw, err := snapshottest.Take(ctx, src, snapshot.Options{})
	requireNoError(t, err)
	requireNoError(t, dst.Restore(ctx, raw))

	gotSvc, err := dst.GetService(ctx, "web")
	requireNoError(t, err)

	gotJob, err := dst.GetJob(ctx, "j")
	requireNoError(t, err)

	if !reflect.DeepEqual(gotSvc.Settings, svc.Settings) || !reflect.DeepEqual(gotSvc.Template, svc.Template) ||
		!reflect.DeepEqual(gotSvc.Containers, svc.Containers) {
		t.Errorf("restored service = %+v, want %+v", gotSvc, svc)
	}

	if !reflect.DeepEqual(gotJob.Settings, job.Settings) || !reflect.DeepEqual(gotJob.Task, job.Task) ||
		!reflect.DeepEqual(gotJob.ExecutionTemplate, job.ExecutionTemplate) {
		t.Errorf("restored job = %+v, want %+v", gotJob, job)
	}
}
