package driver

// CloudFunctionRules is the optional GCP ruleset for Cloud Functions requests.
type CloudFunctionRules interface {
	// ApplyGen1Defaults fills unset v1 deployment settings on create or a masked patch.
	ApplyGen1Defaults(project, functionID string, settings *Gen1Settings)

	// FunctionOrderDescending validates one v2 orderBy term and returns its direction.
	// The scalar flag reports whether field resolves to a scalar in the v2 Function resource.
	FunctionOrderDescending(field, direction string, scalar bool) (bool, error)
}

// Gen1Settings contains the v1 fields that reset to deployment defaults
// when a patch names them in the mask and omits them from the body.
type Gen1Settings struct {
	EntryPoint          string
	MemoryMB            int
	TimeoutSeconds      int
	ServiceAccountEmail string
	IngressSettings     string
	DockerRegistry      string
}
