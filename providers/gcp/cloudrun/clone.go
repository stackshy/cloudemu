package cloudrun

import "github.com/stackshy/cloudemu/v2/services/cloudrun/driver"

// The clones below deep-copy the settings a template carries. An empty slice
// becomes nil, so leaving a field out and sending it empty compare as equal.

func clonePtr[T any](in *T) *T {
	if in == nil {
		return nil
	}

	cp := *in

	return &cp
}

func cloneServiceSettings(in driver.ServiceSettings) driver.ServiceSettings {
	in.BinaryAuthorization = cloneBinaryAuthorization(in.BinaryAuthorization)
	in.SSHEnabled = clonePtr(in.SSHEnabled)

	if in.BuildConfig = clonePtr(in.BuildConfig); in.BuildConfig != nil {
		in.BuildConfig.EnvironmentVariables = cloneMap(in.BuildConfig.EnvironmentVariables)
	}

	if in.MultiRegionSettings = clonePtr(in.MultiRegionSettings); in.MultiRegionSettings != nil {
		in.MultiRegionSettings.Regions = append([]string(nil), in.MultiRegionSettings.Regions...)
	}

	return in
}

//nolint:gocritic // hugeParam: the copy the by-value parameter makes is the clone.
func cloneRevisionSettings(in driver.RevisionSettings) driver.RevisionSettings {
	in.TaskSettings = cloneTaskSettings(in.TaskSettings)
	in.ServiceMesh = clonePtr(in.ServiceMesh)

	return in
}

func cloneJobSettings(in driver.JobSettings) driver.JobSettings {
	in.BinaryAuthorization = cloneBinaryAuthorization(in.BinaryAuthorization)

	return in
}

func cloneExecutionSettings(in driver.ExecutionSettings) driver.ExecutionSettings {
	in.Labels = cloneMap(in.Labels)
	in.Annotations = cloneMap(in.Annotations)

	return in
}

func cloneTaskSettings(in driver.TaskSettings) driver.TaskSettings {
	in.Volumes = cloneVolumes(in.Volumes)
	in.NodeSelector = clonePtr(in.NodeSelector)
	in.GPUZonalRedundancyDisabled = clonePtr(in.GPUZonalRedundancyDisabled)

	return in
}

func cloneBinaryAuthorization(in *driver.BinaryAuthorization) *driver.BinaryAuthorization {
	out := clonePtr(in)
	if out != nil {
		out.UseDefault = clonePtr(out.UseDefault)
	}

	return out
}

func cloneVolumes(in []driver.Volume) []driver.Volume {
	out := append([]driver.Volume(nil), in...)

	for i := range out {
		v := &out[i]
		v.EmptyDir = clonePtr(v.EmptyDir)
		v.NFS = clonePtr(v.NFS)

		if v.Secret = clonePtr(v.Secret); v.Secret != nil {
			v.Secret.Items = append([]driver.VersionToPath(nil), v.Secret.Items...)
		}

		if v.CloudSQLInstance = clonePtr(v.CloudSQLInstance); v.CloudSQLInstance != nil {
			v.CloudSQLInstance.Instances = append([]string(nil), v.CloudSQLInstance.Instances...)
		}

		if v.GCS = clonePtr(v.GCS); v.GCS != nil {
			v.GCS.MountOptions = append([]string(nil), v.GCS.MountOptions...)
		}
	}

	return out
}

func cloneProbe(in *driver.Probe) *driver.Probe {
	out := clonePtr(in)
	if out == nil {
		return nil
	}

	out.TCPSocket = clonePtr(out.TCPSocket)
	out.GRPC = clonePtr(out.GRPC)

	if out.HTTPGet = clonePtr(out.HTTPGet); out.HTTPGet != nil {
		out.HTTPGet.HTTPHeaders = append([]driver.HTTPHeader(nil), out.HTTPGet.HTTPHeaders...)
	}

	return out
}
