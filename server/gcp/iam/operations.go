package iam

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	"github.com/stackshy/cloudemu/v2/server/gcp/oauth"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

const (
	maxBodyBytes = 1 << 20

	saUniqueIDDigits = 21 // real GCP service-account uniqueIds are 21-digit numerics
	keyValidityYears = 10 // user-managed key default validity window
	decimalBase      = 10 // base for the uniqueId digit-range math

	saEtagBytes     = 9
	saRevTag        = "cloudemu.rev"
	tagDisplayName  = "displayName"
	tagDescription  = "description"
	minAccountIDLen = 6
	maxAccountIDLen = 30

	defaultPageSize = 100
	maxPageSize     = 1000
)

// --- ServiceAccounts ---

func (h *Handler) createServiceAccount(w http.ResponseWriter, r *http.Request, project string) {
	var in createServiceAccountRequest
	if !decodeJSONBody(w, r, &in) {
		return
	}

	if msg := validateAccountID(in.AccountID); msg != "" {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", msg)
		return
	}

	email := buildSAEmail(in.AccountID, project)

	// updateServiceAccount deletes and re-creates the account; a create in that
	// gap would drop the keys of a live account.
	h.replaceMu.Lock()
	defer h.replaceMu.Unlock()

	// Nobody signs in as the new account until the old credentials are gone. An
	// account that exists stays usable: CreateUser refuses it below.
	closed := false
	if _, err := h.iam.GetUser(r.Context(), email); err != nil {
		closed = h.closeSignIn(email)
	}

	// Persist as a driver User. The SA email is the natural primary key.
	if _, err := h.iam.CreateUser(r.Context(), iamdriver.UserConfig{
		Name: email,
		Path: project,
		Tags: map[string]string{
			tagDisplayName: in.ServiceAccount.DisplayName,
			tagDescription: in.ServiceAccount.Description,
		},
	}); err != nil {
		// Only undo our own close: an account an earlier create could not clean
		// up stays closed.
		if closed {
			h.openSignIn(email)
		}

		writeCErr(w, err)

		return
	}

	if err := h.dropLeftoverKeys(r.Context(), email); err != nil {
		// Never leave an account that a deleted account's keys can sign in to.
		// If the delete fails too, the account stays closed to sign-in.
		derr := h.iam.DeleteUser(context.WithoutCancel(r.Context()), email)
		if derr == nil || cerrors.IsNotFound(derr) {
			h.openSignIn(email)
		}

		writeCErr(w, err)

		return
	}

	if h.tokens != nil {
		h.tokens.Revoke(email)
	}

	h.openSignIn(email)

	sa := in.ServiceAccount
	sa.Etag = saEtag(email, 0)

	writeJSON(w, toServiceAccountJSON(project, email, &sa))
}

// dropLeftoverKeys removes the keys a deleted account left under email. The
// driver keeps them so undelete can bring them back, but a newly created account
// is a different account and must not accept them.
func (h *Handler) dropLeftoverKeys(ctx context.Context, email string) error {
	keys, err := h.iam.ListAccessKeys(ctx, email)
	if err != nil {
		return err
	}

	for i := range keys {
		id := keys[i].AccessKeyID

		if err := h.iam.DeleteAccessKey(ctx, email, id); err != nil && !cerrors.IsNotFound(err) {
			return err
		}

		h.mu.Lock()
		delete(h.keyDisabled, id)
		h.mu.Unlock()
	}

	return nil
}

func (h *Handler) getServiceAccount(w http.ResponseWriter, r *http.Request, project, email string) {
	user, err := h.iam.GetUser(r.Context(), email)
	if err != nil {
		writeCErr(w, err)
		return
	}

	sa := saFromUser(user)

	h.mu.RLock()
	sa.Disabled = h.disabled[email]
	h.mu.RUnlock()

	writeJSON(w, toServiceAccountJSON(project, email, &sa))
}

