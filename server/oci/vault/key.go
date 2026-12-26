package vault

import (
	"net"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/oci/workrequest"
	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
	secretsdriver "github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// Work request operations the key mutations record.
const (
	opCreateKey            = "CREATE_KEY"
	opEnableKey            = "ENABLE_KEY"
	opDisableKey           = "DISABLE_KEY"
	opUpdateKey            = "UPDATE_KEY"
	opScheduleKeyDeletion  = "SCHEDULE_KEY_DELETION"
	opCancelKeyDeletion    = "CANCEL_KEY_DELETION"
	opChangeKeyCompartment = "CHANGE_KEY_COMPARTMENT"
	opCreateKeyVersion     = "CREATE_KEY_VERSION"

	opScheduleKeyVersionDeletion = "SCHEDULE_KEY_VERSION_DELETION"
	opCancelKeyVersionDeletion   = "CANCEL_KEY_VERSION_DELETION"
)

// Resource kinds a key work request names.
const (
	entityKey        = "key"
	entityKeyVersion = "keyversion"
)

// serveKeys routes the key collection and its key versions.
func (h *Handler) serveKeys(w http.ResponseWriter, r *http.Request, rt route) {
	switch {
	case rt.count() == lenCollection:
		h.serveKeyCollection(w, r)
	case rt.count() == lenResource && rt.seg(idxID) != segActions:
		h.serveKeyResource(w, r, rt.seg(idxID))
	case isAction(rt):
		h.keyAction(w, r, rt.seg(idxID), rt.seg(idxSubID))
	default:
		h.serveKeyVersions(w, r, rt)
	}
}

// serveKeyVersions routes the versions of one key.
func (h *Handler) serveKeyVersions(w http.ResponseWriter, r *http.Request, rt route) {
	switch {
	case rt.seg(idxSub) != segKeyVersions:
		notFound(w, r)
	case rt.count() == lenSub:
		h.serveKeyVersionCollection(w, r, rt.seg(idxID))
	case rt.count() == lenSubID:
		h.getKeyVersion(w, r, rt.seg(idxID), rt.seg(idxSubID))
	case rt.count() == lenSubAction && rt.seg(idxSubActions) == segActions:
		h.keyVersionAction(w, r, rt.seg(idxID), rt.seg(idxSubID), rt.seg(idxSubAction))
	default:
		notFound(w, r)
	}
}

func (h *Handler) serveKeyCollection(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		h.createKey(w, r)
	case http.MethodGet:
		h.listKeys(w, r)
	default:
		methodNotAllowed(w, r)
	}
}

func (h *Handler) serveKeyResource(w http.ResponseWriter, r *http.Request, id string) {
	switch r.Method {
	case http.MethodGet:
		h.getKey(w, r, id)
	case http.MethodPut:
		h.updateKey(w, r, id)
	default:
		methodNotAllowed(w, r)
	}
}

func (h *Handler) serveKeyVersionCollection(w http.ResponseWriter, r *http.Request, keyID string) {
	switch r.Method {
	case http.MethodPost:
		h.createKeyVersion(w, r, keyID)
	case http.MethodGet:
		h.listKeyVersions(w, r, keyID)
	default:
		methodNotAllowed(w, r)
	}
}

// keyAction serves the mutations OCI models as actions on a key.
func (h *Handler) keyAction(w http.ResponseWriter, r *http.Request, id, action string) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, r)
		return
	}

	switch action {
	case actionEnable:
		info, err := h.extras.EnableKey(r.Context(), id, ifMatch(r))
		h.writeKey(w, r, info, err, opEnableKey, workrequest.ActionUpdated)
	case actionDisable:
		info, err := h.extras.DisableKey(r.Context(), id, ifMatch(r))
		h.writeKey(w, r, info, err, opDisableKey, workrequest.ActionUpdated)
	case actionScheduleDeletion:
		h.scheduleKeyDeletion(w, r, id)
	case actionCancelDeletion:
		h.cancelKeyDeletion(w, r, id)
	case actionChangeCompartment:
		h.changeCompartment(w, r, id, opChangeKeyCompartment, entityKey, h.extras.ChangeKeyCompartment)
	default:
		unknownAction(w, r, action)
	}
}

func (h *Handler) createKey(w http.ResponseWriter, r *http.Request) {
	var req keyRequest

	if !ocirest.DecodeJSON(w, r, &req) {
		return
	}

	if !validKeyRequest(w, r, &req) {
		return
	}

	if req.CompartmentID == "" {
		ocirest.WriteError(w, r, http.StatusBadRequest, codeInvalidParameter, "compartmentId is required")
		return
	}

	if req.KeyShape == nil {
		ocirest.WriteError(w, r, http.StatusBadRequest, codeInvalidParameter, "keyShape is required")
		return
	}

	if !h.requireCompartment(w, r, req.CompartmentID) {
		return
	}

	info, err := h.extras.CreateKey(r.Context(), &secretsdriver.OCIKeySpec{
		CompartmentID:  req.CompartmentID,
		VaultID:        h.keyVaultID(r),
		DisplayName:    deref(req.DisplayName),
		Shape:          toProviderShape(*req.KeyShape),
		ProtectionMode: req.ProtectionMode,
		FreeformTags:   req.FreeformTags,
	})

	h.writeKey(w, r, info, err, opCreateKey, workrequest.ActionCreated)
}

