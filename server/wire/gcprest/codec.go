package gcprest

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
)

// challenge is the WWW-Authenticate header of a 401 from a Google API.
const challenge = `Bearer realm="https://accounts.google.com/"`

// Codec writes the errors of a Google REST API.
type Codec struct {
	legacy      bool
	storageAuth bool
	project     projectWords
}

// The codecs of the Google REST APIs: OnePlatform for the ones with a
// google.rpc status, LegacyAPI for Compute and StorageAPI for Cloud Storage,
// which are older than it (see Legacy). Compute, Cloud Storage and Pub/Sub have
// words of their own for a missing project:
//   - https://cloud.google.com/compute/docs/reference/rest/v1/errors
//   - https://cloud.google.com/storage/docs/json_api/v1/status-codes
//   - https://cloud.google.com/pubsub/docs/reference/error-codes
//
//nolint:gochecknoglobals // immutable codecs
var (
	OnePlatform = Codec{}
	LegacyAPI   = Codec{legacy: true, project: projectWords{
		code: cerrors.NotFound, message: "The resource 'projects/{project}' was not found",
	}}
	StorageAPI = Codec{legacy: true, storageAuth: true, project: projectWords{
		code: cerrors.InvalidArgument, message: "Unknown project id: {project}",
	}}
	PubSubAPI = Codec{project: projectWords{
		code: cerrors.NotFound,
		message: "Requested project not found or user does not have access to it (project={project}). " +
			"Make sure to specify the unique project identifier and not the Google Cloud Console display name.",
		hidesDeleted: true,
	}}
)

// WriteError writes err as the API answers it, with the challenge when the
// caller has to authenticate.
func (c Codec) WriteError(w http.ResponseWriter, _ *http.Request, err error) {
	if cerrors.GetCode(err) == cerrors.Unauthenticated {
		w.Header().Set("WWW-Authenticate", challenge)

		if c.storageAuth {
			writeStorageUnauthenticated(w, err)
			return
		}
	}

	if c.legacy {
		w = Legacy(w)
	}

	if denied, ok := cerrors.DetailOf[DeniedConsumer](err); ok {
		writeProjectDenied(w, denied, cerrors.Message(err))
		return
	}

	WriteCErr(w, err)
}

// WriteNotImplemented answers a method cloudemu does not have.
func (c Codec) WriteNotImplemented(w http.ResponseWriter, r *http.Request) {
	c.WriteError(w, r, wire.NotImplementedError(r))
}