// listServiceAccounts returns SAs at the given project. A literal "-" in the
// project segment is the GCP-wide wildcard meaning "every project the caller
// can see". We treat it as match-all because there's no concept of caller
// identity in the emulator.
func (h *Handler) listServiceAccounts(w http.ResponseWriter, r *http.Request, project string) {
	users, err := h.iam.ListUsers(r.Context())
	if err != nil {
		writeCErr(w, err)
		return
	}

	wildcard := project == "-"
	matched := make([]serviceAccount, 0, len(users))

	h.mu.RLock()
	for i := range users {
		u := &users[i]
		if !wildcard && u.Path != project {
			continue
		}

		// When responding to a wildcard query, render each SA against its
		// own real project; the URL "-" never appears in the returned name.
		responseProject := project
		if wildcard {
			responseProject = u.Path
		}

		sa := saFromUser(u)
		sa.Disabled = h.disabled[u.Name] // reflect the disabled bit in list, like Get
		matched = append(matched, toServiceAccountJSON(responseProject, u.Name, &sa))
	}
	h.mu.RUnlock()

	// ListUsers returns map order (random), so sort by the stable resource name
	// before applying the offset page token. Otherwise page boundaries shift
	// between requests and callers see duplicated or skipped accounts.
	sort.Slice(matched, func(i, j int) bool { return matched[i].Name < matched[j].Name })

	page, next := paginate(matched, pageSizeParam(r), decodePageToken(pageTokenParam(r)))

	writeJSON(w, listServiceAccountsResponse{Accounts: page, NextPageToken: next})
}

func (h *Handler) deleteServiceAccount(w http.ResponseWriter, r *http.Request, email string) {
	h.replaceMu.Lock()
	defer h.replaceMu.Unlock()

	// Capture a tombstone before the hard delete so a subsequent undelete can
	// restore the account (real GCP soft-deletes for ~30 days).
	user, gerr := h.iam.GetUser(r.Context(), email)

	if err := h.iam.DeleteUser(r.Context(), email); err != nil {
		writeCErr(w, err)
		return
	}

	if gerr == nil {
		sa := saFromUser(user)

		h.mu.Lock()
		h.deletedSA[email] = &deletedSA{
			project:     user.Path,
			displayName: sa.DisplayName,
			description: sa.Description,
			disabled:    h.disabled[email],
			deletedAt:   h.now(),
		}
		h.pruneLocked()

		h.replaced[email]++
		delete(h.disabled, email)
		delete(h.saPolicy, email)
		delete(h.policyVersion, email)
		h.mu.Unlock()
	}

	// GCP returns an empty body with 200 on successful SA delete.
	writeJSON(w, struct{}{})
}

// updateServiceAccount handles PATCH .../serviceAccounts/{email}. The GCP
// SDK wraps the payload as {"serviceAccount": {...}, "updateMask": "..."}.
// Decoding into a bare serviceAccount silently loses every field, so we
// must decode the wrapper. Only the fields named in updateMask change
// (displayName, description); an empty mask or "*" replaces both, and an
// unknown path is a 400.
//
// When the URL uses the wildcard project segment "projects/-/...", project
// arrives as "-". We look up the existing SA first and reuse its stored
// project for the re-create so the SA doesn't move to a synthetic "-"
// project bucket that would later disappear from listServiceAccounts.
//
// The Delete+Create dance is non-atomic. A concurrent reader between the
// two driver calls observes NotFound. The driver lacks an Update entry
// point so this is the simplest workaround.
func (h *Handler) updateServiceAccount(w http.ResponseWriter, r *http.Request, project, email string) {
	var in patchServiceAccountRequest
	if !decodeJSONBody(w, r, &in) {
		return
	}

	mask, merr := parseUpdateMask(in.UpdateMask, "displayName", "description")
	if merr != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", merr.Error())
		return
	}

	// Taken after the body is read, so a slow client does not block the others.
	h.replaceMu.Lock()
	defer h.replaceMu.Unlock()

	existing, err := h.iam.GetUser(r.Context(), email)
	if err != nil {
		writeCErr(w, err)
		return
	}

	storedProject := project
	if storedProject == "-" {
		storedProject = existing.Path
	}

	merged := saFromUser(existing)
	if mask.has("displayName") {
		merged.DisplayName = in.ServiceAccount.DisplayName
	}

	if mask.has("description") {
		merged.Description = in.ServiceAccount.Description
	}

	rev := saRev(existing) + 1

	if err := h.iam.DeleteUser(r.Context(), email); err != nil {
		writeCErr(w, err)
		return
	}

	if _, err := h.iam.CreateUser(r.Context(), iamdriver.UserConfig{
		Name: email,
		Path: storedProject,
		Tags: map[string]string{
			tagDisplayName: merged.DisplayName,
			tagDescription: merged.Description,
			saRevTag:       strconv.Itoa(rev),
		},
	}); err != nil {
		writeCErr(w, err)
		return
	}

	merged.Etag = saEtag(email, rev)

	h.mu.RLock()
	merged.Disabled = h.disabled[email]
	h.mu.RUnlock()

	writeJSON(w, toServiceAccountJSON(storedProject, email, &merged))
}

