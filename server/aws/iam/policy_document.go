package iam

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// checkPolicyDocument has the driver check a document of the request.
func (h *Handler) checkPolicyDocument(r *http.Request, kind iamdriver.PolicyDocumentKind, doc string) error {
	checks, ok := h.iam.(iamdriver.PolicyChecks)
	if !ok {
		return cerrors.New(cerrors.Unimplemented, "policy documents not supported")
	}

	return checks.CheckPolicyDocument(r.Context(), kind, doc)
}
