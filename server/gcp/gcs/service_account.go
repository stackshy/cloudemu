package gcs

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

const subresServiceAccount = "serviceAccount"

type serviceAccountResource struct {
	EmailAddress string `json:"email_address"`
	Kind         string `json:"kind"`
}

// getServiceAccount serves projects.serviceAccount.get.
func (h *Handler) getServiceAccount(w http.ResponseWriter, r *http.Request, project string) {
	if h.agents == nil {
		writeErr(w, cerrors.New(cerrors.Unimplemented, "service accounts not supported"))
		return
	}

	if r.Method != http.MethodGet {
		writeErr(w, cerrors.NewReason(cerrors.Unimplemented, gcprest.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	email, err := h.agents.ServiceAgentEmail(r.Context(), project)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeResource(w, r, serviceAccountResource{EmailAddress: email, Kind: "storage#serviceAccount"})
}
