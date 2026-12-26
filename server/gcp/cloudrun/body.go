package cloudrun

import (
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// The request bodies the v2 API reads, by google.cloud.run.v2 message name.
const (
	msgService         = "Service"
	msgJob             = "Job"
	msgRunJob          = "RunJobRequest"
	msgCancelExecution = "CancelExecutionRequest"
)

// bodyChecker checks a decoded body against bodyMessages, collecting one
// message per unknown field.
type bodyChecker struct {
	messages map[string]string
	unknown  []string
}

// normalizeBody checks that raw holds only fields of msg and returns it with
// every field under its JSON name and every enum under its value name. As in
// Google's API frontend, an unknown field is an error that names it, and a field
// may be spelled in lowerCamelCase or as in the proto (service_account).
func normalizeBody(raw []byte, msg string) ([]byte, error) {
	var root any
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, cerrors.New(cerrors.InvalidArgument, "invalid JSON: "+err.Error())
	}

	at := ""
	if msg == msgService || msg == msgJob {
		at = strings.ToLower(msg) // the request field that the body fills
	}

	c := bodyChecker{messages: bodyMessages()}
	c.check(at, msg, root)

	if len(c.unknown) > 0 {
		return nil, cerrors.New(cerrors.InvalidArgument, strings.Join(c.unknown, "\n"))
	}

	walkEnums(root)

	return json.Marshal(root)
}

// check walks v, which holds message msg or a list of it, at the path at.
func (c *bodyChecker) check(at, msg string, v any) {
	switch t := v.(type) {
	case []any:
		for i, e := range t {
			c.check(at+"["+strconv.Itoa(i)+"]", msg, e)
		}
	case map[string]any:
		c.checkFields(at, msg, t)
	}
}

func (c *bodyChecker) checkFields(at, msg string, obj map[string]any) {
	fields := messageFields(c.messages[msg])

	for _, key := range slices.Sorted(maps.Keys(obj)) {
		name := key
		if _, ok := fields[name]; !ok {
			name = lowerCamel(key)
		}

		nested, ok := fields[name]
		if !ok {
			c.unknown = append(c.unknown, unknownField(at, key))
			continue
		}

		if name != key {
			obj[name] = obj[key]
			delete(obj, key)
		}

		if nested != "" {
			c.check(strings.TrimPrefix(at+"."+snakeCase(name), "."), nested, obj[name])
		}
	}
}

// unknownField is the message Google's API frontend answers for an unknown
// field; at is empty for a field of the request itself.
func unknownField(at, key string) string {
	msg := "Invalid JSON payload received. Unknown name " + strconv.Quote(key)
	if at != "" {
		msg += " at '" + at + "'"
	}

	return msg + ": Cannot find field."
}

// lowerCamel converts a proto field name to its JSON name.
func lowerCamel(name string) string {
	parts := strings.Split(name, "_")
	for i, p := range parts[1:] {
		if p != "" {
			parts[i+1] = strings.ToUpper(p[:1]) + p[1:]
		}
	}

	return strings.Join(parts, "")
}

// snakeCase converts a JSON field name to its proto name.
func snakeCase(name string) string {
	var b strings.Builder

	for _, r := range name {
		if unicode.IsUpper(r) {
			b.WriteByte('_')
		}

		b.WriteRune(unicode.ToLower(r))
	}

	return b.String()
}

// messageFields parses one entry of bodyMessages into field name -> the message
// the field holds ("" for a scalar or a map).
func messageFields(spec string) map[string]string {
	out := map[string]string{}

	for _, f := range strings.Fields(spec) {
		name, msg, _ := strings.Cut(f, ":")
		out[name] = msg
	}

	return out
}

