package gcs

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

// subresServiceAccount is the /projects/{project}/serviceAccount segment.
const subresServiceAccount = "serviceAccount"

// serviceAccountResource is the storage#serviceAccount resource.
type serviceAccountResource struct {
	Kind         string `json:"kind"`
	EmailAddress string `json:"email_address"`
}

// getServiceAccount serves GET /projects/{project}/serviceAccount.
func (h *Handler) getServiceAccount(w http.ResponseWriter, r *http.Request, project string) {
	if h.serviceAccount == nil {
		writeErr(w, cerrors.New(cerrors.Unimplemented, "service accounts not supported"))
		return
	}

	if r.Method != http.MethodGet {
		writeErr(w, cerrors.NewReason(cerrors.Unimplemented, gcprest.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	email, err := h.serviceAccount.ServiceAccountEmailGCS(r.Context(), project)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, serviceAccountResource{Kind: "storage#serviceAccount", EmailAddress: email})
}
