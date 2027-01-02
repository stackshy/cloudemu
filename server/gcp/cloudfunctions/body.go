package cloudfunctions

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/stackshy/cloudemu/v2/server/wire/gcpenum"
)

// The request bodies this handler reads, by message name in bodyMessages.
const (
	msgGen1Function        = "CloudFunction"
	msgGen2Function        = "Function"
	msgCall                = "CallFunctionRequest"
	msgGenerateDownloadURL = "GenerateDownloadUrlRequest"
	msgTestIamPermissions  = "TestIamPermissionsRequest"
)

// functionField is the request field the body of a create or patch fills.
const functionField = "function"

// bodyReader applies the protobuf JSON rules a Go decoder does not have to a
// decoded body, collecting one message per wrong field.
type bodyReader struct {
	enums gcpenum.Fields
	wrong []string
}

// normalizeBody returns the JSON object raw, a message msg, with every field
// under its JSON name and every numeric enum under its value name. As in
// Google's API frontend, a field may be spelled in lowerCamelCase or as in the
// proto (service_account_email), and an unknown field or enum value is an error
// that names it. https://protobuf.dev/programming-guides/json/
func normalizeBody(raw []byte, msg string) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()

	var root any
	if err := dec.Decode(&root); err != nil {
		return nil, fmt.Errorf("invalid JSON: %w", err)
	}

	reader := bodyReader{}
	at := ""

	switch msg {
	case msgGen1Function:
		at, reader.enums = functionField, gen1FunctionEnums
	case msgGen2Function:
		at, reader.enums = functionField, gen2BodyEnums()
	}

	reader.read(at, "", msg, root)

	if len(reader.wrong) > 0 {
		return nil, bodyError(strings.Join(reader.wrong, "\n"))
	}

	body, err := json.Marshal(root)
	if err != nil {
		return nil, fmt.Errorf("invalid JSON: %w", err)
	}

	return gcpenum.Normalize(body, reader.enums)
}

// bodyError is the text of a body that does not follow its message.
type bodyError string

func (e bodyError) Error() string { return string(e) }

// read walks v, which holds message msg or a list of it. at is the proto path of
// v in the request, and enumPath its JSON path in the enum table.
func (b *bodyReader) read(at, enumPath, msg string, v any) {
	switch t := v.(type) {
	case []any:
		for i, e := range t {
			b.read(at+"["+strconv.Itoa(i)+"]", enumPath, msg, e)
		}
	case map[string]any:
		b.readFields(at, enumPath, msg, t)
	}
}

func (b *bodyReader) readFields(at, enumPath, msg string, obj map[string]any) {
	fields := messageFields(msg)

	for _, key := range slices.Sorted(maps.Keys(obj)) {
		name := key
		if _, ok := fields[name]; !ok {
			name = lowerCamel(key)
		}

		nested, ok := fields[name]
		if !ok {
			b.wrong = append(b.wrong, unknownField(at, key))
			continue
		}

		value := obj[key]

		if name != key {
			// Both spellings name one field, so neither value can be chosen.
			if _, twice := obj[name]; twice {
				b.wrong = append(b.wrong, duplicateField(at, key, name))
				continue
			}

			obj[name] = value
			delete(obj, key)
		}

		fieldAt, fieldPath := joinPath(at, snakeCase(name)), joinPath(enumPath, name)

		if nested == typeDuration {
			b.checkDuration(fieldAt, value)
			continue
		}

		if nested != "" {
			b.read(fieldAt, fieldPath, nested, value)
			continue
		}

		b.checkEnum(fieldAt, fieldPath, value)
	}
}

// checkEnum reports a string that names no value of the enum at path. Numbers
// are left for gcpenum.Normalize.
func (b *bodyReader) checkEnum(at, path string, value any) {
	name, isString := value.(string)

	enum, isEnum := b.enums[path]
	if !isEnum || !isString {
		return
	}

	for _, known := range enum.Names {
		if name == known {
			return
		}
	}

	b.wrong = append(b.wrong, invalidValue(at, enum.Type, name))
}

// checkDuration reports a value that is not a google.protobuf.Duration. A null
// is an unset field.
func (b *bodyReader) checkDuration(at string, value any) {
	text, isString := value.(string)
	if value == nil || (isString && isDuration(text)) {
		return
	}

	b.wrong = append(b.wrong, invalidValue(at, typeDuration, value))
}

// invalidValue is the message Google's API frontend answers for a value that
// does not parse as the proto type of its field.
func invalidValue(at, typ string, value any) string {
	text := fmt.Sprint(value)
	if s, isString := value.(string); isString {
		text = strconv.Quote(s)
	}

	return "Invalid value at '" + at + "' (type.googleapis.com/" + typ + "), " + text
}

