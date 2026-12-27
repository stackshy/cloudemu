package iam

import (
	"bytes"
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

	saUniqueIDDigits       = 21 // real GCP service-account uniqueIds are 21-digit numerics
	systemKeyValidityYears = 10 // Google-managed key validity window
	// neverExpireTime is the end of validity of a user-managed key: without an
	// expiry policy these keys never expire.
	neverExpireTime = "9999-12-31T23:59:59Z"
	decimalBase     = 10

	saEtagBytes     = 9
	saRevTag        = "cloudemu.rev"
	tagDisplayName  = "displayName"
	tagDescription  = "description"
	minAccountIDLen = 6
	maxAccountIDLen = 30

	privateKeyTypeUnspecified = "TYPE_UNSPECIFIED"
	privateKeyTypePKCS12      = "TYPE_PKCS12_FILE"
	privateKeyTypeJSON        = "TYPE_GOOGLE_CREDENTIALS_FILE"
	keyAlgUnspecified         = "KEY_ALG_UNSPECIFIED"
	keyAlgRSA2048             = "KEY_ALG_RSA_2048"
	keyAlgRSA1024             = "KEY_ALG_RSA_1024"
	stageAlpha                = "ALPHA"
	stageBeta                 = "BETA"
	stageGA                   = "GA"
	stageDeprecated           = "DEPRECATED"
	stageEAP                  = "EAP"

	pageSizeBits = 32 // page_size is a proto int32
	listKeyBytes = 9
	pageTokenSep = ":"
)

// --- ServiceAccounts ---

func (h *Handler) createServiceAccount(w http.ResponseWriter, r *http.Request, project string) {
	if !h.checkParent(w, roleParent(project)) {
		return
	}

	var in createServiceAccountRequest
	if !decodeJSONBody(w, r, &in) {
		return
	}

	if msg := validateAccountID(in.AccountID); msg != "" {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", msg)
		return
	}

	if msg := validateAccountText(in.ServiceAccount.DisplayName, in.ServiceAccount.Description); msg != "" {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", msg)
		return
	}

	email := buildSAEmail(in.AccountID, project)

	// Serialize creation with delete and undelete so only a new identity
	// loses the previous account's email-scoped tokens.
	h.replaceMu.Lock()
	defer h.replaceMu.Unlock()

	// Any lookup error revokes: only an account known to be live keeps its tokens.
	if h.tokens != nil {
		if _, err := h.iam.GetUser(r.Context(), email); err != nil {
			h.tokens.Revoke(email)
		}
	}

	// Persist as a driver User. The SA email is the natural primary key.
	user, err := h.iam.CreateUser(r.Context(), iamdriver.UserConfig{
		Name: email,
		Path: project,
		Tags: map[string]string{
			tagDisplayName: in.ServiceAccount.DisplayName,
			tagDescription: in.ServiceAccount.Description,
		},
	})
	if err != nil {
		writeCErr(w, err, accountName(project, email))

		return
	}

	sa := saFromUser(user)

	writeJSON(w, toServiceAccountJSON(project, email, &sa))
}

func (h *Handler) getServiceAccount(w http.ResponseWriter, r *http.Request, project, email string) {
	user, err := h.iam.GetUser(r.Context(), email)
	if err != nil {
		writeCErr(w, err)
		return
	}

	sa := saFromUser(user)
	sa.Disabled = h.isDisabled(email)

	writeJSON(w, toServiceAccountJSON(project, email, &sa))
}

