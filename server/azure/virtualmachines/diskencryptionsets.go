package virtualmachines

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

const (
	resourceTypeDiskEncryptionSets = "diskEncryptionSets"
	subResourceAssociated          = "associatedResources"
	provisioningSucceededDES       = "Succeeded"
)

type desKeyWire struct {
	KeyURL      string       `json:"keyUrl,omitempty"`
	SourceVault *subResource `json:"sourceVault,omitempty"`
}

type desRequest struct {
	Location   string            `json:"location"`
	Tags       map[string]string `json:"tags"`
	Identity   *identity         `json:"identity"`
	Properties struct {
		ActiveKey                         *desKeyWire `json:"activeKey"`
		EncryptionType                    *string     `json:"encryptionType"`
		RotationToLatestKeyVersionEnabled *bool       `json:"rotationToLatestKeyVersionEnabled"`
		FederatedClientID                 *string     `json:"federatedClientId"`
	} `json:"properties"`
}

type desRespProps struct {
	ProvisioningState                 string      `json:"provisioningState"`
	ActiveKey                         *desKeyWire `json:"activeKey,omitempty"`
	EncryptionType                    string      `json:"encryptionType"`
	RotationToLatestKeyVersionEnabled bool        `json:"rotationToLatestKeyVersionEnabled"`
	FederatedClientID                 string      `json:"federatedClientId,omitempty"`
}

type desResponse struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Type       string            `json:"type"`
	Location   string            `json:"location"`
	Tags       map[string]string `json:"tags,omitempty"`
	Identity   *identity         `json:"identity,omitempty"`
	Properties desRespProps      `json:"properties"`
}

// serveDiskEncryptionSet handles Microsoft.Compute/diskEncryptionSets
// (CreateOrUpdate/Update/Get/List/Delete/ListAssociatedResources).
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) serveDiskEncryptionSet(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	store, ok := h.compute.(computedriver.AzureDiskEncryptionSets)
	if !ok {
		writeNotImplemented(w, resourceTypeDiskEncryptionSets)
		return
	}

	if strings.EqualFold(rp.SubResource, subResourceAssociated) && rp.Depth <= 1 {
		h.listDESAssociatedResources(w, r, rp, store)
		return
	}

	if azurearm.GuardLeaf(w, r, &rp, subResourceAssociated) {
		return
	}

	if rp.ResourceName == "" {
		h.listDiskEncryptionSets(w, r, rp, store)
		return
	}

	h.serveDiskEncryptionSetItem(w, r, rp, store)
}

// serveDiskEncryptionSetItem handles the verbs on one named set.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) serveDiskEncryptionSetItem(
	w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store computedriver.AzureDiskEncryptionSets,
) {
	switch r.Method {
	case http.MethodPut, http.MethodPatch:
		h.putDiskEncryptionSet(w, r, rp, store)
	case http.MethodGet:
		des, err := store.GetDiskEncryptionSet(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName)
		if err != nil {
			azurearm.WriteCErr(w, err)
			return
		}

		azurearm.WriteJSON(w, http.StatusOK, toDESResponse(des))
	case http.MethodDelete:
		// Deleting an absent set is idempotent in ARM: 204.
		status := http.StatusOK
		if store.DeleteDiskEncryptionSet(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName) != nil {
			status = http.StatusNoContent
		}

		w.WriteHeader(status)
	default:
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
	}
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) listDiskEncryptionSets(
	w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store computedriver.AzureDiskEncryptionSets,
) {
	if r.Method != http.MethodGet {
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
		return
	}

	sets, err := store.ListDiskEncryptionSets(r.Context(), rp.Subscription, rp.ResourceGroup)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	writeValueList(w, sets, toDESResponse)
}

// listDESAssociatedResources answers ListAssociatedResources. Disks, snapshots
// and images do not reference a disk encryption set yet, so the list is empty.
//
//nolint:gocritic // rp is a request-scoped value
func (*Handler) listDESAssociatedResources(
	w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store computedriver.AzureDiskEncryptionSets,
) {
	if r.Method != http.MethodGet {
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
		return
	}

	if _, err := store.GetDiskEncryptionSet(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, map[string]any{listValueKey: []string{}})
}

