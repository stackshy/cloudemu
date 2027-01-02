package driver

import (
	"context"
	"encoding/json"
)

// TemplateHashResult is the result of Microsoft.Resources/calculateTemplateHash.
type TemplateHashResult struct {
	MinifiedTemplate string
	TemplateHash     string
}

// TemplateHasher is the optional capability that calculates a template hash
// without creating a deployment.
type TemplateHasher interface {
	CalculateTemplateHash(ctx context.Context, template json.RawMessage) (*TemplateHashResult, error)
}