// --- Roles ---

func (h *Handler) createRole(w http.ResponseWriter, r *http.Request, project string) {
	var in createRoleRequest
	if !decodeJSONBody(w, r, &in) {
		return
	}

	if in.RoleID == "" {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT",
			"roleId is required")
		return
	}

	if bad := invalidPermission(in.Role.IncludedPermissions); bad != "" {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "Permission "+bad+" is not valid.")
		return
	}

	props := roleProps{
		Title:               in.Role.Title,
		Description:         in.Role.Description,
		IncludedPermissions: in.Role.IncludedPermissions,
		Stage:               in.Role.Stage,
	}

	propsJSON, err := json.Marshal(props)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL",
			"could not encode role props: "+err.Error())
		return
	}

	if _, err := h.iam.CreateRole(r.Context(), iamdriver.RoleConfig{
		Name:                in.RoleID,
		Path:                project,
		AssumeRolePolicyDoc: string(propsJSON),
	}); err != nil {
		writeCErr(w, err)
		return
	}

	writeJSON(w, toRoleJSON(project, in.RoleID, &props))
}

func (h *Handler) getRole(w http.ResponseWriter, r *http.Request, project, roleID string) {
	dr, err := h.iam.GetRole(r.Context(), roleID)
	if err != nil {
		writeCErr(w, err)
		return
	}

	props, perr := decodeRoleProps(dr.AssumeRolePolicyDoc)
	if perr != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL",
			"could not decode stored role props: "+perr.Error())
		return
	}

	writeJSON(w, toRoleJSON(project, roleID, &props))
}

func (h *Handler) listRoles(w http.ResponseWriter, r *http.Request, project string) {
	q := r.URL.Query()
	full := strings.EqualFold(q.Get("view"), viewFull)

	matched, err := h.customRolesInScope(r, project, full)
	if err != nil {
		writeCErr(w, err)
		return
	}

	if q.Get("showDeleted") == "true" {
		matched = append(matched, h.deletedRolesOf(project, full)...)
	}

	// ListRoles returns map order (random), so sort by the stable role name
	// before applying the offset page token to keep page boundaries consistent
	// across requests (no duplicated or skipped roles).
	sort.Slice(matched, func(i, j int) bool { return matched[i].Name < matched[j].Name })

	page, next := paginate(matched, pageSizeFor(r, defaultRolesListPage), decodePageToken(pageTokenParam(r)))

	writeJSON(w, listRolesResponse{Roles: page, NextPageToken: next})
}

// customRolesInScope lists the live custom roles of a project or organization
// scope. includedPermissions is only set when full is true (view=FULL).
func (h *Handler) customRolesInScope(r *http.Request, scope string, full bool) ([]role, error) {
	roles, err := h.iam.ListRoles(projectctx.WithProject(r.Context(), scope))
	if err != nil {
		return nil, err
	}

	matched := make([]role, 0, len(roles))

	for i := range roles {
		dr := &roles[i]

		// If the stored doc is malformed (e.g. a portable test stashed a
		// non-JSON value via the shared driver), emit the role with just
		// its name rather than silently dropping it from the list. The
		// underlying entry exists and the caller should see something.
		props, _ := decodeRoleProps(dr.AssumeRolePolicyDoc)
		out := toRoleJSON(scope, dr.Name, &props)

		if !full {
			out.IncludedPermissions = nil
		}

		matched = append(matched, out)
	}

	return matched, nil
}

