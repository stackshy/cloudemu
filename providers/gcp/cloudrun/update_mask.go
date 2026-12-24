package cloudrun

import (
	"strings"
	"unicode"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
)

// maskMerger copies one masked field of an update onto the service.
type maskMerger func(svc *driver.Service, cfg *driver.ServiceConfig)

// applyUpdate overlays cfg onto svc: a maskless config (Terraform's full PUT)
// replaces every mutable field; a masked config merges only the named paths,
// preserving everything the caller did not send. A path that names no field of
// Service is rejected before anything changes.
func applyUpdate(svc *driver.Service, cfg *driver.ServiceConfig) error {
	if len(cfg.UpdateMask) == 0 {
		applyServiceConfig(svc, cfg)

		return nil
	}

	paths := make([]string, 0, len(cfg.UpdateMask))

	for _, raw := range cfg.UpdateMask {
		path := lowerCamel(raw)
		if !isServiceField(path) {
			return cerrors.Newf(cerrors.InvalidArgument, "updateMask: %q is not a field of Service.", raw)
		}

		paths = append(paths, path)
	}

	for field, merge := range maskMergers() {
		if maskCovers(paths, field) {
			merge(svc, cfg)
		}
	}

	return nil
}

// maskCovers reports whether a path names field or a message that holds it.
func maskCovers(paths []string, field string) bool {
	for _, p := range paths {
		if p == field || strings.HasPrefix(field, p+".") {
			return true
		}
	}

	return false
}

// lowerCamel converts a mask path to the JSON field names. A FieldMask may
// spell a field in either form (service_account or serviceAccount).
func lowerCamel(path string) string {
	var b strings.Builder

	upper := false

	for _, r := range path {
		switch {
		case r == '_':
			upper = true
		case upper:
			b.WriteRune(unicode.ToUpper(r))

			upper = false
		default:
			b.WriteRune(r)
		}
	}

	return b.String()
}

// isServiceField reports whether path names a field of
// google.cloud.run.v2.Service. A path may enter a message, but not a list or a
// map, which a FieldMask can name only as a whole.
func isServiceField(path string) bool {
	parent, field := "", path
	if i := strings.LastIndex(path, "."); i >= 0 {
		parent, field = path[:i], path[i+1:]
	}

	for _, f := range strings.Fields(serviceMessages()[parent]) {
		if f == field {
			return true
		}
	}

	return false
}

// serviceMessages lists the fields of Service ("") and of each message inside
// it, including those the emulator does not store: a mask naming one is valid.
// See https://cloud.google.com/run/docs/reference/rest/v2/projects.locations.services.
func serviceMessages() map[string]string {
	const condition = "type state message lastTransitionTime severity reason revisionReason executionReason instanceReason"

	return map[string]string{
		"": "name description uid generation labels annotations createTime updateTime deleteTime expireTime " +
			"creator lastModifier client clientVersion ingress launchStage binaryAuthorization template traffic " +
			"scaling invokerIamDisabled defaultUriDisabled urls iapEnabled multiRegionSettings customAudiences " +
			"observedGeneration terminalCondition conditions latestReadyRevision latestCreatedRevision " +
			"trafficStatuses uri satisfiesPzs threatDetectionEnabled sshEnabled buildConfig reconciling etag",
		"binaryAuthorization": "useDefault policy breakglassJustification",
		"buildConfig": "name sourceLocation functionTarget imageUri baseImage enableAutomaticUpdates workerPool " +
			"environmentVariables serviceAccount",
		"multiRegionSettings": "regions multiRegionId",
		"scaling":             "minInstanceCount scalingMode maxInstanceCount manualInstanceCount",
		"terminalCondition":   condition,
		"template": "revision labels annotations scaling vpcAccess timeout serviceAccount containers volumes " +
			"executionEnvironment encryptionKey maxInstanceRequestConcurrency serviceMesh " +
			"encryptionKeyRevocationAction encryptionKeyShutdownDuration sessionAffinity healthCheckDisabled " +
			"nodeSelector gpuZonalRedundancyDisabled client clientVersion",
		"template.nodeSelector": "accelerator",
		"template.scaling":      "minInstanceCount maxInstanceCount cpuUtilization concurrencyUtilization",
		"template.serviceMesh":  "mesh",
		"template.vpcAccess":    "connector egress networkInterfaces",
	}
}

