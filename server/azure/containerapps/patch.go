package containerapps

import (
	"encoding/json"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// applyPatch merges a JSON merge patch into current and decodes the result.
func applyPatch(current any, patch map[string]any, out any) error {
	raw, err := json.Marshal(current)
	if err != nil {
		return err
	}

	var doc map[string]any

	err = json.Unmarshal(raw, &doc)
	if err != nil {
		return err
	}

	mergePatch(doc, patch)

	// An explicit empty tags object clears all tags rather than merging nothing.
	if rawTags, ok := patch["tags"]; ok {
		if tags, isMap := rawTags.(map[string]any); isMap && len(tags) == 0 {
			doc["tags"] = map[string]any{}
		}
	}

	raw, err = json.Marshal(doc)
	if err != nil {
		return err
	}

	err = json.Unmarshal(raw, out)
	if err != nil {
		return cerrors.New(cerrors.InvalidArgument, err.Error())
	}

	return nil
}

// mergePatch applies an RFC 7396 merge patch to dst: null removes a key, an
// object merges and any other value replaces.
func mergePatch(dst, patch map[string]any) {
	for k, v := range patch {
		if v == nil {
			delete(dst, k)
			continue
		}

		obj, ok := v.(map[string]any)
		if !ok {
			dst[k] = v
			continue
		}

		child, ok := dst[k].(map[string]any)
		if !ok {
			child = map[string]any{}
		}

		mergePatch(child, obj)
		dst[k] = child
	}
}