// listServiceAccounts returns SAs at the given project. A literal "-" in the
// project segment is the GCP-wide wildcard meaning "every project the caller
// can see". We treat it as match-all because there's no concept of caller
// identity in the emulator.
func (h *Handler) listServiceAccounts(w http.ResponseWriter, r *http.Request, project string) {
	window, ok := h.queryPage(w, r, iamdriver.GCPListServiceAccounts, listKey(serviceAccountsSeg, project))
	if !ok {
		return
	}

	users, err := h.iam.ListUsers(r.Context())
	if err != nil {
		writeCErr(w, err)
		return
	}

	wildcard := project == "-"
	matched := make([]serviceAccount, 0, len(users))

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
		sa.Disabled = h.isDisabled(u.Name) // reflect the disabled bit in list, like Get
		matched = append(matched, toServiceAccountJSON(responseProject, u.Name, &sa))
	}

	// ListUsers returns map order (random), so sort by the stable resource name
	// before applying the offset page token. Otherwise page boundaries shift
	// between requests and callers see duplicated or skipped accounts.
	sort.Slice(matched, func(i, j int) bool { return matched[i].Name < matched[j].Name })

	page, next := paginate(matched, window)

	writeJSON(w, listServiceAccountsResponse{Accounts: page, NextPageToken: next})
}