// putDiskEncryptionSet serves PUT (create or replace) and PATCH (merge onto the
// stored set). Tags and identity are replaced when supplied. A create needs a
// location and an activeKey.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) putDiskEncryptionSet(
	w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store computedriver.AzureDiskEncryptionSets,
) {
	var req desRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	cur, getErr := store.GetDiskEncryptionSet(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName)

	des, ok := baseDiskEncryptionSet(w, r.Method, rp, &req, cur, getErr)
	if !ok {
		return
	}

	req.applyTo(&des, r.Method == http.MethodPut)

	stored, err := store.PutDiskEncryptionSet(r.Context(), des)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toDESResponse(stored))
}

// baseDiskEncryptionSet is the set a request applies to: the stored one for a
// PATCH (which must exist) and for a PUT that replaces an existing set, or a new
// one. It writes the error and reports false when the request cannot proceed.
//
//nolint:gocritic // rp is a request-scoped value
func baseDiskEncryptionSet(
	w http.ResponseWriter, method string, rp azurearm.ResourcePath, req *desRequest,
	cur *computedriver.AzureDiskEncryptionSet, getErr error,
) (computedriver.AzureDiskEncryptionSet, bool) {
	switch {
	case method == http.MethodPatch && cur == nil:
		azurearm.WriteCErr(w, getErr)
		return computedriver.AzureDiskEncryptionSet{}, false
	case cur != nil:
		return *cur, true
	case req.Location == "":
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonLocationRequired,
			"The location property is required for this definition."))

		return computedriver.AzureDiskEncryptionSet{}, false
	case req.Properties.ActiveKey == nil || req.Properties.ActiveKey.KeyURL == "":
		azurearm.WriteCErr(w, cerrors.New(cerrors.InvalidArgument,
			"The property 'properties.activeKey.keyUrl' is required for a disk encryption set."))

		return computedriver.AzureDiskEncryptionSet{}, false
	}

	return computedriver.AzureDiskEncryptionSet{
		Name: rp.ResourceName, Subscription: rp.Subscription, ResourceGroup: rp.ResourceGroup,
		Location: req.Location,
	}, true
}

// applyTo copies the fields the request carries onto des. A PUT replaces the
// whole resource, so its absent optional fields reset to their defaults; a
// PATCH leaves them as stored.
func (req *desRequest) applyTo(des *computedriver.AzureDiskEncryptionSet, replace bool) {
	if replace {
		des.Tags = req.Tags
		des.Identity = toDriverIdentity(req.Identity)
		des.EncryptionType = ""
		des.RotationToLatestKeyVersionEnabled = false
		des.FederatedClientID = ""
	} else {
		if req.Tags != nil {
			des.Tags = req.Tags
		}

		if req.Identity != nil {
			des.Identity = toDriverIdentity(req.Identity)
		}
	}

	p := &req.Properties

	if k := p.ActiveKey; k != nil {
		des.ActiveKey.KeyURL = k.KeyURL
		des.ActiveKey.SourceVaultID = ""

		if k.SourceVault != nil {
			des.ActiveKey.SourceVaultID = k.SourceVault.ID
		}
	}

	if p.EncryptionType != nil {
		des.EncryptionType = *p.EncryptionType
	}

	if p.RotationToLatestKeyVersionEnabled != nil {
		des.RotationToLatestKeyVersionEnabled = *p.RotationToLatestKeyVersionEnabled
	}

	if p.FederatedClientID != nil {
		des.FederatedClientID = *p.FederatedClientID
	}
}

// toDESResponse renders a set.
func toDESResponse(des *computedriver.AzureDiskEncryptionSet) desResponse {
	id := azurearm.BuildResourceID(des.Subscription, des.ResourceGroup, providerName,
		resourceTypeDiskEncryptionSets, des.Name)

	props := desRespProps{
		ProvisioningState:                 provisioningSucceededDES,
		EncryptionType:                    des.EncryptionType,
		RotationToLatestKeyVersionEnabled: des.RotationToLatestKeyVersionEnabled,
		FederatedClientID:                 des.FederatedClientID,
	}

	if keyURL := des.ActiveKey.KeyURL; keyURL != "" {
		props.ActiveKey = &desKeyWire{KeyURL: keyURL}
		if des.ActiveKey.SourceVaultID != "" {
			props.ActiveKey.SourceVault = &subResource{ID: des.ActiveKey.SourceVaultID}
		}
	}

	return desResponse{
		ID: id, Name: des.Name, Type: providerName + "/" + resourceTypeDiskEncryptionSets,
		Location: des.Location, Tags: des.Tags, Identity: fromDriverIdentity(des.Identity), Properties: props,
	}
}
