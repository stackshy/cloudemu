package iam

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	rolecatalog "github.com/stackshy/cloudemu/v2/providers/gcp/iam/catalog"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

const (
	wildcardProject = "-"

	// orgOnlyResMgrPrefix and folderResMgrPrefix are Resource Manager
	// permissions that cannot be included in project-level custom roles.
	orgOnlyResMgrPrefix = "resourcemanager.organizations."
	folderResMgrPrefix  = "resourcemanager.folders."
)

// validatePermissions returns the 400 message for the first permission no custom
// role in scope may include, or "" when all are valid. Project-level custom roles cannot include
// organization- or folder-level Resource Manager permissions.
func validatePermissions(scope string, perms []string) string {
	projectScope := !strings.HasPrefix(scope, orgScopePrefix)

	for _, p := range perms {
		if !rolecatalog.Valid(p) {
			return invalidPermissionMessage(p)
		}

		if projectScope && (strings.HasPrefix(p, orgOnlyResMgrPrefix) || strings.HasPrefix(p, folderResMgrPrefix)) {
			return invalidPermissionMessage(p)
		}
	}

	return ""
}

func invalidPermissionMessage(perm string) string {
	if perm == "" {
		perm = `""`
	}

	return "Permission " + perm + " is not valid."
}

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
	user, err := h.iam.GetUser(r.Context(), rt.name)
	if err != nil {
		if rt.project == wildcardProject {
			writeError(w, http.StatusForbidden, "PERMISSION_DENIED",
				"Permission 'iam.serviceAccounts.get' denied on resource (or it may not exist).")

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