// deleteServiceAccount deletes the account. The driver keeps it recoverable for
// UndeleteServiceAccount.
func (h *Handler) deleteServiceAccount(w http.ResponseWriter, r *http.Request, email string) {
	if !requireEmptyBody(w, r) {
		return
	}

	h.replaceMu.Lock()
	defer h.replaceMu.Unlock()

	if err := h.iam.DeleteUser(r.Context(), email); err != nil {
		writeCErr(w, err)
		return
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

	h.editAccountText(w, r, project, email, func(sa *serviceAccount) {
		if mask.has("displayName") {
			sa.DisplayName = in.ServiceAccount.DisplayName
		}

		if mask.has("description") {
			sa.Description = in.ServiceAccount.Description
		}
	})
}

// putServiceAccount handles PUT .../serviceAccounts/{email}, which Google is
// deprecating in favor of PATCH. The body is a bare ServiceAccount, and only its
// displayName is updated; the other fields are ignored.
// https://cloud.google.com/iam/docs/reference/rest/v1/projects.serviceAccounts/update
func (h *Handler) putServiceAccount(w http.ResponseWriter, r *http.Request, project, email string) {
	var in serviceAccount
	if !decodeJSONBody(w, r, &in) {
		return
	}

	h.editAccountText(w, r, project, email, func(sa *serviceAccount) {
		sa.DisplayName = in.DisplayName
	})
}

// editAccountText stores the displayName and description that edit sets on the
// account, and writes the updated account.
func (h *Handler) editAccountText(w http.ResponseWriter, r *http.Request, project, email string, edit func(*serviceAccount)) {
	// Taken after the body is read, so a slow client does not block the others.
	h.replaceMu.Lock()
	defer h.replaceMu.Unlock()

	existing, err := h.iam.GetUser(r.Context(), email)
	if err != nil {
		writeCErr(w, err)
		return
	}

	s, ok := h.store(w)
	if !ok {
		return
	}

	merged := saFromUser(existing)
	edit(&merged)

	if msg := validateAccountText(merged.DisplayName, merged.Description); msg != "" {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", msg)
		return
	}

	updated, err := s.UpdateUser(r.Context(), email, map[string]string{
		tagDisplayName: merged.DisplayName,
		tagDescription: merged.Description,
		saRevTag:       strconv.Itoa(saRev(existing) + 1),
	})
	if err != nil {
		writeCErr(w, err)
		return
	}

	out := saFromUser(updated)
	out.Disabled = h.isDisabled(email)

	writeJSON(w, toServiceAccountJSON(project, email, &out))
}

// --- Roles ---

func (h *Handler) createRole(w http.ResponseWriter, r *http.Request, project string) {
	if !h.checkParent(w, roleParent(project)) {
		return
	}

	var in createRoleRequest
	if !decodeJSONBody(w, r, &in) {
		return
	}

	if msg := validateRoleID(in.RoleID); msg != "" {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", msg)
		return
	}

	s, ok := h.store(w)
	if !ok {
		return
	}

	if err := s.CheckRolePermissions(roleParent(project), in.Role.IncludedPermissions); err != nil {
		writeCErr(w, err)
		return
	}

	props := roleProps{
		Title:               in.Role.Title,
		Description:         in.Role.Description,
		IncludedPermissions: in.Role.IncludedPermissions,
		Stage:               string(in.Role.Stage),
	}

	if msg := validateRoleProps(&props); msg != "" {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", msg)
		return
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
		writeCErr(w, err, customRoleName(project, in.RoleID))
		return
	}

	writeJSON(w, toRoleJSON(project, in.RoleID, &props))
}

// getRole returns a custom role. A soft-deleted role is still readable, flagged
// deleted, until its id is released.
func (h *Handler) getRole(w http.ResponseWriter, r *http.Request, project, roleID string) {
	dr, err := h.iam.GetRole(r.Context(), roleID)
	deleted := false

	if s, ok := h.iam.(iamdriver.GCPExtras); ok && cerrors.IsNotFound(err) {
		if tomb, found := s.DeletedRole(r.Context(), roleID); found {
			dr, err, deleted = tomb, nil, true
		}
	}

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

	out := toRoleJSON(project, roleID, &props)
	out.Deleted = deleted

	writeJSON(w, out)
}

func (h *Handler) listRoles(w http.ResponseWriter, r *http.Request, project string) {
	q := r.URL.Query()

	full, ok := h.wantsFullView(w, q.Get("view"))
	if !ok {
		return
	}

	showDeleted, ok := queryBool(w, q, showDeletedParam)
	if !ok {
		return
	}

	key := listKey(rolesSeg, project, strconv.FormatBool(full), strconv.FormatBool(showDeleted))

	window, ok := h.queryPage(w, r, iamdriver.GCPListRoles, key)
	if !ok {
		return
	}

	matched, err := h.customRolesInScope(r, project, full)
	if err != nil {
		writeCErr(w, err)
		return
	}

	if showDeleted {
		matched = append(matched, h.deletedRolesOf(r, project, full)...)
	}

	// ListRoles returns map order (random), so sort by the stable role name
	// before applying the offset page token to keep page boundaries consistent
	// across requests (no duplicated or skipped roles).
	sort.Slice(matched, func(i, j int) bool { return matched[i].Name < matched[j].Name })

	page, next := paginate(matched, window)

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
func (h *Handler) deletedRolesOf(r *http.Request, scope string, full bool) []role {
	s, ok := h.iam.(iamdriver.GCPExtras)
	if !ok {
		return nil
	}

	roles := s.DeletedRoles(projectctx.WithProject(r.Context(), scope))
	out := make([]role, 0, len(roles))

	for i := range roles {
		props, _ := decodeRoleProps(roles[i].AssumeRolePolicyDoc)
		item := toRoleJSON(scope, roles[i].Name, &props)
		item.Deleted = true

		if !full {
			item.IncludedPermissions = nil
		}

		out = append(out, item)
	}

	return out
}

func (h *Handler) deleteRole(w http.ResponseWriter, r *http.Request, project, roleID string) {
	if !requireEmptyBody(w, r) {
		return
	}

	h.replaceMu.Lock()
	defer h.replaceMu.Unlock()

	if h.roleTombstoned(r, roleID) {
		writeError(w, http.StatusBadRequest, "FAILED_PRECONDITION", "You can't delete role_id ("+roleID+") as it is already deleted.")
		return
	}

	props, ok := h.loadRoleProps(w, r, roleID)
	if !ok {
		return
	}

	if !requireCurrentRoleEtag(w, r.URL.Query().Get("etag"), project, roleID, &props) {
		return
	}

	if err := h.iam.DeleteRole(r.Context(), roleID); err != nil {
		writeCErr(w, err)
		return
	}

	// GCP marks the role as deleted in the echoed body.
	out := toRoleJSON(project, roleID, &props)
	out.Deleted = true
	writeJSON(w, out)
}

// undeleteRole restores a custom role deleted in the last 7 days.
func (h *Handler) undeleteRole(w http.ResponseWriter, r *http.Request, project, roleID string) {
	var in struct {
		Etag string `json:"etag"`
	}

	if !decodeOptionalJSONBody(w, r, &in) {
		return
	}

	h.replaceMu.Lock()
	defer h.replaceMu.Unlock()

	s, ok := h.store(w)
	if !ok {
		return
	}

	if tomb, found := s.DeletedRole(r.Context(), roleID); found {
		props, _ := decodeRoleProps(tomb.AssumeRolePolicyDoc)
		if !requireCurrentRoleEtag(w, in.Etag, project, roleID, &props) {
			return
		}
	}

	dr, err := s.UndeleteRole(r.Context(), roleID)
	if err != nil {
		writeCErr(w, err)
		return
	}

	props, _ := decodeRoleProps(dr.AssumeRolePolicyDoc)
	writeJSON(w, toRoleJSON(project, roleID, &props))
}

// updateRole handles PATCH .../roles/{roleId}. Unlike SA Patch the role
// payload is the bare resource body, with updateMask passed as a ?updateMask=
// query parameter. Only the masked fields (title, description,
// includedPermissions, stage) change; an empty mask or "*" replaces all four,
// and an unknown path is a 400. A non-empty body etag must match the stored
// one or the call fails 409 ABORTED. A soft-deleted role cannot be patched.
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

	if h.roleTombstoned(r, roleID) {
		writeError(w, http.StatusBadRequest, "FAILED_PRECONDITION",
			"role "+roleID+" is deleted and cannot be updated; undelete it first")
		return
	}

	props, ok := h.loadRoleProps(w, r, roleID)
	if !ok {
		return
	}

	if !requireCurrentRoleEtag(w, in.Etag, project, roleID, &props) {
		return
	}

	s, ok := h.store(w)
	if !ok {
		return
	}

	if mask.has("includedPermissions") {
		if err := s.CheckRolePermissions(roleParent(project), in.IncludedPermissions); err != nil {
			writeCErr(w, err)
			return
		}
	}

	applyRoleMask(&props, &in, mask)

	if msg := validateRoleProps(&props); msg != "" {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", msg)
		return
	}

	props.Rev++

	if !h.storeRoleProps(w, r, roleID, &props) {
		return
	}

	writeJSON(w, toRoleJSON(project, roleID, &props))
}

// storeRoleProps replaces the stored role with props, writing the error
// response and returning false when it cannot.
func (h *Handler) storeRoleProps(w http.ResponseWriter, r *http.Request, roleID string, props *roleProps) bool {
	propsJSON, err := json.Marshal(props)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL",
			"could not encode role props: "+err.Error())
		return false
	}

	store, ok := h.store(w)
	if !ok {
		return false
	}

	if _, err := store.UpdateRole(r.Context(), roleID, string(propsJSON)); err != nil {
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

// requireCurrentRoleEtag checks a request etag, when set, against the role's
// current one. It writes 400 for an etag that is not base64 and 409 for a stale
// one, and returns false for both. Etags are proto bytes fields, so they are
// compared by their decoded bytes, whatever base64 form the client sent.
func requireCurrentRoleEtag(w http.ResponseWriter, etag, project, roleID string, props *roleProps) bool {
	if etag == "" {
		return true
	}

	got, err := decodeProtoBytes(etag)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT",
			"Invalid value for etag: "+strconv.Quote(etag)+" is not base64-encoded.")
		return false
	}

	want, _ := base64.StdEncoding.DecodeString(roleEtag(project, roleID, props))
	if !bytes.Equal(got, want) {
		writeError(w, http.StatusConflict, "ABORTED",
			"the role was modified since it was read; re-read it and retry with the new etag")
		return false
	}

	return true
}

