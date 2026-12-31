package armdeployments

import (
	"context"
	"encoding/json"
	"reflect"
	"sort"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/armdeployments/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// What-if change types, see
// https://learn.microsoft.com/en-us/rest/api/resources/deployments/what-if.
const (
	changeCreate      = "Create"
	changeModify      = "Modify"
	changeNoChange    = "NoChange"
	changeDeploy      = "Deploy"
	changeIgnore      = "Ignore"
	changeDelete      = "Delete"
	changeUnsupported = "Unsupported"

	modeComplete       = "Complete"
	resultFormatIDOnly = "ResourceIdOnly"
	whatIfSucceeded    = "Succeeded"

	nameKey = "name"
)

// WhatIf predicts what a deployment would change. A planned resource is Create
// when it does not exist, and otherwise NoChange or Modify by comparing the
// properties the template sets with the resource as it is now; a body that
// needs a resource the deployment would create first is Deploy. The group's
// other resources are Ignore in Incremental mode or under a lock, and Delete
// in Complete mode. A resource that could not be read is Unsupported.
//
// A preview changes nothing, so only its operation keeps the result.
//
//cloudemu:operation arm
func (*Mock) WhatIf(_ context.Context, in *driver.WhatIfInput) (*driver.WhatIfResult, error) {
	res := &driver.WhatIfResult{Status: whatIfSucceeded}
	changes := make([]driver.WhatIfChange, 0, len(in.Planned)+len(in.Undeclared))

	for i := range in.Planned {
		// An expanded nested deployment is reported through its resources.
		if !in.Planned[i].Expanded {
			changes = append(changes, plannedChange(&in.Planned[i]))
		}
	}

	complete := strings.EqualFold(in.Mode, modeComplete)
	for i := range in.Undeclared {
		changes = append(changes, undeclaredChange(&in.Undeclared[i], complete))
	}

	if strings.EqualFold(in.ResultFormat, resultFormatIDOnly) {
		for i := range changes {
			changes[i].Before, changes[i].After, changes[i].Delta = nil, nil, nil
		}
	}

	res.Properties.Changes = changes

	return res, nil
}

func (*Mock) whatIfOperation(_ context.Context, in *driver.WhatIfInput, out *driver.WhatIfResult) (opdriver.Start, bool) {
	result, err := json.Marshal(out)
	if err != nil {
		return opdriver.Start{}, false
	}

	s := opdriver.ARMStart(in.Scope+"/whatIfOperationResults/"+idgen.UUID(), operationService, OperationWhatIf, in.Scope)
	s.ResultPath = s.Name
	s.Result = result

	return s, true
}

func plannedChange(p *driver.PlannedResource) driver.WhatIfChange {
	switch {
	case cerrors.IsNotFound(p.ReadErr):
		return createChange(p)
	case p.ReadErr != nil:
		return unsupportedChange(p.ID, p.ReadErr)
	}

	change := driver.WhatIfChange{ResourceID: p.ID, ChangeType: changeDeploy, Before: p.Before}
	if p.DesiredErr != nil {
		return change
	}

	change.Delta = diffDesired("", p.Before, p.Desired)
	change.After = mergeInto(mergeInto(map[string]any{}, p.Before), p.Desired)
	change.After["apiVersion"] = p.APIVersion

	change.ChangeType = changeModify
	if len(change.Delta) == 0 {
		change.ChangeType = changeNoChange
	}

	return change
}

func createChange(p *driver.PlannedResource) driver.WhatIfChange {
	change := driver.WhatIfChange{ResourceID: p.ID, ChangeType: changeCreate}

	if p.DesiredErr == nil {
		identity := map[string]any{"id": p.ID, nameKey: p.Name, "type": p.Type, "apiVersion": p.APIVersion}
		change.After = mergeInto(identity, p.Desired)
	}

	return change
}

// undeclaredChange predicts what happens to a resource the template leaves
// out. The group listed it, so a read that finds nothing only leaves Before
// out, as a Complete deployment counts such a resource as deleted too.
func undeclaredChange(e *driver.ExistingResource, complete bool) driver.WhatIfChange {
	if e.ReadErr != nil && !cerrors.IsNotFound(e.ReadErr) {
		return unsupportedChange(e.ID, e.ReadErr)
	}

	change := driver.WhatIfChange{ResourceID: e.ID, ChangeType: changeIgnore, Before: e.Before}
	if complete && !e.Locked {
		change.ChangeType = changeDelete
	}

	return change
}

func unsupportedChange(id string, readErr error) driver.WhatIfChange {
	return driver.WhatIfChange{
		ResourceID: id, ChangeType: changeUnsupported,
		UnsupportedReason: "The current state of the resource could not be read: " + cerrors.Message(readErr),
	}
}

// Property change types of a what-if delta.
const (
	propertyCreate = "Create"
	propertyDelete = "Delete"
	propertyModify = "Modify"
	propertyArray  = "Array"
)

// diffDesired lists the changes deploying desired would make to before. Only
// the properties desired sets are compared; nested objects flatten into
// dotted paths and arrays report per-index children, as ARM's delta does.
// Locations compare without case and spaces.
func diffDesired(prefix string, before, desired map[string]any) []driver.PropertyChange {
	keys := make([]string, 0, len(desired))
	for k := range desired {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	var out []driver.PropertyChange

	for _, k := range keys {
		path := joinPath(prefix, k)
		want := desired[k]

		got, has := lookupFold(before, k)
		if !has {
			if want != nil {
				out = append(out, driver.PropertyChange{Path: path, PropertyChangeType: propertyCreate, After: want})
			}

			continue
		}

		out = append(out, diffValue(path, got, want)...)
	}

	// A PUT replaces the tag set, so a tag the template drops is deleted.
	if prefix == "" {
		out = append(out, droppedTags(before, desired)...)
	}

	return out
}

// droppedTags reports the tags before carries that desired leaves out, when
// desired sets tags at all.
func droppedTags(before, desired map[string]any) []driver.PropertyChange {
	want, ok := desired["tags"].(map[string]any)
	if !ok {
		return nil
	}

	got, _ := before["tags"].(map[string]any)
	keys := make([]string, 0, len(got))

	for k := range got {
		if _, kept := want[k]; !kept {
			keys = append(keys, k)
		}
	}

	sort.Strings(keys)

	out := make([]driver.PropertyChange, 0, len(keys))
	for _, k := range keys {
		out = append(out, driver.PropertyChange{Path: "tags." + k, PropertyChangeType: propertyDelete, Before: got[k]})
	}

	return out
}

func diffValue(path string, got, want any) []driver.PropertyChange {
	switch w := want.(type) {
	case map[string]any:
		if g, ok := got.(map[string]any); ok {
			return diffDesired(path, g, w)
		}
	case []any:
		if g, ok := got.([]any); ok {
			if children := diffArray(g, w); len(children) > 0 {
				return []driver.PropertyChange{{Path: path, PropertyChangeType: propertyArray, Children: children}}
			}

			return nil
		}
	}

	if sameValue(path, got, want) {
		return nil
	}

	return []driver.PropertyChange{{Path: path, PropertyChangeType: propertyModify, Before: got, After: want}}
}

// diffArray compares two arrays index by index.
func diffArray(got, want []any) []driver.PropertyChange {
	var out []driver.PropertyChange

	for i := 0; i < len(got) || i < len(want); i++ {
		idx := strconv.Itoa(i)

		switch {
		case i >= len(got):
			out = append(out, driver.PropertyChange{Path: idx, PropertyChangeType: propertyCreate, After: want[i]})
		case i >= len(want):
			out = append(out, driver.PropertyChange{Path: idx, PropertyChangeType: propertyDelete, Before: got[i]})
		default:
			if changes := diffValue("", got[i], want[i]); len(changes) > 0 {
				out = append(out, driver.PropertyChange{Path: idx, PropertyChangeType: propertyModify, Before: got[i], After: want[i]})
			}
		}
	}

	return out
}

// sameValue compares two leaf values. Numbers compare by value whatever their
// JSON type, and a location compares without case and spaces.
func sameValue(path string, got, want any) bool {
	if strings.EqualFold(path, "location") {
		g, _ := got.(string)
		w, _ := want.(string)

		return normalizeLocation(g) == normalizeLocation(w)
	}

	if g, ok := toFloat(got); ok {
		if w, ok := toFloat(want); ok {
			return g == w
		}
	}

	return reflect.DeepEqual(got, want)
}

func normalizeLocation(s string) string {
	return strings.ToLower(strings.ReplaceAll(s, " ", ""))
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	}

	return 0, false
}

func lookupFold(m map[string]any, key string) (any, bool) {
	if v, ok := m[key]; ok {
		return v, true
	}

	for k, v := range m {
		if strings.EqualFold(k, key) {
			return v, true
		}
	}

	return nil, false
}

func joinPath(prefix, key string) string {
	if prefix == "" {
		return key
	}

	return prefix + "." + key
}

// mergeInto deep-merges src into dst (src wins) and returns dst.
func mergeInto(dst, src map[string]any) map[string]any {
	for k, v := range src {
		if sm, ok := v.(map[string]any); ok {
			if dm, ok := dst[k].(map[string]any); ok {
				dst[k] = mergeInto(copyMap(dm), sm)
				continue
			}
		}

		dst[k] = v
	}

	return dst
}

func copyMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}

	return out
}
