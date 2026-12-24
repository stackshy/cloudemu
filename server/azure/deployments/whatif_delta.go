package deployments

import (
	"reflect"
	"sort"
	"strconv"
	"strings"
)

// Property change types of a what-if delta.
const (
	propertyCreate = "Create"
	propertyDelete = "Delete"
	propertyModify = "Modify"
	propertyArray  = "Array"
)

// propertyChange is one WhatIfPropertyChange.
type propertyChange struct {
	Path               string           `json:"path"`
	PropertyChangeType string           `json:"propertyChangeType"`
	Before             any              `json:"before,omitempty"`
	After              any              `json:"after,omitempty"`
	Children           []propertyChange `json:"children,omitempty"`
}

// diffDesired lists the changes deploying desired would make to before. Only
// the properties desired sets are compared; nested objects flatten into
// dotted paths and arrays report per-index children, as ARM's delta does.
// Locations compare without case and spaces.
func diffDesired(prefix string, before, desired map[string]any) []propertyChange {
	keys := make([]string, 0, len(desired))
	for k := range desired {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	var out []propertyChange

	for _, k := range keys {
		path := joinPath(prefix, k)
		want := desired[k]

		got, has := lookupFold(before, k)
		if !has {
			if want != nil {
				out = append(out, propertyChange{Path: path, PropertyChangeType: propertyCreate, After: want})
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
func droppedTags(before, desired map[string]any) []propertyChange {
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

	out := make([]propertyChange, 0, len(keys))
	for _, k := range keys {
		out = append(out, propertyChange{Path: "tags." + k, PropertyChangeType: propertyDelete, Before: got[k]})
	}

	return out
}

func diffValue(path string, got, want any) []propertyChange {
	switch w := want.(type) {
	case map[string]any:
		if g, ok := got.(map[string]any); ok {
			return diffDesired(path, g, w)
		}
	case []any:
		if g, ok := got.([]any); ok {
			if children := diffArray(g, w); len(children) > 0 {
				return []propertyChange{{Path: path, PropertyChangeType: propertyArray, Children: children}}
			}

			return nil
		}
	}

	if sameValue(path, got, want) {
		return nil
	}

	return []propertyChange{{Path: path, PropertyChangeType: propertyModify, Before: got, After: want}}
}

// diffArray compares two arrays index by index.
func diffArray(got, want []any) []propertyChange {
	var out []propertyChange

	for i := 0; i < len(got) || i < len(want); i++ {
		idx := strconv.Itoa(i)

		switch {
		case i >= len(got):
			out = append(out, propertyChange{Path: idx, PropertyChangeType: propertyCreate, After: want[i]})
		case i >= len(want):
			out = append(out, propertyChange{Path: idx, PropertyChangeType: propertyDelete, Before: got[i]})
		default:
			if changes := diffValue("", got[i], want[i]); len(changes) > 0 {
				out = append(out, propertyChange{Path: idx, PropertyChangeType: propertyModify, Before: got[i], After: want[i]})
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