// validKeyRequest refuses the key inputs CloudEmu does not model.
func validKeyRequest(w http.ResponseWriter, r *http.Request, req *keyRequest) bool {
	return rejectDefinedTags(w, r, req.DefinedTags) &&
		rejectUnmodelled(w, r, "autoKeyRotationDetails", req.AutoKeyRotationDetails != nil) &&
		rejectUnmodelled(w, r, "externalKeyReference", req.ExternalKeyReference != nil) &&
		rejectUnmodelled(w, r, "desiredState", req.DesiredState != "")
}

func (h *Handler) listKeys(w http.ResponseWriter, r *http.Request) {
	compartmentID, given := ocirest.RequireCompartmentID(w, r)
	if !given {
		return
	}

	infos, err := h.extras.ListKeys(r.Context(), compartmentID, h.keyVaultID(r))
	if err != nil {
		writeDriverError(w, r, err)
		return
	}

	writeList(w, r, infos, toKeyResponse)
}

func (h *Handler) getKey(w http.ResponseWriter, r *http.Request, id string) {
	info, err := h.extras.GetKey(r.Context(), id)
	if err != nil {
		writeDriverError(w, r, err)
		return
	}

	setEtag(w, info.Etag)
	ocirest.WriteJSON(w, r, http.StatusOK, toKeyResponse(info))
}

func (h *Handler) updateKey(w http.ResponseWriter, r *http.Request, id string) {
	var req keyRequest

	if !ocirest.DecodeJSON(w, r, &req) {
		return
	}

	if !validKeyRequest(w, r, &req) {
		return
	}

	if req.KeyShape != nil {
		ocirest.WriteError(w, r, http.StatusBadRequest, codeInvalidParameter,
			"keyShape cannot be changed after a key is created")

		return
	}

	info, err := h.extras.UpdateKey(r.Context(), id, secretsdriver.OCIVaultUpdate{
		DisplayName:  req.DisplayName,
		FreeformTags: req.FreeformTags,
		IfMatch:      ifMatch(r),
	})

	h.writeKey(w, r, info, err, opUpdateKey, workrequest.ActionUpdated)
}

func (h *Handler) scheduleKeyDeletion(w http.ResponseWriter, r *http.Request, id string) {
	at, ok := decodeDeletion(w, r)
	if !ok {
		return
	}

	info, err := h.extras.ScheduleKeyDeletion(r.Context(), id, at, ifMatch(r))

	h.writeKey(w, r, info, err, opScheduleKeyDeletion, workrequest.ActionUpdated)
}

func (h *Handler) cancelKeyDeletion(w http.ResponseWriter, r *http.Request, id string) {
	info, err := h.extras.CancelKeyDeletion(r.Context(), id, ifMatch(r))

	h.writeKey(w, r, info, err, opCancelKeyDeletion, workrequest.ActionUpdated)
}

// writeKey records the work request for a key mutation and writes the key it
// produced.
func (h *Handler) writeKey(
	w http.ResponseWriter, r *http.Request, info *secretsdriver.OCIKeyInfo, err error, operation, actionType string,
) {
	if err != nil {
		writeDriverError(w, r, err)
		return
	}

	h.accept(w, operation, info.CompartmentID, entityKey, actionType, info.ID)
	setEtag(w, info.Etag)
	ocirest.WriteJSON(w, r, http.StatusOK, toKeyResponse(info))
}

// createKeyVersion rotates a key. OCI has no separate rotate operation: a new
// key version becomes the key's current one.
func (h *Handler) createKeyVersion(w http.ResponseWriter, r *http.Request, keyID string) {
	info, err := h.extras.CreateKeyVersion(r.Context(), keyID)

	h.writeKeyVersion(w, r, info, err, opCreateKeyVersion, workrequest.ActionCreated)
}

