package virtualmachines

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	secretsdriver "github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

const (
	resourceTypeDiskEncryptionSets = "diskEncryptionSets"
	subResourceAssociated          = "associatedResources"
	provisioningSucceededDES       = "Succeeded"
	managedHSMHostSuffix           = ".managedhsm."
	keysPathSegment                = "keys"
	ktyRSAPrefix                   = "RSA"
	minKeySegments                 = 2 // keys/{name}
	maxKeySegments                 = 3 // keys/{name}/{version}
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

		azurearm.WriteJSON(w, http.StatusOK, h.toDESResponse(r.Context(), des))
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

	writeValueList(w, sets, func(d *computedriver.AzureDiskEncryptionSet) desResponse {
		return h.toDESResponse(r.Context(), d)
	})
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

	if ae := h.checkDESKey(r.Context(), &des); ae != nil {
		azurearm.WriteError(w, ae.status, ae.code, ae.message)
		return
	}

	stored, err := store.PutDiskEncryptionSet(r.Context(), des)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, h.toDESResponse(r.Context(), stored))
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
		azurearm.WriteError(w, http.StatusBadRequest, "LocationRequired",
			"The location property is required for this definition.")

		return computedriver.AzureDiskEncryptionSet{}, false
	case req.Properties.ActiveKey == nil || req.Properties.ActiveKey.KeyURL == "":
		azurearm.WriteError(w, http.StatusBadRequest, codeInvalidParameter,
			"The property 'properties.activeKey.keyUrl' is required for a disk encryption set.")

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

