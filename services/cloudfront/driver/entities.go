package driver

import (
	"errors"
	"time"
)

// Entity kinds served by the generic entity API.
const (
	EntityOriginAccessIdentity = "origin-access-identity"
	EntityPublicKey            = "public-key"
	EntityKeyGroup             = "key-group"
)

// Kinds of distribution reference ListDistributionIDsByRef understands.
const (
	RefCachePolicy           = "cache-policy"
	RefOriginRequestPolicy   = "origin-request-policy"
	RefResponseHeadersPolicy = "response-headers-policy"
	RefKeyGroup              = "key-group"
)

// Sentinel errors of origin access identities, public keys and key groups.
var (
	ErrNoSuchOriginAccessIdentity           = errors.New("the specified origin access identity does not exist")
	ErrOriginAccessIdentityAlreadyExists    = errors.New("an origin access identity with the same caller reference already exists")
	ErrOriginAccessIdentityInUse            = errors.New("the origin access identity is associated with one or more distributions")
	ErrInvalidOriginAccessIdentity          = errors.New("the origin access identity is not valid")
	ErrNoSuchPublicKey                      = errors.New("the specified public key does not exist")
	ErrPublicKeyAlreadyExists               = errors.New("a public key with the same name or caller reference already exists")
	ErrPublicKeyInUse                       = errors.New("the public key is referenced by one or more key groups")
	ErrKeyGroupAlreadyExists                = errors.New("a key group with the same name already exists")
	ErrKeyGroupInUse                        = errors.New("the key group is referenced by one or more distributions")
	ErrTrustedKeyGroupDoesNotExist          = errors.New("the key group referenced by the distribution does not exist")
	ErrNoSuchOrigin                         = errors.New("the target origin does not exist in the distribution")
	ErrCNAMEAlreadyExists                   = errors.New("a CNAME you provided is already associated with a different resource")
	ErrNoSuchFunctionExists                 = errors.New("the specified function does not exist")
	ErrFunctionAlreadyExists                = errors.New("a function with the same name already exists")
	ErrFunctionInUse                        = errors.New("the function is associated with one or more distributions")
	ErrFunctionSizeLimitExceeded            = errors.New("the function code is too large")
	ErrInvalidFunctionAssociation           = errors.New("the function association is not valid")
	ErrCannotChangeImmutablePublicKeyFields = errors.New("the public key encoded key and caller reference cannot be changed")
	ErrTestFunctionFailed                   = errors.New("the function was not run: the emulator has no JavaScript engine to execute it")
)

// Entity is an origin access identity, public key or key group. Only the
// fields of its kind are set.
type Entity struct {
	Kind string
	ID   string
	ETag string
	// Name is the public key or key group name.
	Name    string
	Comment string
	// CallerReference identifies an origin access identity or public key.
	CallerReference string
	// S3CanonicalUserID is the canonical user id of an origin access identity.
	S3CanonicalUserID string
	// EncodedKey is the PEM encoded RSA public key of a public key.
	EncodedKey string
	// Members are the public key ids of a key group.
	Members          []string
	CreatedTime      time.Time
	LastModifiedTime time.Time
	Seq              int64
}

// EntityInput is the writable part of an Entity.
type EntityInput struct {
	Name            string
	Comment         string
	CallerReference string
	EncodedKey      string
	Members         []string
}

// Function stages.
const (
	StageDevelopment = "DEVELOPMENT"
	StageLive        = "LIVE"
)

// Function runtimes.
const (
	RuntimeJS1 = "cloudfront-js-1.0"
	RuntimeJS2 = "cloudfront-js-2.0"
)

// Function statuses.
const (
	FunctionUnpublished  = "UNPUBLISHED"
	FunctionUnassociated = "UNASSOCIATED"
	FunctionAssociated   = "ASSOCIATED"
)

// FunctionInput is the writable part of a CloudFront Function.
type FunctionInput struct {
	Name    string
	Comment string
	Runtime string
	// KeyValueStoreARNs are the key value stores the function is associated with.
	KeyValueStoreARNs []string
	Code              []byte
}

// Function is one stage (DEVELOPMENT or LIVE) of a CloudFront Function.
type Function struct {
	Name              string
	ARN               string
	Stage             string
	Status            string
	Comment           string
	Runtime           string
	KeyValueStoreARNs []string
	Code              []byte
	ETag              string
	CreatedTime       time.Time
	LastModifiedTime  time.Time
}