// keyVersionAction serves the scheduled deletion of a single key version.
func (h *Handler) keyVersionAction(w http.ResponseWriter, r *http.Request, keyID, versionID, action string) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, r)
		return
	}

	switch action {
	case actionScheduleDeletion:
		at, ok := decodeDeletion(w, r)
		if !ok {
			return
		}

		info, err := h.extras.ScheduleKeyVersionDeletion(r.Context(), keyID, versionID, at, ifMatch(r))
		h.writeKeyVersion(w, r, info, err, opScheduleKeyVersionDeletion, workrequest.ActionUpdated)
	case actionCancelDeletion:
		info, err := h.extras.CancelKeyVersionDeletion(r.Context(), keyID, versionID, ifMatch(r))
		h.writeKeyVersion(w, r, info, err, opCancelKeyVersionDeletion, workrequest.ActionUpdated)
	default:
		unknownAction(w, r, action)
	}
}

// writeKeyVersion records the work request for a key version mutation and
// writes the version it produced.
func (h *Handler) writeKeyVersion(
	w http.ResponseWriter, r *http.Request, info *secretsdriver.OCIKeyVersionInfo, err error,
	operation, actionType string,
) {
	if err != nil {
		writeDriverError(w, r, err)
		return
	}

	h.accept(w, operation, info.CompartmentID, entityKeyVersion, actionType, info.ID)
	setEtag(w, info.Etag)
	ocirest.WriteJSON(w, r, http.StatusOK, toKeyVersionResponse(info))
}

// listKeyVersions lists a key's versions. Real OCI takes no compartmentId
// here — the key in the path already names one.
func (h *Handler) listKeyVersions(w http.ResponseWriter, r *http.Request, keyID string) {
	infos, err := h.extras.ListKeyVersions(r.Context(), keyID)
	if err != nil {
		writeDriverError(w, r, err)
		return
	}

	writeList(w, r, infos, toKeyVersionResponse)
}

func (h *Handler) getKeyVersion(w http.ResponseWriter, r *http.Request, keyID, versionID string) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, r)
		return
	}

	info, err := h.extras.GetKeyVersion(r.Context(), keyID, versionID)
	if err != nil {
		writeDriverError(w, r, err)
		return
	}

	setEtag(w, info.Etag)
	ocirest.WriteJSON(w, r, http.StatusOK, toKeyVersionResponse(info))
}

// vaultIDOf reads the vaultId query parameter. The KMS management endpoint is
// per-vault in real OCI, so the vault is addressed by host there; CloudEmu
// serves every vault from one address and takes it as a parameter instead.
func vaultIDOf(r *http.Request) string {
	return r.URL.Query().Get("vaultId")
}

// keyVaultID names the vault a key request addresses: the host label when a
// label domain is set and the request came in on a labeled host, else
// ?vaultId=. With neither, the provider falls back to the tenancy's only vault.
func (h *Handler) keyVaultID(r *http.Request) string {
	if label, ok := endpointLabelOf(r.Host, h.endpointDomain); ok {
		if id, found := h.extras.VaultIDByLabel(r.Context(), label); found {
			return id
		}
	}

	return vaultIDOf(r)
}

// endpointLabelOf reads the vault label out of a <label>-management.<domain>
// or <label>-crypto.<domain> host.
func endpointLabelOf(host, domain string) (string, bool) {
	if domain == "" {
		return "", false
	}

	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}

	first, rest, found := strings.Cut(host, ".")
	if !found || !strings.EqualFold(rest, domain) {
		return "", false
	}

	for _, kind := range []string{endpointManagement, endpointCrypto} {
		if label, ok := strings.CutSuffix(first, "-"+kind); ok && label != "" {
			return label, true
		}
	}

	return "", false
}

func toProviderShape(shape keyShape) secretsdriver.OCIKeyShape {
	return secretsdriver.OCIKeyShape{
		Algorithm: shape.Algorithm,
		Length:    shape.Length,
		CurveID:   shape.CurveID,
	}
}

func toKeyResponse(info *secretsdriver.OCIKeyInfo) keyResponse {
	return keyResponse{
		ID:            info.ID,
		CompartmentID: info.CompartmentID,
		VaultID:       info.VaultID,
		DisplayName:   info.DisplayName,
		KeyShape: keyShape{
			Algorithm: info.Shape.Algorithm,
			Length:    info.Shape.Length,
			CurveID:   info.Shape.CurveID,
		},
		ProtectionMode:    info.ProtectionMode,
		LifecycleState:    info.LifecycleState,
		CurrentKeyVersion: info.CurrentKeyVersion,
		TimeCreated:       info.TimeCreated,
		TimeOfDeletion:    info.TimeOfDeletion,
		FreeformTags:      info.FreeformTags,
		DefinedTags:       definedTags{},
	}
}

func toKeyVersionResponse(info *secretsdriver.OCIKeyVersionInfo) keyVersionResponse {
	return keyVersionResponse{
		ID:             info.ID,
		KeyID:          info.KeyID,
		VaultID:        info.VaultID,
		CompartmentID:  info.CompartmentID,
		LifecycleState: info.LifecycleState,
		TimeCreated:    info.TimeCreated,
		TimeOfDeletion: info.TimeOfDeletion,
	}
}
