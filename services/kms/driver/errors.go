package driver

import (
	stderrors "errors"

	"github.com/stackshy/cloudemu/v2/errors"
)

// KMS exception names that don't map one-to-one onto a canonical cloudemu
// error code. Errors with one of these as the reason reach the client as
// that exact exception, so an SDK caller can errors.As the typed exception.
const (
	ExTag                             = "TagException"
	ExInvalidArn                      = "InvalidArnException"
	ExInvalidMarker                   = "InvalidMarkerException"
	ExCustomKeyStoreNotFound          = "CustomKeyStoreNotFoundException"
	ExCustomKeyStoreNameInUse         = "CustomKeyStoreNameInUseException"
	ExCustomKeyStoreInvalidState      = "CustomKeyStoreInvalidStateException"
	ExCustomKeyStoreHasCMKs           = "CustomKeyStoreHasCMKsException"
	ExCloudHsmClusterInUse            = "CloudHsmClusterInUseException"
	ExXksProxyURIInUse                = "XksProxyUriInUseException"
	ExXksProxyURIEndpointInUse        = "XksProxyUriEndpointInUseException"
	ExXksProxyVpcEndpointServiceInUse = "XksProxyVpcEndpointServiceInUseException"
	ExXksKeyAlreadyInUse              = "XksKeyAlreadyInUseException"
	ExUnsupportedOperation            = "UnsupportedOperationException"
	ExInvalidImportToken              = "InvalidImportTokenException"
	ExExpiredImportToken              = "ExpiredImportTokenException"
	ExKMSInvalidState                 = "KMSInvalidStateException"
)

// sentinelMessageError is a sentinel error with a request-specific message.
type sentinelMessageError struct {
	err      *errors.Error
	sentinel error
}

func (e *sentinelMessageError) Error() string        { return e.err.Error() }
func (e *sentinelMessageError) Unwrap() error        { return e.err }
func (e *sentinelMessageError) Is(target error) bool { return stderrors.Is(target, e.sentinel) }

// WithMessage returns an error that matches errors.Is(err, sentinel) and keeps
// the sentinel's code, but carries its own message, so the client sees the
// exact reason (for example "<key ARN> is unavailable") under the sentinel's
// exception.
func WithMessage(sentinel *errors.Error, format string, args ...any) error {
	return &sentinelMessageError{err: errors.Newf(sentinel.Code, format, args...), sentinel: sentinel}
}
