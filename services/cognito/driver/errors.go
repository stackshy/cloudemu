package driver

// Cognito exception names, used to select the precise __type at the wire layer.
// These match the typed exceptions the aws-sdk-go-v2/service/cognitoidentity
// provider client models, so callers can errors.As them and the Terraform AWS
// provider recognizes a missing pool/client on its delete and refresh paths.
const (
	ExResourceNotFound = "ResourceNotFoundException"
	ExInvalidParameter = "InvalidParameterException"
	ExInternalError    = "InternalErrorException"
	ExTooManyRequests  = "TooManyRequestsException"
	ExLimitExceeded    = "LimitExceededException"
)

// Exception names for the user-management operations.
const (
	ExUserNotFound         = "UserNotFoundException"
	ExUsernameExists       = "UsernameExistsException"
	ExAliasExists          = "AliasExistsException"
	ExInvalidPassword      = "InvalidPasswordException"
	ExNotAuthorized        = "NotAuthorizedException"
	ExUnsupportedUserState = "UnsupportedUserStateException"
)

// Exception names for groups, sign-up and sign-in.
const (
	ExGroupExists           = "GroupExistsException"
	ExCodeMismatch          = "CodeMismatchException"
	ExExpiredCode           = "ExpiredCodeException"
	ExUserNotConfirmed      = "UserNotConfirmedException"
	ExPasswordResetRequired = "PasswordResetRequiredException"
	ExUnsupportedOperation  = "UnsupportedOperationException"
	ExUnsupportedTokenType  = "UnsupportedTokenTypeException"
	ExUnauthorized          = "UnauthorizedException"
)
