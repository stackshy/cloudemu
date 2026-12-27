package iam

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rolecatalog "github.com/stackshy/cloudemu/v2/providers/gcp/iam/catalog"
	"github.com/stackshy/cloudemu/v2/server/wire/gcpiam"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
	resourceiamdriver "github.com/stackshy/cloudemu/v2/services/resourceiam/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	jsonKeyID   = "keyId"
	disableVerb = "disable"
	enableVerb  = "enable"

	generateTokenVerb = "generateAccessToken"

	stageDisabled = "DISABLED"

	// maxTokenLifetime is the longest lifetime generateAccessToken grants.
	maxTokenLifetime = time.Hour

	// keyDisableReasonUserInitiated mirrors the real GCP enum value stamped on
	// a key disabled via the disable() method (as opposed to automatic
	// rotation-driven disablement, which cloudemu does not model).
	keyDisableReasonUserInitiated = "SERVICE_ACCOUNT_KEY_DISABLE_REASON_USER_INITIATED"
)

// routeSAVerb dispatches the one-off ":method" service-account calls. All are
// POSTs on a specific SA.
func (h *Handler) routeSAVerb(w http.ResponseWriter, r *http.Request, rt *route) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "methodNotAllowed",
			"method "+rt.verb+" requires POST")

		return
	}

	// undelete acts on a tombstone, not a live account, so it must not go
	// through the existence check below (the SA is gone from the driver).
	if rt.verb == undeleteVerb {
		h.undeleteServiceAccount(w, r, rt.project, rt.name)

		return
	}

	// generateAccessToken answers a missing account with 403, not 404.
	if rt.verb == generateTokenVerb {
		h.generateAccessToken(w, r, rt.name)

		return
	}

	// Confirm the SA exists (all remaining verbs act on an existing account).
	user, err := h.iam.GetUser(r.Context(), rt.name)
	if err != nil {
		writeCErr(w, err)

		return
	}

	h.dispatchSAVerb(w, r, rt, policyName(user))
}

// dispatchSAVerb routes the ":method" calls that act on an existing SA.
func (h *Handler) dispatchSAVerb(w http.ResponseWriter, r *http.Request, rt *route, resource string) {
	switch rt.verb {
	case gcpiam.VerbGet, gcpiam.VerbSet:
		gcpiam.Serve(w, r, rt.verb, resource, h.policies)
	case gcpiam.VerbTest:
		h.testSAIamPermissions(w, r, resource)
	case "signBlob":
		h.signBlob(w, r, rt.name)
	case "signJwt":
		h.signJwt(w, r, rt.name)
	case enableVerb:
		h.setDisabled(w, r, rt.name, false)
	case disableVerb:
		h.setDisabled(w, r, rt.name, true)
	default:
		writeError(w, http.StatusNotFound, "notFound", "unknown method: "+rt.verb)
	}
}

// policyName keys the resource policy of a service account by its uniqueId, so
// an undeleted account gets its policy back and a recreated one starts empty.
func policyName(user *iamdriver.UserInfo) string {
	return "projects/" + user.Path + "/serviceAccounts/" + user.ID
}

// testSAIamPermissions returns the subset of the requested permissions the
// caller holds. The emulator has no request-principal identity, so it grants
// exactly the permissions of the roles bound in the SA resource policy. With no
// matching policy every requested permission is held.
func (h *Handler) testSAIamPermissions(w http.ResponseWriter, r *http.Request, resource string) {
	var body struct {
		Permissions []string `json:"permissions"`
	}

	if !decodeJSON(w, r, &body) {
		return
	}

	held, err := h.heldPermissions(r, resource)
	if err != nil {
		writeCErr(w, err)

		return
	}

	out := struct {
		Permissions []string `json:"permissions,omitempty"`
	}{Permissions: make([]string, 0, len(body.Permissions))}

	for _, p := range body.Permissions {
		if held == nil || held[p] {
			out.Permissions = append(out.Permissions, p)
		}
	}

	if len(out.Permissions) == 0 {
		out.Permissions = nil
	}

	writeJSON(w, &out)
}

// heldPermissions returns the set of permissions granted on the resource. A nil
// map means "grant everything requested" (no binding has been set, so the
// resource owner implicitly holds all permissions).
func (h *Handler) heldPermissions(r *http.Request, resource string) (map[string]bool, error) {
	var (
		pol resourceiamdriver.Policy
		err error
	)

	if h.policies != nil {
		pol, err = h.policies.GetIamPolicy(r.Context(), resource)
	}

	if err != nil || len(pol.Bindings) == 0 {
		return nil, err
	}

	held := make(map[string]bool)

	for i := range pol.Bindings {
		for _, p := range h.rolePermissions(r, pol.Bindings[i].Role) {
			held[p] = true
		}
	}

	return held, nil
}

// rolePermissions returns what a bound role grants. A deleted or DISABLED
// custom role grants nothing.
func (h *Handler) rolePermissions(r *http.Request, roleName string) []string {
	// Predefined roles are "roles/{id}" and resolve through the catalog.
	if strings.HasPrefix(roleName, rolecatalog.Prefix) {
		return rolecatalog.Held(roleName)
	}

	// A custom role resolves in the project or organization its name carries.
	ctx := r.Context()
	if parent := roleScopeOf(roleName); parent != "" {
		ctx = scope.WithProject(ctx, parent)
	}

	dr, err := h.iam.GetRole(ctx, roleName[strings.LastIndex(roleName, "/")+1:])
	if err != nil {
		return nil
	}

	props, perr := decodeRoleProps(dr.AssumeRolePolicyDoc)
	if perr != nil || props.Stage == stageDisabled {
		return nil
	}

	return props.IncludedPermissions
}

