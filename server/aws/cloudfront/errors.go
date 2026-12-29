package cloudfront

import (
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsrestxml"
	cfdriver "github.com/stackshy/cloudemu/v2/services/cloudfront/driver"
)

// codeIllegalUpdate is the XML code of an update the API does not allow.
const codeIllegalUpdate = "IllegalUpdate"

const codeMethodNotAllowed = "MethodNotAllowed"

// errTable maps each driver sentinel error to its CloudFront XML code and HTTP
// status, in match order.
//
//nolint:gochecknoglobals // static lookup table
var errTable = []struct {
	err    error
	status int
	code   string
}{
	{cfdriver.ErrNoSuchDistribution, http.StatusNotFound, "NoSuchDistribution"},
	{cfdriver.ErrNoSuchInvalidation, http.StatusNotFound, "NoSuchInvalidation"},
	{cfdriver.ErrDistributionAlreadyExists, http.StatusConflict, "DistributionAlreadyExists"},
	{cfdriver.ErrInvalidIfMatchVersion, http.StatusBadRequest, "InvalidIfMatchVersion"},
	{cfdriver.ErrPreconditionFailed, http.StatusPreconditionFailed, "PreconditionFailed"},
	{cfdriver.ErrDistributionNotDisabled, http.StatusConflict, "DistributionNotDisabled"},
	{cfdriver.ErrCallerReferenceImmutable, http.StatusBadRequest, codeIllegalUpdate},
	{cfdriver.ErrIllegalUpdate, http.StatusBadRequest, codeIllegalUpdate},
	{cfdriver.ErrIllegalDelete, http.StatusBadRequest, "IllegalDelete"},
	{cfdriver.ErrInconsistentQuantities, http.StatusBadRequest, "InconsistentQuantities"},
	{cfdriver.ErrNoSuchOriginAccessControl, http.StatusNotFound, "NoSuchOriginAccessControl"},
	{cfdriver.ErrOriginAccessControlAlreadyExists, http.StatusConflict, "OriginAccessControlAlreadyExists"},
	{cfdriver.ErrOriginAccessControlInUse, http.StatusConflict, "OriginAccessControlInUse"},
	{cfdriver.ErrInvalidOriginAccessControl, http.StatusBadRequest, "InvalidOriginAccessControl"},
	{cfdriver.ErrNoSuchCachePolicy, http.StatusNotFound, "NoSuchCachePolicy"},
	{cfdriver.ErrCachePolicyAlreadyExists, http.StatusConflict, "CachePolicyAlreadyExists"},
	{cfdriver.ErrCachePolicyInUse, http.StatusConflict, "CachePolicyInUse"},
	{cfdriver.ErrNoSuchOriginRequestPolicy, http.StatusNotFound, "NoSuchOriginRequestPolicy"},
	{cfdriver.ErrOriginRequestPolicyAlreadyExists, http.StatusConflict, "OriginRequestPolicyAlreadyExists"},
	{cfdriver.ErrOriginRequestPolicyInUse, http.StatusConflict, "OriginRequestPolicyInUse"},
	{cfdriver.ErrNoSuchResponseHeadersPolicy, http.StatusNotFound, "NoSuchResponseHeadersPolicy"},
	{cfdriver.ErrResponseHeadersPolicyAlreadyExists, http.StatusConflict, "ResponseHeadersPolicyAlreadyExists"},
	{cfdriver.ErrResponseHeadersPolicyInUse, http.StatusConflict, "ResponseHeadersPolicyInUse"},
	{cfdriver.ErrNoSuchOriginAccessIdentity, http.StatusNotFound, "NoSuchCloudFrontOriginAccessIdentity"},
	{cfdriver.ErrOriginAccessIdentityAlreadyExists, http.StatusConflict, "CloudFrontOriginAccessIdentityAlreadyExists"},
	{cfdriver.ErrOriginAccessIdentityInUse, http.StatusConflict, "CloudFrontOriginAccessIdentityInUse"},
	{cfdriver.ErrInvalidOriginAccessIdentity, http.StatusBadRequest, "InvalidOriginAccessIdentity"},
	{cfdriver.ErrNoSuchPublicKey, http.StatusNotFound, "NoSuchPublicKey"},
	{cfdriver.ErrPublicKeyAlreadyExists, http.StatusConflict, "PublicKeyAlreadyExists"},
	{cfdriver.ErrPublicKeyInUse, http.StatusConflict, "PublicKeyInUse"},
	{cfdriver.ErrKeyGroupAlreadyExists, http.StatusConflict, "KeyGroupAlreadyExists"},
	{cfdriver.ErrKeyGroupInUse, http.StatusConflict, "ResourceInUse"},
	{cfdriver.ErrTrustedKeyGroupDoesNotExist, http.StatusNotFound, "TrustedKeyGroupDoesNotExist"},
	{cfdriver.ErrNoSuchOrigin, http.StatusNotFound, "NoSuchOrigin"},
	{cfdriver.ErrCNAMEAlreadyExists, http.StatusConflict, "CNAMEAlreadyExists"},
	{cfdriver.ErrNoSuchFunctionExists, http.StatusNotFound, "NoSuchFunctionExists"},
	{cfdriver.ErrFunctionAlreadyExists, http.StatusConflict, "FunctionAlreadyExists"},
	{cfdriver.ErrFunctionInUse, http.StatusConflict, "FunctionInUse"},
	{cfdriver.ErrFunctionSizeLimitExceeded, http.StatusRequestEntityTooLarge, "FunctionSizeLimitExceeded"},
	{cfdriver.ErrInvalidFunctionAssociation, http.StatusBadRequest, "InvalidFunctionAssociation"},
	{cfdriver.ErrCannotChangeImmutablePublicKeyFields, http.StatusBadRequest, "CannotChangeImmutablePublicKeyFields"},
	{cfdriver.ErrTestFunctionFailed, http.StatusInternalServerError, "TestFunctionFailed"},
	{cfdriver.ErrInvalidArgument, http.StatusBadRequest, "InvalidArgument"},
	{cfdriver.ErrNoSuchResource, http.StatusNotFound, "NoSuchResource"},
	{cfdriver.ErrMalformedXML, http.StatusBadRequest, "MalformedXML"},
}

// errorTable holds the CloudFront answers: the shared codes, the codes of
// errTable and those of a request no driver sees.
func errorTable() wire.Table[awsrestxml.Entry] {
	reasons := map[string]awsrestxml.Entry{codeMethodNotAllowed: {Status: http.StatusMethodNotAllowed, Code: codeMethodNotAllowed}}
	for _, e := range errTable {
		reasons[e.code] = awsrestxml.Entry{Status: e.status, Code: e.code}
	}

	return awsrestxml.ErrorResponseErrors().With(wire.Table[awsrestxml.Entry]{Reasons: reasons})
}

// writeErr writes a driver sentinel with its own code and any other error as
// the shared table answers it.
func writeErr(w http.ResponseWriter, err error) {
	for _, e := range errTable {
		if errors.Is(err, e.err) {
			err = cerrors.NewReason(cerrors.GetCode(err), e.code, err.Error())
			break
		}
	}

	awsrestxml.WriteErrorResponseCErr(w, xmlns, errorTable(), err)
}
