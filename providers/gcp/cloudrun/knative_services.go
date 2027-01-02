package cloudrun

import (
	"maps"
	"slices"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
)

const (
	manifestAPIVersion = "serving.knative.dev/v1"
	manifestKind       = "Service"
)

// SetProjectNumbers wires the lookup of a project's number, which a v1 manifest
// may give as its namespace instead of the project ID.
func (m *Mock) SetProjectNumbers(fn func(project string) string) { m.projectNumber = fn }

// checkManifest checks that a v1 manifest describes a service, and the one the
// request addresses: name in project. See
// https://cloud.google.com/run/docs/reference/rest/v1/namespaces.services.
func (m *Mock) checkManifest(manifest *driver.ServiceManifest, project, name string) error {
	if manifest == nil {
		return nil
	}

	if manifest.APIVersion != manifestAPIVersion {
		return cerrors.Newf(cerrors.InvalidArgument, "apiVersion: Invalid value %q; it must be %q.",
			manifest.APIVersion, manifestAPIVersion)
	}

	if manifest.Kind != manifestKind {
		return cerrors.Newf(cerrors.InvalidArgument, "kind: Invalid value %q; it must be %q.", manifest.Kind, manifestKind)
	}

	if ns := manifest.Namespace; ns != "" && !m.sameProject(ns, project) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"metadata.namespace: Invalid value %q; it must be the ID or number of project %q.", ns, project)
	}

	if manifest.Name != "" && manifest.Name != name {
		return cerrors.Newf(cerrors.InvalidArgument,
			"metadata.name: Invalid value %q; it must match the service name %q in the request.", manifest.Name, name)
	}

	return nil
}

// checkReadable refuses a v1 write with a value that could not be read, which
// would otherwise clear the stored setting.
func checkReadable(unreadable []driver.UnreadableValue) error {
	if len(unreadable) == 0 {
		return nil
	}

	u := unreadable[0]

	return cerrors.Newf(cerrors.InvalidArgument, "%s: Invalid value %q; it must be %s.", u.Field, u.Value, u.Want)
}

// sameProject reports whether a and b, each a project ID or number, name one
// project.
func (m *Mock) sameProject(a, b string) bool {
	return a == b || (m.projectNumber != nil && (m.projectNumber(a) == b || a == m.projectNumber(b)))
}

// A v1 (Knative) replace sends the whole resource, but v1 cannot say everything
// v2 stores. What it cannot say keeps its stored value.

// keepBeyondV1 restores on svc what a v1 replace of stored cannot express.
func keepBeyondV1(svc, stored *driver.Service) {
	kept := cloneServiceSettings(stored.Settings)
	svc.Settings.BuildConfig = kept.BuildConfig
	svc.Settings.SSHEnabled = kept.SSHEnabled
	svc.Settings.MultiRegionSettings = kept.MultiRegionSettings

	old := stored.Clone()
	svc.Client, svc.ClientVersion = old.Client, old.ClientVersion
	svc.Template.Client, svc.Template.ClientVersion = old.Template.Client, old.Template.ClientVersion
	keepUtilization(svc, old.Scaling)
	keepSourceCode(svc.Containers, old.Containers)
	keepCloudSQL(&svc.Template.Volumes, svc.Containers, old.Template.Volumes, old.Containers)
}

// keepJobBeyondV1 is keepBeyondV1 for a job.
func keepJobBeyondV1(cfg *driver.JobConfig, stored *driver.Job) {
	old := stored.Clone()

	cfg.Settings.Client, cfg.Settings.ClientVersion = old.Settings.Client, old.Settings.ClientVersion
	cfg.Settings.StartExecutionToken = old.Settings.StartExecutionToken
	cfg.Settings.RunExecutionToken = old.Settings.RunExecutionToken
	cfg.ExecutionTemplate.Client = old.ExecutionTemplate.Client
	cfg.ExecutionTemplate.ClientVersion = old.ExecutionTemplate.ClientVersion
	keepSourceCode(cfg.Containers, old.Containers)
	keepCloudSQL(&cfg.Task.Volumes, cfg.Containers, old.Task.Volumes, old.Containers)
}

// keepUtilization restores the load targets, which v1 has no field for.
func keepUtilization(svc *driver.Service, old *driver.ServiceScaling) {
	if old == nil || (old.CPUUtilization == nil && old.ConcurrencyUtilization == nil) {
		return
	}

	if svc.Scaling == nil {
		svc.Scaling = &driver.ServiceScaling{}
	}

	svc.Scaling.CPUUtilization, svc.Scaling.ConcurrencyUtilization = old.CPUUtilization, old.ConcurrencyUtilization
}

// keepSourceCode restores the source of each container from the stored one of
// the same name.
func keepSourceCode(cs, oldCS []driver.Container) {
	for i := range cs {
		j := slices.IndexFunc(oldCS, func(c driver.Container) bool { return c.Name == cs[i].Name })
		if j >= 0 {
			cs[i].SourceCode = oldCS[j].SourceCode
		}
	}
}

