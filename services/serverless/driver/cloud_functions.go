package driver

// CloudFunctionRules is the optional GCP ruleset for Cloud Functions requests.
type CloudFunctionRules interface {
	// ApplyGen1Defaults fills unset v1 deployment settings on create or a masked patch.
	ApplyGen1Defaults(project, functionID string, settings *Gen1Settings)

	// CheckFunctionEnvironment returns InvalidArgument for a runtime environment variable with a key functions cannot
	// have. The field is the proto path of the variables in the request.
	CheckFunctionEnvironment(field string, variables map[string]string) error

	// CheckFunctionExists returns NotFound when a requested function does not exist.
	CheckFunctionExists(functionID string, exists bool) error

	// CheckFunctionLabels returns InvalidArgument for a label key or value outside the Google Cloud label rules.
	CheckFunctionLabels(labels map[string]string) error

	// CheckFunctionLocation returns InvalidArgument for a location that does not offer functions of the environment,
	// GEN_1 or GEN_2.
	CheckFunctionLocation(location, environment string) error

	// CheckFunctionRevision returns NotFound when a v2 get names a version a GEN_1 function does not have.
	// The current version is the only one kept, and other environments ignore the requested one.
	CheckFunctionRevision(functionID, environment, requested, current string) error

	// CheckFunctionSource returns InvalidArgument unless a deploy sets exactly one of the members of its source oneof.
	CheckFunctionSource(message, oneof string, members, set []string) error

	// CheckGen1Limits returns InvalidArgument for v1 deployment limits outside the published ranges.
	CheckGen1Limits(limits Gen1Limits) error

	// CheckRunServiceName returns AlreadyExists when another owner has the Cloud Run service name of a v2 deploy.
	CheckRunServiceName(service string, taken bool) error

	// FunctionEntryPoint returns the entry point of a deploy: the function ID when the request sets none.
	FunctionEntryPoint(functionID, entryPoint string) string

	// FunctionID returns the id of a function to create under parent from its resource name or the functionId parameter.
	// It returns InvalidArgument when neither is set, the id is malformed or the name has another parent.
	FunctionID(parent, name, functionID string) (string, error)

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

// Gen1Limits contains the v1 deployment limits. A zero value is unset.
type Gen1Limits struct {
	MemoryMB       int
	TimeoutSeconds int
	MinInstances   int
	MaxInstances   int
}