// customRolesOf is customRolesInScope for callers that cannot fail the request
// over a driver error (the grantable-roles query).
func (h *Handler) customRolesOf(r *http.Request, scope string, full bool) []role {
	out, err := h.customRolesInScope(r, scope, full)
	if err != nil {
		return nil
	}

	return out
}

// deletedRolesOf lists the soft-deleted custom roles of scope, flagged deleted.
func (h *Handler) deletedRolesOf(scope string, full bool) []role {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.pruneLocked()

	var out []role

	for key, tomb := range h.deletedRole {
		if tomb.project != scope {
			continue
		}

		_, id, _ := strings.Cut(key, "/")
		r := toRoleJSON(scope, id, &tomb.props)
		r.Deleted = true

		if !full {
			r.IncludedPermissions = nil
		}

		out = append(out, r)
	}

	return out
}

func (h *Handler) deleteRole(w http.ResponseWriter, r *http.Request, project, roleID string) {
	dr, err := h.iam.GetRole(r.Context(), roleID)
	if err != nil {
		writeCErr(w, err)
		return
	}

	props, perr := decodeRoleProps(dr.AssumeRolePolicyDoc)
	if perr != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL",
			"could not decode stored role props: "+perr.Error())
		return
	}

	if err := h.iam.DeleteRole(r.Context(), roleID); err != nil {
		writeCErr(w, err)
		return
	}

	// Tombstone the role so it can be undeleted (real GCP soft-deletes custom
	// roles for 7 days).
	h.mu.Lock()
	h.deletedRole[projectctx.Key(project, roleID)] = &deletedRole{project: project, props: props, deletedAt: h.now()}
	h.pruneLocked()
	h.mu.Unlock()

	// GCP marks the role as deleted in the echoed body.
	out := toRoleJSON(project, roleID, &props)
	out.Deleted = true
	writeJSON(w, out)
}

// undeleteRole restores a soft-deleted custom role from its tombstone.
func (h *Handler) undeleteRole(w http.ResponseWriter, r *http.Request, project, roleID string) {
	h.mu.Lock()
	h.pruneLocked()
	tomb := h.deletedRole[projectctx.Key(project, roleID)]
	h.mu.Unlock()

	if tomb == nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND",
			"role "+roleID+" was not found or is not recoverable")

		return
	}

	propsJSON, err := json.Marshal(tomb.props)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL",
			"could not encode role props: "+err.Error())
		return
	}

	if _, err := h.iam.CreateRole(r.Context(), iamdriver.RoleConfig{
		Name:                roleID,
		Path:                tomb.project,
		AssumeRolePolicyDoc: string(propsJSON),
	}); err != nil {
		writeCErr(w, err)
		return
	}

	h.mu.Lock()
	delete(h.deletedRole, projectctx.Key(project, roleID))
	h.mu.Unlock()

	writeJSON(w, toRoleJSON(project, roleID, &tomb.props))
}

// updateRole handles PATCH .../roles/{roleId}. Unlike SA Patch the role
// payload is the bare resource body, with updateMask passed as a ?updateMask=
// query parameter. Only the masked fields (title, description,
// includedPermissions, stage) change; an empty mask or "*" replaces all four,
// and an unknown path is a 400. A non-empty body etag must match the stored
// one or the call fails 409 ABORTED. A soft-deleted role cannot be patched.
//
// The Delete+Create dance is non-atomic. A concurrent reader between the
// two driver calls observes NotFound. The driver lacks an Update entry
// point so this is the simplest workaround.
func (h *Handler) updateRole(w http.ResponseWriter, r *http.Request, project, roleID string) {
	var in role
	if !decodeJSONBody(w, r, &in) {
		return
	}

	mask, merr := parseUpdateMask(r.URL.Query().Get("updateMask"),
		"title", "description", "includedPermissions", "stage")
	if merr != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", merr.Error())
		return
	}

	h.replaceMu.Lock()
	defer h.replaceMu.Unlock()

	if h.roleTombstoned(project, roleID) {
		writeError(w, http.StatusBadRequest, "FAILED_PRECONDITION",
			"role "+roleID+" is deleted and cannot be updated; undelete it first")
		return
	}

	props, ok := h.loadRoleProps(w, r, roleID)
	if !ok {
		return
	}

	if staleRoleEtag(in.Etag, project, roleID, &props) {
		writeError(w, http.StatusConflict, "ABORTED",
			"the role was modified since it was read; re-read it and retry with the new etag")
		return
	}

	if bad := applyRoleMask(&props, &in, mask); bad != "" {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "Permission "+bad+" is not valid.")
		return
	}

	props.Rev++

	if !h.storeRoleProps(w, r, project, roleID, &props) {
		return
	}

	writeJSON(w, toRoleJSON(project, roleID, &props))
}

