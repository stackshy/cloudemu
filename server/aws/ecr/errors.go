package ecr

import (
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/server/wire/distribution"
)

// Exceptions that answer more than one error.
const (
	excLimitExceeded = "LimitExceededException"
)

const codeServiceUnavailable = "ServiceUnavailable"

// codeServer as a reason answers a feature the provider does not have.
const codeServer = "ServerException"

// errorTable holds the ECR API answers: every caller fault is a 400.
// https://docs.aws.amazon.com/AmazonECR/latest/APIReference/CommonErrors.html
func errorTable() wire.Table[awsjson.Entry] {
	return wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.NotFound:           {Status: http.StatusBadRequest, Type: excRepositoryNotFound},
		cerrors.AlreadyExists:      {Status: http.StatusBadRequest, Type: "RepositoryAlreadyExistsException"},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Type: "InvalidParameterException"},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: "RepositoryNotEmptyException"},
		cerrors.PermissionDenied:   {Status: http.StatusBadRequest, Type: "AccessDeniedException"},
		cerrors.Throttled:          {Status: http.StatusBadRequest, Type: "ThrottlingException"},
		cerrors.Internal:           {Status: http.StatusInternalServerError, Type: codeServer},
		cerrors.Unimplemented:      {Status: http.StatusBadRequest, Type: "UnknownOperationException"},
		cerrors.ResourceExhausted:  {Status: http.StatusBadRequest, Type: excLimitExceeded},
		cerrors.Unavailable:        {Status: http.StatusServiceUnavailable, Type: codeServiceUnavailable},
		cerrors.Unauthenticated:    {Status: http.StatusBadRequest, Type: "UnrecognizedClientException"},
		cerrors.Aborted:            {Status: http.StatusBadRequest, Type: "ConflictException"},
	}, Reasons: awsjson.Reasons(map[int][]string{
		http.StatusBadRequest: {
			"EmptyUploadException",
			"ImageTagAlreadyExistsException",
			"LayerAlreadyExistsException",
			"LayerInaccessibleException",
			"LifecyclePolicyNotFoundException",
			"LifecyclePolicyPreviewInProgressException",
			"LifecyclePolicyPreviewNotFoundException",
			excLimitExceeded,
			"PullThroughCacheRuleAlreadyExistsException",
			"PullThroughCacheRuleNotFoundException",
			"RegistryPolicyNotFoundException",
			"RepositoryPolicyNotFoundException",
			"ScanNotFoundException",
			"TemplateAlreadyExistsException",
			"TemplateNotFoundException",
			excDigestMismatch,
			excImageAlreadyExists,
			excImageNotFound,
			excInvalidLayer,
			excInvalidLayerPart,
			excLayersNotFound,
			excRepositoryNotFound,
			excUploadNotFound,
			codeServer,
		},
	})}
}

// writeErr writes err as the ECR API answers it. A provider error may name an
// exception its code does not tell, such as ScanNotFoundException.
func writeErr(w http.ResponseWriter, err error) {
	awsjson.WriteCErr(w, errorTable(), wire.WithReason(err, exceptionOf(err)))
}

// exceptionOf is the ECR exception name the provider tagged err with, or "".
func exceptionOf(err error) string {
	var ex interface{ ECRException() string }
	if errors.As(err, &ex) {
		return ex.ECRException()
	}

	return ""
}

// registryErrors holds the registry v2 answers to the exceptions the provider
// tags its errors with, and the codes ECR answers differently.
func registryErrors() wire.Table[distribution.Entry] {
	return distribution.Errors().With(wire.Table[distribution.Entry]{
		Codes: map[cerrors.Code]distribution.Entry{
			cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Code: distribution.CodeTagInvalid},
		},
		Reasons: map[string]distribution.Entry{
			excRepositoryNotFound: {Status: http.StatusNotFound, Code: distribution.CodeNameUnknown},
			excImageNotFound:      {Status: http.StatusNotFound, Code: distribution.CodeManifestUnknown},
			excLayersNotFound:     {Status: http.StatusNotFound, Code: distribution.CodeBlobUnknown},
			excUploadNotFound:     {Status: http.StatusNotFound, Code: distribution.CodeBlobUploadUnknown},
			excInvalidLayer:       {Status: http.StatusBadRequest, Code: distribution.CodeDigestInvalid},
			excDigestMismatch:     {Status: http.StatusBadRequest, Code: distribution.CodeDigestInvalid},
			excInvalidLayerPart:   {Status: http.StatusRequestedRangeNotSatisfiable, Code: distribution.CodeBlobUploadInvalid},
		},
	}).With(wire.Table[distribution.Entry]{Reasons: distribution.Reasons(map[int][]string{
		http.StatusBadRequest: {
			distribution.CodeBlobUploadInvalid, distribution.CodeDigestInvalid, distribution.CodeManifestBlobUnknown,
			distribution.CodePaginationInvalid, distribution.CodeTagInvalid, distribution.CodeUnknown,
		},
		// The referrers API answers UNSUPPORTED with a 404: clients then use the tag schema.
		http.StatusNotFound:              {distribution.CodeManifestUnknown, distribution.CodeUnsupported},
		http.StatusRequestEntityTooLarge: {distribution.CodeSizeInvalid},
	})})
}

// writeBackendErr writes a provider error as the registry answers it.
func writeBackendErr(w http.ResponseWriter, err error) {
	distribution.WriteCErr(w, registryErrors(), wire.WithReason(err, exceptionOf(err)))
}

// s3Entry is how S3 answers a request for a layer's presigned URL.
type s3Entry struct {
	status int
	code   string
}

// presignedErrors holds the S3 answers to a layer download.
// https://docs.aws.amazon.com/AmazonS3/latest/API/ErrorResponses.html
func presignedErrors() wire.Table[s3Entry] {
	return wire.Table[s3Entry]{Codes: map[cerrors.Code]s3Entry{
		cerrors.NotFound:         {http.StatusNotFound, "NoSuchKey"},
		cerrors.PermissionDenied: {distribution.Errors().Codes[cerrors.PermissionDenied].Status, "AccessDenied"},
		cerrors.Throttled:        {http.StatusServiceUnavailable, "SlowDown"},
		cerrors.Internal:         {http.StatusInternalServerError, "InternalError"},
		cerrors.Unavailable:      {http.StatusServiceUnavailable, codeServiceUnavailable},
	}}
}

func writePresignedErr(w http.ResponseWriter, err error) {
	e := presignedErrors().Resolve(err)
	writeS3Error(w, e.status, e.code, cerrors.Message(err))
}
