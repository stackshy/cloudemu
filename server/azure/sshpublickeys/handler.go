// Package sshpublickeys serves Azure ARM Microsoft.Compute/sshPublicKeys
// requests against the underlying compute driver's KeyPair operations.
package sshpublickeys

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

const (
	providerName = "Microsoft.Compute"
	resourceType = "sshPublicKeys"
	armNameTag   = "cloudemu:azureSSHKeyName"
	rgTag        = "cloudemu:azureRG"
	subTag       = "cloudemu:azureSub" // the subscription a resource was created in
	publicKeyTag = "cloudemu:publicKey"
)

// Handler serves Microsoft.Compute/sshPublicKeys requests.
type Handler struct {
	compute computedriver.Compute
}

// New returns an SSH public keys handler.
func New(c computedriver.Compute) *Handler {
	return &Handler{compute: c}
}

func (*Handler) claims(r *http.Request) bool {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		return false
	}

	return rp.Provider == providerName && rp.ResourceType == resourceType
}

// Routes declares the ARM resource types the handler serves.
func (h *Handler) Routes() []server.Route {
	return server.ARMRoutes(providerName, h.claims, resourceType)
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, "malformed ARM path"))
		return
	}

	// /sshPublicKeys/{name}/generateKeyPair is a POST sub-resource action.
	if strings.EqualFold(rp.SubResource, "generateKeyPair") && rp.SubResourceName == "" {
		h.generateKeyPair(w, r, rp)
		return
	}

	if rp.ResourceName == "" {
		h.serveCollection(w, r, rp)
		return
	}

	if azurearm.GuardLeaf(w, r, &rp) {
		return
	}

	switch r.Method {
	case http.MethodPut:
		h.createOrUpdate(w, r, rp)
	case http.MethodPatch:
		h.update(w, r, rp)
	case http.MethodGet:
		h.get(w, r, rp)
	case http.MethodDelete:
		h.delete(w, r, rp)
	default:
		azurearm.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "not implemented: "+r.Method+" "+r.URL.Path))
	}
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) serveCollection(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	if r.Method != http.MethodGet {
		azurearm.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "not implemented: "+r.Method+" "+r.URL.Path))

		return
	}

	keys, err := h.compute.DescribeKeyPairs(r.Context(), nil)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := make([]sshKeyResponse, 0, len(keys))

	for i := range keys {
		if rp.ResourceGroup != "" && !strings.EqualFold(tagOr(keys[i].Tags, rgTag, ""), rp.ResourceGroup) {
			continue
		}

		if sub := tagOr(keys[i].Tags, subTag, ""); sub != "" && !strings.EqualFold(sub, rp.Subscription) {
			continue
		}

		name := tagOr(keys[i].Tags, armNameTag, keys[i].Name)
		scope := rp
		scope.ResourceName = name
		// A subscription-wide list has no resourceGroups segment, so each id
		// takes the group the key was created in.
		scope.ResourceGroup = tagOr(keys[i].Tags, rgTag, rp.ResourceGroup)
		out = append(out, toSSHKeyResponse(&keys[i], scope, computedriver.ResourceLocationOf(h.compute, "")))
	}

	azurearm.WriteJSON(w, http.StatusOK, sshKeyListResponse{Value: out})
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) createOrUpdate(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	if rp.ResourceGroup == "" {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, "missing resourceGroups segment"))
		return
	}

	var req sshKeyRequest

	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	if strings.TrimSpace(req.Location) == "" {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonLocationRequired, "The location property is required for this definition."))
		return
	}

	// ARM CreateOrUpdate is idempotent: a repeated PUT replaces the resource
	// rather than failing with AlreadyExists. Names are unique per resource
	// group, so only this group's key is replaced. The whole decision —
	// create or replace, and validating any carried publicKey before
	// mutating — is one provider operation; the handler only translates.
	scoped, scopedErr := h.keys()
	if scopedErr != nil {
		azurearm.WriteCErr(w, scopedErr)
		return
	}

	var publicKey *string

	if req.Properties.PublicKey != "" {
		publicKey = &req.Properties.PublicKey
	}

	key, err := scoped.CreateOrUpdateKeyPairScoped(
		r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName, publicKey,
		mergeTags(req.Tags, rp.ResourceName, req.Properties.PublicKey, rp.ResourceGroup, rp.Subscription),
	)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	location := computedriver.ResourceLocationOf(h.compute, req.Location)

	body := toSSHKeyResponse(key, rp, location)
	if req.Properties.PublicKey != "" {
		body.Properties.PublicKey = req.Properties.PublicKey
	}

	// SDK is happiest with sync 200/201 for sshPublicKeys.
	azurearm.WriteJSON(w, http.StatusOK, body)
}

