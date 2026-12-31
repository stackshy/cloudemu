package iam

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const wildcardProject = "-"

// resolveAccountRequest resolves the account a request names, by email or
// uniqueId, and its owning project. Collection calls, undelete (the account is
// gone) and generateAccessToken (its own 403 rules) pass through unchanged.
func (h *Handler) resolveAccountRequest(w http.ResponseWriter, r *http.Request, rt *route) *http.Request {
	if rt.name == "" || rt.verb == undeleteVerb || rt.verb == generateTokenVerb {
		return r
	}

	if s, ok := h.iam.(iamdriver.GCPExtras); ok {
		if email, found := s.UserByUniqueID(rt.name); found {
			rt.name = email
		}
	}

	return h.resolveAccountProject(w, r, rt)
}

// resolveAccountProject pins rt.project to the project that owns the account.
// The "-" wildcard resolves to the real project (a wildcard lookup of a missing
// account is a 403, as in real IAM); a named project that does not own the
// account is a 404. It returns the request carrying the resolved project, or
// nil after writing the error.
func (h *Handler) resolveAccountProject(w http.ResponseWriter, r *http.Request, rt *route) *http.Request {
	user, err := h.iam.GetUser(r.Context(), "projects/"+rt.project+"/serviceAccounts/"+rt.name)
	if cerrors.ReasonOf(err) == iamdriver.ReasonForeignAccount {
		writeCErr(w, err)
		return nil
	}

	if err != nil {
		if rt.project == wildcardProject {
			gcprest.WriteCErr(w, cerrors.New(cerrors.PermissionDenied,
				"Permission 'iam.serviceAccounts.get' denied on resource (or it may not exist)."))

			return nil
		}

		return r
	}

	if user.Path == "" {
		return r
	}

	if rt.project == wildcardProject {
		rt.project = user.Path
	}

	return r.WithContext(scope.WithProject(r.Context(), rt.project))
}
