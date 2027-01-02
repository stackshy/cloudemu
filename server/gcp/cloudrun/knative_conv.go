package cloudrun

import (
	"cmp"
	"encoding/json"
	"maps"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
)

const (
	annIngress       = "run.googleapis.com/ingress"
	annIngressStatus = "run.googleapis.com/ingress-status"
	annDescription   = "run.googleapis.com/description"
	annLaunchStage   = "run.googleapis.com/launch-stage"
	annInvokerOff    = "run.googleapis.com/invoker-iam-disabled"
	annServiceMin    = "run.googleapis.com/minScale"
	annAudiences     = "run.googleapis.com/custom-audiences"
	annCreator       = "serving.knative.dev/creator"

	annMinScale    = "autoscaling.knative.dev/minScale"
	annMaxScale    = "autoscaling.knative.dev/maxScale"
	annThrottling  = "run.googleapis.com/cpu-throttling"
	annBoost       = "run.googleapis.com/startup-cpu-boost"
	annExecEnv     = "run.googleapis.com/execution-environment"
	annAffinity    = "run.googleapis.com/sessionAffinity"
	annConnector   = "run.googleapis.com/vpc-access-connector"
	annEgress      = "run.googleapis.com/vpc-access-egress"
	annInterfaces  = "run.googleapis.com/network-interfaces"
	labelLocation  = "cloud.googleapis.com/location"
	labelService   = "serving.knative.dev/service"
	labelConfig    = "serving.knative.dev/configuration"
	labelJob       = "run.googleapis.com/job"
	labelExecution = "run.googleapis.com/execution"

	labelRunningState = "run.googleapis.com/runningState"

	execEnvPrefix = "EXECUTION_ENVIRONMENT_"
	ingressPrefix = "INGRESS_TRAFFIC_"
	trueValue     = "true"
	falseValue    = "false"
	statusTrue    = "True"
	statusFalse   = "False"
	condReadyType = "Ready"

	launchStageGAName = "GA"
)

// ingressPairs maps v1 ingress annotation values to v2 enum values.
func ingressPairs() map[string]string {
	return map[string]string{
		allValue:                            ingressPrefix + "ALL",
		"internal":                          ingressPrefix + "INTERNAL_ONLY",
		"internal-and-cloud-load-balancing": ingressPrefix + "INTERNAL_LOAD_BALANCER",
	}
}

func ingressFromV1(v string) string {
	if e, ok := ingressPairs()[v]; ok {
		return e
	}

	return v
}

func ingressToV1(enum string) string {
	for v, e := range ingressPairs() {
		if e == enum {
			return v
		}
	}

	return allValue
}

// takeAnnotation removes key from m and returns its value.
func takeAnnotation(m map[string]string, key string) string {
	v := m[key]
	delete(m, key)

	return v
}

// copyAnnotations copies m into a map that is never nil.
func copyAnnotations(m map[string]string) map[string]string {
	out := maps.Clone(m)
	if out == nil {
		out = map[string]string{}
	}

	return out
}

func setAnnotation(m map[string]string, key, value string) {
	if value != "" {
		m[key] = value
	}
}

// setLaunchStage writes the launch stage annotation. GA is the default, which
// v1 leaves unsaid.
func setLaunchStage(ann map[string]string, stage string) {
	if stage != launchStageGAName {
		setAnnotation(ann, annLaunchStage, stage)
	}
}