// update handles PATCH .../sshPublicKeys/{name}. It updates the resource's
// publicKey and/or tags in place (Azure SshPublicKeys Update). A publicKey
// omitted from the body leaves the key material unchanged; a tags object
// present in the body replaces the resource's tags.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) update(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	updater, ok := h.compute.(computedriver.AzureSSHKeyUpdater)
	if !ok {
		azurearm.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "sshPublicKeys update not supported"))
		return
	}

	existing, err := h.find(r.Context(), rp)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	var req sshKeyRequest

	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	// PATCH semantics: an omitted publicKey keeps the current key material; an
	// omitted tags object keeps the current tags. The resolved key still goes
	// into the merged tags, but only a key the request carries is passed for
	// update: a nil update leaves the stored material alone (and is not
	// re-validated against a provider-minted placeholder key).
	publicKey := tagOr(existing.Tags, publicKeyTag, existing.PublicKey)

	var keyUpdate *string

	if req.Properties.PublicKey != "" {
		publicKey = req.Properties.PublicKey
		keyUpdate = &publicKey
	}

	userTags := stripInternalTags(existing.Tags)
	if req.Tags != nil {
		userTags = req.Tags
	}

	merged := mergeTags(userTags, rp.ResourceName, publicKey, rp.ResourceGroup, rp.Subscription)

	var updated *computedriver.KeyPairInfo
	if s, ok := h.compute.(computedriver.AzureScopedSSHKeys); ok {
		updated, err = s.UpdateKeyPairScoped(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName, keyUpdate, merged)
	} else {
		updated, err = updater.UpdateKeyPair(r.Context(), rp.ResourceName, keyUpdate, merged)
	}

	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toSSHKeyResponse(updated, rp, computedriver.ResourceLocationOf(h.compute, "")))
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) get(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	key, err := h.find(r.Context(), rp)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toSSHKeyResponse(key, rp, computedriver.ResourceLocationOf(h.compute, "")))
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) delete(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	if _, err := h.find(r.Context(), rp); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	if err := h.deleteKey(r.Context(), rp); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	w.WriteHeader(http.StatusOK)
}

// generateKeyPair handles POST .../sshPublicKeys/{name}/generateKeyPair. Real
// Azure generates a fresh 2048-bit RSA pair server-side, stores the public key
// on the resource, and returns both keys (the only time the private key is
// disclosed). We delegate to the driver's KeyPairGenerator when available.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) generateKeyPair(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	if r.Method != http.MethodPost {
		azurearm.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "not implemented: "+r.Method))

		return
	}

	// The body is optional, and so is the type in it.
	var req generateKeyPairRequest

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidRequestContent, err.Error()))
		return
	}

	key, err := h.newKeyPair(r.Context(), rp, req.EncryptionType)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, generateKeyPairResponse{
		ID:         azurearm.BuildResourceID(rp.Subscription, rp.ResourceGroup, providerName, resourceType, rp.ResourceName),
		PublicKey:  key.PublicKey,
		PrivateKey: key.PrivateKey,
	})
}

