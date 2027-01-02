package cloudrun

import (
	"cmp"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
)

// This file maps the settings a template carries onto the v1 (Knative) API. The
// v2 API uses the driver's types as they are. v1 has the same fields for volumes,
// mounts and probes under Kubernetes names, and annotations for the rest.

const (
	annBinAuthz      = "run.googleapis.com/binary-authorization"
	annBreakglass    = "run.googleapis.com/binary-authorization-breakglass"
	annURLDisabled   = "run.googleapis.com/default-url-disabled"
	annIAP           = "run.googleapis.com/iap-enabled"
	annServiceMax    = "run.googleapis.com/maxScale"
	annScalingMode   = "run.googleapis.com/scalingMode"
	annManualCount   = "run.googleapis.com/manualInstanceCount"
	annEncryptionKey = "run.googleapis.com/encryption-key"
	annRevocation    = "run.googleapis.com/post-key-revocation-action-type"
	annShutdownHours = "run.googleapis.com/encryption-key-shutdown-hours"
	annHealthCheck   = "run.googleapis.com/health-check-disabled"
	annGPURedundancy = "run.googleapis.com/gpu-zonal-redundancy-disabled"
	annMesh          = "run.googleapis.com/mesh"
	annDependencies  = "run.googleapis.com/container-dependencies"
	annCloudSQL      = "run.googleapis.com/cloudsql-instances"
	annSecrets       = "run.googleapis.com/secrets" //nolint:gosec // G101: an annotation name, not a credential.
	annBaseImages    = "run.googleapis.com/base-images"
	keyAccelerator   = "run.googleapis.com/accelerator" // of a node selector

	binAuthzDefault  = "default"
	cloudSQLVolume   = "cloudsql" // the volume name v1 reserves
	cloudSQLPath     = "/cloudsql"
	gcsFuseDriver    = "gcsfuse.run.googleapis.com"
	attrBucketName   = "bucketName"
	attrMountOptions = "mountOptions"
)

type knVolume struct {
	Name     string                  `json:"name,omitempty"`
	Secret   *knSecretVolume         `json:"secret,omitempty"`
	EmptyDir *knEmptyDir             `json:"emptyDir,omitempty"`
	NFS      *driver.NFSVolumeSource `json:"nfs,omitempty"`
	CSI      *knCSIVolume            `json:"csi,omitempty"`
}

type knSecretVolume struct {
	SecretName  string        `json:"secretName,omitempty"`
	Items       []knKeyToPath `json:"items,omitempty"`
	DefaultMode int           `json:"defaultMode,omitempty"`
}

type knKeyToPath struct {
	Key  string `json:"key,omitempty"`
	Path string `json:"path,omitempty"`
	Mode int    `json:"mode,omitempty"`
}

// knEmptyDir spells the medium "Memory", where v2 has the enum MEMORY.
type knEmptyDir struct {
	Medium    string `json:"medium,omitempty"`
	SizeLimit string `json:"sizeLimit,omitempty"`
}

type knCSIVolume struct {
	Driver           string            `json:"driver,omitempty"`
	ReadOnly         bool              `json:"readOnly,omitempty"`
	VolumeAttributes map[string]string `json:"volumeAttributes,omitempty"`
}

func volumesFromV1(in []knVolume) []driver.Volume {
	out := make([]driver.Volume, 0, len(in))

	for _, v := range in {
		d := driver.Volume{Name: v.Name, NFS: v.NFS}

		if s := v.Secret; s != nil {
			d.Secret = &driver.SecretVolumeSource{Secret: s.SecretName, DefaultMode: s.DefaultMode}
			for _, item := range s.Items {
				d.Secret.Items = append(d.Secret.Items, driver.VersionToPath{Path: item.Path, Version: item.Key, Mode: item.Mode})
			}
		}

		if v.EmptyDir != nil {
			d.EmptyDir = &driver.EmptyDirVolumeSource{Medium: strings.ToUpper(v.EmptyDir.Medium), SizeLimit: v.EmptyDir.SizeLimit}
		}

		if v.CSI != nil && v.CSI.Driver == gcsFuseDriver {
			d.GCS = &driver.GCSVolumeSource{Bucket: v.CSI.VolumeAttributes[attrBucketName], ReadOnly: v.CSI.ReadOnly}
			if options := v.CSI.VolumeAttributes[attrMountOptions]; options != "" {
				d.GCS.MountOptions = strings.Split(options, ",")
			}
		}

		out = append(out, d)
	}

	return out
}