// serviceConfigFromV1 maps a v1 Service manifest onto the driver config. The
// annotations v1 uses for typed fields are lifted into those fields.
func serviceConfigFromV1(k *knRequest, body *knService) driver.ServiceConfig {
	ann := copyAnnotations(body.Metadata.Annotations)

	labels := maps.Clone(body.Metadata.Labels)
	location := labels[labelLocation]
	delete(labels, labelLocation)

	if k.region != "" {
		location = k.region
	}

	for _, key := range []string{annIngressStatus, annCreator, "serving.knative.dev/lastModifier", "run.googleapis.com/urls"} {
		delete(ann, key)
	}

	minCount, _ := strconv.Atoi(takeAnnotation(ann, annServiceMin))
	cfg := driver.ServiceConfig{
		Name:               body.Metadata.Name,
		Location:           location,
		Project:            k.project,
		Description:        takeAnnotation(ann, annDescription),
		Ingress:            ingressFromV1(takeAnnotation(ann, annIngress)),
		LaunchStage:        takeAnnotation(ann, annLaunchStage),
		InvokerIAMDisabled: takeAnnotation(ann, annInvokerOff) == trueValue,
		MinInstances:       minCount,
		Labels:             labels,
		Traffic:            trafficFromV1(body.Spec.Traffic),
		KnativeAPI:         true,
		Unreadable:         unreadableAnnotations(body.Metadata.Annotations, body.Spec.Template.Metadata.Annotations),
		Manifest: &driver.ServiceManifest{
			APIVersion: body.APIVersion, Kind: body.Kind, Name: body.Metadata.Name, Namespace: body.Metadata.Namespace,
		},
	}

	serviceSettingsFromV1(&cfg, ann)

	if raw := takeAnnotation(ann, annAudiences); raw != "" {
		_ = json.Unmarshal([]byte(raw), &cfg.CustomAudiences)
	}

	cfg.Annotations = ann
	templateFromV1(&cfg, &body.Spec.Template)

	return cfg
}

func templateFromV1(cfg *driver.ServiceConfig, t *knRevisionTemplate) {
	ann := copyAnnotations(t.Metadata.Annotations)

	cfg.Revision = t.Metadata.Name
	cfg.TemplateLabels = maps.Clone(t.Metadata.Labels)
	cfg.Scaling = scalingFromV1(ann)
	cfg.SessionAffinity = takeAnnotation(ann, annAffinity) == trueValue
	cfg.ExecutionEnvironment = execEnvFromV1(takeAnnotation(ann, annExecEnv))
	cfg.VPCAccess = vpcFromV1(ann)
	cfg.ServiceAccount = t.Spec.ServiceAccountName
	cfg.MaxInstanceRequestConcurrency = t.Spec.ContainerConcurrency
	cfg.Containers = containersFromV1(t.Spec.Containers)
	applyCPUAnnotations(cfg.Containers, ann)
	cfg.Template = revisionSettingsFromV1(ann, &t.Spec, cfg.Containers)

	if t.Spec.TimeoutSeconds != 0 {
		cfg.Timeout = strconv.FormatInt(int64(t.Spec.TimeoutSeconds), 10) + "s"
	}

	cfg.TemplateAnnotations = ann
}

func scalingFromV1(ann map[string]string) *driver.ServiceScaling {
	minRaw, maxRaw := takeAnnotation(ann, annMinScale), takeAnnotation(ann, annMaxScale)
	if minRaw == "" && maxRaw == "" {
		return nil
	}

	lo, _ := strconv.Atoi(minRaw)
	hi, _ := strconv.Atoi(maxRaw)

	return &driver.ServiceScaling{MinInstanceCount: lo, MaxInstanceCount: hi}
}

func execEnvFromV1(v string) string {
	if v == "" {
		return ""
	}

	return execEnvPrefix + strings.ToUpper(v)
}

func execEnvToV1(enum string) string { return strings.ToLower(strings.TrimPrefix(enum, execEnvPrefix)) }

func vpcFromV1(ann map[string]string) *driver.VpcAccess {
	connector, egress := takeAnnotation(ann, annConnector), takeAnnotation(ann, annEgress)
	raw := takeAnnotation(ann, annInterfaces)

	if connector == "" && egress == "" && raw == "" {
		return nil
	}

	if egress == allValue { // the deprecated name of all-traffic, which gcloud still sends
		egress = "all-traffic"
	}

	out := &driver.VpcAccess{Connector: connector, Egress: strings.ToUpper(strings.ReplaceAll(egress, "-", "_"))}

	var nics []networkInterface

	_ = json.Unmarshal([]byte(raw), &nics)

	for _, n := range nics {
		out.NetworkInterfaces = append(out.NetworkInterfaces,
			driver.VpcNetworkInterface{Network: n.Network, Subnetwork: n.Subnetwork, Tags: n.Tags})
	}

	return out
}

