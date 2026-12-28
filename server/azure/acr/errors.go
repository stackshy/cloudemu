package acr

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/distribution"
)

const (
	codeTagUnknown = "TAG_UNKNOWN"
	// reasonNotSupported is an operation the registry driver does not have.
	reasonNotSupported = "NotSupported"
)

// registryErrors holds the registry answers that differ from the shared ones.
func registryErrors() wire.Table[distribution.Entry] {
	return distribution.Errors().With(wire.Table[distribution.Entry]{Codes: map[cerrors.Code]distribution.Entry{
		cerrors.InvalidArgument:   {Status: http.StatusBadRequest, Code: "INVALID_REQUEST"},
		cerrors.Internal:          {Status: http.StatusInternalServerError, Code: "INTERNAL"},
		cerrors.ResourceExhausted: {Status: http.StatusTooManyRequests, Code: distribution.CodeTooManyRequests},
		cerrors.Aborted:           {Status: http.StatusConflict, Code: distribution.CodeDenied},
	}, Reasons: map[string]distribution.Entry{
		reasonNotSupported:               {Status: http.StatusNotImplemented, Code: distribution.CodeUnsupported},
		codeTagUnknown:                   {Status: http.StatusNotFound, Code: codeTagUnknown},
		distribution.CodeManifestUnknown: {Status: http.StatusNotFound, Code: distribution.CodeManifestUnknown},
	}})
}

func writeCErr(w http.ResponseWriter, err error) {
	distribution.WriteCErr(w, registryErrors(), err)
}
