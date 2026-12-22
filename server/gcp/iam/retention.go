package iam

import (
	"net/http"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	rolecatalog "github.com/stackshy/cloudemu/v2/providers/gcp/iam/catalog"
)

const (
	wildcardProject = "-"

	// saRetention is how long a deleted service account stays undeletable.
	saRetention = 30 * 24 * time.Hour
	// roleRetention is how long a deleted custom role stays undeletable.
	roleRetention = 7 * 24 * time.Hour
)

// now is the handler clock's current time.
func (h *Handler) now() time.Time { return h.clock.Now() }

// pruneLocked drops tombstones past their retention window, which keeps the
// tombstone maps bounded. The caller must hold h.mu for writing.
func (h *Handler) pruneLocked() {
	now := h.now()

	for k, t := range h.deletedSA {
		if now.Sub(t.deletedAt) >= saRetention {
			delete(h.deletedSA, k)
		}
	}

	for k, t := range h.deletedRole {
		if now.Sub(t.deletedAt) >= roleRetention {
			delete(h.deletedRole, k)
		}
	}
}

// invalidPermission returns the first permission no custom role may include,
// or "" when all are valid.
func invalidPermission(perms []string) string {
	for _, p := range perms {
		if !rolecatalog.Valid(p) {
			return p
		}
	}

	return ""
}

// resolveAccountRequest resolves the owning project of the account a request
// names. Collection calls, undelete (the account is gone) and
// generateAccessToken (its own 403 rules) pass through unchanged.
func (h *Handler) resolveAccountRequest(w http.ResponseWriter, r *http.Request, rt *route) *http.Request {
	if rt.name == "" || rt.verb == undeleteVerb || rt.verb == generateTokenVerb {
		return r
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
