package aks

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/aks/driver"
)

// armAADProfile mirrors armcontainerservice.ManagedClusterAADProfile without
// the application ids of the retired unmanaged integration.
type armAADProfile struct {
	Managed             *bool    `json:"managed,omitempty"`
	EnableAzureRBAC     *bool    `json:"enableAzureRBAC,omitempty"`
	AdminGroupObjectIDs []string `json:"adminGroupObjectIDs"`
	TenantID            string   `json:"tenantID,omitempty"`
}

func toAADProfile(p *driver.AADProfile) *armAADProfile {
	if p == nil {
		return nil
	}

	return &armAADProfile{
		Managed: &p.Managed, EnableAzureRBAC: &p.EnableAzureRBAC, TenantID: p.TenantID,
		AdminGroupObjectIDs: append([]string{}, p.AdminGroupObjectIDs...),
	}
}

func (p *armAADProfile) toDriver() *driver.AADProfile {
	if p == nil {
		return nil
	}

	isSet := func(b *bool) bool { return b != nil && *b }

	return &driver.AADProfile{
		Managed: isSet(p.Managed), EnableAzureRBAC: isSet(p.EnableAzureRBAC),
		AdminGroupObjectIDs: p.AdminGroupObjectIDs, TenantID: p.TenantID,
	}
}

// listClusterCredentials returns the kubeconfig the action of the path asks
// for.
func (h *Handler) listClusterCredentials(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	role := credentialRole(rp.SubResource)

	kubeconfig, err := h.be.ListClusterCredentials(r.Context(), rp.ResourceGroup, rp.ResourceName, role, r.URL.Query().Get("format"))
	if err != nil {
		azurearm.WriteCErrFrom(w, errorTable(), err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, armCredentialResults{
		Kubeconfigs: []armCredentialResult{{Name: string(role), Value: kubeconfig}},
	})
}

// credentialRole maps the listCluster*Credential action onto the role, whose
// name is also that of the kubeconfig in the reply.
func credentialRole(action string) driver.CredentialRole {
	switch {
	case strings.EqualFold(action, "listClusterAdminCredential"):
		return driver.CredentialAdmin
	case strings.EqualFold(action, "listClusterMonitoringUserCredential"):
		return driver.CredentialMonitoringUser
	default:
		return driver.CredentialUser
	}
}

// errorTable holds the ARM answers with the one AKS documents for itself.
func errorTable() wire.Table[azurearm.Entry] {
	return azurearm.Errors().With(wire.Table[azurearm.Entry]{Reasons: map[string]azurearm.Entry{
		driver.ReasonLocalAccountsDisabled: {Status: http.StatusBadRequest, Code: "BadRequest"},
	}})
}
