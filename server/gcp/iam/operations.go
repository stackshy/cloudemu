package iam

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"math"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/gcp/oauth"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	maxBodyBytes = 1 << 20

	saUniqueIDDigits       = 21 // real GCP service-account uniqueIds are 21-digit numerics
	systemKeyValidityYears = 10 // Google-managed key validity window
	// neverExpireTime is the end of validity of a user-managed key: without an
	// expiry policy these keys never expire.
	neverExpireTime = "9999-12-31T23:59:59Z"
	decimalBase     = 10

	saEtagBytes = 9
	roleEtagLen = 9 // bytes
	stageAlpha  = "ALPHA"

	privateKeyTypePKCS12 = "TYPE_PKCS12_FILE"

	pageSizeBits = 32 // page_size is a proto int32
	listKeyBytes = 9
	pageTokenSep = ":"
)

// --- ServiceAccounts ---

func (h *Handler) createServiceAccount(w http.ResponseWriter, r *http.Request, project string) {
	// Asked first, so a malformed parent is a 400 and not an unknown project.
	// The create checks it again.
	if !h.checkParent(w, r, roleParent(project)) {
		return
	}

	var in createServiceAccountRequest
	if !decodeJSONBody(w, r, &in) {
		return
	}

	email := buildSAEmail(in.AccountID, project)

	// Persist as a driver User. The SA email is the natural primary key.
	user, err := h.iam.CreateUser(r.Context(), iamdriver.UserConfig{
		Name: email,
		Path: project,
		Tags: map[string]string{
			iamdriver.GCPDisplayNameTag: in.ServiceAccount.DisplayName,
			iamdriver.GCPDescriptionTag: in.ServiceAccount.Description,
		},
	})
	if err != nil {
		writeCErr(w, err, serviceAccountExists(accountName(project, email)))

		return
	}

	// A created account is always a new identity, so the email-scoped tokens
	// of an earlier account with this email stop working.
	if h.tokens != nil {
		h.tokens.RevokeAccountTokens(r.Context(), email)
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

	tags := map[string]string{}
	if mask.has("displayName") {
		tags[iamdriver.GCPDisplayNameTag] = in.ServiceAccount.DisplayName
	}

	if mask.has("description") {
		tags[iamdriver.GCPDescriptionTag] = in.ServiceAccount.Description
	}

	h.patchAccount(w, r, project, email, tags)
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

	h.patchAccount(w, r, project, email, map[string]string{iamdriver.GCPDisplayNameTag: in.DisplayName})
}

// patchAccount stores tags on the account and writes the updated account.
func (h *Handler) patchAccount(w http.ResponseWriter, r *http.Request, project, email string, tags map[string]string) {
	s, ok := h.store(w)
	if !ok {
		return
	}

	// The provider merges the fields and bumps the revision in one step.
	updated, err := s.PatchServiceAccount(r.Context(), email, tags)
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
	// Asked first, so a malformed parent is a 400 and not an unknown project.
	// The create checks it again.
	if !h.checkParent(w, r, roleParent(project)) {
		return
	}

	var in createRoleRequest
	if !decodeJSONBody(w, r, &in) {
		return
	}

	props := roleProps{
		Title:               in.Role.Title,
		Description:         in.Role.Description,
		IncludedPermissions: in.Role.IncludedPermissions,
		Stage:               string(in.Role.Stage),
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
		writeCErr(w, err, roleExists(customRoleName(project, in.RoleID)))
		return
	}

	writeJSON(w, toRoleJSON(project, in.RoleID, &props))
}

// getRole returns a custom role. A soft-deleted role is still readable, flagged
// deleted, until its id is released.
func (h *Handler) getRole(w http.ResponseWriter, r *http.Request, project, roleID string) {
	dr, deleted, err := h.storedRole(r, roleID)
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

// storedRole reads a custom role, live or soft-deleted.
func (h *Handler) storedRole(r *http.Request, roleID string) (dr *iamdriver.RoleInfo, deleted bool, err error) {
	dr, err = h.iam.GetRole(r.Context(), roleID)

	if s, ok := h.iam.(iamdriver.GCPExtras); ok && cerrors.IsNotFound(err) {
		if tomb, found := s.DeletedRole(r.Context(), roleID); found {
			return tomb, true, nil
		}
	}

	return dr, false, err
}

func (h *Handler) listRoles(w http.ResponseWriter, r *http.Request, project string) {
	q := r.URL.Query()

	full, ok := h.wantsFullView(w, r, q.Get("view"))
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
func (h *Handler) customRolesInScope(r *http.Request, parent string, full bool) ([]role, error) {
	roles, err := h.iam.ListRoles(scope.WithProject(r.Context(), parent))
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
		out := toRoleJSON(parent, dr.Name, &props)

		if !full {
			out.IncludedPermissions = nil
		}

		matched = append(matched, out)
	}

	return matched, nil
}

// deletedRolesOf lists the soft-deleted custom roles of parent, flagged deleted.
func (h *Handler) deletedRolesOf(r *http.Request, parent string, full bool) []role {
	s, ok := h.iam.(iamdriver.GCPExtras)
	if !ok {
		return nil
	}

	roles := s.DeletedRoles(scope.WithProject(r.Context(), parent))
	out := make([]role, 0, len(roles))

	for i := range roles {
		props, _ := decodeRoleProps(roles[i].AssumeRolePolicyDoc)
		item := toRoleJSON(parent, roles[i].Name, &props)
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

	s, ok := h.store(w)
	if !ok {
		return
	}

	props, ok := h.loadRoleProps(w, r, roleID)
	if !ok {
		return
	}

	etag := r.URL.Query().Get("etag")
	if !validEtag(w, etag) {
		return
	}

	// With an etag the role must still be at the revision it names; the
	// provider checks that again as it deletes.
	rev := -1

	if etag != "" {
		rev = revisionOf(etag, project, roleID, &props)
	}

	if err := s.DeleteRoleAt(r.Context(), roleID, rev); err != nil {
		writeRoleErr(w, err)
		return
	}

	// GCP marks the role as deleted in the echoed body.
	out := toRoleJSON(project, roleID, &props)
	out.Deleted = true
	writeJSON(w, out)
}

// undeleteRole restores a custom role deleted in the last 7 days.
func (h *Handler) undeleteRole(w http.ResponseWriter, r *http.Request, project, roleID string) {
	s, ok := h.store(w)
	if !ok {
		return
	}

	var in struct {
		Etag string `json:"etag"`
	}

	if !decodeOptionalJSONBody(w, r, &in) || !validEtag(w, in.Etag) {
		return
	}

	dr, err := undelete(r.Context(), s, project, roleID, in.Etag)
	if err != nil {
		writeRoleErr(w, err)
		return
	}

	props, _ := decodeRoleProps(dr.AssumeRolePolicyDoc)
	writeJSON(w, toRoleJSON(project, roleID, &props))
}

// undelete restores the role, at the revision etag was read at when there is one.
func undelete(ctx context.Context, s iamdriver.GCPExtras, project, roleID, etag string) (*iamdriver.RoleInfo, error) {
	tomb, found := s.DeletedRole(ctx, roleID)
	if etag == "" || !found {
		return s.UndeleteRole(ctx, roleID)
	}

	props, _ := decodeRoleProps(tomb.AssumeRolePolicyDoc)

	return s.UndeleteRoleAt(ctx, roleID, revisionOf(etag, project, roleID, &props))
}

func writeStaleRole(w http.ResponseWriter) {
	writeError(w, http.StatusConflict, "ABORTED",
		"the role was modified since it was read; re-read it and retry with the new etag")
}

// writeRoleErr writes a role change the provider refused: a stale revision is
// 409 ABORTED, the rest map as usual.
func writeRoleErr(w http.ResponseWriter, err error) {
	if cerrors.ReasonOf(err) == iamdriver.ReasonStaleRevision {
		writeStaleRole(w)
		return
	}

	writeCErr(w, err)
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

	s, ok := h.store(w)
	if !ok || !validEtag(w, in.Etag) {
		return
	}

	for attempt := 1; ; attempt++ {
		props, ok := h.loadRoleProps(w, r, roleID)
		if !ok {
			return
		}

		rev := revisionOf(in.Etag, project, roleID, &props)
		applyRoleMask(&props, &in, mask)

		// The provider stores the definition only if the role is still at the
		// revision read here, and bumps the revision.
		updated, err := patchRole(r, s, roleID, rev, &props)

		// Without an etag the patch applies to the role as it now stands, so
		// one that lost the race reads the role again.
		if cerrors.ReasonOf(err) == iamdriver.ReasonStaleRevision && in.Etag == "" && attempt < rolePatchAttempts {
			continue
		}

		if err != nil {
			writeRoleErr(w, err)
			return
		}

		writeJSON(w, toRoleJSON(project, roleID, updated))

		return
	}
}

// rolePatchAttempts bounds how often a role patch without an etag reads the
// role again. Each retry means another patch landed, so only a long burst of
// patches to one role exhausts it; the patch then answers 409 ABORTED.
const rolePatchAttempts = 256

// patchRole stores props through the provider if the role is still at revision
// rev, returning the stored definition.
func patchRole(r *http.Request, s iamdriver.GCPExtras, roleID string, rev int, props *roleProps) (*roleProps, error) {
	doc, err := json.Marshal(props)
	if err != nil {
		return nil, cerrors.Newf(cerrors.Internal, "could not encode role props: %v", err)
	}

	dr, err := s.PatchRole(r.Context(), roleID, rev, string(doc))
	if err != nil {
		return nil, err
	}

	stored, err := decodeRoleProps(dr.AssumeRolePolicyDoc)
	if err != nil {
		return nil, cerrors.Newf(cerrors.Internal, "could not decode stored role props: %v", err)
	}

	return &stored, nil
}

// loadRoleProps reads and decodes a stored role, also a soft-deleted one, whose
// change the provider refuses. It writes the error response and returns false
// when it cannot.
func (h *Handler) loadRoleProps(w http.ResponseWriter, r *http.Request, roleID string) (roleProps, bool) {
	dr, _, err := h.storedRole(r, roleID)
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

// validEtag writes a 400 and returns false for a set etag that is not base64.
func validEtag(w http.ResponseWriter, etag string) bool {
	if _, err := decodeProtoBytes(etag); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT",
			"Invalid value for etag: "+strconv.Quote(etag)+" is not base64-encoded.")
		return false
	}

	return true
}

// staleRoleEtag reports whether a request etag is set and no longer matches.
// Etags are proto bytes fields, so they are compared by their decoded bytes,
// whatever base64 form the client sent.
func staleRoleEtag(etag, project, roleID string, props *roleProps) bool {
	if etag == "" {
		return false
	}

	sent, err := decodeProtoBytes(etag)

	return err != nil || !bytes.Equal(sent, roleEtagBytes(project, roleID, props))
}

// revisionOf is the revision a request with etag expects the role at: the one
// props were read at, or one no role has when the etag is of another revision.
func revisionOf(etag, project, roleID string, props *roleProps) int {
	if staleRoleEtag(etag, project, roleID, props) {
		return math.MaxInt
	}

	return props.Rev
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

	if in.PrivateKeyType == privateKeyTypePKCS12 {
		writeError(w, http.StatusNotImplemented, "UNIMPLEMENTED", "cloudemu does not issue PKCS12 key files")
		return
	}

	rules, ok := h.credentialRules(w)
	if !ok {
		return
	}

	algorithm, err := rules.NewKeyAlgorithmGCP(r.Context(), string(in.PrivateKeyType), string(in.KeyAlgorithm))
	if err != nil {
		writeCErr(w, err)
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

// uploadKey registers the public key the client sent as a key of the account.
// The emulator never sees the private half, so the answer has none.
func (h *Handler) uploadKey(w http.ResponseWriter, r *http.Request, project, email string) {
	s, ok := h.store(w)
	if !ok {
		return
	}

	var in struct {
		PublicKeyData string `json:"publicKeyData"`
	}

	if !decodeJSONBody(w, r, &in) {
		return
	}

	cert, err := decodeProtoBytes(in.PublicKeyData)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT",
			"Invalid value at 'public_key_data' (TYPE_BYTES), Base64 decoding failed: "+err.Error())
		return
	}

	k, err := s.UploadAccessKey(r.Context(), email, cert)
	if err != nil {
		writeCErr(w, err)
		return
	}

	out := toKeyJSON(project, email, k.AccessKeyID, "", k.CreatedAt, h.isKeyDisabled(k.AccessKeyID))
	out.PrivateKeyType = ""
	out.KeyType = k.KeyType
	out.KeyOrigin = k.KeyOrigin
	out.KeyAlgorithm = k.KeyAlgorithm
	out.ValidAfterTime = k.ValidAfterTime
	out.ValidBeforeTime = k.ValidBeforeTime

	writeJSON(w, out)
}

// keyJSON renders a stored key with its disabled state and algorithm. An
// uploaded key is valid for as long as its certificate.
func (h *Handler) keyJSON(project, email string, k *iamdriver.AccessKeyInfo, private string) serviceAccountKey {
	out := toKeyJSON(project, email, k.AccessKeyID, private, k.CreatedAt, h.isKeyDisabled(k.AccessKeyID))

	out.KeyType = keyTypeOf(k.SecretAccessKey)
	out.KeyAlgorithm = keyAlgorithmOf(k.SecretAccessKey)
	out.ValidBeforeTime = keyValidBefore(out.KeyType, out.ValidAfterTime)

	if cert := uploadedCertificate(k.SecretAccessKey); cert != nil {
		out.PrivateKeyType = ""
		out.KeyOrigin = keyOriginUserProvided
		out.ValidAfterTime = cert.NotBefore.UTC().Format(time.RFC3339)
		out.ValidBeforeTime = cert.NotAfter.UTC().Format(time.RFC3339)
	}

	return out
}

func (h *Handler) getKey(w http.ResponseWriter, r *http.Request, project, email, keyID string) {
	rules, ok := h.credentialRules(w)
	if !ok {
		return
	}

	k, err := rules.FindAccessKeyGCP(r.Context(), email, keyID)
	if err != nil {
		writeCErr(w, err)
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

	rules, ok := h.credentialRules(w)
	if !ok {
		return
	}

	if err := rules.CheckKeyTypesGCP(r.Context(), types); err != nil {
		writeCErr(w, err)
		return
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

	if err := h.iam.DeleteAccessKey(r.Context(), email, keyID); err != nil {
		writeCErr(w, err)
		return
	}

	writeJSON(w, struct{}{})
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
	out := serviceAccount{Etag: saEtag(u.Name, saRev(u)), UniqueID: u.ID}

	if u.Tags != nil {
		out.DisplayName = u.Tags[iamdriver.GCPDisplayNameTag]
		out.Description = u.Tags[iamdriver.GCPDescriptionTag]
	}

	return out
}

func accountName(project, account string) string {
	return "projects/" + project + "/serviceAccounts/" + account
}

func customRoleName(owner, roleID string) string {
	return roleParent(owner) + "/roles/" + roleID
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
	n, err := strconv.Atoi(u.Tags[iamdriver.GCPRevisionTag])
	if err != nil || n < 0 {
		return 0
	}

	return n
}

// roleEtag returns the etag of a custom role. It is derived from the role's
// content so it changes on every real update, which lets Patch detect a stale
// read-modify-write.
func roleEtag(project, roleID string, props *roleProps) string {
	return base64.StdEncoding.EncodeToString(roleEtagBytes(project, roleID, props))
}

func roleEtagBytes(project, roleID string, props *roleProps) []byte {
	body, _ := json.Marshal(props)
	sum := sha256.Sum256(append([]byte("role:"+project+"/"+roleID+":"), body...))

	return sum[:roleEtagLen]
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
	// The provider stamps createdAt; a key without one reports no validity
	// window rather than one starting now.
	validAfter := createdAt

	out := serviceAccountKey{
		Name: "projects/" + project + "/serviceAccounts/" + email +
			"/keys/" + keyID,
		KeyAlgorithm:   iamdriver.GCPKeyAlgRSA2048,
		PrivateKeyData: private,
		ValidAfterTime: validAfter,
		KeyOrigin:      "GOOGLE_PROVIDED",
		Disabled:       disabled,
	}

	if private != "" {
		out.PrivateKeyType = iamdriver.GCPKeyFileJSON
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

	return h.newPageRequest(w, r, list, key, int32(size), q.Get("pageToken"))
}

// newPageRequest returns the window that size and token ask for in list. It
// writes a 400 and returns false for a size the provider refuses, a token this
// server did not issue, or a token of a list other than key.
func (h *Handler) newPageRequest(
	w http.ResponseWriter, r *http.Request, list iamdriver.GCPList, key string, size int32, token string,
) (pageRequest, bool) {
	s, ok := h.store(w)
	if !ok {
		return pageRequest{}, false
	}

	n, err := s.ListPageSize(r.Context(), list, int(size))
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

	if err = s.CheckPageToken(r.Context(), token, tokenKey, key); err != nil {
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
// exists is the detail of an ALREADY_EXISTS error, which a create or undelete
// call passes.
func writeCErr(w http.ResponseWriter, err error, exists ...any) {
	if !cerrors.IsAlreadyExists(err) {
		exists = nil
	}

	e := gcprest.Errors().Resolve(err)
	writeError(w, e.HTTP, e.Status, cerrors.Message(err), exists...)
}
