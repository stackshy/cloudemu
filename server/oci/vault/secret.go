package vault

import (
	"encoding/base64"
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/oci/workrequest"
	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
	secretsdriver "github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// Work request operations the secret mutations record.
const (
	opCreateSecret                 = "CREATE_SECRET"
	opUpdateSecret                 = "UPDATE_SECRET"
	opScheduleSecretDeletion       = "SCHEDULE_SECRET_DELETION"
	opCancelSecretDeletion         = "CANCEL_SECRET_DELETION"
	opChangeSecretCompartment      = "CHANGE_SECRET_COMPARTMENT"
	opScheduleSecretVersionDeleted = "SCHEDULE_SECRET_VERSION_DELETION"
	opCancelSecretVersionDeleted   = "CANCEL_SECRET_VERSION_DELETION"
)

// Resource kinds a secret work request names.
const (
	entitySecret        = "secret"
	entitySecretVersion = "secretversion"
)

// serveSecrets routes the secret collection and the paths addressing one
// secret.
func (h *Handler) serveSecrets(w http.ResponseWriter, r *http.Request, rt route) {
	switch {
	case rt.count() == lenCollection:
		h.serveSecretCollection(w, r)
	case rt.seg(idxID) == segActions:
		notFound(w, r)
	case rt.count() == lenResource:
		h.serveSecretResource(w, r, rt.seg(idxID))
	case isAction(rt):
		h.secretAction(w, r, rt.seg(idxID), rt.seg(idxSubID))
	default:
		h.serveSecretVersions(w, r, rt)
	}
}

// serveSecretVersions routes the versions of one secret. Only the list is
// plural; OCI addresses a single version under the singular /version/{n}.
func (h *Handler) serveSecretVersions(w http.ResponseWriter, r *http.Request, rt route) {
	switch {
	case rt.count() == lenSub && rt.seg(idxSub) == segVersions:
		h.listSecretVersions(w, r, rt.seg(idxID))
	case rt.seg(idxSub) != segVersion:
		notFound(w, r)
	case rt.count() == lenSubID:
		h.getSecretVersion(w, r, rt.seg(idxID), rt.seg(idxSubID))
	case rt.count() == lenSubAction && rt.seg(idxSubActions) == segActions:
		h.secretVersionAction(w, r, rt.seg(idxID), rt.seg(idxSubID), rt.seg(idxSubAction))
	default:
		notFound(w, r)
	}
}

func (h *Handler) serveSecretCollection(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		h.createSecret(w, r)
	case http.MethodGet:
		h.listSecrets(w, r)
	default:
		methodNotAllowed(w, r)
	}
}

func (h *Handler) serveSecretResource(w http.ResponseWriter, r *http.Request, id string) {
	switch r.Method {
	case http.MethodGet:
		h.getSecret(w, r, id)
	case http.MethodPut:
		h.updateSecret(w, r, id)
	default:
		methodNotAllowed(w, r)
	}
}

// secretAction serves the mutations OCI models as actions on a secret.
func (h *Handler) secretAction(w http.ResponseWriter, r *http.Request, id, action string) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, r)
		return
	}

	switch action {
	case actionScheduleDeletion:
		h.scheduleSecretDeletion(w, r, id)
	case actionCancelDeletion:
		h.cancelSecretDeletion(w, r, id)
	case actionChangeCompartment:
		h.changeCompartment(w, r, id, opChangeSecretCompartment, entitySecret, h.extras.ChangeSecretCompartment)
	default:
		unknownAction(w, r, action)
	}
}

func (h *Handler) createSecret(w http.ResponseWriter, r *http.Request) {
	var req secretRequest

	if !ocirest.DecodeJSON(w, r, &req) {
		return
	}

	if !validSecretRequest(w, r, &req) {
		return
	}

	if req.CompartmentID == "" {
		ocirest.WriteError(w, r, http.StatusBadRequest, codeInvalidParameter, "compartmentId is required")
		return
	}

	if req.SecretContent == nil {
		ocirest.WriteError(w, r, http.StatusBadRequest, codeInvalidParameter, "secretContent is required")
		return
	}

	if !h.requireCompartment(w, r, req.CompartmentID) {
		return
	}

	content, ok := decodeContent(w, r, req.SecretContent)
	if !ok {
		return
	}

	info, err := h.extras.CreateOCISecret(r.Context(), &secretsdriver.OCISecretSpec{
		CompartmentID: req.CompartmentID,
		VaultID:       req.VaultID,
		KeyID:         req.KeyID,
		Name:          req.SecretName,
		Description:   deref(req.Description),
		Content:       content,
		ContentName:   req.SecretContent.Name,
		FreeformTags:  req.FreeformTags,
	})
	if err != nil {
		writeDriverError(w, r, err)
		return
	}

	h.accept(w, opCreateSecret, info.CompartmentID, entitySecret, workrequest.ActionCreated, info.ID)
	setEtag(w, info.Etag)
	ocirest.WriteJSON(w, r, http.StatusOK, toSecretResponse(info))
}

