package cloudfunctions

import (
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// updateMask is the update mask of a patch. A field it covers takes the value
// of the patch even when that is empty. Without a mask only the values that
// are set are written.
type updateMask []string

func newUpdateMask(paths []string) updateMask { return slices.Clone(paths) }

// explicit reports whether the client sent a mask.
func (m updateMask) explicit() bool { return len(m) > 0 }

// covers reports whether the mask names field or a parent of it, as
// "serviceConfig" does for "serviceConfig.maxInstanceCount".
func (m updateMask) covers(field string) bool {
	return !m.explicit() || slices.ContainsFunc(m, func(p string) bool {
		return field == p || strings.HasPrefix(field, p+".")
	})
}

// writes reports whether the patch value of field, set or not, is written.
func (m updateMask) writes(field string, set bool) bool {
	return m.covers(field) && (m.explicit() || set)
}

// apply writes val into cur when the mask says so.
func apply[T comparable](m updateMask, field string, cur *T, val T) {
	var unset T
	if m.writes(field, val != unset) {
		*cur = val
	}
}

// mergeGen2 merges a patch into dst. A buildConfig or serviceConfig in the
// patch merges field by field, so one setting never wipes the others. A mask
// also clears the settings it names when the patch leaves the whole block out.
func mergeGen2(dst, src *driver.Gen2Function, mask updateMask) {
	if mask.explicit() {
		setDefault(&src.BuildConfig, &driver.Gen2BuildConfig{})
		setDefault(&src.ServiceConfig, &driver.Gen2ServiceConfig{})
	}

	apply(mask, "description", &dst.Description, src.Description)

	if mask.writes("labels", src.Labels != nil) {
		dst.Labels = src.Labels
	}

	if src.BuildConfig != nil {
		if dst.BuildConfig == nil {
			dst.BuildConfig = &driver.Gen2BuildConfig{}
		}

		mergeBuildConfig(dst.BuildConfig, src.BuildConfig, mask)
	}

	if src.ServiceConfig != nil {
		if dst.ServiceConfig == nil {
			dst.ServiceConfig = &driver.Gen2ServiceConfig{}
		}

		mergeServiceConfig(dst.ServiceConfig, src.ServiceConfig, mask)
	}

	if src.EventTrigger != nil && mask.covers("eventTrigger") {
		src.EventTrigger.Trigger = ""
		if dst.EventTrigger != nil {
			src.EventTrigger.Trigger = dst.EventTrigger.Trigger
		}

		dst.EventTrigger = src.EventTrigger
	}
}

func mergeBuildConfig(dst, src *driver.Gen2BuildConfig, mask updateMask) {
	apply(mask, "buildConfig.runtime", &dst.Runtime, src.Runtime)
	apply(mask, "buildConfig.entryPoint", &dst.EntryPoint, src.EntryPoint)
	apply(mask, "buildConfig.dockerRegistry", &dst.DockerRegistry, src.DockerRegistry)
	apply(mask, "buildConfig.dockerRepository", &dst.DockerRepository, src.DockerRepository)
	apply(mask, "buildConfig.serviceAccount", &dst.ServiceAccount, src.ServiceAccount)
	apply(mask, "buildConfig.workerPool", &dst.WorkerPool, src.WorkerPool)

	if mask.writes("buildConfig.environmentVariables", src.EnvironmentVariables != nil) {
		dst.EnvironmentVariables = src.EnvironmentVariables
	}

	if mask.covers("buildConfig.source") && src.Source != nil {
		dst.Source = src.Source
	}
}

func mergeServiceConfig(dst, src *driver.Gen2ServiceConfig, mask updateMask) {
	resetDefaultCPU(dst, src, mask)
	mergeConnections(dst, src, mask)
	apply(mask, "serviceConfig.serviceAccountEmail", &dst.ServiceAccountEmail, src.ServiceAccountEmail)
	apply(mask, "serviceConfig.availableMemory", &dst.AvailableMemory, src.AvailableMemory)
	apply(mask, "serviceConfig.availableCpu", &dst.AvailableCPU, src.AvailableCPU)
	apply(mask, "serviceConfig.timeoutSeconds", &dst.TimeoutSeconds, src.TimeoutSeconds)
	apply(mask, "serviceConfig.ingressSettings", &dst.IngressSettings, src.IngressSettings)
	apply(mask, "serviceConfig.maxInstanceCount", &dst.MaxInstanceCount, src.MaxInstanceCount)
	apply(mask, "serviceConfig.minInstanceCount", &dst.MinInstanceCount, src.MinInstanceCount)
	apply(mask, "serviceConfig.maxInstanceRequestConcurrency",
		&dst.MaxInstanceRequestConcurrency, src.MaxInstanceRequestConcurrency)

	if mask.writes("serviceConfig.environmentVariables", src.EnvironmentVariables != nil) {
		dst.EnvironmentVariables = src.EnvironmentVariables
	}
}

// resetDefaultCPU drops a CPU that was derived from the old memory size when a
// patch changes memory and says nothing about CPU, so it is derived again.
func resetDefaultCPU(dst, src *driver.Gen2ServiceConfig, mask updateMask) {
	if src.AvailableMemory == "" || src.AvailableCPU != "" || !mask.covers("serviceConfig.availableMemory") {
		return
	}

	if dst.AvailableCPU == defaultCPUFor(dst.AvailableMemory) {
		dst.AvailableCPU = ""
	}
}

// mergeConnections merges the connector and secret settings.
func mergeConnections(dst, src *driver.Gen2ServiceConfig, mask updateMask) {
	apply(mask, "serviceConfig.vpcConnector", &dst.VPCConnector, src.VPCConnector)
	apply(mask, "serviceConfig.vpcConnectorEgressSettings",
		&dst.VPCConnectorEgressSettings, src.VPCConnectorEgressSettings)

	if mask.writes("serviceConfig.secretEnvironmentVariables", src.SecretEnvironmentVariables != nil) {
		dst.SecretEnvironmentVariables = src.SecretEnvironmentVariables
	}

	if mask.writes("serviceConfig.secretVolumes", src.SecretVolumes != nil) {
		dst.SecretVolumes = src.SecretVolumes
	}
}

// mergeGen1 merges a patch into dst. The service account, ingress setting and
// registry always have a value, so a patch sets but never clears them.
func mergeGen1(dst, src *driver.Gen1Metadata, mask updateMask) {
	apply(nil, "serviceAccountEmail", &dst.ServiceAccountEmail, src.ServiceAccountEmail)
	apply(nil, "ingressSettings", &dst.IngressSettings, src.IngressSettings)
	apply(nil, "dockerRegistry", &dst.DockerRegistry, src.DockerRegistry)

	apply(mask, "description", &dst.Description, src.Description)
	apply(mask, "vpcConnector", &dst.VPCConnector, src.VPCConnector)
	apply(mask, "vpcConnectorEgressSettings", &dst.VPCConnectorEgressSettings, src.VPCConnectorEgressSettings)
	apply(mask, "maxInstances", &dst.MaxInstances, src.MaxInstances)
	apply(mask, "minInstances", &dst.MinInstances, src.MinInstances)
	apply(mask, "eventTrigger", &dst.EventTrigger, src.EventTrigger)
	apply(mask, "sourceRepository", &dst.SourceRepository, src.SourceRepository)

	// A redeploy from a new source shows it, whatever the mask says.
	apply(nil, "sourceArchiveUrl", &dst.SourceArchiveURL, src.SourceArchiveURL)
	apply(nil, "sourceUploadUrl", &dst.SourceUploadURL, src.SourceUploadURL)
}
