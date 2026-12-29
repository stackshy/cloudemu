package driver

// CodeArtifact exception names. These select the precise X-Amzn-Errortype at the
// wire layer.
const (
	ExNotFound     = "ResourceNotFoundException"
	ExValidation   = "ValidationException"
	ExConflict     = "ConflictException"
	ExServiceQuota = "ServiceQuotaExceededException"
	ExInternal     = "InternalServerException"
)

// Resource types a ResourceNotFound, Conflict or ServiceQuotaExceeded error names
// (the ResourceType enum of the CodeArtifact API).
const (
	ResourceTypeDomain         = "domain"
	ResourceTypeRepository     = "repository"
	ResourceTypePackage        = "package"
	ResourceTypePackageVersion = "package-version"
	ResourceTypeAsset          = "asset"
)

// ReasonFieldValidationFailed is the ValidationException reason reported for a
// request field that fails the API's constraints.
const ReasonFieldValidationFailed = "FIELD_VALIDATION_FAILED"

// ResourceDetail holds the members a CodeArtifact exception has besides its
// message. ResourceID and ResourceType identify the resource of a not-found,
// conflict or quota exception and Reason is the ValidationException reason.
type ResourceDetail struct {
	ResourceID   string
	ResourceType string
	Reason       string
}
