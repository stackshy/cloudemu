package driver

// CosmosScriptKind names one of the three server-side script families of a
// container.
type CosmosScriptKind string

// Cosmos script kinds.
const (
	CosmosScriptStoredProcedure CosmosScriptKind = "sproc"
	CosmosScriptTrigger         CosmosScriptKind = "trigger"
	CosmosScriptUDF             CosmosScriptKind = "udf"
)

// CosmosScript is a stored procedure, trigger or user-defined function. The body is
// stored, not executed.
type CosmosScript struct {
	ID               string `json:"id"`
	Body             string `json:"body"`
	TriggerType      string `json:"triggerType,omitempty"`
	TriggerOperation string `json:"triggerOperation,omitempty"`
	// Version increases on every write; the wire layer derives _etag from it.
	Version int64 `json:"version"`
	// TS is the Unix time of the last write.
	TS int64 `json:"ts"`
}

// CosmosScriptWrite selects create, replace or create-or-replace semantics.
type CosmosScriptWrite int

// Cosmos script write modes.
const (
	CosmosScriptCreate CosmosScriptWrite = iota
	CosmosScriptReplace
	CosmosScriptUpsert
)