// keepCloudSQL restores the Cloud SQL volumes and mounts of a resource whose
// instances a v1 replace left as they were. v1 names only the instances, so the
// request arrives with one volume mounted in the first container.
func keepCloudSQL(volumes *[]driver.Volume, cs []driver.Container, oldVolumes []driver.Volume, oldCS []driver.Container) {
	instances := cloudSQLInstances(oldVolumes)
	if len(instances) == 0 || !slices.Equal(instances, cloudSQLInstances(*volumes)) {
		return
	}

	injected := cloudSQLVolumeNames(*volumes)
	freeCloudSQLNames(*volumes, oldVolumes, oldCS)
	*volumes = keepCloudSQLVolumes(*volumes, oldVolumes)

	// cloudSQLInstances found instances above, so there is a stored SQL volume.
	first := oldVolumes[slices.IndexFunc(oldVolumes, isCloudSQL)].Name

	keepCloudSQLMounts(cs, oldCS, injected, cloudSQLVolumeNames(oldVolumes), first)
}

// freeCloudSQLNames renames each stored Cloud SQL volume, and its mounts, whose
// name the request gives to a volume of another kind.
func freeCloudSQLNames(volumes, oldVolumes []driver.Volume, oldCS []driver.Container) {
	requested := map[string]bool{}

	for _, v := range volumes {
		if !isCloudSQL(v) {
			requested[v.Name] = true
		}
	}

	taken := maps.Clone(requested)
	for _, v := range oldVolumes {
		taken[v.Name] = true
	}

	for i := range oldVolumes {
		name := oldVolumes[i].Name
		if !isCloudSQL(oldVolumes[i]) || !requested[name] {
			continue
		}

		free := name + "-sql"
		for n := 2; taken[free]; n++ {
			free = name + "-sql-" + strconv.Itoa(n)
		}

		oldVolumes[i].Name, taken[free] = free, true

		for j := range oldCS {
			renameMounts(oldCS[j].VolumeMounts, func(vm driver.VolumeMount) bool { return vm.Name == name }, free)
		}
	}
}

// keepCloudSQLVolumes is the requested volumes with the stored Cloud SQL ones in
// place of the injected one.
func keepCloudSQLVolumes(volumes, oldVolumes []driver.Volume) []driver.Volume {
	rest := slices.DeleteFunc(slices.Clone(volumes), isCloudSQL)
	if !sameNames(rest, slices.DeleteFunc(slices.Clone(oldVolumes), isCloudSQL)) {
		sql := slices.DeleteFunc(slices.Clone(oldVolumes), func(v driver.Volume) bool { return !isCloudSQL(v) })

		return slices.Concat(rest, sql)
	}

	// Keep the stored order, so an unchanged replace cuts no revision.
	merged := slices.Clone(oldVolumes)

	for i := range merged {
		j := slices.IndexFunc(rest, func(v driver.Volume) bool { return v.Name == merged[i].Name })
		if j >= 0 && !isCloudSQL(merged[i]) {
			merged[i] = rest[j]
		}
	}

	return merged
}

// keepCloudSQLMounts swaps each container's injected Cloud SQL mount for the
// mounts it had before.
func keepCloudSQLMounts(cs, oldCS []driver.Container, injected, stored map[string]bool, volume string) {
	isInjected := func(vm driver.VolumeMount) bool { return injected[vm.Name] && vm.MountPath == cloudSQLMountPath }
	isStored := func(vm driver.VolumeMount) bool { return stored[vm.Name] }

	for i := range cs {
		mounts := slices.DeleteFunc(slices.Clone(cs[i].VolumeMounts), isInjected)

		j := slices.IndexFunc(oldCS, func(c driver.Container) bool { return c.Name == cs[i].Name })
		if j < 0 {
			// A new or renamed container keeps the connection it asked for.
			renameMounts(cs[i].VolumeMounts, isInjected, volume)

			continue
		}

		before := oldCS[j].VolumeMounts
		if slices.Equal(mounts, slices.DeleteFunc(slices.Clone(before), isStored)) {
			cs[i].VolumeMounts = slices.Clone(before)

			continue
		}

		sql := slices.DeleteFunc(slices.Clone(before), func(vm driver.VolumeMount) bool { return !isStored(vm) })
		cs[i].VolumeMounts = slices.Concat(mounts, sql)
	}
}

// renameMounts points the mounts that match at volume.
func renameMounts(mounts []driver.VolumeMount, match func(driver.VolumeMount) bool, volume string) {
	for i := range mounts {
		if match(mounts[i]) {
			mounts[i].Name = volume
		}
	}
}

func isCloudSQL(v driver.Volume) bool { return v.CloudSQLInstance != nil }

// cloudSQLVolumeNames are the names of the volumes that hold Cloud SQL instances.
func cloudSQLVolumeNames(volumes []driver.Volume) map[string]bool {
	names := map[string]bool{}

	for _, v := range volumes {
		if isCloudSQL(v) {
			names[v.Name] = true
		}
	}

	return names
}

func cloudSQLInstances(volumes []driver.Volume) []string {
	var out []string

	for _, v := range volumes {
		if v.CloudSQLInstance != nil {
			out = append(out, v.CloudSQLInstance.Instances...)
		}
	}

	return out
}

func sameNames(a, b []driver.Volume) bool {
	return slices.EqualFunc(a, b, func(x, y driver.Volume) bool { return x.Name == y.Name })
}
