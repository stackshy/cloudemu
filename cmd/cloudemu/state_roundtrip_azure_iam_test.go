//go:build unix

package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/authorization/armauthorization/v3"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

const (
	azRoleScope        = "/subscriptions/" + azureSubscription
	azRoleID           = "5e5e5e5e-0000-0000-0000-000000000001"
	azRoleAssignmentID = "5e5e5e5e-0000-0000-0000-000000000002"
	azRolePrincipal    = "5e5e5e5e-0000-0000-0000-000000000003"
	azRoleDefinitionID = azRoleScope + "/providers/Microsoft.Authorization/roleDefinitions/" + azRoleID
)

func azRoleClients(e *servetest.Env) (*armauthorization.RoleDefinitionsClient, *armauthorization.RoleAssignmentsClient, error) {
	cf, err := armauthorization.NewClientFactory(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, nil, err
	}

	return cf.NewRoleDefinitionsClient(), cf.NewRoleAssignmentsClient(), nil
}

// azRoleCreate writes a custom role twice, so createdOn and updatedOn differ,
// and assigns it.
func azRoleCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := azureEnsureSubscription(ctx, e.Inst); err != nil {
		return nil, err
	}

	defs, assigns, err := azRoleClients(e)
	if err != nil {
		return nil, err
	}

	for _, description := range []string{"first write", "second write"} {
		if _, err := defs.CreateOrUpdate(ctx, azRoleScope, azRoleID, armauthorization.RoleDefinition{
			Properties: &armauthorization.RoleDefinitionProperties{
				RoleName: to.Ptr("rt operator"), RoleType: to.Ptr("CustomRole"), Description: to.Ptr(description),
				AssignableScopes: []*string{to.Ptr(azRoleScope)},
				Permissions: []*armauthorization.Permission{{
					Actions:    []*string{to.Ptr("Microsoft.Compute/*/read")},
					NotActions: []*string{to.Ptr("Microsoft.Compute/disks/read")},
				}},
			},
		}, nil); err != nil {
			return nil, err
		}
	}

	_, err = assigns.Create(ctx, azRoleScope, azRoleAssignmentID, armauthorization.RoleAssignmentCreateParameters{
		Properties: &armauthorization.RoleAssignmentProperties{
			PrincipalID: to.Ptr(azRolePrincipal), RoleDefinitionID: to.Ptr(azRoleDefinitionID),
			PrincipalType: to.Ptr(armauthorization.PrincipalTypeServicePrincipal),
		},
	}, nil)

	return servetest.Ref{}, err
}

// azRoleWant is what azRoleCreate wrote, as azRoleRead reports it.
func azRoleWant() servetest.Observed {
	return servetest.Observed{
		"role.id":                                    `"` + azRoleDefinitionID + `"`,
		"role.properties.roleName":                   `"rt operator"`,
		"role.properties.type":                       `"CustomRole"`,
		"role.properties.description":                `"second write"`,
		"role.properties.assignableScopes.0":         `"` + azRoleScope + `"`,
		"role.properties.permissions.0.actions.0":    `"Microsoft.Compute/*/read"`,
		"role.properties.permissions.0.notActions.0": `"Microsoft.Compute/disks/read"`,
		"assignment.properties.principalId":          `"` + azRolePrincipal + `"`,
		"assignment.properties.roleDefinitionId":     `"` + azRoleDefinitionID + `"`,
	}
}

func azRoleRead(ctx context.Context, e *servetest.Env, _ servetest.Ref) (servetest.Observed, error) {
	defs, assigns, err := azRoleClients(e)
	if err != nil {
		return nil, err
	}

	return observeAll([]modelRead{
		{"role", func() (any, error) {
			got, err := defs.Get(ctx, azRoleScope, azRoleID, nil)
			return got.RoleDefinition, err
		}},
		{"assignment", func() (any, error) {
			got, err := assigns.Get(ctx, azRoleScope, azRoleAssignmentID, nil)
			return got.RoleAssignment, err
		}},
	})
}

// azRoleCheck proves the assignment still holds the role after the round
// trip: ARM refuses to delete a role definition in use.
func azRoleCheck(ctx context.Context, e *servetest.Env, _ servetest.Ref) error {
	defs, _, err := azRoleClients(e)
	if err != nil {
		return err
	}

	_, err = defs.Delete(ctx, azRoleScope, azRoleID, nil)

	var respErr *azcore.ResponseError
	if !errors.As(err, &respErr) || respErr.StatusCode != http.StatusConflict || respErr.ErrorCode != "RoleDefinitionHasAssignments" {
		return fmt.Errorf("%w: delete of a role in use = %w, want 409 RoleDefinitionHasAssignments", errMismatch, err)
	}

	return nil
}