// roleTombstoned reports whether the custom role is soft-deleted.
func (h *Handler) roleTombstoned(r *http.Request, roleID string) bool {
	s, ok := h.iam.(iamdriver.GCPExtras)
	if !ok {
		return false
	}

	_, found := s.DeletedRole(r.Context(), roleID)

	return found
}

// applyRoleMask copies the masked fields of in onto props.
func applyRoleMask(props *roleProps, in *role, mask maskSet) {
	if mask.has("includedPermissions") {
		props.IncludedPermissions = in.IncludedPermissions
	}

	if mask.has("title") {
		props.Title = in.Title
	}

	if mask.has("description") {
		props.Description = in.Description
	}

	if mask.has("stage") {
		props.Stage = string(in.Stage)
	}
}

// --- Service Account Keys ---

// createKeyRequest is the optional POST body of serviceAccounts.keys.create.
type createKeyRequest struct {
	PrivateKeyType privateKeyType `json:"privateKeyType"`
	KeyAlgorithm   keyAlgorithm   `json:"keyAlgorithm"`
}

func (h *Handler) createKey(w http.ResponseWriter, r *http.Request, project, email string) {
	var in createKeyRequest
	if !decodeOptionalJSONBody(w, r, &in) {
		return
	}

	algorithm, ok := requestedKeyAlgorithm(w, &in)
	if !ok {
		return
	}

	k, privPEM, err := h.mintKey(r.Context(), email, algorithm, keyTypeUserManaged)
	if err != nil {
		writeCErr(w, err)
		return
	}

	// privateKeyData is the base64 credentials file, returned once at create.
	keyFile := buildKeyFileData(project, email, h.clientID(r.Context(), email), k.AccessKeyID, privPEM, oauth.TokenURI(r))
	writeJSON(w, h.keyJSON(project, email, k, keyFile))
}

