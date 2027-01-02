package cloudrun

import (
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
)

const (
	defaultProbeTimeout   = 1
	defaultProbePeriod    = 10
	defaultProbeFailures  = 3
	defaultProbePath      = "/"
	fieldStartupProbe     = "startupProbe"
	fieldLivenessProbe    = "livenessProbe"
	fieldReadinessProbe   = "readinessProbe"
	maxProbeSeconds       = 3600
	maxStartupSeconds     = 240
	maxFileMode           = 0o777
	cloudSQLMountPath     = "/cloudsql"
	minUtilization        = 0.1
	maxCPUUtilization     = 0.90
	maxRequestUtilization = 0.95
)

// probePtrs returns where c keeps each of its probes, by API field name.
func probePtrs(c *driver.Container) map[string]**driver.Probe {
	return map[string]**driver.Probe{
		fieldStartupProbe: &c.StartupProbe, fieldLivenessProbe: &c.LivenessProbe, fieldReadinessProbe: &c.ReadinessProbe,
	}
}

// applyProbeDefaults fills in what the probes of c leave out, as documented at
// https://cloud.google.com/run/docs/reference/rest/v2/Container#Probe.
func applyProbeDefaults(c *driver.Container) {
	port := 0
	if len(c.Ports) > 0 {
		port = c.Ports[0].ContainerPort
	}

	for _, at := range probePtrs(c) {
		p := *at
		if p == nil {
			continue
		}

		p.TimeoutSeconds = orDefault(p.TimeoutSeconds, defaultProbeTimeout)
		p.PeriodSeconds = orDefault(p.PeriodSeconds, defaultProbePeriod)
		p.FailureThreshold = orDefault(p.FailureThreshold, defaultProbeFailures)

		if p.HTTPGet != nil {
			p.HTTPGet.Path = orDefault(p.HTTPGet.Path, defaultProbePath)
			p.HTTPGet.Port = orDefault(p.HTTPGet.Port, port)
		}

		if p.TCPSocket != nil {
			p.TCPSocket.Port = orDefault(p.TCPSocket.Port, port)
		}

		if p.GRPC != nil {
			p.GRPC.Port = orDefault(p.GRPC.Port, port)
		}
	}
}

// defaultProbePorts points the probes of a service's only container at the
// default ingress port when the container declares none. A job or a sidecar has
// no such port.
func defaultProbePorts(cs []driver.Container) {
	if len(cs) != 1 || len(cs[0].Ports) > 0 {
		return
	}

	for _, at := range probePtrs(&cs[0]) {
		p := *at
		if p == nil {
			continue
		}

		if p.HTTPGet != nil {
			p.HTTPGet.Port = orDefault(p.HTTPGet.Port, defaultPort)
		}

		if p.TCPSocket != nil {
			p.TCPSocket.Port = orDefault(p.TCPSocket.Port, defaultPort)
		}

		if p.GRPC != nil {
			p.GRPC.Port = orDefault(p.GRPC.Port, defaultPort)
		}
	}
}

// validateTaskSettings checks the volumes of the template at the path at, and the
// probes, mounts and dependencies of its containers.
func validateTaskSettings(at string, s *driver.TaskSettings, cs []driver.Container) error {
	volumes, err := validateVolumes(at, s.Volumes)
	if err != nil {
		return err
	}

	names := make(map[string]bool, len(cs))
	for i := range cs {
		names[cs[i].Name] = true
	}

	for i := range cs {
		field := at + ".containers[" + strconv.Itoa(i) + "]"

		if err := validateMounts(field, cs[i].VolumeMounts, volumes); err != nil {
			return err
		}

		if err := validateProbes(field, &cs[i]); err != nil {
			return err
		}

		if err := validateDependsOn(field, &cs[i], names); err != nil {
			return err
		}
	}

	return nil
}

// validateDependsOn checks that c depends only on other containers in names.
func validateDependsOn(at string, c *driver.Container, names map[string]bool) error {
	for _, dep := range c.DependsOn {
		if dep == "" || dep == c.Name || !names[dep] {
			return cerrors.Newf(cerrors.InvalidArgument, "%s.dependsOn: %q is not the name of another container.", at, dep)
		}
	}

	return nil
}