// volumesToV1 leaves out the Cloud SQL volumes, which v1 shows as an annotation.
func volumesToV1(in []driver.Volume, aliases map[string]string) []knVolume {
	out := make([]knVolume, 0, len(in))

	for _, v := range in {
		if v.CloudSQLInstance != nil {
			continue
		}

		k := knVolume{Name: v.Name, NFS: v.NFS}

		if s := v.Secret; s != nil {
			k.Secret = &knSecretVolume{SecretName: cmp.Or(aliases[s.Secret], s.Secret), DefaultMode: s.DefaultMode}
			for _, item := range s.Items {
				k.Secret.Items = append(k.Secret.Items, knKeyToPath{Key: item.Version, Path: item.Path, Mode: item.Mode})
			}
		}

		if v.EmptyDir != nil {
			k.EmptyDir = &knEmptyDir{Medium: capitalized(v.EmptyDir.Medium), SizeLimit: v.EmptyDir.SizeLimit}
		}

		if v.GCS != nil {
			k.CSI = &knCSIVolume{
				Driver: gcsFuseDriver, ReadOnly: v.GCS.ReadOnly, VolumeAttributes: map[string]string{attrBucketName: v.GCS.Bucket},
			}
			setAnnotation(k.CSI.VolumeAttributes, attrMountOptions, strings.Join(v.GCS.MountOptions, ","))
		}

		out = append(out, k)
	}

	return out
}

// v1 names a secret of another project by an alias, which the
// run.googleapis.com/secrets annotation defines as alias:projects/p/secrets/s.

// resolveSecretAliases replaces the aliases in the volumes and variables with
// the secrets the annotation defines them as.
func resolveSecretAliases(annotation string, volumes []driver.Volume, cs []driver.Container) {
	paths := map[string]string{}

	for _, def := range strings.Split(annotation, ",") {
		if alias, path, ok := strings.Cut(strings.TrimSpace(def), ":"); ok {
			paths[alias] = path
		}
	}

	for i := range volumes {
		if s := volumes[i].Secret; s != nil {
			s.Secret = cmp.Or(paths[s.Secret], s.Secret)
		}
	}

	for i := range cs {
		for j := range cs[i].Env {
			cs[i].Env[j].Secret = cmp.Or(paths[cs[i].Env[j].Secret], cs[i].Env[j].Secret)
		}
	}
}

// secretAliases gives each secret of the volumes and variables that is named by
// its full path an alias that no local secret of theirs uses. The names that
// annotation defines come first, so a client reads back the aliases it sent.
func secretAliases(annotation string, volumes []driver.Volume, cs []driver.Container) map[string]string {
	var paths []string

	taken := map[string]bool{}
	used := map[string]bool{}

	for _, secret := range secretRefs(volumes, cs) {
		if strings.HasPrefix(secret, "projects/") {
			paths = append(paths, secret)
			used[secret] = true
		} else {
			taken[secret] = true
		}
	}

	out := definedAliases(annotation, used, taken)

	for _, path := range paths {
		if out[path] != "" {
			continue
		}

		out[path] = freeAlias(path, taken)
		taken[out[path]] = true
	}

	return out
}

// definedAliases are the aliases annotation defines for the used paths. It marks
// them as taken.
func definedAliases(annotation string, used, taken map[string]bool) map[string]string {
	out := map[string]string{}

	for _, def := range strings.Split(annotation, ",") {
		alias, path, ok := strings.Cut(strings.TrimSpace(def), ":")
		if ok && used[path] && out[path] == "" && !taken[alias] {
			out[path], taken[alias] = alias, true
		}
	}

	return out
}

// freeAlias is the secret's id, numbered when that name is taken.
func freeAlias(path string, taken map[string]bool) string {
	id := path[strings.LastIndex(path, "/")+1:]
	alias := id

	for n := 2; taken[alias]; n++ {
		alias = id + "-" + strconv.Itoa(n)
	}

	return alias
}

// secretRefs are the secrets the volumes and then the variables name.
func secretRefs(volumes []driver.Volume, cs []driver.Container) []string {
	var refs []string

	for _, v := range volumes {
		if v.Secret != nil {
			refs = append(refs, v.Secret.Secret)
		}
	}

	for i := range cs {
		for _, e := range cs[i].Env {
			if e.Secret != "" {
				refs = append(refs, e.Secret)
			}
		}
	}

	return refs
}

// setSecretAnnotation writes the annotation that defines aliases, and drops a
// stored one when nothing needs an alias any more.
func setSecretAnnotation(ann, aliases map[string]string) {
	defs := make([]string, 0, len(aliases))

	for path, alias := range aliases {
		defs = append(defs, alias+":"+path)
	}

	slices.Sort(defs)
	delete(ann, annSecrets)
	setAnnotation(ann, annSecrets, strings.Join(defs, ","))
}