// requestedKeyAlgorithm validates the requested key format and algorithm and
// returns the keyAlgorithm to record. It writes the error and returns false for
// a bad request. KEY_ALG_RSA_1024 is refused because cloudemu only generates
// 2048-bit RSA keys.
func requestedKeyAlgorithm(w http.ResponseWriter, in *createKeyRequest) (string, bool) {
	switch in.PrivateKeyType {
	case "", privateKeyTypeUnspecified, privateKeyTypeJSON:
	case privateKeyTypePKCS12:
		writeError(w, http.StatusNotImplemented, "UNIMPLEMENTED", "cloudemu does not issue PKCS12 key files")
		return "", false
	default:
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "Invalid value for privateKeyType: "+string(in.PrivateKeyType))
		return "", false
	}

	switch in.KeyAlgorithm {
	case "", keyAlgUnspecified, keyAlgRSA2048:
		return keyAlgRSA2048, true
	case keyAlgRSA1024:
		writeError(w, http.StatusNotImplemented, "UNIMPLEMENTED",
			"cloudemu does not issue 1024-bit RSA keys (KEY_ALG_RSA_1024); use KEY_ALG_RSA_2048")
		return "", false
	default:
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "Invalid value for keyAlgorithm: "+string(in.KeyAlgorithm))
		return "", false
	}
}

// keyJSON renders a stored key with its disabled state and algorithm.
func (h *Handler) keyJSON(project, email string, k *iamdriver.AccessKeyInfo, private string) serviceAccountKey {
	out := toKeyJSON(project, email, k.AccessKeyID, private, k.CreatedAt, h.isKeyDisabled(k.AccessKeyID))

	out.KeyType = keyTypeOf(k.SecretAccessKey)
	out.KeyAlgorithm = keyAlgorithmOf(k.SecretAccessKey)
	out.ValidBeforeTime = keyValidBefore(out.KeyType, out.ValidAfterTime)

	return out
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
	out := h.keyJSON(project, email, k, "")
	if !addPublicKey(w, &out, email, k, r.URL.Query().Get("publicKeyType")) {
		return
	}

	writeJSON(w, out)
}