// bodyMessages lists the fields of each message a request body can hold,
// including those the emulator does not store: sending one is valid. "field:M"
// holds message M or a list of it. The lists follow
// https://cloud.google.com/run/docs/reference/rest/v2 and the
// google.cloud.run.v2 protos, which define a few more fields than that page.
func bodyMessages() map[string]string {
	return map[string]string{
		msgService: "name description uid generation labels annotations createTime updateTime deleteTime expireTime " +
			"creator lastModifier client clientVersion ingress launchStage binaryAuthorization:BinaryAuthorization " +
			"template:RevisionTemplate traffic:TrafficTarget scaling:ServiceScaling invokerIamDisabled " +
			"defaultUriDisabled urls iapEnabled multiRegionSettings:MultiRegionSettings customAudiences " +
			"observedGeneration terminalCondition:Condition conditions:Condition latestReadyRevision " +
			"latestCreatedRevision trafficStatuses:TrafficTargetStatus uri satisfiesPzs threatDetectionEnabled " +
			"sshEnabled buildConfig:BuildConfig reconciling etag functionalType",
		msgJob: "name uid generation labels annotations createTime updateTime deleteTime expireTime creator " +
			"lastModifier client clientVersion launchStage binaryAuthorization:BinaryAuthorization " +
			"template:ExecutionTemplate observedGeneration terminalCondition:Condition conditions:Condition " +
			"executionCount latestCreatedExecution:ExecutionReference reconciling satisfiesPzs " +
			"startExecutionToken runExecutionToken etag functionalType",
		msgRunJob:          "name validateOnly etag overrides:Overrides",
		msgCancelExecution: "name validateOnly etag",

		"Overrides":         "containerOverrides:ContainerOverride taskCount timeout delayExecution",
		"ContainerOverride": "name args env:EnvVar clearArgs",

		"RevisionTemplate": "revision labels annotations scaling:RevisionScaling vpcAccess:VpcAccess timeout " +
			"serviceAccount containers:Container volumes:Volume executionEnvironment encryptionKey " +
			"maxInstanceRequestConcurrency serviceMesh:ServiceMesh encryptionKeyRevocationAction " +
			"encryptionKeyShutdownDuration sessionAffinity healthCheckDisabled nodeSelector:NodeSelector " +
			"gpuZonalRedundancyDisabled client clientVersion sandboxes:SandboxConfiguration " +
			"workloadIdentityConfig:WorkloadIdentityConfig ambientNetworking:AmbientNetworking",
		"ExecutionTemplate": "labels annotations parallelism taskCount template:TaskTemplate client clientVersion delayExecution",
		"TaskTemplate": "containers:Container volumes:Volume maxRetries timeout serviceAccount executionEnvironment " +
			"encryptionKey vpcAccess:VpcAccess nodeSelector:NodeSelector gpuZonalRedundancyDisabled " +
			"sandboxes:SandboxConfiguration workloadIdentityConfig:WorkloadIdentityConfig",

		"Container": "name image sourceCode:SourceCode command args env:EnvVar resources:ResourceRequirements " +
			"ports:ContainerPort volumeMounts:VolumeMount workingDir livenessProbe:Probe startupProbe:Probe " +
			"readinessProbe:Probe dependsOn baseImageUri buildInfo:BuildInfo sandboxLauncher " +
			"buildConfig:BuildConfiguration",
		"SourceCode":           "cloudStorageSource:CloudStorageSource inlinedSource:InlinedSource",
		"CloudStorageSource":   "bucket object generation",
		"InlinedSource":        "sources:SourceFile",
		"SourceFile":           "filename content",
		"BuildInfo":            "functionTarget sourceLocation",
		"ContainerPort":        "name containerPort",
		"EnvVar":               "name value valueSource:EnvVarSource",
		"EnvVarSource":         "secretKeyRef:SecretKeySelector",
		"SecretKeySelector":    "secret version",
		"ResourceRequirements": "limits cpuIdle startupCpuBoost",
		"VolumeMount":          "name mountPath subPath",

		// A container's buildConfig; a service's own buildConfig is BuildConfig.
		"BuildConfiguration": "serviceAccount tags workerConfiguration:WorkerConfiguration " +
			"dockerBuild:BuildConfigurationDockerBuild environmentVariables:EnvVar " +
			"buildpacksBuild:BuildConfigurationBuildpacksBuild imageRepositoryUri",
		"WorkerConfiguration":               "cloudBuildWorkerConfiguration:CloudBuildWorkerConfiguration",
		"CloudBuildWorkerConfiguration":     "machineType workerPool",
		"BuildConfigurationDockerBuild":     "", // has no fields
		"BuildConfigurationBuildpacksBuild": "buildBaseImageUri cacheImageUri environmentVariables",

		"Probe": "initialDelaySeconds timeoutSeconds periodSeconds failureThreshold httpGet:HTTPGetAction " +
			"tcpSocket:TCPSocketAction grpc:GRPCAction",
		"HTTPGetAction":   "path httpHeaders:HTTPHeader port",
		"HTTPHeader":      "name value",
		"TCPSocketAction": "port",
		"GRPCAction":      "port service",

		"Volume": "name secret:SecretVolumeSource cloudSqlInstance:CloudSqlInstance emptyDir:EmptyDirVolumeSource " +
			"nfs:NFSVolumeSource gcs:GCSVolumeSource",
		"SecretVolumeSource":   "secret items:VersionToPath defaultMode",
		"VersionToPath":        "path version mode",
		"CloudSqlInstance":     "instances",
		"EmptyDirVolumeSource": "medium sizeLimit",
		"NFSVolumeSource":      "server path readOnly",
		"GCSVolumeSource":      "bucket readOnly mountOptions",

		"VpcAccess":        "connector egress networkInterfaces:NetworkInterface",
		"NetworkInterface": "network subnetwork tags",

		"RevisionScaling":     "minInstanceCount maxInstanceCount cpuUtilization concurrencyUtilization",
		"ServiceScaling":      "minInstanceCount scalingMode maxInstanceCount manualInstanceCount",
		"TrafficTarget":       "type revision percent tag",
		"TrafficTargetStatus": "type revision percent tag uri",

		"BinaryAuthorization": "useDefault policy breakglassJustification",
		"BuildConfig": "name sourceLocation functionTarget imageUri baseImage enableAutomaticUpdates workerPool " +
			"environmentVariables serviceAccount",
		"Condition":              "type state message lastTransitionTime severity reason revisionReason executionReason instanceReason",
		"ExecutionReference":     "name createTime completionTime deleteTime completionStatus",
		"MultiRegionSettings":    "regions multiRegionId",
		"NodeSelector":           "accelerator",
		"ServiceMesh":            "mesh",
		"AmbientNetworking":      "enabled ambientScope",
		"SandboxConfiguration":   "templates:SandboxTemplate",
		"SandboxTemplate":        "name image command args env:EnvVar volumeMounts:VolumeMount workingDir",
		"WorkloadIdentityConfig": "identity identityCertificateEnabled identityType",
	}
}