// validateVolumes checks the volumes of a template and returns them by name.
func validateVolumes(at string, vs []driver.Volume) (map[string]*driver.Volume, error) {
	volumes := make(map[string]*driver.Volume, len(vs))

	for i := range vs {
		v := &vs[i]
		field := at + ".volumes[" + strconv.Itoa(i) + "]"

		if err := validateVolume(field, v); err != nil {
			return nil, err
		}

		if volumes[v.Name] != nil {
			return nil, cerrors.Newf(cerrors.InvalidArgument, "%s.name: duplicate volume name %q.", field, v.Name)
		}

		volumes[v.Name] = v
	}

	return volumes, nil
}

func validateVolume(at string, v *driver.Volume) error {
	if v.Name == "" {
		return cerrors.Newf(cerrors.InvalidArgument, "%s.name: is required.", at)
	}

	sources := 0

	for _, set := range []bool{v.Secret != nil, v.CloudSQLInstance != nil, v.EmptyDir != nil, v.NFS != nil, v.GCS != nil} {
		if set {
			sources++
		}
	}

	if sources > 1 {
		return cerrors.Newf(cerrors.InvalidArgument, "%s: volume %q must have only one source, got %d.", at, v.Name, sources)
	}

	if v.Secret == nil {
		return nil
	}

	return validateSecretVolume(at+".secret", v.Secret)
}

func validateSecretVolume(at string, s *driver.SecretVolumeSource) error {
	if s.Secret == "" {
		return cerrors.Newf(cerrors.InvalidArgument, "%s.secret: is required.", at)
	}

	if err := validateFileMode(at+".defaultMode", s.DefaultMode); err != nil {
		return err
	}

	for i, item := range s.Items {
		field := at + ".items[" + strconv.Itoa(i) + "]"

		if item.Path == "" {
			return cerrors.Newf(cerrors.InvalidArgument, "%s.path: is required.", field)
		}

		if strings.HasPrefix(item.Path, "/") {
			return cerrors.Newf(cerrors.InvalidArgument, "%s.path: %q must be a relative path.", field, item.Path)
		}

		if item.Version == "" {
			return cerrors.Newf(cerrors.InvalidArgument, "%s.version: is required.", field)
		}

		if err := validateFileMode(field+".mode", item.Mode); err != nil {
			return err
		}
	}

	return nil
}

func validateFileMode(at string, mode int) error {
	if mode < 0 || mode > maxFileMode {
		return cerrors.Newf(cerrors.InvalidArgument, "%s: must be between 0 and 0777 (octal), got %#o.", at, mode)
	}

	return nil
}

// validateMounts checks the mounts of a container. A Cloud SQL volume has a fixed
// path, which its mount may leave out.
func validateMounts(at string, mounts []driver.VolumeMount, volumes map[string]*driver.Volume) error {
	for i, vm := range mounts {
		field := at + ".volumeMounts[" + strconv.Itoa(i) + "]"

		v := volumes[vm.Name]
		if v == nil {
			return cerrors.Newf(cerrors.InvalidArgument, "%s.name: %q is not the name of a volume.", field, vm.Name)
		}

		if err := validateMountPath(field+".mountPath", vm.MountPath, v.CloudSQLInstance != nil); err != nil {
			return err
		}

		if v.Secret != nil && vm.SubPath != "" {
			return cerrors.Newf(cerrors.InvalidArgument, "%s.subPath: is not supported for the secret volume %q.", field, vm.Name)
		}
	}

	return nil
}

func validateMountPath(at, path string, cloudSQL bool) error {
	switch {
	case cloudSQL && path != "" && path != cloudSQLMountPath:
		return cerrors.Newf(cerrors.InvalidArgument,
			"%s: a Cloud SQL volume must be mounted at %s, got %q.", at, cloudSQLMountPath, path)
	case !cloudSQL && path == "":
		return cerrors.Newf(cerrors.InvalidArgument, "%s: is required.", at)
	case strings.Contains(path, ":"):
		return cerrors.Newf(cerrors.InvalidArgument, "%s: %q must not contain ':'.", at, path)
	}

	return nil
}

func validateProbes(at string, c *driver.Container) error {
	for _, probe := range []struct {
		field string
		p     *driver.Probe
		limit int // of initialDelaySeconds and periodSeconds
	}{
		{fieldStartupProbe, c.StartupProbe, maxStartupSeconds},
		{fieldLivenessProbe, c.LivenessProbe, maxProbeSeconds},
		{fieldReadinessProbe, c.ReadinessProbe, maxProbeSeconds},
	} {
		if probe.p == nil {
			continue
		}

		if err := validateProbe(at+"."+probe.field, probe.p, probe.limit); err != nil {
			return err
		}
	}

	return nil
}

