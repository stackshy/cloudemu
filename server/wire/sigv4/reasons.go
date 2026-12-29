package sigv4

import cerrors "github.com/stackshy/cloudemu/v2/errors"

// The reasons of a refused AWS request. Every AWS codec maps them to the code
// its protocol documents, such as InvalidSignatureException in JSON.
// https://docs.aws.amazon.com/IAM/latest/APIReference/CommonErrors.html
const (
	ReasonMissingToken     = "MissingAuthenticationToken"
	ReasonUnknownKey       = "InvalidClientTokenId"
	ReasonBadSignature     = "SignatureDoesNotMatch"
	ReasonIncomplete       = "IncompleteSignature"
	ReasonExpiredToken     = "ExpiredToken"
	ReasonRequestExpired   = "RequestExpired"
	ReasonTimeSkewed       = "RequestTimeTooSkewed"
	ReasonBodyHashMismatch = "XAmzContentSHA256Mismatch"
	ReasonBadQueryParams   = "AuthorizationQueryParametersError"
	// ReasonInvalidRegion is a credential scoped to a region AWS does not have.
	ReasonInvalidRegion = "InvalidRegion"
	// ReasonAccessDenied is an IAM denial: the caller is known and no policy
	// allows the action. It tells the denial apart from the exception a service
	// itself uses for PermissionDenied.
	ReasonAccessDenied = "AccessDenied"
)

// ErrMissingToken is the refusal of a request that carries no signature.
func ErrMissingToken() error {
	return cerrors.NewReason(cerrors.Unauthenticated, ReasonMissingToken, "Request is missing Authentication Token")
}

func errBadSignature() error {
	return cerrors.NewReason(cerrors.Unauthenticated, ReasonBadSignature,
		"The request signature we calculated does not match the signature you provided.")
}

// ErrUnknownKey is the refusal of an access key id or session token the server
// does not know.
func ErrUnknownKey() error {
	return cerrors.NewReason(cerrors.Unauthenticated, ReasonUnknownKey, "The security token included in the request is invalid.")
}

// ErrInvalidRegion is the refusal of a credential scoped to a region AWS does
// not have.
func ErrInvalidRegion() error {
	return cerrors.NewReason(cerrors.Unauthenticated, ReasonInvalidRegion, "Credential should be scoped to a valid region.")
}

// ErrExpiredToken is the refusal of a session token past its expiration.
func ErrExpiredToken() error {
	return cerrors.NewReason(cerrors.Unauthenticated, ReasonExpiredToken, "The security token included in the request is expired.")
}
