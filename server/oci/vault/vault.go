package vault

import (
	"net"
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/oci/workrequest"
	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
	secretsdriver "github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// Work request operations the vault mutations record.
const (
	opCreateVault            = "CREATE_VAULT"
	opUpdateVault            = "UPDATE_VAULT"
	opScheduleVaultDeletion  = "SCHEDULE_VAULT_DELETION"
	opCancelVaultDeletion    = "CANCEL_VAULT_DELETION"
	opChangeVaultCompartment = "CHANGE_VAULT_COMPARTMENT"
)

// entityVault is the resource kind a vault work request names.
const entityVault = "vault"

// serveVaults routes the vault collection.
func (h *Handler) serveVaults(w http.ResponseWriter, r *http.Request, rt route) {
	switch {
	case rt.count() == lenCollection:
		h.serveVaultCollection(w, r)
	case rt.count() == lenResource && rt.seg(idxID) != segActions:
		h.serveVaultResource(w, r, rt.seg(idxID))
	case isAction(rt):
		h.vaultAction(w, r, rt.seg(idxID), rt.seg(idxSubID))
	default:
		notFound(w, r)
	}
}

func (h *Handler) serveVaultCollection(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		h.createVault(w, r)
	case http.MethodGet:
		h.listVaults(w, r)
	default:
		methodNotAllowed(w, r)
	}
}

func (h *Handler) serveVaultResource(w http.ResponseWriter, r *http.Request, id string) {
	switch r.Method {
	case http.MethodGet:
		h.getVault(w, r, id)
	case http.MethodPut:
		h.updateVault(w, r, id)
	default:
		methodNotAllowed(w, r)
	}
}

// vaultAction serves the mutations OCI models as actions on a vault. All three
// are asynchronous in real OCI.
func (h *Handler) vaultAction(w http.ResponseWriter, r *http.Request, id, action string) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, r)
		return
	}

	switch action {
	case actionScheduleDeletion:
		h.scheduleVaultDeletion(w, r, id)
	case actionCancelDeletion:
		h.cancelVaultDeletion(w, r, id)
	case actionChangeCompartment:
		h.changeCompartment(w, r, id, opChangeVaultCompartment, entityVault, h.extras.ChangeVaultCompartment)
	default:
		unknownAction(w, r, action)
	}
}

func (h *Handler) createVault(w http.ResponseWriter, r *http.Request) {
	var req vaultRequest

	if !ocirest.DecodeJSON(w, r, &req) {
		return
	}

	if !validVaultRequest(w, r, &req) {
		return
	}

	if req.CompartmentID == "" {
		ocirest.WriteError(w, r, http.StatusBadRequest, codeInvalidParameter, "compartmentId is required")
		return
	}

	if !h.requireCompartment(w, r, req.CompartmentID) {
		return
	}

	info, err := h.extras.CreateVault(r.Context(), &secretsdriver.OCIVaultSpec{
		CompartmentID: req.CompartmentID,
		DisplayName:   deref(req.DisplayName),
		VaultType:     req.VaultType,
		FreeformTags:  req.FreeformTags,
	})

	h.writeVault(w, r, info, err, opCreateVault, workrequest.ActionCreated)
}

// validVaultRequest refuses the vault inputs CloudEmu does not model.
func validVaultRequest(w http.ResponseWriter, r *http.Request, req *vaultRequest) bool {
	return rejectDefinedTags(w, r, req.DefinedTags) &&
		rejectUnmodelled(w, r, "restoreFromFile", req.RestoreFromFile != nil) &&
		rejectUnmodelled(w, r, "restoreFromObjectStore", req.RestoreFromObjectStore != nil) &&
		rejectUnmodelled(w, r, "externalKeyManagerMetadata", req.ExternalKeyManagerMetadata != nil)
}

func (h *Handler) listVaults(w http.ResponseWriter, r *http.Request) {
	compartmentID, given := ocirest.RequireCompartmentID(w, r)
	if !given {
		return
	}

	infos, err := h.extras.ListVaults(r.Context(), compartmentID)
	if err != nil {
		writeDriverError(w, r, err)
		return
	}

	writeList(w, r, infos, func(info *secretsdriver.OCIVaultInfo) vaultResponse { return h.toVaultResponse(r, info) })
}

