package armdeployments

import (
	"context"
	"encoding/json"
	"hash/fnv"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	template "github.com/stackshy/cloudemu/v2/internal/armtemplate"
	"github.com/stackshy/cloudemu/v2/services/armdeployments/driver"
)

// CalculateTemplateHash returns the canonical JSON and stable decimal hash of
// a template. It uses the same JSON normalization and FNV-1a hash as a
// deployment's templateHash.
func (*Mock) CalculateTemplateHash(_ context.Context, raw json.RawMessage) (*driver.TemplateHashResult, error) {
	var document json.RawMessage
	if err := json.Unmarshal(raw, &document); err != nil {
		return nil, cerrors.NewReason(cerrors.InvalidArgument, driver.ReasonInvalidContent,
			"The template is not valid JSON: "+err.Error())
	}

	value, err := template.DecodeJSON(document)
	if err != nil {
		return nil, cerrors.NewReason(cerrors.InvalidArgument, driver.ReasonInvalidContent,
			"The template is not valid JSON: "+err.Error())
	}

	object, ok := value.(map[string]any)
	if !ok {
		return nil, cerrors.NewReason(cerrors.InvalidArgument, driver.ReasonInvalidContent,
			"The template must be a JSON object.")
	}

	minified, err := json.Marshal(object)
	if err != nil {
		return nil, cerrors.NewReason(cerrors.InvalidArgument, driver.ReasonInvalidContent,
			"The template could not be normalized: "+err.Error())
	}

	hash := fnv.New64a()
	_, _ = hash.Write(minified)

	return &driver.TemplateHashResult{
		MinifiedTemplate: string(minified),
		TemplateHash:     strconv.FormatUint(hash.Sum64(), 10),
	}, nil
}
