package iam

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	"github.com/stackshy/cloudemu/v2/server/wire/gcpiam"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

const (
	wildcardProject = "-"

	accountPermissions = "iam.serviceAccounts."
	keyPermissions     = "iam.serviceAccountKeys."
)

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
// account is a 403 that names the permission of the method); a named project that does not own the
// account is a 404. It returns the request carrying the resolved project, or
// nil after writing the error.
func (h *Handler) resolveAccountProject(w http.ResponseWriter, r *http.Request, rt *route) *http.Request {
	user, err := h.iam.GetUser(r.Context(), rt.name)
	if err != nil {
		if rt.project == wildcardProject {
			writeError(w, http.StatusForbidden, "PERMISSION_DENIED",
				"Permission '"+accountPermission(r.Method, rt)+"' denied on resource (or it may not exist).")

			return nil
		}

		return r
	}

	if user.Path == "" {
		return r
	}

	switch {
	case rt.project == wildcardProject:
		rt.project = user.Path
	case rt.project != user.Path:
		writeError(w, http.StatusNotFound, "NOT_FOUND", "Unknown service account")
		return nil
	}

	return r.WithContext(projectctx.WithProject(r.Context(), rt.project))
}

// accountPermission returns the IAM permission that the method called on the
// account or key of rt requires.
// https://cloud.google.com/iam/docs/reference/rest/v1/projects.serviceAccounts
func accountPermission(httpMethod string, rt *route) string {
	if rt.subKind == keysSeg {
		return keyPermissions + keyAction(httpMethod, rt)
	}

	switch rt.verb {
	case disableVerb, enableVerb, signBlobVerb, signJwtVerb, gcpiam.VerbGet, gcpiam.VerbSet:
		return accountPermissions + rt.verb
	}

	switch httpMethod {
	case http.MethodDelete:
		return accountPermissions + "delete"
	case http.MethodPatch:
		return accountPermissions + "update"
	default:
		return accountPermissions + "get"
	}
}

func keyAction(httpMethod string, rt *route) string {
	switch {
	case rt.verb == disableVerb || rt.verb == enableVerb:
		return rt.verb
	case httpMethod == http.MethodPost:
		return "create"
	case httpMethod == http.MethodDelete:
		return "delete"
	case rt.subName == "":
		return "list"
	default:
		return "get"
	}
}