func validateProbe(at string, p *driver.Probe, limit int) error {
	for _, n := range []struct {
		field        string
		value        int
		lowest, most int
	}{
		{"initialDelaySeconds", p.InitialDelaySeconds, 0, limit},
		{"timeoutSeconds", p.TimeoutSeconds, 1, maxProbeSeconds},
		{"periodSeconds", p.PeriodSeconds, 1, limit},
	} {
		if n.value < n.lowest || n.value > n.most {
			return cerrors.Newf(cerrors.InvalidArgument, "%s.%s: must be between %d and %d, got %d.",
				at, n.field, n.lowest, n.most, n.value)
		}
	}

	if p.FailureThreshold < 1 {
		return cerrors.Newf(cerrors.InvalidArgument, "%s.failureThreshold: must be at least 1, got %d.", at, p.FailureThreshold)
	}

	if p.TimeoutSeconds > p.PeriodSeconds {
		return cerrors.Newf(cerrors.InvalidArgument, "%s.timeoutSeconds: %d must not be greater than periodSeconds, %d.",
			at, p.TimeoutSeconds, p.PeriodSeconds)
	}

	return validateProbeAction(at, p)
}

func validateProbeAction(at string, p *driver.Probe) error {
	actions, action, port := 0, "", 0

	if p.HTTPGet != nil {
		actions, action, port = actions+1, "httpGet", p.HTTPGet.Port
	}

	if p.TCPSocket != nil {
		actions, action, port = actions+1, "tcpSocket", p.TCPSocket.Port
	}

	if p.GRPC != nil {
		actions, action, port = actions+1, "grpc", p.GRPC.Port
	}

	if actions != 1 {
		return cerrors.Newf(cerrors.InvalidArgument,
			"%s: exactly one of httpGet, tcpSocket, or grpc must be specified, got %d.", at, actions)
	}

	// The port stays 0 when neither the probe nor its container names one.
	if port < 0 || port > maxPort {
		return cerrors.Newf(cerrors.InvalidArgument, "%s.%s.port: %d is not a valid port number; it must be between %d and %d.",
			at, action, port, minPort, maxPort)
	}

	if p.HTTPGet == nil {
		return nil
	}

	for i, h := range p.HTTPGet.HTTPHeaders {
		if h.Name == "" {
			return cerrors.Newf(cerrors.InvalidArgument, "%s.httpGet.httpHeaders[%d].name: is required.", at, i)
		}
	}

	return nil
}

func validateBinaryAuthorization(b *driver.BinaryAuthorization) error {
	if b == nil {
		return nil
	}

	useDefault := b.UseDefault != nil && *b.UseDefault

	if b.UseDefault != nil && b.Policy != "" {
		return cerrors.New(cerrors.InvalidArgument, "binaryAuthorization: must set only one of useDefault and policy.")
	}

	if b.BreakglassJustification != "" && b.Policy == "" && !useDefault {
		return cerrors.New(cerrors.InvalidArgument,
			"binaryAuthorization.breakglassJustification: must be empty when binary authorization is disabled.")
	}

	return nil
}

// validateShutdownDuration checks template.encryptionKeyShutdownDuration, which
// counts whole hours.
func validateShutdownDuration(v string) error {
	if v == "" {
		return nil
	}

	d, err := time.ParseDuration(v)
	if err != nil || !durationPattern.MatchString(v) || d%time.Hour != 0 {
		return cerrors.Newf(cerrors.InvalidArgument, "template.encryptionKeyShutdownDuration: %q must be a duration in seconds "+
			"ending with 's' and a multiple of 1 hour (3600s).", v)
	}

	return nil
}

// validateUtilization checks the load targets of the template scaling.
func validateUtilization(s *driver.ServiceScaling) error {
	for _, u := range []struct {
		field string
		value *float64
		most  float64
	}{
		{"cpuUtilization", s.CPUUtilization, maxCPUUtilization},
		{"concurrencyUtilization", s.ConcurrencyUtilization, maxRequestUtilization},
	} {
		if u.value != nil && *u.value != 0 && (*u.value < minUtilization || *u.value > u.most) {
			return cerrors.Newf(cerrors.InvalidArgument,
				"template.scaling.%s: must be 0 or between %g and %g, got %g.", u.field, minUtilization, u.most, *u.value)
		}
	}

	if isZero(s.CPUUtilization) && isZero(s.ConcurrencyUtilization) {
		return cerrors.New(cerrors.InvalidArgument,
			"template.scaling: cpuUtilization and concurrencyUtilization cannot both be disabled.")
	}

	return nil
}