// capitalized turns an enum value such as MEMORY into Memory.
func capitalized(enum string) string {
	if enum == "" {
		return ""
	}

	return enum[:1] + strings.ToLower(enum[1:])
}

// mountsToV1 leaves out the mounts of the Cloud SQL volumes.
func mountsToV1(mounts []driver.VolumeMount, volumes []driver.Volume) []driver.VolumeMount {
	sql := map[string]bool{}
	for _, v := range volumes {
		sql[v.Name] = v.CloudSQLInstance != nil
	}

	var out []driver.VolumeMount

	for _, m := range mounts {
		if !sql[m.Name] {
			out = append(out, m)
		}
	}

	return out
}

// serviceSettingsFromV1 lifts the annotations of a service that hold typed
// fields into cfg.
func serviceSettingsFromV1(cfg *driver.ServiceConfig, ann map[string]string) {
	cfg.MaxInstances, _ = strconv.Atoi(takeAnnotation(ann, annServiceMax))
	cfg.ScalingMode = strings.ToUpper(takeAnnotation(ann, annScalingMode))

	if n, err := strconv.Atoi(takeAnnotation(ann, annManualCount)); err == nil {
		cfg.ManualInstances = &n
	}

	cfg.Settings = driver.ServiceSettings{
		BinaryAuthorization: binAuthzFromV1(ann),
		DefaultURIDisabled:  takeAnnotation(ann, annURLDisabled) == trueValue,
		IAPEnabled:          takeAnnotation(ann, annIAP) == trueValue,
	}
}

func serviceSettingsToV1(ann map[string]string, s *driver.Service) {
	if s.MaxInstances > 0 {
		ann[annServiceMax] = strconv.Itoa(s.MaxInstances)
	}

	setAnnotation(ann, annScalingMode, strings.ToLower(s.ScalingMode))

	if s.ManualInstances != nil {
		ann[annManualCount] = strconv.Itoa(*s.ManualInstances)
	}

	binAuthzToV1(ann, s.Settings.BinaryAuthorization)
	setFlag(ann, annURLDisabled, s.Settings.DefaultURIDisabled)
	setFlag(ann, annIAP, s.Settings.IAPEnabled)
}

func setFlag(ann map[string]string, key string, on bool) {
	if on {
		ann[key] = trueValue
	}
}

// binAuthzFromV1 reads the policy annotation: "default" or a policy path.
func binAuthzFromV1(ann map[string]string) *driver.BinaryAuthorization {
	policy, breakglass := takeAnnotation(ann, annBinAuthz), takeAnnotation(ann, annBreakglass)
	if policy == "" && breakglass == "" {
		return nil
	}

	if policy != binAuthzDefault {
		return &driver.BinaryAuthorization{Policy: policy, BreakglassJustification: breakglass}
	}

	useDefault := true

	return &driver.BinaryAuthorization{UseDefault: &useDefault, BreakglassJustification: breakglass}
}

func binAuthzToV1(ann map[string]string, b *driver.BinaryAuthorization) {
	if b == nil {
		return
	}

	setAnnotation(ann, annBinAuthz, b.Policy)
	setAnnotation(ann, annBreakglass, b.BreakglassJustification)

	if b.UseDefault != nil && *b.UseDefault {
		ann[annBinAuthz] = binAuthzDefault
	}
}

// revisionSettingsFromV1 lifts the annotations of a revision template that hold
// typed fields. It adds what they say about containers to cs.
func revisionSettingsFromV1(ann map[string]string, spec *knPodSpec, cs []driver.Container) driver.RevisionSettings {
	out := driver.RevisionSettings{
		TaskSettings:        taskSettingsFromV1(ann, spec.Volumes, spec.NodeSelector, cs),
		HealthCheckDisabled: takeAnnotation(ann, annHealthCheck) == trueValue,
	}

	switch action := takeAnnotation(ann, annRevocation); action {
	case "":
	case v1RevocationShutdown:
		out.EncryptionKeyRevocationAction = revocationShutdown
	default:
		out.EncryptionKeyRevocationAction = strings.ToUpper(strings.ReplaceAll(action, "-", "_"))
	}

	if hours, err := strconv.Atoi(takeAnnotation(ann, annShutdownHours)); err == nil {
		out.EncryptionKeyShutdownDuration = strconv.Itoa(hours*secondsPerHour) + "s"
	}

	if mesh := takeAnnotation(ann, annMesh); mesh != "" {
		out.ServiceMesh = &driver.ServiceMesh{Mesh: mesh}
	}

	return out
}

