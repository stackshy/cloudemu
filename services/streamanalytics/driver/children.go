package driver

import (
	"encoding/json"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

const (
	// KindTransformations / KindInputs / KindOutputs / KindFunctions are the ARM
	// child-collection type segments nested under a streaming job. A single
	// generic child store, keyed by kind, backs all four so their near-identical
	// CRUD lives in one place.
	KindTransformations = "transformations"
	KindInputs          = "inputs"
	KindOutputs         = "outputs"
	KindFunctions       = "functions"
)

// Child is a stored transformation / input / output / function under a streaming
// job. Its Properties block (datasource, serialization, query, binding, …) is
// held as raw JSON and round-trips verbatim, so the caller reads back exactly
// the type discriminator and properties it sent. Etag is minted once at create
// and stays stable, and is injected into the Properties block on the wire.
type Child struct {
	Subscription  string          `json:"subscription"`
	ResourceGroup string          `json:"resourceGroup"`
	JobName       string          `json:"jobName"`
	Kind          string          `json:"kind"`
	Name          string          `json:"name"`
	Properties    json.RawMessage `json:"properties,omitempty"`
	Etag          string          `json:"etag"`
}

// ARMID returns the fully-qualified ARM resource id of the child, nested under
// its parent job (e.g. .../streamingjobs/{job}/inputs/{name}).
func (c *Child) ARMID() string {
	return jobResourceID(c.Subscription, c.ResourceGroup, c.JobName) + "/" + c.Kind + "/" + c.Name
}

// ARMType returns the child's ARM resource type (e.g.
// Microsoft.StreamAnalytics/streamingjobs/inputs).
func (c *Child) ARMType() string {
	return ProviderNamespace + "/" + JobType + "/" + c.Kind
}

// jobResourceID returns a job's ARM resource id with the caller's casing
// preserved (unlike jobKey, which lower-cases for storage).
func jobResourceID(sub, rg, job string) string {
	return "/subscriptions/" + sub + "/resourceGroups/" + rg +
		"/providers/" + ProviderNamespace + "/" + JobType + "/" + job
}

// ValidateDefinition rejects a child without a name, and an input or output
// without the properties Azure requires: a datasource with a type, and for an
// input also its own type.
func ValidateDefinition(kind, name string, properties json.RawMessage) error {
	if name == "" {
		// Only a child embedded in a job body can lack its name.
		return cerrors.Newf(cerrors.InvalidArgument, "embedded %s requires a name", kind)
	}

	if kind != KindInputs && kind != KindOutputs {
		return nil
	}

	noun := strings.TrimSuffix(kind, "s")

	var p struct {
		Type       string `json:"type"`
		Datasource struct {
			Type string `json:"type"`
		} `json:"datasource"`
	}

	if len(properties) > 0 {
		if err := json.Unmarshal(properties, &p); err != nil {
			return cerrors.Newf(cerrors.InvalidArgument, "%s properties are not valid: %v", noun, err)
		}
	}

	if kind == KindInputs && !strings.EqualFold(p.Type, "Stream") && !strings.EqualFold(p.Type, "Reference") {
		return cerrors.Newf(cerrors.InvalidArgument, "input type must be Stream or Reference, not %q", p.Type)
	}

	if p.Datasource.Type == "" {
		return cerrors.Newf(cerrors.InvalidArgument, "%s requires a datasource with a type", noun)
	}

	return nil
}
