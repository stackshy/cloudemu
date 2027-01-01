package cloudfunctions

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// updateMask is the field mask of an update, as paths in JSON form. A listed
// field that is unset in the update is cleared. Without a mask only the set
// fields are written.
type updateMask []string

func newUpdateMask(paths []string) updateMask { return slices.Clone(paths) }

func (m updateMask) explicit() bool { return len(m) > 0 }

// covers reports whether field is written: there is no mask, or it lists the
// field or a parent of it.
func (m updateMask) covers(field string) bool {
	return !m.explicit() || slices.ContainsFunc(m, func(p string) bool {
		return field == p || strings.HasPrefix(field, p+".")
	})
}

// names reports whether the mask lists field itself, not only a parent of it.
func (m updateMask) names(field string) bool { return slices.Contains(m, field) }

// reachesInto reports whether the mask lists a field inside field.
func (m updateMask) reachesInto(field string) bool {
	return slices.ContainsFunc(m, func(p string) bool { return strings.HasPrefix(p, field+".") })
}

// writes reports whether an update writes field. set is whether the update
// carries a value for it.
func (m updateMask) writes(field string, set bool) bool {
	return m.covers(field) && (m.explicit() || set)
}

// apply writes val into cur when the update writes the field.
func apply[T comparable](m updateMask, field string, cur *T, val T) {
	var unset T

	if m.writes(field, val != unset) {
		*cur = val
	}
}

const (
	fieldBuildConfig   = "buildConfig"
	fieldServiceConfig = "serviceConfig"
	fieldBuildSource   = "buildConfig.source"
	fieldAllTraffic    = "serviceConfig.allTrafficOnLatestRevision"
	fieldStorageSource = "storageSource"
	fieldRepoSource    = "repoSource"
	fieldGitURI        = "gitUri"
)

// mergeGen2 returns cur with a patch applied. Every path of the mask takes the
// value the patch has there, and is cleared when the patch has none. Without a
// mask the patch sets the fields it carries and clears nothing.
//
// The merge works on the JSON form of the resource, so a path reaches any field
// of it.
func mergeGen2(cur, patch *driver.Gen2Function, mask updateMask) (*driver.Gen2Function, error) {
	merged, err := jsonFields(cur)
	if err != nil {
		return nil, err
	}

	src, err := jsonFields(patch)
	if err != nil {
		return nil, err
	}

	for _, path := range patchPaths(src, mask) {
		applyPath(merged, src, path)
	}

	raw, err := json.Marshal(merged)
	if err != nil {
		return nil, cerrors.Newf(cerrors.Internal, "encode patched function: %v", err)
	}

	out := &driver.Gen2Function{}
	if err := json.Unmarshal(raw, out); err != nil {
		return nil, cerrors.Newf(cerrors.Internal, "decode patched function: %v", err)
	}

	finishGen2Patch(out, cur, patch, mask)

	return out, nil
}

func jsonFields(fn *driver.Gen2Function) (map[string]any, error) {
	raw, err := json.Marshal(fn)
	if err != nil {
		return nil, cerrors.Newf(cerrors.Internal, "encode function: %v", err)
	}

	// Numbers stay as written: a float64 cannot hold every int64 generation.
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()

	var fields map[string]any
	if err := dec.Decode(&fields); err != nil {
		return nil, cerrors.Newf(cerrors.Internal, "decode function: %v", err)
	}

	return fields, nil
}

// patchPaths lists the paths a patch writes: those of the mask, or without one
// the fields the patch carries. buildConfig and serviceConfig then merge field
// by field, so a partial one keeps the runtime or scaling it does not mention.
func patchPaths(src map[string]any, mask updateMask) []string {
	if mask.explicit() {
		return slices.Sorted(slices.Values(mask))
	}

	var paths []string

	for _, key := range slices.Sorted(maps.Keys(src)) {
		config, ok := src[key].(map[string]any)
		if !ok || (key != fieldBuildConfig && key != fieldServiceConfig) {
			paths = append(paths, key)
			continue
		}

		for sub, v := range config {
			if v != nil {
				paths = append(paths, key+"."+sub)
			}
		}
	}

	return paths
}

// applyPath copies the field at path from src to dst, or clears it in dst when
// src has none.
func applyPath(dst, src map[string]any, path string) {
	parent, leaf := "", path
	if i := strings.LastIndex(path, "."); i >= 0 {
		parent, leaf = path[:i], path[i+1:]
	}

	value := objectAt(src, parent, false)[leaf]
	if value == nil {
		delete(objectAt(dst, parent, false), leaf)

		return
	}

	if into := objectAt(dst, parent, true); into != nil {
		into[leaf] = value

		clearOneofSiblings(dst, path)
	}
}

