package sigv4

import (
	"encoding/xml"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
)

type presignEntry struct {
	status int
	code   string
}

// presignErrors holds S3's answer to a failed request of a presigned link.
func presignErrors() wire.Table[presignEntry] {
	return wire.Table[presignEntry]{Codes: map[cerrors.Code]presignEntry{
		cerrors.PermissionDenied: {http.StatusForbidden, "AccessDenied"},
		cerrors.NotFound:         {http.StatusNotFound, "NoSuchKey"},
		cerrors.Unimplemented:    {http.StatusNotImplemented, "NotImplemented"},
		cerrors.Internal:         {http.StatusInternalServerError, "InternalError"},
	}}
}

// WritePresignErr writes err as the S3 error document the holder of a
// presigned link gets. The reason of err, when it has one, is the S3 code.
func WritePresignErr(w http.ResponseWriter, err error) {
	entry := presignErrors().Resolve(err)
	if reason := cerrors.ReasonOf(err); reason != "" {
		entry.code = reason
	}

	wire.WriteXML(w, entry.status, struct {
		XMLName xml.Name `xml:"Error"`
		Code    string   `xml:"Code"`
		Message string   `xml:"Message"`
	}{Code: entry.code, Message: cerrors.Message(err)})
}
