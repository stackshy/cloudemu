package storageaccount

import (
	"net/http"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

const encryptionScopeType = providerName + "/" + resourceType + "/encryptionScopes"

// armEncryptionScope is the EncryptionScope resource shape.
// https://learn.microsoft.com/en-us/rest/api/storagerp/encryption-scopes
type armEncryptionScope struct {
	ID         string                   `json:"id,omitempty"`
	Name       string                   `json:"name,omitempty"`
	Type       string                   `json:"type,omitempty"`
	Properties *armEncryptionScopeProps `json:"properties,omitempty"`
}

type armEncryptionScopeProps struct {
	Source                          string                 `json:"source,omitempty"`
	State                           string                 `json:"state,omitempty"`
	CreationTime                    string                 `json:"creationTime,omitempty"`
	LastModifiedTime                string                 `json:"lastModifiedTime,omitempty"`
	KeyVaultProperties              *armScopeKeyVaultProps `json:"keyVaultProperties,omitempty"`
	RequireInfrastructureEncryption *bool                  `json:"requireInfrastructureEncryption,omitempty"`
}

type armScopeKeyVaultProps struct {
	KeyURI                        string `json:"keyUri,omitempty"`
	CurrentVersionedKeyIdentifier string `json:"currentVersionedKeyIdentifier,omitempty"`
	LastKeyRotationTimestamp      string `json:"lastKeyRotationTimestamp,omitempty"`
}

// serveEncryptionScopes serves …/storageAccounts/{name}/encryptionScopes[/{scope}]:
// PUT and PATCH create and update, GET reads or lists. Real Azure has no
// DELETE for an encryption scope (it is disabled instead), so DELETE is 405.
func (h *Handler) serveEncryptionScopes(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	const scopeDepth = 3

	if azurearm.TooDeep(w, r, rp, scopeDepth) {
		return
	}

	scopes, ok := h.bucket.(storagedriver.AzureEncryptionScopes)
	if !ok {
		azurearm.WriteChildNotImplemented(w, rp)
		return
	}

	if _, ok := h.lookup(w, r, rp); !ok {
		return
	}

	if rp.SubResourceName == "" {
		h.listEncryptionScopes(w, r, rp, scopes)
		return
	}

	switch r.Method {
	case http.MethodGet:
		scope, err := scopes.GetEncryptionScope(r.Context(), rp.ResourceName, rp.SubResourceName)
		if err != nil {
			azurearm.WriteCErr(w, err)
			return
		}

		azurearm.WriteJSON(w, http.StatusOK, toARMScope(rp, &scope))
	case http.MethodPut, http.MethodPatch:
		h.putEncryptionScope(w, r, rp, scopes)
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed,
			"an encryption scope cannot be deleted; set its state to Disabled instead"))
	}
}

func (*Handler) listEncryptionScopes(
	w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, scopes storagedriver.AzureEncryptionScopes,
) {
	if r.Method != http.MethodGet {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	list, err := scopes.ListEncryptionScopes(r.Context(), rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	// $include filters by state: All (default), Enabled or Disabled.
	include := r.URL.Query().Get("$include")

	out := struct {
		Value []armEncryptionScope `json:"value"`
	}{Value: []armEncryptionScope{}}

	for i := range list {
		if include == "" || include == "All" || include == list[i].State {
			out.Value = append(out.Value, toARMScope(rp, &list[i]))
		}
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

// putEncryptionScope handles PUT (full replace) and PATCH (merge onto the
// existing scope, which must exist).
func (*Handler) putEncryptionScope(
	w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, scopes storagedriver.AzureEncryptionScopes,
) {
	var body armEncryptionScope
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	scope := storagedriver.EncryptionScope{Name: rp.SubResourceName}

	if r.Method == http.MethodPatch {
		cur, err := scopes.GetEncryptionScope(r.Context(), rp.ResourceName, rp.SubResourceName)
		if err != nil {
			azurearm.WriteCErr(w, err)
			return
		}

		scope = cur
	}

	applyScopeProps(&scope, body.Properties)

	out, created, err := scopes.PutEncryptionScope(r.Context(), rp.ResourceName, &scope)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}

	azurearm.WriteJSON(w, status, toARMScope(rp, &out))
}

func applyScopeProps(scope *storagedriver.EncryptionScope, p *armEncryptionScopeProps) {
	if p == nil {
		return
	}

	if p.Source != "" {
		scope.Source = p.Source
	}

	if p.State != "" {
		scope.State = p.State
	}

	if p.KeyVaultProperties != nil {
		scope.KeyURI = p.KeyVaultProperties.KeyURI
	}

	if p.RequireInfrastructureEncryption != nil {
		scope.RequireInfrastructureEncryption = *p.RequireInfrastructureEncryption
	}
}

func toARMScope(rp *azurearm.ResourcePath, s *storagedriver.EncryptionScope) armEncryptionScope {
	props := &armEncryptionScopeProps{
		Source: s.Source, State: s.State,
		CreationTime: armTime(s.CreationTime), LastModifiedTime: armTime(s.LastModifiedTime),
		RequireInfrastructureEncryption: &s.RequireInfrastructureEncryption,
	}

	if s.KeyURI != "" {
		props.KeyVaultProperties = &armScopeKeyVaultProps{KeyURI: s.KeyURI, CurrentVersionedKeyIdentifier: s.KeyURI}
	}

	return armEncryptionScope{
		ID: azurearm.BuildResourceID(rp.Subscription, rp.ResourceGroup, providerName, resourceType, rp.ResourceName) +
			"/encryptionScopes/" + s.Name,
		Name: s.Name, Type: encryptionScopeType, Properties: props,
	}
}

// armTime renders a provider timestamp as RFC3339 for ARM.
func armTime(v string) string {
	t, err := time.Parse(time.RFC3339Nano, v)
	if err != nil {
		return v
	}

	return t.UTC().Format(time.RFC3339)
}