// writeSecretAction records the work request for a secret mutation OCI answers
// with headers only: 204 and no body, unlike the key and vault equivalents,
// which are 200 carrying the entity. The asymmetry is real OCI's — secrets
// management and KMS are separate services that merely share the /20180608
// prefix, and the SDK's ScheduleSecretDeletionResponse carries only headers
// where ScheduleKeyDeletionResponse carries a Key.
func (h *Handler) writeSecretAction(
	w http.ResponseWriter, r *http.Request, info *secretsdriver.OCISecretInfo, err error, operation string,
) {
	if err != nil {
		writeDriverError(w, r, err)
		return
	}

	h.accept(w, operation, info.CompartmentID, entitySecret, workrequest.ActionUpdated, info.ID)
	setEtag(w, info.Etag)
	ocirest.WriteJSON(w, r, http.StatusNoContent, nil)
}

// validSecretRequest refuses the secret inputs CloudEmu does not model.
func validSecretRequest(w http.ResponseWriter, r *http.Request, req *secretRequest) bool {
	return rejectDefinedTags(w, r, req.DefinedTags) &&
		rejectUnmodelled(w, r, "secretRules", len(req.SecretRules) > 0) &&
		rejectUnmodelled(w, r, "rotationConfig", req.RotationConfig != nil) &&
		rejectUnmodelled(w, r, "secretGenerationContext", req.SecretGeneration != nil)
}

func (h *Handler) listSecrets(w http.ResponseWriter, r *http.Request) {
	compartmentID, given := ocirest.RequireCompartmentID(w, r)
	if !given {
		return
	}

	infos, err := h.extras.ListOCISecrets(r.Context(), compartmentID, vaultIDOf(r), r.URL.Query().Get("name"))
	if err != nil {
		writeDriverError(w, r, err)
		return
	}

	writeList(w, r, infos, toSecretResponse)
}

func (h *Handler) getSecret(w http.ResponseWriter, r *http.Request, id string) {
	info, err := h.extras.GetOCISecret(r.Context(), id)
	if err != nil {
		writeDriverError(w, r, err)
		return
	}

	setEtag(w, info.Etag)
	ocirest.WriteJSON(w, r, http.StatusOK, toSecretResponse(info))
}

func (h *Handler) updateSecret(w http.ResponseWriter, r *http.Request, id string) {
	var req secretRequest

	if !ocirest.DecodeJSON(w, r, &req) {
		return
	}

	if !validSecretRequest(w, r, &req) {
		return
	}

	// UpdateSecretDetails has no keyId: a secret's key is fixed at creation.
	if req.KeyID != "" {
		ocirest.WriteError(w, r, http.StatusBadRequest, codeInvalidParameter, "keyId cannot be changed on update")
		return
	}

	upd := &secretsdriver.OCISecretUpdate{
		Description:          req.Description,
		CurrentVersionNumber: req.CurrentVersionNumber,
		FreeformTags:         req.FreeformTags,
		IfMatch:              ifMatch(r),
	}

	if req.SecretContent != nil {
		content, ok := decodeContent(w, r, req.SecretContent)
		if !ok {
			return
		}

		upd.Content = content
		upd.ContentName = req.SecretContent.Name
		upd.Stage = req.SecretContent.Stage
		upd.ContentGiven = true
	}

	info, err := h.extras.UpdateOCISecret(r.Context(), id, upd)
	if err != nil {
		writeDriverError(w, r, err)
		return
	}

	h.accept(w, opUpdateSecret, info.CompartmentID, entitySecret, workrequest.ActionUpdated, info.ID)
	setEtag(w, info.Etag)
	ocirest.WriteJSON(w, r, http.StatusOK, toSecretResponse(info))
}

// scheduleSecretDeletion moves a secret to PENDING_DELETION. OCI answers with
// no body here, only the headers a waiter needs.
func (h *Handler) scheduleSecretDeletion(w http.ResponseWriter, r *http.Request, id string) {
	at, ok := decodeDeletion(w, r)
	if !ok {
		return
	}

	info, err := h.extras.ScheduleOCISecretDeletion(r.Context(), id, at, ifMatch(r))

	h.writeSecretAction(w, r, info, err, opScheduleSecretDeletion)
}

func (h *Handler) cancelSecretDeletion(w http.ResponseWriter, r *http.Request, id string) {
	info, err := h.extras.CancelOCISecretDeletion(r.Context(), id, ifMatch(r))

	h.writeSecretAction(w, r, info, err, opCancelSecretDeletion)
}