func (h *Handler) getVault(w http.ResponseWriter, r *http.Request, id string) {
	info, err := h.extras.GetVault(r.Context(), id)
	if err != nil {
		writeDriverError(w, r, err)
		return
	}

	setEtag(w, info.Etag)
	ocirest.WriteJSON(w, r, http.StatusOK, h.toVaultResponse(r, info))
}

func (h *Handler) updateVault(w http.ResponseWriter, r *http.Request, id string) {
	var req vaultRequest

	if !ocirest.DecodeJSON(w, r, &req) {
		return
	}

	if !validVaultRequest(w, r, &req) {
		return
	}

	info, err := h.extras.UpdateVault(r.Context(), id, secretsdriver.OCIVaultUpdate{
		DisplayName:  req.DisplayName,
		FreeformTags: req.FreeformTags,
		IfMatch:      ifMatch(r),
	})

	h.writeVault(w, r, info, err, opUpdateVault, workrequest.ActionUpdated)
}

func (h *Handler) scheduleVaultDeletion(w http.ResponseWriter, r *http.Request, id string) {
	at, ok := decodeDeletion(w, r)
	if !ok {
		return
	}

	info, err := h.extras.ScheduleVaultDeletion(r.Context(), id, at, ifMatch(r))

	h.writeVault(w, r, info, err, opScheduleVaultDeletion, workrequest.ActionUpdated)
}

func (h *Handler) cancelVaultDeletion(w http.ResponseWriter, r *http.Request, id string) {
	info, err := h.extras.CancelVaultDeletion(r.Context(), id, ifMatch(r))

	h.writeVault(w, r, info, err, opCancelVaultDeletion, workrequest.ActionUpdated)
}

// writeVault records the work request for a vault mutation and writes the
// vault it produced.
func (h *Handler) writeVault(
	w http.ResponseWriter, r *http.Request, info *secretsdriver.OCIVaultInfo, err error, operation, actionType string,
) {
	if err != nil {
		writeDriverError(w, r, err)
		return
	}

	h.accept(w, operation, info.CompartmentID, entityVault, actionType, info.ID)
	setEtag(w, info.Etag)
	ocirest.WriteJSON(w, r, http.StatusOK, h.toVaultResponse(r, info))
}

// Endpoint host parts for a label domain: <label>-management.<domain> and
// <label>-crypto.<domain>.
const (
	endpointManagement = "management"
	endpointCrypto     = "crypto"
)

// vaultEndpoint renders one of a vault's endpoints against the emulator's own
// address. Without a label domain both endpoints are that address; with one,
// the host carries the vault's label on the port the request came in on.
func (h *Handler) vaultEndpoint(r *http.Request, label, kind string) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}

	if h.endpointDomain == "" {
		return scheme + "://" + r.Host
	}

	host := label + "-" + kind + "." + h.endpointDomain
	if _, port, err := net.SplitHostPort(r.Host); err == nil && port != "" {
		host = net.JoinHostPort(host, port)
	}

	return scheme + "://" + host
}

func (h *Handler) toVaultResponse(r *http.Request, info *secretsdriver.OCIVaultInfo) vaultResponse {
	return vaultResponse{
		ID:                 info.ID,
		CompartmentID:      info.CompartmentID,
		DisplayName:        info.DisplayName,
		VaultType:          info.VaultType,
		WrappingKeyID:      info.WrappingKeyID,
		CryptoEndpoint:     h.vaultEndpoint(r, info.EndpointLabel, endpointCrypto),
		ManagementEndpoint: h.vaultEndpoint(r, info.EndpointLabel, endpointManagement),
		LifecycleState:     info.LifecycleState,
		TimeCreated:        info.TimeCreated,
		TimeOfDeletion:     info.TimeOfDeletion,
		FreeformTags:       info.FreeformTags,
		DefinedTags:        definedTags{},
	}
}

// deref reads an optional string field, which is absent rather than empty when
// an update leaves it alone.
func deref(s *string) string {
	if s == nil {
		return ""
	}

	return *s
}