func isZero(v *float64) bool { return v != nil && *v == 0 }

// settingMergers copies each field of the service and template settings that an
// update mask can select.
func settingMergers() map[string]maskMerger {
	return map[string]maskMerger{
		"scaling.maxInstanceCount":    func(s *driver.Service, c *driver.ServiceConfig) { s.MaxInstances = c.MaxInstances },
		"scaling.scalingMode":         func(s *driver.Service, c *driver.ServiceConfig) { s.ScalingMode = c.ScalingMode },
		"scaling.manualInstanceCount": func(s *driver.Service, c *driver.ServiceConfig) { s.ManualInstances = clonePtr(c.ManualInstances) },
		"defaultUriDisabled": mergeSettings(func(dst, src *driver.ServiceSettings) {
			dst.DefaultURIDisabled = src.DefaultURIDisabled
		}),
		"iapEnabled": mergeSettings(func(dst, src *driver.ServiceSettings) { dst.IAPEnabled = src.IAPEnabled }),
		"sshEnabled": mergeSettings(func(dst, src *driver.ServiceSettings) { dst.SSHEnabled = src.SSHEnabled }),
		fieldBinaryAuthorization: mergeSettings(func(dst, src *driver.ServiceSettings) {
			dst.BinaryAuthorization = src.BinaryAuthorization
		}),
		fieldBuildConfig: mergeSettings(func(dst, src *driver.ServiceSettings) { dst.BuildConfig = src.BuildConfig }),
		fieldMultiRegionSettings: mergeSettings(func(dst, src *driver.ServiceSettings) {
			dst.MultiRegionSettings = src.MultiRegionSettings
		}),
		"binaryAuthorization.useDefault": mergeBinaryAuthorization(func(dst, src *driver.BinaryAuthorization) {
			dst.UseDefault = src.UseDefault
			// The two are one choice: picking one drops the other. A request
			// that sends both keeps both and is refused.
			if src.UseDefault != nil && src.Policy == "" {
				dst.Policy = ""
			}
		}),
		"binaryAuthorization.policy": mergeBinaryAuthorization(func(dst, src *driver.BinaryAuthorization) {
			dst.Policy = src.Policy
			if src.Policy != "" && src.UseDefault == nil {
				dst.UseDefault = nil
			}
		}),
		"binaryAuthorization.breakglassJustification": mergeBinaryAuthorization(func(dst, src *driver.BinaryAuthorization) {
			dst.BreakglassJustification = src.BreakglassJustification
		}),
		"multiRegionSettings.regions": mergeMultiRegion(func(dst, src *driver.MultiRegionSettings) { dst.Regions = src.Regions }),
		"multiRegionSettings.multiRegionId": mergeMultiRegion(func(dst, src *driver.MultiRegionSettings) {
			dst.MultiRegionID = src.MultiRegionID
		}),
		"buildConfig.sourceLocation": mergeBuildConfig(func(dst, src *driver.BuildConfig) { dst.SourceLocation = src.SourceLocation }),
		"buildConfig.functionTarget": mergeBuildConfig(func(dst, src *driver.BuildConfig) { dst.FunctionTarget = src.FunctionTarget }),
		"buildConfig.imageUri":       mergeBuildConfig(func(dst, src *driver.BuildConfig) { dst.ImageURI = src.ImageURI }),
		"buildConfig.baseImage":      mergeBuildConfig(func(dst, src *driver.BuildConfig) { dst.BaseImage = src.BaseImage }),
		"buildConfig.enableAutomaticUpdates": mergeBuildConfig(func(dst, src *driver.BuildConfig) {
			dst.EnableAutomaticUpdates = src.EnableAutomaticUpdates
		}),
		"buildConfig.workerPool": mergeBuildConfig(func(dst, src *driver.BuildConfig) { dst.WorkerPool = src.WorkerPool }),
		"buildConfig.environmentVariables": mergeBuildConfig(func(dst, src *driver.BuildConfig) {
			dst.EnvironmentVariables = src.EnvironmentVariables
		}),
		"buildConfig.serviceAccount": mergeBuildConfig(func(dst, src *driver.BuildConfig) { dst.ServiceAccount = src.ServiceAccount }),
	}
}

