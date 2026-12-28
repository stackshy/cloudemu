package gcprest

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
)

// DeniedConsumer is the detail of the 403 of a call whose project cannot be
// used. Codec.WriteError answers it with the ErrorInfo that names both.
type DeniedConsumer struct {
	Project string
	Service string // the API, such as "run"
}

// MissingProject is a project a request names that does not exist or is pending
// deletion.
type MissingProject struct {
	// ID and Number name the project. Number is the ID when it does not exist.
	ID, Number string
	// Deleted is set while the project is pending deletion.
	Deleted bool
	// Service is the API of the request, such as "run".
	Service string
	// Path is the URL path of the request.
	Path string
}

// projectWords is how an API with words of its own answers a missing project.
type projectWords struct {
	code cerrors.Code
	// message is the text. "{project}" in it stands for the project id.
	message string
	// hidesDeleted is set when a project pending deletion gets the same answer.
	hidesDeleted bool
}

// RefuseProject returns the refusal of p for WriteError to write. An API without
// words of its own answers 403 PERMISSION_DENIED with an ErrorInfo that names
// it, which does not tell a missing project from one the caller may not see.
// https://cloud.google.com/iam/docs/permission-error-messages
func (c Codec) RefuseProject(p *MissingProject) error {
	msg := "Permission denied on resource project " + p.ID + "."

	switch {
	case p.Deleted && !c.project.hidesDeleted:
		msg = "Project #" + p.Number + " has been deleted."
	case c.project.message != "":
		return cerrors.New(c.project.code, strings.ReplaceAll(c.project.message, "{project}", p.ID))
	}

	return cerrors.New(cerrors.PermissionDenied, msg).WithDetails(DeniedConsumer{Project: p.ID, Service: p.Service})
}

// ProjectsAPI is the OnePlatform codec of Resource Manager, which answers for a
// missing project itself in the calls Answers reports for their URL path.
type ProjectsAPI struct {
	Codec
	Answers func(path string) bool
}

// RefuseProject returns the refusal of p, or nil for a call the handler answers.
func (c ProjectsAPI) RefuseProject(p *MissingProject) error {
	if c.Answers(p.Path) {
		return nil
	}

	if p.Deleted {
		return c.Codec.RefuseProject(p)
	}

	return cerrors.New(cerrors.PermissionDenied, "The caller does not have permission")
}

// writeProjectDenied writes the answer of a denied project.
// https://github.com/googleapis/googleapis/blob/master/google/api/error_reason.proto
func writeProjectDenied(w http.ResponseWriter, c DeniedConsumer, msg string) {
	e := Entry{HTTP: http.StatusForbidden, Status: codePermissionDenied, Reason: reasonForbidden}
	if _, ok := w.(legacyWriter); ok {
		writeLegacyEntry(w, e, msg)
		return
	}

	wire.NoteError(w, e.Status, msg)
	WriteJSON(w, e.HTTP, errorEnvelope{
		Error: errorBody{
			Code:    e.HTTP,
			Message: msg,
			Status:  e.Status,
			Errors:  []errorDetail{{Message: msg, Domain: domainGlobal, Reason: e.Reason}},
			Details: []any{map[string]any{
				"@type":  "type.googleapis.com/google.rpc.ErrorInfo",
				"reason": "CONSUMER_INVALID",
				"domain": "googleapis.com",
				"metadata": map[string]string{
					"consumer": "projects/" + c.Project,
					"service":  c.Service + ".googleapis.com",
				},
			}},
		},
	})
}
