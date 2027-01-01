package driver

// App Runner exception names, as they appear in the __type member of a JSON 1.0
// error body. These are the exact names the aws-sdk-go-v2/service/apprunner
// client (and terraform-provider-aws) match on.
const (
	ExInvalidRequest      = "InvalidRequestException"
	ExInvalidState        = "InvalidStateException"
	ExResourceNotFound    = "ResourceNotFoundException"
	ExServiceQuota        = "ServiceQuotaExceededException"
	ExInternalServerError = "InternalServiceErrorException"
)
