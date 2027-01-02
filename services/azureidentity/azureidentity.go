// Package azureidentity holds the managed identity block an Azure resource
// carries at its top level, in the shape ARM reads and writes it.
package azureidentity

import (
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
)

// tenantID is the one Entra ID directory every emulated principal lives in.
const tenantID = "11111111-1111-1111-1111-111111111111"

const (
	typeNone           = "None"
	typeSystemAssigned = "systemassigned"
	typeUserAssigned   = "userassigned"
)

// Identity is a resource's ManagedServiceIdentity. PrincipalID and TenantID,
// and the values of UserAssigned, are filled in by Resolve; a request carries
// only the type and the ids of the user-assigned identities. A nil value in
// UserAssigned is the JSON null with which a request removes that identity.
type Identity struct {
	Type         string                   `json:"type,omitempty"`
	PrincipalID  string                   `json:"principalId,omitempty"`
	TenantID     string                   `json:"tenantId,omitempty"`
	UserAssigned map[string]*UserAssigned `json:"userAssignedIdentities,omitempty"`
}

// UserAssigned is the principal and client id of an attached user-assigned
// identity.
type UserAssigned struct {
	PrincipalID string `json:"principalId,omitempty"`
	ClientID    string `json:"clientId,omitempty"`
}

// Resolve returns requested as the resource with id resourceID stores it, with
// the ids Azure assigns. No identity and type None both resolve to nil. A
// user-assigned identity that is nil in requested is left out.
func Resolve(requested *Identity, resourceID string) *Identity {
	if requested == nil || requested.Type == "" || strings.EqualFold(requested.Type, typeNone) {
		return nil
	}

	out := &Identity{Type: requested.Type}

	if strings.Contains(strings.ToLower(requested.Type), typeSystemAssigned) {
		out.PrincipalID = idgen.SyntheticGUID("principal/" + strings.ToLower(resourceID))
		out.TenantID = tenantID
	}

	if len(requested.UserAssigned) > 0 {
		out.UserAssigned = make(map[string]*UserAssigned, len(requested.UserAssigned))
	}

	for id, value := range requested.UserAssigned {
		if value == nil {
			continue
		}

		out.UserAssigned[id] = &UserAssigned{
			PrincipalID: idgen.SyntheticGUID("principal/uai/" + id),
			ClientID:    idgen.SyntheticGUID("client/uai/" + id),
		}
	}

	return out
}

// Over returns i as the request for a resource that has the identity stored.
// A request that removes a user-assigned identity with null names only what
// changes, so the stored ones it does not name are added to it. Without a null
// it names every identity the resource keeps, and Over returns i.
func (i *Identity) Over(stored *Identity) *Identity {
	if i == nil || stored == nil || !i.removes() || !strings.Contains(strings.ToLower(i.Type), typeUserAssigned) {
		return i
	}

	out := i.Clone()

	for id, value := range stored.UserAssigned {
		if !i.names(id) {
			out.UserAssigned[id] = value
		}
	}

	return out
}

// removes reports whether i removes a user-assigned identity with null.
func (i *Identity) removes() bool {
	for _, value := range i.UserAssigned {
		if value == nil {
			return true
		}
	}

	return false
}

// names reports whether i lists the user-assigned identity id. ARM ids compare
// without case.
func (i *Identity) names(id string) bool {
	for named := range i.UserAssigned {
		if strings.EqualFold(named, id) {
			return true
		}
	}

	return false
}

// Clone returns a deep copy of i.
func (i *Identity) Clone() *Identity {
	if i == nil {
		return nil
	}

	out := *i

	if i.UserAssigned != nil {
		out.UserAssigned = make(map[string]*UserAssigned, len(i.UserAssigned))
	}

	for id, value := range i.UserAssigned {
		if value != nil {
			copied := *value
			value = &copied
		}

		out.UserAssigned[id] = value
	}

	return &out
}