// newKeyPair generates a key pair of the given type, or of the default type if
// there is none.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) newKeyPair(ctx context.Context, rp azurearm.ResourcePath, encryptionType string) (*computedriver.KeyPairInfo, error) {
	if s, ok := h.compute.(computedriver.AzureScopedSSHKeys); ok {
		if encryptionType == "" {
			return s.GenerateKeyPairScoped(ctx, rp.Subscription, rp.ResourceGroup, rp.ResourceName)
		}

		return s.GenerateKeyPairOfType(ctx, rp.Subscription, rp.ResourceGroup, rp.ResourceName, encryptionType)
	}

	gen, ok := h.compute.(computedriver.KeyPairGenerator)
	if !ok || encryptionType != "" {
		return nil, cerrors.New(cerrors.Unimplemented, "generateKeyPair not supported")
	}

	return gen.GenerateKeyPair(ctx, rp.ResourceName)
}

// keys returns the calls that name a key within its resource group.
func (h *Handler) keys() (computedriver.AzureScopedSSHKeys, error) {
	s, ok := h.compute.(computedriver.AzureScopedSSHKeys)
	if !ok {
		return nil, cerrors.New(cerrors.Unimplemented, "sshPublicKeys are not supported")
	}

	return s, nil
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) find(ctx context.Context, rp azurearm.ResourcePath) (*computedriver.KeyPairInfo, error) {
	s, err := h.keys()
	if err != nil {
		return nil, err
	}

	return s.GetKeyPairScoped(ctx, rp.Subscription, rp.ResourceGroup, rp.ResourceName)
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) deleteKey(ctx context.Context, rp azurearm.ResourcePath) error {
	s, err := h.keys()
	if err != nil {
		return err
	}

	return s.DeleteKeyPairScoped(ctx, rp.Subscription, rp.ResourceGroup, rp.ResourceName)
}

//nolint:gocritic // rp is a request-scoped value
func toSSHKeyResponse(key *computedriver.KeyPairInfo, rp azurearm.ResourcePath, location string) sshKeyResponse {
	name := tagOr(key.Tags, armNameTag, key.Name)

	pub := tagOr(key.Tags, publicKeyTag, key.PublicKey)

	return sshKeyResponse{
		ID:       azurearm.BuildResourceID(rp.Subscription, rp.ResourceGroup, providerName, resourceType, name),
		Name:     name,
		Type:     providerName + "/" + resourceType,
		Location: location,
		Tags:     stripInternalTags(key.Tags),
		Properties: sshKeyResponseProps{
			PublicKey: pub,
		},
	}
}

// extraSlots is the size headroom we add when copying a tag map and inserting
// the cloudemu-internal name, resource-group, and public-key tags.
const extraSlots = 3

// mergeTags copies the caller-visible tags in and then sets the internal
// cloudemu: tags from the request itself. Internal tags present in the
// caller input are ignored: they are set only here, from the explicit
// arguments, so a user-supplied cloudemu:publicKey (or name/resource-group/
// subscription tag) can never become stored state.
func mergeTags(in map[string]string, name, publicKey, resourceGroup, subscription string) map[string]string {
	out := make(map[string]string, len(in)+extraSlots)

	for k, v := range in {
		if isInternalTag(k) {
			continue
		}

		out[k] = v
	}

	out[armNameTag] = name

	if resourceGroup != "" {
		out[rgTag] = resourceGroup
	}

	if subscription != "" {
		out[subTag] = subscription
	}

	if publicKey != "" {
		out[publicKeyTag] = publicKey
	}

	return out
}

func tagOr(m map[string]string, key, fallback string) string {
	if v, ok := m[key]; ok {
		return v
	}

	return fallback
}

// isInternalTag reports whether key is one of the cloudemu: tags that record
// request-derived state on a key pair. Callers never set them directly:
// mergeTags sets them from the request, stripInternalTags hides them.
func isInternalTag(key string) bool {
	return key == armNameTag || key == publicKeyTag || key == rgTag || key == subTag
}

func stripInternalTags(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}

	out := make(map[string]string, len(in))

	for k, v := range in {
		if isInternalTag(k) {
			continue
		}

		out[k] = v
	}

	if len(out) == 0 {
		return nil
	}

	return out
}
