package ecr

import "github.com/stackshy/cloudemu/v2/errors"

// ECR exception names surfaced on the wire. Several ECR operations return the
// canonical NotFound code for distinct real-AWS exceptions (a missing
// repository, a missing image, a missing scan, a missing repository policy), so
// the provider names the precise exception as the reason of the error the server should
// surface rather than letting the generic code-based mapping collapse them all
// to RepositoryNotFoundException.
const (
	excRepositoryNotFound       = "RepositoryNotFoundException"
	excImageNotFound            = "ImageNotFoundException"
	excScanNotFound             = "ScanNotFoundException"
	excRepositoryPolicyNotFound = "RepositoryPolicyNotFoundException"
	excLifecyclePolicyNotFound  = "LifecyclePolicyNotFoundException"
	excImageAlreadyExists       = "ImageAlreadyExistsException"
	excRegistryPolicyNotFound   = "RegistryPolicyNotFoundException"
	excPullThroughRuleNotFound  = "PullThroughCacheRuleNotFoundException"
	excPullThroughRuleExists    = "PullThroughCacheRuleAlreadyExistsException"
	excImageDigestDoesNotMatch  = "ImageDigestDoesNotMatchException"
	excLayersNotFound           = "LayersNotFoundException"
	excLayerInaccessible        = "LayerInaccessibleException"
	excUploadNotFound           = "UploadNotFoundException"
	excInvalidLayer             = "InvalidLayerException"
	excInvalidLayerPart         = "InvalidLayerPartException"
)

// apiErrf builds a NotFound error with a formatted message. Every ECR
// exception that needs a precise name here (repository, image, scan, or
// repository-policy not found) is a NotFound-category error, so the canonical
// code is fixed; the exception argument carries the AWS distinction.
func apiErrf(exception, format string, args ...any) error {
	return errors.NewReasonf(errors.NotFound, exception, format, args...)
}

// apiErrExistsf builds an AlreadyExists error with a formatted message, for
// ECR exceptions (ImageAlreadyExistsException) that the generic code-based
// mapping would otherwise collapse to RepositoryAlreadyExistsException.
func apiErrExistsf(exception, format string, args ...any) error {
	return errors.NewReasonf(errors.AlreadyExists, exception, format, args...)
}

// apiErrInvalidf builds an InvalidArgument error for ECR exceptions that the
// generic mapping would turn into InvalidParameterException.
func apiErrInvalidf(exception, format string, args ...any) error {
	return errors.NewReasonf(errors.InvalidArgument, exception, format, args...)
}