// templateMergers is settingMergers for the settings of the revision template.
func templateMergers() map[string]maskMerger {
	// NodeSelector and ServiceMesh have one field, so naming it names all of them.
	selector := mergeTemplate(func(dst, src *driver.RevisionSettings) { dst.NodeSelector = src.NodeSelector })
	mesh := mergeTemplate(func(dst, src *driver.RevisionSettings) { dst.ServiceMesh = src.ServiceMesh })

	return map[string]maskMerger{
		fieldTemplateNodeSelector:           selector,
		"template.nodeSelector.accelerator": selector,
		fieldTemplateServiceMesh:            mesh,
		"template.serviceMesh.mesh":         mesh,

		"template.volumes":       mergeTemplate(func(dst, src *driver.RevisionSettings) { dst.Volumes = src.Volumes }),
		"template.encryptionKey": mergeTemplate(func(dst, src *driver.RevisionSettings) { dst.EncryptionKey = src.EncryptionKey }),
		"template.encryptionKeyRevocationAction": mergeTemplate(func(dst, src *driver.RevisionSettings) {
			dst.EncryptionKeyRevocationAction = src.EncryptionKeyRevocationAction
		}),
		"template.encryptionKeyShutdownDuration": mergeTemplate(func(dst, src *driver.RevisionSettings) {
			dst.EncryptionKeyShutdownDuration = src.EncryptionKeyShutdownDuration
		}),
		"template.healthCheckDisabled": mergeTemplate(func(dst, src *driver.RevisionSettings) {
			dst.HealthCheckDisabled = src.HealthCheckDisabled
		}),
		"template.gpuZonalRedundancyDisabled": mergeTemplate(func(dst, src *driver.RevisionSettings) {
			dst.GPUZonalRedundancyDisabled = src.GPUZonalRedundancyDisabled
		}),
		"template.client":        mergeTemplate(func(dst, src *driver.RevisionSettings) { dst.Client = src.Client }),
		"template.clientVersion": mergeTemplate(func(dst, src *driver.RevisionSettings) { dst.ClientVersion = src.ClientVersion }),
		"template.scaling.cpuUtilization": mergeScaling(func(dst, src *driver.ServiceScaling) {
			dst.CPUUtilization = clonePtr(src.CPUUtilization)
		}),
		"template.scaling.concurrencyUtilization": mergeScaling(func(dst, src *driver.ServiceScaling) {
			dst.ConcurrencyUtilization = clonePtr(src.ConcurrencyUtilization)
		}),
	}
}

func mergeSettings(set func(dst, src *driver.ServiceSettings)) maskMerger {
	return func(s *driver.Service, c *driver.ServiceConfig) {
		src := cloneServiceSettings(c.Settings)
		set(&s.Settings, &src)
	}
}

func mergeTemplate(set func(dst, src *driver.RevisionSettings)) maskMerger {
	return func(s *driver.Service, c *driver.ServiceConfig) {
		src := cloneRevisionSettings(c.Template)
		set(&s.Template, &src)
	}
}

func mergeBinaryAuthorization(set func(dst, src *driver.BinaryAuthorization)) maskMerger {
	return mergeSettings(func(dst, src *driver.ServiceSettings) {
		mergeMessage(&dst.BinaryAuthorization, src.BinaryAuthorization, set)
	})
}

func mergeBuildConfig(set func(dst, src *driver.BuildConfig)) maskMerger {
	return mergeSettings(func(dst, src *driver.ServiceSettings) { mergeMessage(&dst.BuildConfig, src.BuildConfig, set) })
}

func mergeMultiRegion(set func(dst, src *driver.MultiRegionSettings)) maskMerger {
	return mergeSettings(func(dst, src *driver.ServiceSettings) {
		mergeMessage(&dst.MultiRegionSettings, src.MultiRegionSettings, set)
	})
}

// mergeMessage applies set to the message at dst. A field the update leaves out
// is cleared; with no message on either side there is nothing to clear.
func mergeMessage[T any](dst **T, src *T, set func(dst, src *T)) {
	if *dst == nil && src == nil {
		return
	}

	*dst = orEmpty(*dst)
	set(*dst, orEmpty(src))
}
