package resourcediscovery

import (
	"context"
	"sort"
)

// tagKeys returns the deduplicated, sorted set of tag keys present on
// any resource across the engine's drivers.
func (e *Engine) tagKeys(ctx context.Context) ([]string, error) {
	all, err := e.list(ctx, &Query{})
	if err != nil {
		return nil, err
	}

	set := make(map[string]struct{})

	for i := range all {
		for k := range all[i].Tags {
			set[k] = struct{}{}
		}
	}

	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}

	sort.Strings(out)

	return out, nil
}

// tagValues returns the deduplicated, sorted set of values seen for the
// given tag key across every resource.
func (e *Engine) tagValues(ctx context.Context, key string) ([]string, error) {
	if key == "" {
		return nil, validationErr("Key is required")
	}

	all, err := e.list(ctx, &Query{})
	if err != nil {
		return nil, err
	}

	set := make(map[string]struct{})

	for i := range all {
		if v, ok := all[i].Tags[key]; ok {
			set[v] = struct{}{}
		}
	}

	out := make([]string, 0, len(set))
	for v := range set {
		out = append(out, v)
	}

	sort.Strings(out)

	return out, nil
}
