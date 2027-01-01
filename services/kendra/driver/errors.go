package driver

// Amazon Kendra exception names, as they appear in the __type member of a JSON
// 1.1 error body. These are the exact names the aws-sdk-go-v2/service/kendra
// client (and terraform-provider-aws) match on.
const (
	ExValidation           = "ValidationException"
	ExResourceNotFound     = "ResourceNotFoundException"
	ExConflict             = "ConflictException"
	ExResourceAlreadyExist = "ResourceAlreadyExistException"
	ExInternalServer       = "InternalServerException"
	ExResourceInUse        = "ResourceInUseException"
	ExFeaturedConflict     = "FeaturedResultsConflictException"
)

// ConflictingItem names a query text and the featured results set that owns it.
type ConflictingItem struct {
	QueryText string
	SetName   string
	SetID     string
}