const secondsPerHour = int(time.Hour / time.Second)

func revisionSettingsToV1(ann map[string]string, s *driver.RevisionSettings, cs []driver.Container) {
	taskSettingsToV1(ann, &s.TaskSettings, cs)
	setFlag(ann, annHealthCheck, s.HealthCheckDisabled)

	switch s.EncryptionKeyRevocationAction {
	case revocationPreventNew:
		ann[annRevocation] = "prevent-new"
	case revocationShutdown:
		ann[annRevocation] = v1RevocationShutdown
	}

	if s.EncryptionKeyShutdownDuration != "" {
		ann[annShutdownHours] = strconv.Itoa(int(timeoutSeconds(s.EncryptionKeyShutdownDuration)) / secondsPerHour)
	}

	if s.ServiceMesh != nil {
		setAnnotation(ann, annMesh, s.ServiceMesh.Mesh)
	}
}

// taskSettingsFromV1 is revisionSettingsFromV1 for what a job's task has too.
func taskSettingsFromV1(
	ann map[string]string, volumes []knVolume, selector map[string]string, cs []driver.Container,
) driver.TaskSettings {
	out := driver.TaskSettings{Volumes: volumesFromV1(volumes), EncryptionKey: takeAnnotation(ann, annEncryptionKey)}
	// The annotation stays stored, so a read can give the same aliases back.
	resolveSecretAliases(ann[annSecrets], out.Volumes, cs)

	if gpu := selector[keyAccelerator]; gpu != "" {
		out.NodeSelector = &driver.NodeSelector{Accelerator: gpu}
	}

	if off, err := strconv.ParseBool(takeAnnotation(ann, annGPURedundancy)); err == nil {
		out.GPUZonalRedundancyDisabled = &off
	}

	// The instances are mounted in the first container, the one that also takes
	// the CPU annotations.
	if instances := takeAnnotation(ann, annCloudSQL); instances != "" && len(cs) > 0 {
		out.Volumes = append(out.Volumes, driver.Volume{
			Name: cloudSQLVolume, CloudSQLInstance: &driver.CloudSQLInstance{Instances: strings.Split(instances, ",")},
		})

		cs[0].VolumeMounts = append(cs[0].VolumeMounts, driver.VolumeMount{Name: cloudSQLVolume, MountPath: cloudSQLPath})
	}

	containerAnnotationsFromV1(ann, cs)

	return out
}

// containerAnnotationsFromV1 reads the annotations that are JSON objects keyed by
// container name.
func containerAnnotationsFromV1(ann map[string]string, cs []driver.Container) {
	var (
		dependencies map[string][]string
		baseImages   map[string]string
	)

	_ = json.Unmarshal([]byte(takeAnnotation(ann, annDependencies)), &dependencies)
	_ = json.Unmarshal([]byte(takeAnnotation(ann, annBaseImages)), &baseImages)

	for i := range cs {
		cs[i].DependsOn = dependencies[cs[i].Name]
		cs[i].BaseImageURI = baseImages[cs[i].Name]
	}
}

func taskSettingsToV1(ann map[string]string, s *driver.TaskSettings, cs []driver.Container) {
	setAnnotation(ann, annEncryptionKey, s.EncryptionKey)

	if s.GPUZonalRedundancyDisabled != nil {
		ann[annGPURedundancy] = strconv.FormatBool(*s.GPUZonalRedundancyDisabled)
	}

	var instances []string

	for _, v := range s.Volumes {
		if v.CloudSQLInstance != nil {
			instances = append(instances, v.CloudSQLInstance.Instances...)
		}
	}

	setAnnotation(ann, annCloudSQL, strings.Join(instances, ","))
	setSecretAnnotation(ann, secretAliases(ann[annSecrets], s.Volumes, cs))

	dependencies, baseImages := map[string][]string{}, map[string]string{}

	for i := range cs {
		if len(cs[i].DependsOn) > 0 {
			dependencies[cs[i].Name] = cs[i].DependsOn
		}

		if cs[i].BaseImageURI != "" {
			baseImages[cs[i].Name] = cs[i].BaseImageURI
		}
	}

	setJSON(ann, annDependencies, dependencies)
	setJSON(ann, annBaseImages, baseImages)
}

func setJSON[V any](ann map[string]string, annKey string, m map[string]V) {
	if len(m) == 0 {
		return
	}

	if b, err := json.Marshal(m); err == nil {
		ann[annKey] = string(b)
	}
}

func nodeSelectorToV1(s *driver.NodeSelector) map[string]string {
	if s == nil {
		return nil
	}

	return map[string]string{keyAccelerator: s.Accelerator}
}