// objectAt returns the object at path, the root for an empty one. It returns nil
// when a field on the way is missing or not an object. With create set, missing
// ones are added.
func objectAt(root map[string]any, path string, create bool) map[string]any {
	if path == "" {
		return root
	}

	at := root

	for _, field := range strings.Split(path, ".") {
		if at[field] == nil && create {
			at[field] = map[string]any{}
		}

		next, ok := at[field].(map[string]any)
		if !ok {
			return nil
		}

		at = next
	}

	return at
}

// clearOneofSiblings drops the other members of the union the field at path
// belongs to: setting one member of a union unsets the rest.
func clearOneofSiblings(dst map[string]any, path string) {
	unions := map[string][]string{
		fieldBuildConfig: {"automaticUpdatePolicy", "onDeployUpdatePolicy"},
		fieldBuildSource: {fieldStorageSource, fieldRepoSource, fieldGitURI},
	}

	for parent, members := range unions {
		member, ok := strings.CutPrefix(path, parent+".")
		member, _, _ = strings.Cut(member, ".")

		if !ok || !slices.Contains(members, member) {
			continue
		}

		for _, other := range members {
			if other != member {
				delete(objectAt(dst, parent, false), other)
			}
		}
	}
}

// finishGen2Patch settles what the mask alone does not decide: the output-only
// fields a replaced object lost, the defaults derived from other fields, and the
// empty maps the JSON form leaves out.
func finishGen2Patch(out, cur, patch *driver.Gen2Function, mask updateMask) {
	out.CreateTime = cur.CreateTime

	if out.EventTrigger != nil {
		out.EventTrigger.Trigger = orEmpty(cur.EventTrigger).Trigger
	}

	out.ServiceConfig = orEmpty(out.ServiceConfig)
	sc, was, sent := out.ServiceConfig, orEmpty(cur.ServiceConfig), orEmpty(patch.ServiceConfig)
	sc.URI = was.URI

	// A CPU derived from the old memory size is derived again from a new one.
	if sc.AvailableMemory != was.AvailableMemory && sent.AvailableCPU == "" &&
		sc.AvailableCPU == defaultCPUFor(was.AvailableMemory) {
		sc.AvailableCPU = ""
	}

	// Proto clients leave a false bool out of the JSON, so false is what naming
	// the field in the mask without a value asks for.
	if mask.names(fieldAllTraffic) && sent.AllTrafficOnLatestRevision == nil {
		latest := false
		sc.AllTrafficOnLatestRevision = &latest
	}

	if !mask.explicit() {
		keepEmptyMaps(out, patch)
	}
}

// keepEmptyMaps applies the empty maps and secret lists of an unmasked patch, which clear what
// the function had.
func keepEmptyMaps(out, patch *driver.Gen2Function) {
	if patch.Labels != nil && len(patch.Labels) == 0 {
		out.Labels = patch.Labels
	}

	if bc := patch.BuildConfig; bc != nil && bc.EnvironmentVariables != nil && len(bc.EnvironmentVariables) == 0 {
		out.BuildConfig = orEmpty(out.BuildConfig)
		out.BuildConfig.EnvironmentVariables = bc.EnvironmentVariables
	}

	if sc := patch.ServiceConfig; sc != nil && sc.EnvironmentVariables != nil && len(sc.EnvironmentVariables) == 0 {
		out.ServiceConfig.EnvironmentVariables = sc.EnvironmentVariables
	}

	keepEmptySecrets(out.ServiceConfig, orEmpty(patch.ServiceConfig))
}

func keepEmptySecrets(out, patch *driver.Gen2ServiceConfig) {
	if patch.SecretEnvironmentVariables != nil && len(patch.SecretEnvironmentVariables) == 0 {
		out.SecretEnvironmentVariables = patch.SecretEnvironmentVariables
	}

	if patch.SecretVolumes != nil && len(patch.SecretVolumes) == 0 {
		out.SecretVolumes = patch.SecretVolumes
	}
}

// orEmpty returns p, or a new zero value when p is nil.
func orEmpty[T any](p *T) *T {
	if p == nil {
		return new(T)
	}

	return p
}

// The paths of a 1st gen eventTrigger.
const (
	maskEventTrigger              = "eventTrigger"
	maskEventTriggerEventType     = "eventTrigger.eventType"
	maskEventTriggerResource      = "eventTrigger.resource"
	maskEventTriggerService       = "eventTrigger.service"
	maskEventTriggerFailurePolicy = "eventTrigger.failurePolicy"
)