// applyCPUAnnotations moves the CPU throttling and boost annotations onto the
// first container's resources.
func applyCPUAnnotations(cs []driver.Container, ann map[string]string) {
	throttling, boost := takeAnnotation(ann, annThrottling), takeAnnotation(ann, annBoost)
	if len(cs) == 0 || (throttling == "" && boost == "") {
		return
	}

	if cs[0].Resources == nil {
		cs[0].Resources = &driver.ResourceRequirements{}
	}

	if throttling != "" {
		idle := throttling != falseValue
		cs[0].Resources.CPUIdle = &idle
	}

	if boost != "" {
		on := boost == trueValue
		cs[0].Resources.StartupCPUBoost = &on
	}
}

func containersFromV1(in []knContainer) []driver.Container {
	out := make([]driver.Container, 0, len(in))

	for i := range in {
		c := driver.Container{
			Name: in[i].Name, Image: in[i].Image, Command: in[i].Command, Args: in[i].Args,
			Env: envFromV1(in[i].Env), Ports: toDriverPorts(in[i].Ports),
			WorkingDir: in[i].WorkingDir, VolumeMounts: in[i].VolumeMounts, StartupProbe: in[i].StartupProbe,
			LivenessProbe: in[i].LivenessProbe, ReadinessProbe: in[i].ReadinessProbe, SandboxLauncher: in[i].SandboxLauncher,
		}
		if in[i].Resources != nil {
			c.Resources = &driver.ResourceRequirements{Limits: in[i].Resources.Limits}
		}

		out = append(out, c)
	}

	return out
}

func envFromV1(in []knEnv) []driver.EnvVar {
	out := make([]driver.EnvVar, 0, len(in))

	for _, e := range in {
		v := driver.EnvVar{Name: e.Name, Value: e.Value}
		if e.ValueFrom != nil && e.ValueFrom.SecretKeyRef != nil {
			v.Secret, v.SecretVersion = e.ValueFrom.SecretKeyRef.Name, e.ValueFrom.SecretKeyRef.Key
		}

		out = append(out, v)
	}

	return out
}

func containersToV1(in []driver.Container, volumes []driver.Volume, aliases map[string]string) []knContainer {
	out := make([]knContainer, 0, len(in))

	for i := range in {
		c := knContainer{
			Name: in[i].Name, Image: in[i].Image, Command: in[i].Command, Args: in[i].Args,
			Ports: toWirePorts(in[i].Ports), WorkingDir: in[i].WorkingDir, VolumeMounts: mountsToV1(in[i].VolumeMounts, volumes),
			StartupProbe: in[i].StartupProbe, LivenessProbe: in[i].LivenessProbe, ReadinessProbe: in[i].ReadinessProbe,
			SandboxLauncher: in[i].SandboxLauncher,
		}

		for _, e := range in[i].Env {
			v := knEnv{Name: e.Name, Value: e.Value}
			if e.Secret != "" {
				v.ValueFrom = &knEnvFrom{SecretKeyRef: &knSecretKey{Name: cmp.Or(aliases[e.Secret], e.Secret), Key: e.SecretVersion}}
			}

			c.Env = append(c.Env, v)
		}

		if r := in[i].Resources; r != nil && len(r.Limits) > 0 {
			c.Resources = &knResources{Limits: r.Limits}
		}

		out = append(out, c)
	}

	return out
}

func trafficFromV1(in []knTraffic) []driver.TrafficTarget {
	out := make([]driver.TrafficTarget, 0, len(in))

	for _, t := range in {
		d := driver.TrafficTarget{Revision: t.RevisionName, Percent: t.Percent, Tag: t.Tag, Type: trafficTypeRevisionV2}
		if t.LatestRevision {
			d.Type = trafficTypeLatestV2
		}

		out = append(out, d)
	}

	return out
}