// maskMergers copies each stored field an update mask can select.
func maskMergers() map[string]maskMerger {
	return map[string]maskMerger{
		"description": func(s *driver.Service, c *driver.ServiceConfig) { s.Description = c.Description },
		"ingress":     func(s *driver.Service, c *driver.ServiceConfig) { s.Ingress = orDefault(c.Ingress, ingressDefault) },
		"launchStage": func(s *driver.Service, c *driver.ServiceConfig) {
			s.LaunchStage = orDefault(c.LaunchStage, launchStageGA)
		},
		"labels":             func(s *driver.Service, c *driver.ServiceConfig) { s.Labels = cloneMap(c.Labels) },
		"annotations":        func(s *driver.Service, c *driver.ServiceConfig) { s.Annotations = cloneMap(c.Annotations) },
		"traffic":            func(s *driver.Service, c *driver.ServiceConfig) { s.Traffic = cloneTraffic(c.Traffic) },
		"invokerIamDisabled": func(s *driver.Service, c *driver.ServiceConfig) { s.InvokerIAMDisabled = c.InvokerIAMDisabled },
		"customAudiences": func(s *driver.Service, c *driver.ServiceConfig) {
			s.CustomAudiences = append([]string(nil), c.CustomAudiences...)
		},
		"client":                   func(s *driver.Service, c *driver.ServiceConfig) { s.Client = c.Client },
		"clientVersion":            func(s *driver.Service, c *driver.ServiceConfig) { s.ClientVersion = c.ClientVersion },
		"scaling.minInstanceCount": func(s *driver.Service, c *driver.ServiceConfig) { s.MinInstances = c.MinInstances },

		"template.revision":       func(s *driver.Service, c *driver.ServiceConfig) { s.Revision = c.Revision },
		"template.containers":     func(s *driver.Service, c *driver.ServiceConfig) { s.Containers = cloneContainers(c.Containers) },
		"template.serviceAccount": func(s *driver.Service, c *driver.ServiceConfig) { s.ServiceAccount = c.ServiceAccount },
		"template.timeout":        func(s *driver.Service, c *driver.ServiceConfig) { s.Timeout = c.Timeout },
		"template.executionEnvironment": func(s *driver.Service, c *driver.ServiceConfig) {
			s.ExecutionEnvironment = c.ExecutionEnvironment
		},
		"template.maxInstanceRequestConcurrency": func(s *driver.Service, c *driver.ServiceConfig) {
			s.MaxInstanceRequestConcurrency = c.MaxInstanceRequestConcurrency
		},
		"template.sessionAffinity": func(s *driver.Service, c *driver.ServiceConfig) { s.SessionAffinity = c.SessionAffinity },
		"template.labels":          func(s *driver.Service, c *driver.ServiceConfig) { s.TemplateLabels = cloneMap(c.TemplateLabels) },
		"template.annotations": func(s *driver.Service, c *driver.ServiceConfig) {
			s.TemplateAnnotations = cloneMap(c.TemplateAnnotations)
		},
		"template.scaling":   func(s *driver.Service, c *driver.ServiceConfig) { s.Scaling = cloneScaling(c.Scaling) },
		"template.vpcAccess": func(s *driver.Service, c *driver.ServiceConfig) { s.VPCAccess = cloneVPCAccess(c.VPCAccess) },
		"template.scaling.minInstanceCount": mergeScaling(func(dst, src *driver.ServiceScaling) {
			dst.MinInstanceCount = src.MinInstanceCount
		}),
		"template.scaling.maxInstanceCount": mergeScaling(func(dst, src *driver.ServiceScaling) {
			dst.MaxInstanceCount = src.MaxInstanceCount
		}),
		"template.vpcAccess.connector": mergeVPCAccess(func(dst, src *driver.VpcAccess) { dst.Connector = src.Connector }),
		"template.vpcAccess.egress":    mergeVPCAccess(func(dst, src *driver.VpcAccess) { dst.Egress = src.Egress }),
		"template.vpcAccess.networkInterfaces": mergeVPCAccess(func(dst, src *driver.VpcAccess) {
			dst.NetworkInterfaces = cloneVPCAccess(src).NetworkInterfaces
		}),
	}
}

// mergeScaling applies set to the template scaling. A bound the update leaves
// out is cleared; with no scaling on either side there is nothing to clear.
func mergeScaling(set func(dst, src *driver.ServiceScaling)) maskMerger {
	return func(s *driver.Service, c *driver.ServiceConfig) {
		if s.Scaling == nil && c.Scaling == nil {
			return
		}

		s.Scaling = orEmpty(s.Scaling)
		set(s.Scaling, orEmpty(c.Scaling))
	}
}

// mergeVPCAccess is mergeScaling for the template VPC access.
func mergeVPCAccess(set func(dst, src *driver.VpcAccess)) maskMerger {
	return func(s *driver.Service, c *driver.ServiceConfig) {
		if s.VPCAccess == nil && c.VPCAccess == nil {
			return
		}

		s.VPCAccess = orEmpty(s.VPCAccess)
		set(s.VPCAccess, orEmpty(c.VPCAccess))
	}
}

func orEmpty[T any](v *T) *T {
	if v == nil {
		return new(T)
	}

	return v
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}

	return v
}
