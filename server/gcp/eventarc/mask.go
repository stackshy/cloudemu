package eventarc

import (
	"encoding/json"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// mutableTriggerFields are the top-level fields triggers.patch can change.
var mutableTriggerFields = []string{ //nolint:gochecknoglobals // constant list
	"destination", "eventDataContentType", "eventFilters", "labels", "retryPolicy", "serviceAccount",
}

// touches reports whether an update mask can change the named field.
func touches(mask []string, field string) bool {
	if len(mask) == 0 || slices.Contains(mask, "*") {
		return true
	}

	return slices.ContainsFunc(mask, func(p string) bool {
		top, _, _ := strings.Cut(p, ".")
		return top == field
	})
}

// applyTriggerMask copies the masked paths of body onto a copy of cur. gcloud
// sends nested paths such as destination.cloudRun.path.
func applyTriggerMask(cur, body *triggerJSON, mask []string) (*triggerJSON, error) {
	dst, err := toMap(cur)
	if err != nil {
		return nil, err
	}

	src, err := toMap(body)
	if err != nil {
		return nil, err
	}

	if len(mask) == 0 || slices.Contains(mask, "*") {
		mask = nil

		for _, f := range mutableTriggerFields {
			if _, ok := src[f]; ok {
				mask = append(mask, f)
			}
		}
	}

	for _, path := range mask {
		segments := strings.Split(path, ".")
		if !slices.Contains(mutableTriggerFields, segments[0]) {
			return nil, cerrors.Newf(cerrors.InvalidArgument, "invalid update_mask field %q", path)
		}

		copyPath(dst, src, segments)
	}

	b, err := json.Marshal(dst)
	if err != nil {
		return nil, err
	}

	out := &triggerJSON{}

	return out, json.Unmarshal(b, out)
}

// copyPath replaces the value at segments in dst with the one in src, removing
// it when src has none.
func copyPath(dst, src map[string]any, segments []string) {
	key := segments[0]

	if len(segments) == 1 {
		if v, ok := src[key]; ok {
			dst[key] = v
		} else {
			delete(dst, key)
		}

		return
	}

	from, _ := src[key].(map[string]any)

	to, ok := dst[key].(map[string]any)
	if !ok {
		if from == nil {
			return
		}

		to = map[string]any{}
		dst[key] = to
	}

	copyPath(to, from, segments[1:])
}

func toMap(v *triggerJSON) (map[string]any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}

	out := map[string]any{}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}

	return out, nil
}