// undeleteServiceAccount restores a recently deleted SA. The name segment may
// be its uniqueId or its email.
func (h *Handler) undeleteServiceAccount(w http.ResponseWriter, r *http.Request, project, name string) {
	s, ok := h.store(w)
	if !ok {
		return
	}

	user, err := s.UndeleteUser(r.Context(), name)
	if err != nil {
		writeCErr(w, err)
		return
	}

	if project == wildcardProject {
		project = user.Path
	}

	sa := saFromUser(user)
	sa.Disabled = s.UserDisabled(user.Name)

	writeJSON(w, map[string]any{"restoredAccount": toServiceAccountJSON(project, user.Name, &sa)})
}

// generateAccessToken mints a real emulator access token for the service
// account, like iamcredentials.googleapis.com: scope is required, lifetime
// defaults to and may not exceed 3600s, a missing account is a 403 and a
// disabled one a 400.
func (h *Handler) generateAccessToken(w http.ResponseWriter, r *http.Request, email string) {
	var body struct {
		Scope    []string `json:"scope"`
		Lifetime string   `json:"lifetime"`
	}

	if !decodeJSON(w, r, &body) {
		return
	}

	lifetime, ok := parseTokenLifetime(body.Lifetime)
	if !ok {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT",
			"Invalid lifetime: the maximum is 3600s, with the default 3600s.")

		return
	}

	if len(body.Scope) == 0 {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "Request contains an invalid argument.")
		return
	}

	before, err := h.iam.GetUser(r.Context(), email)
	if err != nil {
		writeTokenDenied(w)
		return
	}

	if h.isDisabled(email) {
		writeError(w, http.StatusBadRequest, "FAILED_PRECONDITION", "Service account "+email+" is disabled.")
		return
	}

	if h.tokens == nil {
		writeError(w, http.StatusNotImplemented, "UNIMPLEMENTED", "access token issuing is not configured")
		return
	}

	token, err := h.tokens.IssueAccessToken(r.Context(), email, lifetime)
	if err != nil {
		writeCErr(w, err)
		return
	}

	// If the account was deleted, or deleted and created again, while the token
	// was issued, the token belongs to the old account: revoke it, as the
	// replacing create would have.
	if after, lookupErr := h.iam.GetUser(r.Context(), email); lookupErr != nil || after.ID != before.ID {
		h.tokens.RevokeAccountTokens(r.Context(), email)
	}

	writeJSON(w, map[string]string{
		"accessToken": token.Token,
		"expireTime":  token.Expires.Format(time.RFC3339),
	})
}

// writeTokenDenied writes generateAccessToken's answer for a missing account.
func writeTokenDenied(w http.ResponseWriter) {
	gcprest.WriteCErr(w, cerrors.New(cerrors.PermissionDenied,
		"Permission 'iam.serviceAccounts.getAccessToken' denied on resource (or it may not exist)."))
}

// parseTokenLifetime reads a generateAccessToken lifetime ("1800s"), defaulting
// to and capped at an hour. ok is false for an unparsable or too-long value.
func parseTokenLifetime(raw string) (time.Duration, bool) {
	if raw == "" {
		return maxTokenLifetime, true
	}

	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 || d > maxTokenLifetime {
		return 0, false
	}

	return d, true
}

func (h *Handler) setDisabled(w http.ResponseWriter, r *http.Request, email string, disabled bool) {
	s, ok := h.store(w)
	if !ok {
		return
	}

	if err := s.SetUserDisabled(r.Context(), email, disabled); err != nil {
		writeCErr(w, err)
		return
	}

	writeJSON(w, map[string]any{})
}

// routeKeyVerb dispatches the one-off ":method" service-account-key calls
// (disable, enable). Both are POSTs on a specific key, mirroring
// projects.serviceAccounts.keys.disable/enable in the real API.
func (h *Handler) routeKeyVerb(w http.ResponseWriter, r *http.Request, rt *route) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "methodNotAllowed",
			"method "+rt.verb+" requires POST")

		return
	}

	switch rt.verb {
	case disableVerb:
		h.setKeyDisabled(w, r, rt.name, rt.subName, true)
	case enableVerb:
		h.setKeyDisabled(w, r, rt.name, rt.subName, false)
	default:
		writeError(w, http.StatusNotFound, "notFound", "unknown method: "+rt.verb)
	}
}

// setKeyDisabled toggles the disabled bit of a SA key, matching
// projects.serviceAccounts.keys.disable/enable, which return an empty body.
func (h *Handler) setKeyDisabled(w http.ResponseWriter, r *http.Request, email, keyID string, disabled bool) {
	s, ok := h.store(w)
	if !ok {
		return
	}

	if !h.mutableKey(w, r, email, keyID) {
		return
	}

	if err := s.SetAccessKeyDisabled(r.Context(), email, keyID, disabled); err != nil {
		writeCErr(w, err)
		return
	}

	writeJSON(w, map[string]any{})
}

// decodeJSON decodes a JSON request body, writing a 400 on failure.
func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "invalidArgument", "invalid JSON: "+err.Error())
		return false
	}

	return true
}