const (
	trafficTypeLatestV2   = "TRAFFIC_TARGET_ALLOCATION_TYPE_LATEST"
	trafficTypeRevisionV2 = "TRAFFIC_TARGET_ALLOCATION_TYPE_REVISION"
)

func trafficToV1(in []driver.TrafficTarget) []knTraffic {
	out := make([]knTraffic, 0, len(in))

	for _, t := range in {
		v := knTraffic{Percent: t.Percent, Tag: t.Tag, URL: t.URI, RevisionName: t.Revision}
		if t.Type == trafficTypeLatestV2 {
			v.LatestRevision = true
		}

		out = append(out, v)
	}

	return out
}

// templateAnnotationsToV1 rebuilds the v1 revision annotations from the typed
// template fields.
func templateAnnotationsToV1(base map[string]string, scaling *driver.ServiceScaling, affinity bool,
	execEnv string, vpc *driver.VpcAccess, cs []driver.Container, settings *driver.RevisionSettings,
) map[string]string {
	out := copyAnnotations(base)

	if scaling != nil {
		if scaling.MinInstanceCount > 0 {
			out[annMinScale] = strconv.Itoa(scaling.MinInstanceCount)
		}

		if scaling.MaxInstanceCount > 0 {
			out[annMaxScale] = strconv.Itoa(scaling.MaxInstanceCount)
		}
	}

	if affinity {
		out[annAffinity] = trueValue
	}

	setAnnotation(out, annExecEnv, execEnvToV1(execEnv))
	vpcToV1(out, vpc)
	revisionSettingsToV1(out, settings, cs)

	if len(cs) > 0 && cs[0].Resources != nil {
		if v := cs[0].Resources.CPUIdle; v != nil {
			out[annThrottling] = strconv.FormatBool(*v)
		}

		if v := cs[0].Resources.StartupCPUBoost; v != nil {
			out[annBoost] = strconv.FormatBool(*v)
		}
	}

	return out
}

func vpcToV1(out map[string]string, vpc *driver.VpcAccess) {
	if vpc == nil {
		return
	}

	setAnnotation(out, annConnector, vpc.Connector)
	setAnnotation(out, annEgress, strings.ToLower(strings.ReplaceAll(vpc.Egress, "_", "-")))

	if len(vpc.NetworkInterfaces) > 0 {
		b, err := json.Marshal(toWireVPC(vpc).NetworkInterfaces)
		if err == nil {
			out[annInterfaces] = string(b)
		}
	}
}

func timeoutSeconds(d string) flexInt {
	n, _ := strconv.ParseFloat(strings.TrimSuffix(d, "s"), 64)

	return flexInt(n)
}

func resourceVersion(etag string) string { return strings.Trim(etag, `"`) }

func withLabels(base map[string]string, extra ...string) map[string]string {
	out := maps.Clone(base)
	if out == nil {
		out = map[string]string{}
	}

	for i := 0; i+1 < len(extra); i += 2 {
		out[extra[i]] = extra[i+1]
	}

	return out
}

func trueCondition(t, at string) knCondition {
	return knCondition{Type: t, Status: statusTrue, LastTransitionTime: at}
}

func conditionStatus(state string) string {
	switch state {
	case condSucceeded:
		return statusTrue
	case condFailed:
		return statusFalse
	default:
		return "Unknown"
	}
}

