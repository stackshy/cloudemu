package cloudfunctions

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

const (
	fieldBuildConfig   = "buildConfig"
	fieldServiceConfig = "serviceConfig"
	fieldAllTraffic    = "serviceConfig.allTrafficOnLatestRevision"
)

// mergeGen2 returns cur with a patch applied. Every path of the update mask
// takes the value the patch has there, and is cleared when the patch has none.
// Without a mask the patch sets the fields it carries and clears nothing.
//
// The merge works on the JSON form of the resource, so a path reaches any field
// of it.
func mergeGen2(cur, patch *gen2Function, mask updateMask) (*gen2Function, error) {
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

	out := &gen2Function{revisionSeq: cur.revisionSeq}
	if err := json.Unmarshal(raw, out); err != nil {
		return nil, cerrors.Newf(cerrors.Internal, "decode patched function: %v", err)
	}

	finishGen2Patch(out, cur, patch, mask)

	return out, nil
}

func jsonFields(fn *gen2Function) (map[string]any, error) {
	raw, err := json.Marshal(fn)
	if err != nil {
		return nil, cerrors.Newf(cerrors.Internal, "encode function: %v", err)
	}

	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, cerrors.Newf(cerrors.Internal, "decode function: %v", err)
	}

	return fields, nil
}

// patchPaths lists the paths a patch writes: those of the mask, or without one
// the fields the patch carries. buildConfig and serviceConfig then merge field
// by field, so a partial one keeps the runtime or scaling it does not mention.
func patchPaths(src map[string]any, mask updateMask) []string {
	if mask.explicit() {
		return slices.Sorted(maps.Keys(mask.paths))
	}

	var paths []string

	for key, value := range src {
		config, ok := value.(map[string]any)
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
		"buildConfig":        {"automaticUpdatePolicy", "onDeployUpdatePolicy"},
		"buildConfig.source": {fieldStorageSource, fieldRepoSource, fieldGitURI},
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
// fields a replaced object lost, and the defaults derived from other fields.
func finishGen2Patch(out, cur, patch *gen2Function, mask updateMask) {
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
		sc.AllTrafficOnLatestRevision = boolPtr(false)
	}
}

// orEmpty returns p, or a new zero value when p is nil.
func orEmpty[T any](p *T) *T {
	if p == nil {
		return new(T)
	}

	return p
}
