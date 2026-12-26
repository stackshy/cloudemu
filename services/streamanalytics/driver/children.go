package driver

import (
	"encoding/json"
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