// duplicateField is the message for a field sent under both of its names.
func duplicateField(at, key, name string) string {
	msg := "Invalid JSON payload received. Field " + strconv.Quote(key)
	if at != "" {
		msg += " at '" + at + "'"
	}

	return msg + " is already set as " + strconv.Quote(name) + "."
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

func joinPath(parent, name string) string {
	if parent == "" {
		return name
	}

	return parent + "." + name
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

// gen2BodyEnums is gen2FunctionEnums with the enum fields of the v2 API that the
// proto package it is generated from does not have yet. Their values are listed
// in the order of the v2 discovery document.
func gen2BodyEnums() gcpenum.Fields {
	enums := maps.Clone(gen2FunctionEnums)

	enums["serviceConfig.directVpcEgress"] = gcpenum.Enum{
		Type: "google.cloud.functions.v2.ServiceConfig.DirectVpcEgress",
		Names: map[int32]string{
			0: "DIRECT_VPC_EGRESS_UNSPECIFIED",
			1: "VPC_EGRESS_PRIVATE_RANGES_ONLY",
			2: "VPC_EGRESS_ALL_TRAFFIC",
		},
	}

	return enums
}

// messageFields returns the fields of message msg: the message each holds,
// typeDuration for a Duration, or "" for a scalar, an enum or a map.
func messageFields(msg string) map[string]string {
	out := map[string]string{}

	for _, f := range strings.Fields(bodyMessages(msg)) {
		name, nested, _ := strings.Cut(f, ":")
		out[name] = nested
	}

	return out
}

// bodyMessages lists the fields of a message a request body can hold, including
// output-only ones and those the emulator does not store: sending one is valid.
// "field:M" holds message M or a list of it, or a Duration. The lists follow the discovery
// documents of the v1 and v2 APIs.
func bodyMessages(msg string) string {
	return map[string]string{ //nolint:gosec // G101: field names of the API, not credentials.
		msgGen1Function: "name description sourceArchiveUrl sourceRepository:SourceRepository sourceUploadUrl " +
			"httpsTrigger:HttpsTrigger eventTrigger:EventTrigger status entryPoint runtime timeout:" + typeDuration + " availableMemoryMb " +
			"serviceAccountEmail updateTime versionId labels environmentVariables buildEnvironmentVariables network " +
			"maxInstances minInstances vpcConnector vpcConnectorEgressSettings ingressSettings kmsKeyName " +
			"buildWorkerPool buildId buildName secretEnvironmentVariables:SecretEnvVar secretVolumes:SecretVolume " +
			"sourceToken dockerRepository dockerRegistry buildServiceAccount automaticUpdatePolicy:AutomaticUpdatePolicy " +
			"onDeployUpdatePolicy:OnDeployUpdatePolicy satisfiesPzi satisfiesPzs buildpackStack",
		"SourceRepository": "url deployedUrl",
		"HttpsTrigger":     "url securityLevel",
		"EventTrigger":     "eventType resource service failurePolicy:FailurePolicy",
		"FailurePolicy":    "retry:Retry",
		"Retry":            "", // has no fields

		msgCall:                "name data",
		msgGenerateDownloadURL: "name versionId",
		msgTestIamPermissions:  "resource permissions",

		msgGen2Function: "name description buildConfig:BuildConfig serviceConfig:ServiceConfig " +
			"eventTrigger:Gen2EventTrigger state updateTime labels stateMessages:StateMessage environment url " +
			"kmsKeyName satisfiesPzs satisfiesPzi createTime upgradeInfo:UpgradeInfo",
		"BuildConfig": "build runtime entryPoint source:Source sourceProvenance:SourceProvenance workerPool " +
			"environmentVariables dockerRegistry dockerRepository serviceAccount sourceToken " +
			"automaticUpdatePolicy:AutomaticUpdatePolicy onDeployUpdatePolicy:OnDeployUpdatePolicy",
		"Source":        "storageSource:StorageSource repoSource:RepoSource gitUri",
		"StorageSource": "bucket object generation sourceUploadUrl",
		"RepoSource":    "projectId repoName branchName tagName commitSha dir invertRegex",
		"SourceProvenance": "resolvedStorageSource:StorageSource resolvedRepoSource:RepoSource " +
			"gitUri",
		"ServiceConfig": "service timeoutSeconds availableMemory availableCpu environmentVariables " +
			"maxInstanceCount minInstanceCount vpcConnector vpcConnectorEgressSettings ingressSettings uri " +
			"serviceAccountEmail allTrafficOnLatestRevision secretEnvironmentVariables:SecretEnvVar " +
			"secretVolumes:SecretVolume revision maxInstanceRequestConcurrency securityLevel " +
			"binaryAuthorizationPolicy directVpcEgress directVpcNetworkInterface:DirectVpcNetworkInterface",
		"DirectVpcNetworkInterface": "network subnetwork tags",
		"Gen2EventTrigger": "trigger triggerRegion eventType eventFilters:EventFilter pubsubTopic " +
			"serviceAccountEmail retryPolicy channel service",
		"EventFilter":  "attribute value operator",
		"StateMessage": "severity type message",
		"UpgradeInfo": "upgradeState buildConfig:BuildConfig serviceConfig:ServiceConfig " +
			"eventTrigger:Gen2EventTrigger",

		"SecretEnvVar":          "key projectId secret version",
		"SecretVolume":          "mountPath projectId secret versions:SecretVersion",
		"SecretVersion":         "version path",
		"AutomaticUpdatePolicy": "", // has no fields
		"OnDeployUpdatePolicy":  "runtimeVersion",
	}[msg]
}