// storeRoleProps replaces the stored role with props, writing the error
// response and returning false when it cannot.
func (h *Handler) storeRoleProps(w http.ResponseWriter, r *http.Request, project, roleID string, props *roleProps) bool {
	propsJSON, err := json.Marshal(props)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL",
			"could not encode role props: "+err.Error())
		return false
	}

	if err := h.iam.DeleteRole(r.Context(), roleID); err != nil {
		writeCErr(w, err)
		return false
	}

	if _, err := h.iam.CreateRole(r.Context(), iamdriver.RoleConfig{
		Name:                roleID,
		Path:                project,
		AssumeRolePolicyDoc: string(propsJSON),
	}); err != nil {
		writeCErr(w, err)
		return false
	}

	return true
}

// loadRoleProps reads and decodes a stored role, writing the error response
// and returning false when it cannot.
func (h *Handler) loadRoleProps(w http.ResponseWriter, r *http.Request, roleID string) (roleProps, bool) {
	dr, err := h.iam.GetRole(r.Context(), roleID)
	if err != nil {
		writeCErr(w, err)
		return roleProps{}, false
	}

	props, perr := decodeRoleProps(dr.AssumeRolePolicyDoc)
	if perr != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL",
			"could not decode stored role props: "+perr.Error())
		return roleProps{}, false
	}

	return props, true
}

// staleRoleEtag reports whether a request etag is set and no longer matches.
func staleRoleEtag(etag, project, roleID string, props *roleProps) bool {
	return etag != "" && etag != roleEtag(project, roleID, props)
}

// roleTombstoned reports whether the custom role is soft-deleted.
func (h *Handler) roleTombstoned(project, roleID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.pruneLocked()

	_, ok := h.deletedRole[projectctx.Key(project, roleID)]

	return ok
}

// applyRoleMask copies the masked fields of in onto props. It returns the
// first invalid permission and leaves props untouched when one is found.
func applyRoleMask(props *roleProps, in *role, mask maskSet) string {
	if mask.has("includedPermissions") {
		if bad := invalidPermission(in.IncludedPermissions); bad != "" {
			return bad
		}

		props.IncludedPermissions = in.IncludedPermissions
	}

	if mask.has("title") {
		props.Title = in.Title
	}

	if mask.has("description") {
		props.Description = in.Description
	}

	if mask.has("stage") {
		props.Stage = in.Stage
	}

	return ""
}

// --- Service Account Keys ---

func (h *Handler) createKey(w http.ResponseWriter, r *http.Request, project, email string) {
	// SDK sometimes sends an empty body, sometimes a body with key algorithm
	// hints we don't honor. Accept either.
	_ = drainBody(r)

	k, privPEM, err := h.mintKey(r.Context(), email, keyTypeUserManaged)
	if err != nil {
		writeCErr(w, err)
		return
	}

	// privateKeyData is the base64 credentials file, returned once at create.
	// A freshly created key is never disabled.
	keyFile := buildKeyFileData(project, email, k.AccessKeyID, privPEM, oauth.TokenURI(r))
	writeJSON(w, toKeyJSON(project, email, k, keyFile, false))
}

func (h *Handler) getKey(w http.ResponseWriter, r *http.Request, project, email, keyID string) {
	keys, err := h.iam.ListAccessKeys(r.Context(), email)
	if err != nil {
		writeCErr(w, err)
		return
	}

	k := keyByID(keys, keyID)
	if k == nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND",
			"service account key "+keyID+" not found")

		return
	}

	// Empty private-key body on GET: GCP only returns the private material once
	// at create time.
	writeJSON(w, toKeyJSON(project, email, k, "", h.isKeyDisabled(keyID)))
}