// toDESResponse renders a set. When the set follows the latest key version the
// reported activeKey is the key's current version.
func (h *Handler) toDESResponse(ctx context.Context, des *computedriver.AzureDiskEncryptionSet) desResponse {
	id := azurearm.BuildResourceID(des.Subscription, des.ResourceGroup, providerName,
		resourceTypeDiskEncryptionSets, des.Name)

	keyURL := des.ActiveKey.KeyURL
	if des.RotationToLatestKeyVersionEnabled {
		if latest := h.latestKeyURL(ctx, keyURL); latest != "" {
			keyURL = latest
		}
	}

	props := desRespProps{
		ProvisioningState:                 provisioningSucceededDES,
		EncryptionType:                    des.EncryptionType,
		RotationToLatestKeyVersionEnabled: des.RotationToLatestKeyVersionEnabled,
		FederatedClientID:                 des.FederatedClientID,
	}

	if keyURL != "" {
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

// keyRef is a Key Vault key URL split into vault, key name and version.
type keyRef struct {
	vault   string
	name    string
	version string
}

// parseKeyURL splits a Key Vault key URL into vault, key name and version. Two
// forms are accepted, matching how the Key Vault data plane is addressed: the
// vault host https://{vault}.vault.azure.net/keys/{name}[/{version}], and the
// bare host of a local server, https://host:port/{vault}/keys/{name}[/{version}].
// A bare-host URL without a vault segment (the id a local server reports for a
// key) parses with an empty vault. ok is false for a URL that is none of these.
func parseKeyURL(raw string) (keyRef, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return keyRef{}, false
	}

	segs := strings.Split(strings.Trim(u.Path, "/"), "/")
	vault := ""

	if i := strings.Index(strings.ToLower(u.Hostname()), ".vault."); i > 0 {
		vault = u.Hostname()[:i]
	} else if !strings.EqualFold(segs[0], keysPathSegment) {
		vault, segs = segs[0], segs[1:]
	}

	if len(segs) < minKeySegments || len(segs) > maxKeySegments || !strings.EqualFold(segs[0], keysPathSegment) || segs[1] == "" {
		return keyRef{}, false
	}

	ref := keyRef{vault: strings.ToLower(vault), name: segs[1]}
	if len(segs) == maxKeySegments {
		ref.version = segs[2]
	}

	return ref, true
}

// latestKeyURL returns rawURL pointing at the key's current version, or "" when
// it cannot be resolved.
func (h *Handler) latestKeyURL(ctx context.Context, rawURL string) string {
	keys, ok := h.keyVault.(secretsdriver.KeyVaultKeys)
	ref, parsed := parseKeyURL(rawURL)

	if !ok || !parsed || ref.vault == "" {
		return ""
	}

	key, err := keys.GetKey(ctx, ref.vault, ref.name, "")
	if err != nil {
		return ""
	}

	if ref.version != "" {
		return strings.TrimSuffix(rawURL, ref.version) + key.Version
	}

	return strings.TrimSuffix(rawURL, "/") + "/" + key.Version
}

// checkDESKey validates a set's activeKey against Key Vault: the URL must be a
// key URL, the key must exist and be an RSA key, sourceVault must be the vault
// the URL names, and the URL must carry a version unless the set follows the
// latest key version. A set without a wired Key Vault, or a managed HSM key, is
// not checked.
func (h *Handler) checkDESKey(ctx context.Context, des *computedriver.AzureDiskEncryptionSet) *armError {
	keyURL := des.ActiveKey.KeyURL
	if keyURL == "" {
		return nil
	}

	ref, ok := parseKeyURL(keyURL)
	if !ok {
		return &armError{http.StatusBadRequest, codeInvalidParameter,
			"The key URL '" + keyURL + "' is not a valid Key Vault key URL."}
	}

	if ref.version == "" && !des.RotationToLatestKeyVersionEnabled {
		return &armError{http.StatusBadRequest, codeInvalidParameter,
			"The key URL '" + keyURL + "' must include the key version unless rotationToLatestKeyVersionEnabled is true."}
	}

	if ae := vaultMismatch(des.ActiveKey.SourceVaultID, &ref); ae != nil {
		return ae
	}

	if ref.vault == "" || strings.Contains(strings.ToLower(keyURL), managedHSMHostSuffix) {
		return nil
	}

	return h.checkKeyExists(ctx, &ref, keyURL)
}

// checkKeyExists looks the key up in Key Vault: its vault must be live, the key
// (at its version) must exist, and it must be an RSA key.
func (h *Handler) checkKeyExists(ctx context.Context, ref *keyRef, keyURL string) *armError {
	keys, ok := h.keyVault.(secretsdriver.KeyVaultKeys)
	if !ok {
		return nil
	}

	if vaults, isVaults := h.keyVault.(secretsdriver.KeyVaultVaults); isVaults && vaults.IsVaultSoftDeleted(ref.vault) {
		return &armError{http.StatusBadRequest, codeInvalidParameter, "The Key Vault '" + ref.vault + "' was not found."}
	}

	key, err := keys.GetKey(ctx, ref.vault, ref.name, ref.version)
	if err != nil {
		return &armError{http.StatusBadRequest, codeInvalidParameter,
			"The Key Vault key '" + keyURL + "' was not found."}
	}

	if !strings.HasPrefix(strings.ToUpper(key.Kty), ktyRSAPrefix) {
		return &armError{http.StatusBadRequest, codeInvalidParameter,
			"The Key Vault key '" + ref.name + "' is a " + key.Kty + " key; a disk encryption set needs an RSA key."}
	}

	return nil
}

// vaultMismatch rejects a sourceVault that is not the vault the key URL names.
// A key URL that names no vault takes the sourceVault's name.
func vaultMismatch(sourceVaultID string, ref *keyRef) *armError {
	if sourceVaultID == "" {
		return nil
	}

	vp, ok := azurearm.ParsePath(sourceVaultID)
	if !ok || vp.ResourceName == "" {
		return &armError{http.StatusBadRequest, codeInvalidParameter,
			"The source vault id '" + sourceVaultID + "' is malformed."}
	}

	if ref.vault == "" {
		ref.vault = vp.ResourceName
	}

	if !strings.EqualFold(vp.ResourceName, ref.vault) {
		return &armError{http.StatusBadRequest, codeInvalidParameter,
			"The key URL names vault '" + ref.vault + "' but sourceVault is '" + vp.ResourceName + "'."}
	}

	return nil
}