func (h *Handler) listKeys(w http.ResponseWriter, r *http.Request, project, email string) {
	types := r.URL.Query()["keyTypes"]
	for i, t := range types {
		if (t != keyTypeUserManaged && t != keyTypeSystemManaged) || slices.Contains(types[:i], t) {
			writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "Invalid value for keyTypes: "+t)
			return
		}
	}

	keys, err := h.iam.ListAccessKeys(r.Context(), email)
	if err != nil {
		writeCErr(w, err)
		return
	}

	sort.Slice(keys, func(i, j int) bool { return keys[i].AccessKeyID < keys[j].AccessKeyID })

	out := listKeysResponse{Keys: make([]serviceAccountKey, 0, len(keys))}

	for i := range keys {
		key := h.keyJSON(project, email, &keys[i], "")
		if len(types) == 0 || slices.Contains(types, key.KeyType) {
			out.Keys = append(out.Keys, key)
		}
	}

	writeJSON(w, out)
}

func (h *Handler) deleteKey(w http.ResponseWriter, r *http.Request, email, keyID string) {
	if !requireEmptyBody(w, r) {
		return
	}

	if !h.mutableKey(w, r, email, keyID) {
		return
	}

	if err := h.iam.DeleteAccessKey(r.Context(), email, keyID); err != nil {
		writeCErr(w, err)
		return
	}

	writeJSON(w, struct{}{})
}

// mutableKey guards all user mutations of Google-managed keys.
func (h *Handler) mutableKey(w http.ResponseWriter, r *http.Request, email, keyID string) bool {
	keys, err := h.iam.ListAccessKeys(r.Context(), email)
	if err != nil {
		writeCErr(w, err)
		return false
	}

	if k := keyByID(keys, keyID); k != nil && keyTypeOf(k.SecretAccessKey) == keyTypeSystemManaged {
		writeError(w, http.StatusBadRequest, "FAILED_PRECONDITION",
			"Google-managed service account keys cannot be deleted, disabled or enabled.")
		return false
	}

	return true
}

// isKeyDisabled reports whether keyID currently carries the disabled bit set
// via keys.disable (and not since cleared by keys.enable).
func (h *Handler) isKeyDisabled(keyID string) bool {
	s, ok := h.iam.(iamdriver.GCPExtras)
	return ok && s.AccessKeyDisabled(keyID)
}

// --- helpers ---

// buildSAEmail constructs a GCP-shaped service account email. Real GCP
// derives the domain from the project ID; we follow the same convention so
// returned values look like the real thing. The domain-scoped project
// "example.com:my-project" gives "{id}@my-project.example.com.iam...".
func buildSAEmail(accountID, project string) string {
	if domain, id, ok := strings.Cut(project, domainSep); ok {
		project = id + "." + domain
	}

	return accountID + "@" + project + ".iam.gserviceaccount.com"
}

// saFromUser reconstructs the wire-shape ServiceAccount from a driver User.
// DisplayName + Description come back via the tags we stashed at create.
func saFromUser(u *iamdriver.UserInfo) serviceAccount {
	out := serviceAccount{Etag: saEtag(u.Name, saRev(u))}

	// An account restored from an older snapshot has a non-numeric ID; its
	// uniqueId is then derived from the email.
	if len(u.ID) == saUniqueIDDigits {
		out.UniqueID = u.ID
	}

	if u.Tags != nil {
		out.DisplayName = u.Tags[tagDisplayName]
		out.Description = u.Tags[tagDescription]
	}

	return out
}

func accountName(project, account string) string {
	return "projects/" + project + "/serviceAccounts/" + account
}

func customRoleName(scope, roleID string) string {
	return roleParent(scope) + "/roles/" + roleID
}