func (h *Handler) listKeys(w http.ResponseWriter, r *http.Request, project, email string) {
	types := r.URL.Query()["keyTypes"]
	for _, t := range types {
		if t != keyTypeUserManaged && t != keyTypeSystemManaged {
			writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "Invalid value for keyTypes: "+t)
			return
		}
	}

	keys, err := h.iam.ListAccessKeys(r.Context(), email)
	if err != nil {
		writeCErr(w, err)
		return
	}

	out := listKeysResponse{Keys: make([]serviceAccountKey, 0, len(keys))}

	for i := range keys {
		if len(types) > 0 && !slices.Contains(types, keyTypeOf(keys[i].SecretAccessKey)) {
			continue
		}

		out.Keys = append(out.Keys, toKeyJSON(project, email, &keys[i], "", h.isKeyDisabled(keys[i].AccessKeyID)))
	}

	writeJSON(w, out)
}

func (h *Handler) deleteKey(w http.ResponseWriter, r *http.Request, email, keyID string) {
	keys, err := h.iam.ListAccessKeys(r.Context(), email)
	if err != nil {
		writeCErr(w, err)
		return
	}

	if k := keyByID(keys, keyID); k != nil && keyTypeOf(k.SecretAccessKey) == keyTypeSystemManaged {
		writeSystemKeyImmutable(w)
		return
	}

	if err := h.iam.DeleteAccessKey(r.Context(), email, keyID); err != nil {
		writeCErr(w, err)
		return
	}

	h.mu.Lock()
	delete(h.keyDisabled, keyID)
	h.mu.Unlock()

	writeJSON(w, struct{}{})
}

// writeSystemKeyImmutable refuses a user change to a Google-managed key.
func writeSystemKeyImmutable(w http.ResponseWriter) {
	writeError(w, http.StatusBadRequest, "FAILED_PRECONDITION",
		"Google-managed service account keys cannot be deleted, disabled or enabled.")
}

// isKeyDisabled reports whether keyID currently carries the disabled bit set
// via keys.disable (and not since cleared by keys.enable).
func (h *Handler) isKeyDisabled(keyID string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()

	return h.keyDisabled[keyID]
}

// --- helpers ---

// buildSAEmail constructs a GCP-shaped service account email. Real GCP
// derives the domain from the project ID; we follow the same convention so
// returned values look like the real thing.
func buildSAEmail(accountID, project string) string {
	return accountID + "@" + project + ".iam.gserviceaccount.com"
}

// saFromUser reconstructs the wire-shape ServiceAccount from a driver User.
// DisplayName + Description come back via the tags we stashed at create.
func saFromUser(u *iamdriver.UserInfo) serviceAccount {
	out := serviceAccount{Etag: saEtag(u.Name, saRev(u))}

	if u.Tags != nil {
		out.DisplayName = u.Tags[tagDisplayName]
		out.Description = u.Tags[tagDescription]
	}

	return out
}

// toServiceAccountJSON fills the wire envelope with derived fields the
// driver doesn't carry. The "name" field is always the resource path; email
// is the same as the URL segment.
func toServiceAccountJSON(project, email string, sa *serviceAccount) serviceAccount {
	out := *sa
	out.Name = "projects/" + project + "/serviceAccounts/" + email
	out.ProjectID = project
	out.Email = email

	if out.UniqueID == "" {
		out.UniqueID = saUniqueID(email)
	}

	// In real GCP the OAuth2 client id equals the numeric unique id, and every
	// SA carries a (deprecated but populated) etag.
	out.OAuth2ClientID = out.UniqueID

	if out.Etag == "" {
		out.Etag = saEtag(email, 0)
	}

	return out
}

// saUniqueID derives a stable 21-digit numeric unique id from the SA email,
// matching the shape of a real GCP service-account uniqueId (and oauth2ClientId).
func saUniqueID(email string) string {
	sum := sha256.Sum256([]byte("uid:" + email))
	n := new(big.Int).SetBytes(sum[:])

	base := big.NewInt(decimalBase)
	// 21-digit numbers span [10^20, 10^21); map the hash into that half-open range.
	lo := new(big.Int).Exp(base, big.NewInt(saUniqueIDDigits-1), nil)
	hi := new(big.Int).Exp(base, big.NewInt(saUniqueIDDigits), nil)
	span := new(big.Int).Sub(hi, lo)

	n.Mod(n, span)
	n.Add(n, lo)

	return n.String()
}

