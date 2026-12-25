// Package azureidentity holds the managed identity block an Azure resource
// carries at its top level, in the shape ARM reads and writes it.
package azureidentity

import (
	"maps"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
)

// tenantID is the one Entra ID directory every emulated principal lives in.
const tenantID = "11111111-1111-1111-1111-111111111111"

const (
	typeNone           = "None"
	typeSystemAssigned = "systemassigned"
)

// Identity is a resource's ManagedServiceIdentity. PrincipalID and TenantID,
// and the values of UserAssigned, are filled in by Resolve; a request carries
// only the type and the ids of the user-assigned identities.
type Identity struct {
	Type         string                  `json:"type,omitempty"`
	PrincipalID  string                  `json:"principalId,omitempty"`
	TenantID     string                  `json:"tenantId,omitempty"`
	UserAssigned map[string]UserAssigned `json:"userAssignedIdentities,omitempty"`
}

// UserAssigned is the principal and client id of an attached user-assigned
// identity.
type UserAssigned struct {
	PrincipalID string `json:"principalId,omitempty"`
	ClientID    string `json:"clientId,omitempty"`
}

// Resolve returns requested as the resource with id resourceID stores it, with
// the ids Azure assigns. No identity and type None both resolve to nil.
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
		out.UserAssigned = make(map[string]UserAssigned, len(requested.UserAssigned))
	}

	for id := range requested.UserAssigned {
		out.UserAssigned[id] = UserAssigned{
			PrincipalID: idgen.SyntheticGUID("principal/uai/" + id),
			ClientID:    idgen.SyntheticGUID("client/uai/" + id),
		}
	}

	return out
}

// Clone returns a deep copy of i.
func (i *Identity) Clone() *Identity {
	if i == nil {
		return nil
	}

	out := *i
	out.UserAssigned = maps.Clone(i.UserAssigned)

	return &out
}