// toServiceAccountJSON fills the wire envelope with derived fields the
// driver doesn't carry. The "name" field is always the resource path; email
// is the same as the URL segment.
func toServiceAccountJSON(project, email string, sa *serviceAccount) serviceAccount {
	out := *sa
	out.Name = accountName(project, email)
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
// is the canonical resource path. Google omits the stage field when the role's
// launch stage is ALPHA.
func toRoleJSON(project, roleID string, props *roleProps) role {
	stage := props.Stage
	if stage == stageAlpha {
		stage = ""
	}

	return role{
		Name:                customRoleName(project, roleID),
		Title:               props.Title,
		Description:         props.Description,
		IncludedPermissions: props.IncludedPermissions,
		Stage:               roleStage(stage),
		Etag:                roleEtag(project, roleID, props),
	}
}

// toKeyJSON builds the wire envelope for a service-account key. private is
// only populated on create (GCP returns the private key material, and its
// privateKeyType, exactly once). GET and LIST pass an empty string.
func toKeyJSON(project, email, keyID, private, createdAt string, disabled bool) serviceAccountKey {
	validAfter := createdAt
	if validAfter == "" {
		validAfter = time.Now().UTC().Format(time.RFC3339)
	}

	out := serviceAccountKey{
		Name: "projects/" + project + "/serviceAccounts/" + email +
			"/keys/" + keyID,
		KeyAlgorithm:   keyAlgRSA2048,
		PrivateKeyData: private,
		ValidAfterTime: validAfter,
		KeyOrigin:      "GOOGLE_PROVIDED",
		Disabled:       disabled,
	}

	if private != "" {
		out.PrivateKeyType = privateKeyTypeJSON
	}

	if disabled {
		out.DisableReason = keyDisableReasonUserInitiated
	}

	return out
}

// keyValidBefore returns the end of validity of a key of keyType that is valid
// from validAfter. Google rotates its own keys, so only those have an end.
func keyValidBefore(keyType, validAfter string) string {
	if keyType != keyTypeSystemManaged {
		return neverExpireTime
	}

	start, err := time.Parse(time.RFC3339, validAfter)
	if err != nil {
		return validAfter
	}

	return start.AddDate(systemKeyValidityYears, 0, 0).UTC().Format(time.RFC3339)
}

// clientID is the OAuth2 client id of the account, its uniqueId.
func (h *Handler) clientID(ctx context.Context, email string) string {
	if user, err := h.iam.GetUser(ctx, email); err == nil && len(user.ID) == saUniqueIDDigits {
		return user.ID
	}

	return saUniqueID(email)
}

// buildKeyFileData returns the base64-encoded service-account credentials file
// (JSON) that real GCP hands back exactly once, at key-create time. The private
// key is the real RSA key the emulator minted, and token_uri points back at the
// emulator's own token endpoint so Google client libraries authenticate against it.
func buildKeyFileData(project, email, clientID, keyID, privateKeyPEM, tokenURI string) string {
	keyFile := map[string]string{
		"type":                        "service_account",
		"project_id":                  project,
		"private_key_id":              keyID,
		"private_key":                 privateKeyPEM,
		"client_email":                email,
		"client_id":                   clientID,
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

// requireEmptyBody rejects a non-empty request body on DELETE endpoints whose
// REST contract forbids one.
func requireEmptyBody(w http.ResponseWriter, r *http.Request) bool {
	if r.Body == nil || r.Body == http.NoBody {
		return true
	}

	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	_ = r.Body.Close()

	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "could not read request body: "+err.Error())
		return false
	}

	if len(raw) > 0 {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "Request body must be empty.")
		return false
	}

	return true
}

// --- pagination ---

// paginate returns the window of items that p asks for and the opaque
// nextPageToken for the following window, or "" when exhausted.
func paginate[T any](items []T, p pageRequest) (page []T, nextToken string) {
	if p.offset >= len(items) {
		return []T{}, ""
	}

	end := p.offset + p.size
	if end >= len(items) {
		return items[p.offset:], ""
	}

	return items[p.offset:end], encodePageToken(p.key, end)
}

// pageRequest is the window of a list a request asks for.
type pageRequest struct {
	key          string // listKey of the request
	size, offset int
}

// listKey identifies a list by its method and by every argument but the page
// size and token. A page token carries the key of the list it continues.
// https://google.aip.dev/158
func listKey(method string, args ...string) string {
	h := sha256.New()

	for _, part := range append([]string{method}, args...) {
		h.Write([]byte(strconv.Quote(part)))
	}

	return base64.RawStdEncoding.EncodeToString(h.Sum(nil)[:listKeyBytes])
}