// saEtag returns the etag of a service account at revision rev. It changes on
// every update, like the (deprecated but populated) etag of a real account.
func saEtag(email string, rev int) string {
	sum := sha256.Sum256([]byte("sa:" + email + ":" + strconv.Itoa(rev)))

	return base64.StdEncoding.EncodeToString(sum[:saEtagBytes])
}

// saRev reads the update revision stored in the account's tags.
func saRev(u *iamdriver.UserInfo) int {
	n, err := strconv.Atoi(u.Tags[saRevTag])
	if err != nil || n < 0 {
		return 0
	}

	return n
}

// accountIDPattern is the RFC1035 label form a service account id must match.
var accountIDPattern = regexp.MustCompile(`^[a-z]([-a-z0-9]*[a-z0-9])$`)

// validateAccountID returns the 400 message for a bad accountId, or "".
func validateAccountID(id string) string {
	if id == "" {
		return "accountId is required"
	}

	if len(id) < minAccountIDLen || len(id) > maxAccountIDLen || !accountIDPattern.MatchString(id) {
		return "Invalid service account ID '" + id + "'. Service account IDs must be 6-30 characters long and match " +
			"the regular expression [a-z]([-a-z0-9]*[a-z0-9]) to comply with RFC1035."
	}

	return ""
}

// roleEtag returns the etag of a custom role. It is derived from the role's
// content so it changes on every real update, which lets Patch detect a stale
// read-modify-write.
func roleEtag(project, roleID string, props *roleProps) string {
	body, _ := json.Marshal(props)
	sum := sha256.Sum256(append([]byte("role:"+project+"/"+roleID+":"), body...))

	return base64.StdEncoding.EncodeToString(sum[:9])
}

// toRoleJSON builds the wire envelope for a custom role. The "name" field
// is the canonical resource path.
func toRoleJSON(project, roleID string, props *roleProps) role {
	return role{
		Name:                roleParent(project) + "/roles/" + roleID,
		Title:               props.Title,
		Description:         props.Description,
		IncludedPermissions: props.IncludedPermissions,
		Stage:               props.Stage,
		Etag:                roleEtag(project, roleID, props),
	}
}

// toKeyJSON builds the wire envelope for a service-account key. private is
// only populated on create (GCP returns the private key material exactly
// once); GET / LIST pass an empty string. k.CreatedAt (RFC3339) drives the
// validity window; a zero value means "now". disabled reflects the handler's
// local keys.disable/enable tracking, since the driver has no such field.
func toKeyJSON(project, email string, k *iamdriver.AccessKeyInfo, private string, disabled bool) serviceAccountKey {
	validAfter := k.CreatedAt
	if validAfter == "" {
		validAfter = time.Now().UTC().Format(time.RFC3339)
	}

	validBefore := validAfter
	if t, err := time.Parse(time.RFC3339, validAfter); err == nil {
		validBefore = t.AddDate(keyValidityYears, 0, 0).UTC().Format(time.RFC3339)
	}

	out := serviceAccountKey{
		Name: "projects/" + project + "/serviceAccounts/" + email +
			"/keys/" + k.AccessKeyID,
		PrivateKeyType:  "TYPE_GOOGLE_CREDENTIALS_FILE",
		KeyAlgorithm:    "KEY_ALG_RSA_2048",
		PrivateKeyData:  private,
		ValidAfterTime:  validAfter,
		ValidBeforeTime: validBefore,
		KeyOrigin:       "GOOGLE_PROVIDED",
		KeyType:         keyTypeOf(k.SecretAccessKey),
		Disabled:        disabled,
	}

	if disabled {
		out.DisableReason = keyDisableReasonUserInitiated
	}

	return out
}