func serviceToV1(k *knRequest, s *driver.Service) knService {
	at := formatTime(s.UpdateTime)
	ann := copyAnnotations(s.Annotations)
	ann[annIngress] = ingressToV1(s.Ingress)
	ann[annIngressStatus] = ann[annIngress]
	setAnnotation(ann, annDescription, s.Description)
	setLaunchStage(ann, s.LaunchStage)

	if s.InvokerIAMDisabled {
		ann[annInvokerOff] = trueValue
	}

	if s.MinInstances > 0 {
		ann[annServiceMin] = strconv.Itoa(s.MinInstances)
	}

	serviceSettingsToV1(ann, s)

	if len(s.CustomAudiences) > 0 {
		if b, err := json.Marshal(s.CustomAudiences); err == nil {
			ann[annAudiences] = string(b)
		}
	}

	aliases := secretAliases(s.TemplateAnnotations[annSecrets], s.Template.Volumes, s.Containers)

	return knService{
		APIVersion: servingVersion,
		Kind:       "Service",
		Metadata: knMeta{
			Name: s.Name, Namespace: k.project, UID: s.UID, Generation: s.Generation,
			SelfLink:        servingPrefix + k.project + "/services/" + s.Name,
			ResourceVersion: resourceVersion(s.Etag), CreationTimestamp: formatTime(s.CreateTime),
			Labels: withLabels(s.Labels, labelLocation, s.Location), Annotations: ann,
		},
		Spec: knServiceSpec{
			Template: knRevisionTemplate{
				Metadata: knMeta{
					Name: s.Revision, Labels: s.TemplateLabels,
					Annotations: templateAnnotationsToV1(s.TemplateAnnotations, s.Scaling, s.SessionAffinity,
						s.ExecutionEnvironment, s.VPCAccess, s.Containers, &s.Template),
				},
				Spec: knPodSpec{
					ContainerConcurrency: s.MaxInstanceRequestConcurrency, TimeoutSeconds: timeoutSeconds(s.Timeout),
					ServiceAccountName: s.ServiceAccount, Containers: containersToV1(s.Containers, s.Template.Volumes, aliases),
					Volumes: volumesToV1(s.Template.Volumes, aliases), NodeSelector: nodeSelectorToV1(s.Template.NodeSelector),
				},
			},
			Traffic: trafficToV1(s.Traffic),
		},
		Status: serviceStatusToV1(s, at),
	}
}

func serviceStatusToV1(s *driver.Service, at string) knServiceStatus {
	return knServiceStatus{
		ObservedGeneration: s.ObservedGeneration,
		Conditions: []knCondition{
			trueCondition(condReadyType, at), trueCondition("ConfigurationsReady", at), trueCondition("RoutesReady", at),
		},
		LatestReadyRevisionName:   s.LatestReadyRevision,
		LatestCreatedRevisionName: s.LatestCreatedRevision,
		Traffic:                   trafficToV1(s.TrafficStatuses),
		URL:                       s.URI,
		Address:                   &knAddress{URL: s.URI},
	}
}

func revisionToV1(k *knRequest, r *driver.Revision, location string) knRevision {
	at := formatTime(r.UpdateTime)

	aliases := secretAliases(r.Annotations[annSecrets], r.Template.Volumes, r.Containers)

	return knRevision{
		APIVersion: servingVersion,
		Kind:       "Revision",
		Metadata: knMeta{
			Name: r.Name, Namespace: k.project, UID: r.UID, Generation: 1,
			SelfLink:        servingPrefix + k.project + "/revisions/" + r.Name,
			ResourceVersion: resourceVersion(r.Etag), CreationTimestamp: formatTime(r.CreateTime),
			Labels: withLabels(r.Labels, labelService, r.Service, labelConfig, r.Service, labelLocation, location,
				"serving.knative.dev/configurationGeneration", strconv.FormatInt(r.Generation, 10)),
			Annotations: templateAnnotationsToV1(r.Annotations, r.Scaling, r.SessionAffinity,
				r.ExecutionEnvironment, r.VPCAccess, r.Containers, &r.Template),
		},
		Spec: knPodSpec{
			ContainerConcurrency: r.MaxInstanceRequestConcurrency, TimeoutSeconds: timeoutSeconds(r.Timeout),
			ServiceAccountName: r.ServiceAccount, Containers: containersToV1(r.Containers, r.Template.Volumes, aliases),
			Volumes: volumesToV1(r.Template.Volumes, aliases), NodeSelector: nodeSelectorToV1(r.Template.NodeSelector),
		},
		Status: knRevisionStatus{
			ObservedGeneration: 1,
			LogURL:             r.LogURI,
			Conditions: []knCondition{
				trueCondition(condReadyType, at), trueCondition("Active", at),
				trueCondition("ContainerHealthy", at), trueCondition("ResourcesAvailable", at),
			},
		},
	}
}