// queryPage reads the pageSize and pageToken query parameters. It writes a 400
// and returns false for an invalid one.
func (h *Handler) queryPage(w http.ResponseWriter, r *http.Request, list iamdriver.GCPList, key string) (pageRequest, bool) {
	q := r.URL.Query()
	size := int64(0)

	if raw := q.Get("pageSize"); raw != "" {
		var err error
		if size, err = strconv.ParseInt(raw, decimalBase, pageSizeBits); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT",
				"Invalid value at 'page_size' (TYPE_INT32), "+strconv.Quote(raw))
			return pageRequest{}, false
		}
	}

	return h.newPageRequest(w, list, key, int32(size), q.Get("pageToken"))
}

// newPageRequest returns the window that size and token ask for in list. It
// writes a 400 and returns false for a size the provider refuses, a token this
// server did not issue, or a token of a list other than key.
func (h *Handler) newPageRequest(
	w http.ResponseWriter, list iamdriver.GCPList, key string, size int32, token string,
) (pageRequest, bool) {
	s, ok := h.store(w)
	if !ok {
		return pageRequest{}, false
	}

	n, err := s.ListPageSize(list, int(size))
	if err != nil {
		writeCErr(w, err)
		return pageRequest{}, false
	}

	if token == "" {
		return pageRequest{key: key, size: n}, true
	}

	tokenKey, offset, ok := decodePageToken(token)
	if !ok {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT",
			"Invalid value for page_token: "+strconv.Quote(token)+".")
		return pageRequest{}, false
	}

	if err = s.CheckPageToken(token, tokenKey, key); err != nil {
		writeCErr(w, err)
		return pageRequest{}, false
	}

	return pageRequest{key: key, size: n, offset: offset}, true
}

// encodePageToken/decodePageToken carry a listKey and a slice offset as an
// opaque base64 token. Decoding accepts only what encoding emits.
func encodePageToken(key string, offset int) string {
	return base64.StdEncoding.EncodeToString([]byte(key + pageTokenSep + strconv.Itoa(offset)))
}

func decodePageToken(tok string) (key string, offset int, ok bool) {
	b, err := base64.StdEncoding.DecodeString(tok)
	if err != nil {
		return "", 0, false
	}

	key, rawOffset, _ := strings.Cut(string(b), pageTokenSep)
	offset, err = strconv.Atoi(rawOffset)

	return key, offset, err == nil && offset > 0 && encodePageToken(key, offset) == tok
}

// writeCErr maps canonical cloudemu errors to GCP JSON error envelopes.
// resource is the name of the resource a create or undelete call asks for,
// which the detail of an ALREADY_EXISTS error reports.
func writeCErr(w http.ResponseWriter, err error, resource ...string) {
	msg := cerrors.Message(err)

	switch {
	case cerrors.IsNotFound(err):
		writeError(w, http.StatusNotFound, "NOT_FOUND", msg)
	case cerrors.IsAlreadyExists(err):
		writeError(w, http.StatusConflict, "ALREADY_EXISTS", msg, newErrorInfo(reasonAlreadyExists, resourceMetadata(resource)))
	case cerrors.IsInvalidArgument(err):
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", msg)
	case cerrors.IsFailedPrecondition(err):
		writeError(w, http.StatusBadRequest, "FAILED_PRECONDITION", msg)
	case cerrors.GetCode(err) == cerrors.ResourceExhausted:
		writeError(w, http.StatusTooManyRequests, "RESOURCE_EXHAUSTED", msg)
	default:
		writeError(w, http.StatusInternalServerError, "INTERNAL", msg)
	}
}

// resourceMetadata returns the ErrorInfo metadata that names resource, or nil
// when the call does not name one.
func resourceMetadata(resource []string) map[string]string {
	if len(resource) == 0 {
		return nil
	}

	return map[string]string{"resource": resource[0]}
}