// buildKeyFileData returns the base64-encoded service-account credentials file
// (JSON) that real GCP hands back exactly once, at key-create time. The private
// key is the real RSA key the emulator minted, and token_uri points back at the
// emulator's own token endpoint so Google client libraries authenticate against it.
func buildKeyFileData(project, email, keyID, privateKeyPEM, tokenURI string) string {
	keyFile := map[string]string{
		"type":                        "service_account",
		"project_id":                  project,
		"private_key_id":              keyID,
		"private_key":                 privateKeyPEM,
		"client_email":                email,
		"client_id":                   saUniqueID(email),
		"auth_uri":                    "https://accounts.google.com/o/oauth2/auth",
		"token_uri":                   tokenURI,
		"auth_provider_x509_cert_url": "https://www.googleapis.com/oauth2/v1/certs",
		"client_x509_cert_url":        "https://www.googleapis.com/robot/v1/metadata/x509/" + url.PathEscape(email),
	}

	raw, err := json.Marshal(keyFile)
	if err != nil {
		return ""
	}

	return base64.StdEncoding.EncodeToString(raw)
}

func decodeRoleProps(doc string) (roleProps, error) {
	if doc == "" {
		return roleProps{}, nil
	}

	var props roleProps
	if err := json.Unmarshal([]byte(doc), &props); err != nil {
		return roleProps{}, err
	}

	return props, nil
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	defer func() { _ = r.Body.Close() }()

	raw, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT",
			"could not read request body: "+err.Error())
		return false
	}

	if len(raw) == 0 {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT",
			"empty request body")
		return false
	}

	if err := json.Unmarshal(raw, v); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT",
			"could not parse JSON body: "+err.Error())
		return false
	}

	return true
}

// drainBody reads and discards the body so the connection isn't left in
// a half-read state. Used by endpoints that don't need request data.
func drainBody(r *http.Request) error {
	r.Body = http.MaxBytesReader(nil, r.Body, maxBodyBytes)
	defer func() { _ = r.Body.Close() }()

	_, err := io.Copy(io.Discard, r.Body)

	return err
}

// --- pagination ---

// paginate returns the slice window starting at offset (capped to pageSize)
// and the opaque nextPageToken for the following window, or "" when exhausted.
func paginate[T any](items []T, pageSize, offset int) (page []T, nextToken string) {
	if offset < 0 || offset >= len(items) {
		return []T{}, ""
	}

	end := offset + pageSize
	if end >= len(items) {
		return items[offset:], ""
	}

	return items[offset:end], encodePageToken(end)
}

// pageSizeParam reads ?pageSize, clamping to a sane default/max.
func pageSizeParam(r *http.Request) int { return pageSizeFor(r, defaultPageSize) }

// pageSizeFor is pageSizeParam with a caller-chosen default.
func pageSizeFor(r *http.Request, def int) int {
	n, err := strconv.Atoi(r.URL.Query().Get("pageSize"))
	if err != nil || n <= 0 {
		return def
	}

	if n > maxPageSize {
		return maxPageSize
	}

	return n
}

func pageTokenParam(r *http.Request) string {
	return r.URL.Query().Get("pageToken")
}

// encodePageToken/decodePageToken carry a slice offset as an opaque base64 token.
func encodePageToken(offset int) string {
	return base64.StdEncoding.EncodeToString([]byte(strconv.Itoa(offset)))
}

func decodePageToken(tok string) int {
	if tok == "" {
		return 0
	}

	b, err := base64.StdEncoding.DecodeString(tok)
	if err != nil {
		return 0
	}

	n, err := strconv.Atoi(string(b))
	if err != nil || n < 0 {
		return 0
	}

	return n
}

// writeCErr maps canonical cloudemu errors to GCP JSON error envelopes.
func writeCErr(w http.ResponseWriter, err error) {
	msg := cerrors.Message(err)

	switch {
	case cerrors.IsNotFound(err):
		writeError(w, http.StatusNotFound, "NOT_FOUND", msg)
	case cerrors.IsAlreadyExists(err):
		writeError(w, http.StatusConflict, "ALREADY_EXISTS", msg)
	case cerrors.IsInvalidArgument(err):
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", msg)
	default:
		writeError(w, http.StatusInternalServerError, "INTERNAL", msg)
	}
}