// listSecretVersions lists a secret's versions. Real OCI takes no
// compartmentId here — the secret in the path already names one.
func (h *Handler) listSecretVersions(w http.ResponseWriter, r *http.Request, secretID string) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, r)
		return
	}

	infos, err := h.extras.ListOCISecretVersions(r.Context(), secretID)
	if err != nil {
		writeDriverError(w, r, err)
		return
	}

	writeList(w, r, infos, toSecretVersionResponse)
}

func (h *Handler) getSecretVersion(w http.ResponseWriter, r *http.Request, secretID, raw string) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, r)
		return
	}

	number, ok := versionNumber(w, r, raw)
	if !ok {
		return
	}

	info, err := h.extras.GetOCISecretVersion(r.Context(), secretID, number)
	if err != nil {
		writeDriverError(w, r, err)
		return
	}

	setEtag(w, info.Etag)
	ocirest.WriteJSON(w, r, http.StatusOK, toSecretVersionResponse(info))
}

// secretVersionAction serves the scheduled deletion of a single version.
func (h *Handler) secretVersionAction(w http.ResponseWriter, r *http.Request, secretID, raw, action string) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, r)
		return
	}

	number, ok := versionNumber(w, r, raw)
	if !ok {
		return
	}

	switch action {
	case actionScheduleDeletion:
		h.scheduleSecretVersionDeletion(w, r, secretID, number)
	case actionCancelDeletion:
		h.cancelSecretVersionDeletion(w, r, secretID, number)
	default:
		unknownAction(w, r, action)
	}
}

func (h *Handler) scheduleSecretVersionDeletion(w http.ResponseWriter, r *http.Request, secretID string, n int64) {
	at, ok := decodeDeletion(w, r)
	if !ok {
		return
	}

	info, err := h.extras.ScheduleSecretVersionDeletion(r.Context(), secretID, n, at, ifMatch(r))
	if err != nil {
		writeDriverError(w, r, err)
		return
	}

	h.acceptVersion(w, opScheduleSecretVersionDeleted, info)
	setEtag(w, info.Etag)
	ocirest.WriteJSON(w, r, http.StatusNoContent, nil)
}

func (h *Handler) cancelSecretVersionDeletion(w http.ResponseWriter, r *http.Request, secretID string, n int64) {
	info, err := h.extras.CancelSecretVersionDeletion(r.Context(), secretID, n, ifMatch(r))
	if err != nil {
		writeDriverError(w, r, err)
		return
	}

	h.acceptVersion(w, opCancelSecretVersionDeleted, info)
	setEtag(w, info.Etag)
	ocirest.WriteJSON(w, r, http.StatusNoContent, nil)
}

// acceptVersion records a work request against a secret version, which has no
// OCID of its own: OCI identifies it by the secret and the version number.
func (h *Handler) acceptVersion(w http.ResponseWriter, operation string, info *secretsdriver.OCISecretVersionInfo) {
	h.accept(w, operation, info.CompartmentID, entitySecretVersion,
		workrequest.ActionUpdated, versionIdentifier(info.SecretID, info.VersionNumber))
}

// decodeContent reads a secretContent payload, which OCI base64-encodes.
func decodeContent(w http.ResponseWriter, r *http.Request, sc *secretContent) ([]byte, bool) {
	if sc.ContentType != "" && sc.ContentType != contentTypeBase64 {
		ocirest.WriteError(w, r, http.StatusBadRequest, codeInvalidParameter,
			"secretContent.contentType "+sc.ContentType+" is not supported; only "+contentTypeBase64+" is")

		return nil, false
	}

	content, err := base64.StdEncoding.DecodeString(sc.Content)
	if err != nil {
		ocirest.WriteError(w, r, http.StatusBadRequest, codeInvalidParameter,
			"secretContent.content is not valid base64")

		return nil, false
	}

	return content, true
}

func toSecretResponse(info *secretsdriver.OCISecretInfo) secretResponse {
	return secretResponse{
		ID:                   info.ID,
		CompartmentID:        info.CompartmentID,
		VaultID:              info.VaultID,
		KeyID:                info.KeyID,
		SecretName:           info.Name,
		Description:          info.Description,
		LifecycleState:       info.LifecycleState,
		CurrentVersionNumber: info.CurrentVersionNumber,
		TimeCreated:          info.TimeCreated,
		TimeOfDeletion:       info.TimeOfDeletion,
		FreeformTags:         info.FreeformTags,
		DefinedTags:          definedTags{},
	}
}

func toSecretVersionResponse(info *secretsdriver.OCISecretVersionInfo) secretVersionResponse {
	return secretVersionResponse{
		SecretID:       info.SecretID,
		ContentType:    contentTypeBase64,
		VersionNumber:  info.VersionNumber,
		Name:           info.Name,
		Stages:         info.Stages,
		TimeCreated:    info.TimeCreated,
		TimeOfDeletion: info.TimeOfDeletion,
	}
}