// mergeGen1 applies a patch of the metadata of a 1st gen function under mask.
// The service account, ingress settings and registry always have a value: a
// patch that clears one carries its default.
func mergeGen1(dst, src *driver.Gen1Metadata, mask updateMask) {
	apply(nil, "serviceAccountEmail", &dst.ServiceAccountEmail, src.ServiceAccountEmail)
	apply(nil, "ingressSettings", &dst.IngressSettings, src.IngressSettings)
	apply(nil, "dockerRegistry", &dst.DockerRegistry, src.DockerRegistry)
	// A mask that names the timeout and sends none clears it.
	apply(mask, "timeout", &dst.Timeout, src.Timeout)
	apply(mask, "description", &dst.Description, src.Description)
	apply(mask, "vpcConnector", &dst.VPCConnector, src.VPCConnector)
	apply(mask, "vpcConnectorEgressSettings", &dst.VPCConnectorEgressSettings, src.VPCConnectorEgressSettings)
	apply(mask, "maxInstances", &dst.MaxInstances, src.MaxInstances)
	apply(mask, "minInstances", &dst.MinInstances, src.MinInstances)
	dst.EventTrigger = mergeGen1Trigger(dst.EventTrigger, src.EventTrigger, mask)
	mergeGen1Source(dst, src, mask)
}

// mergeGen1Source records the deploy source of a patch. A function has a single
// source, so a new one replaces whichever it had.
func mergeGen1Source(dst, src *driver.Gen1Metadata, mask updateMask) {
	in := maskedSource(src, mask)
	if len(gen1Sources(&in)) > 0 {
		dst.SourceArchiveURL, dst.SourceUploadURL = in.SourceArchiveURL, in.SourceUploadURL
		dst.SourceRepository = in.SourceRepository

		return
	}

	if mask.names(fieldSourceArchive) {
		dst.SourceArchiveURL = ""
	}

	if mask.names(fieldSourceUpload) {
		dst.SourceUploadURL = ""
	}

	if mask.names(fieldSourceRepository) {
		dst.SourceRepository = nil
	}
}

// maskedSource is the source fields a patch writes. The repository follows the
// mask; a new archive or upload shows whatever the mask says.
func maskedSource(src *driver.Gen1Metadata, mask updateMask) driver.Gen1Metadata {
	out := driver.Gen1Metadata{SourceArchiveURL: src.SourceArchiveURL, SourceUploadURL: src.SourceUploadURL}

	if mask.covers(fieldSourceRepository) || mask.reachesInto(fieldSourceRepository) {
		out.SourceRepository = src.SourceRepository
	}

	return out
}

func triggerFieldsNamed(mask updateMask) bool {
	return mask.explicit() && (mask.covers(maskEventTriggerEventType) || mask.covers(maskEventTriggerResource) ||
		mask.covers(maskEventTriggerService) || mask.covers(maskEventTriggerFailurePolicy))
}

// patchesTrigger reports whether a patch writes the event trigger.
func patchesTrigger(patch *driver.Gen1EventTrigger, mask updateMask) bool {
	if !mask.explicit() {
		return patch != nil
	}

	return mask.covers(maskEventTrigger) || triggerFieldsNamed(mask)
}

func mergeGen1Trigger(cur, patch *driver.Gen1EventTrigger, mask updateMask) *driver.Gen1EventTrigger {
	switch {
	case !mask.explicit():
		return mergeUnmaskedTrigger(cur, patch)
	case mask.covers(maskEventTrigger):
		return patch
	case triggerFieldsNamed(mask):
		return applyTriggerFields(cur, patch, mask)
	default:
		return cur
	}
}

// mergeUnmaskedTrigger keeps what a patch does not set. Another event type is
// another trigger, so nothing of the old one stays.
func mergeUnmaskedTrigger(cur, patch *driver.Gen1EventTrigger) *driver.Gen1EventTrigger {
	switch {
	case patch == nil:
		return cur
	case cur == nil || (patch.EventType != "" && patch.EventType != cur.EventType):
		return patch
	}

	out := *cur
	apply(nil, maskEventTriggerResource, &out.Resource, patch.Resource)
	apply(nil, maskEventTriggerService, &out.Service, patch.Service)

	if patch.FailurePolicy != nil {
		out.FailurePolicy = patch.FailurePolicy
	}

	return &out
}

// applyTriggerFields applies the masked eventTrigger fields to the stored
// trigger. Clearing fields of a function that has no event trigger changes
// nothing: an empty trigger would replace its httpsTrigger.
func applyTriggerFields(cur, patch *driver.Gen1EventTrigger, mask updateMask) *driver.Gen1EventTrigger {
	out := *orEmpty(cur)
	src := orEmpty(patch)

	apply(mask, maskEventTriggerEventType, &out.EventType, src.EventType)
	apply(mask, maskEventTriggerResource, &out.Resource, src.Resource)
	apply(mask, maskEventTriggerService, &out.Service, src.Service)

	if mask.covers(maskEventTriggerFailurePolicy) {
		out.FailurePolicy = src.FailurePolicy
	}

	if cur == nil && out == (driver.Gen1EventTrigger{}) {
		return nil
	}

	return &out
}
