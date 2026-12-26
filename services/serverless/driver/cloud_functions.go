package driver

// CloudFunctionRules is the optional GCP ruleset for Cloud Functions requests.
type CloudFunctionRules interface {
	// FunctionOrderDescending validates one v2 orderBy term. Scalar reports
	// whether field resolves to a scalar in the v2 Function resource.
	FunctionOrderDescending(field, direction string, scalar bool) (bool, error)
}
