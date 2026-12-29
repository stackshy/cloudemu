package iam_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/authorization/armauthorization/v3"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

const (
	semPrincipalA = "aaaaaaaa-5555-0000-0000-00000000000a"
	semPrincipalB = "bbbbbbbb-5555-0000-0000-00000000000b"
	semCondition  = "@Resource[Microsoft.Storage/storageAccounts/blobServices/containers:ContainerName] StringEquals 'c1'"
)

func TestSDKAzureIAMAssignmentNameMustBeGUID(t *testing.T) {
	_, roleAssigns := newSDKClients(t)

	_, err := roleAssigns.Create(context.Background(), testScope, "not-a-guid",
		assignmentParams(builtInReaderRoleDefinitionID(), semPrincipalA), nil)
	if got := statusCode(t, err); got != 400 {
		t.Fatalf("status %d, want 400", got)
	}

	if code := errorCode(t, err); code != "InvalidRoleAssignmentId" {
		t.Fatalf("code %q, want InvalidRoleAssignmentId", code)
	}
}

func TestSDKAzureIAMAssignmentConditionRoundTrips(t *testing.T) {
	_, roleAssigns := newSDKClients(t)
	ctx := context.Background()

	const id = "c0c0c0c0-0000-0000-0000-000000000001"

	params := armauthorization.RoleAssignmentCreateParameters{
		Properties: &armauthorization.RoleAssignmentProperties{
			RoleDefinitionID: to.Ptr(builtInReaderRoleDefinitionID()),
			PrincipalID:      to.Ptr(semPrincipalA),
			Condition:        to.Ptr(semCondition),
			Description:      to.Ptr("blob reader on c1"),
			DelegatedManagedIdentityResourceID: to.Ptr(testScope +
				"/resourceGroups/rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/id1"),
		},
	}

	if _, err := roleAssigns.Create(ctx, testScope, id, params, nil); err != nil {
		t.Fatalf("Create: %v", err)
	}

	got, err := roleAssigns.Get(ctx, testScope, id, nil)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	p := got.Properties

	switch {
	case p.Condition == nil || *p.Condition != semCondition:
		t.Fatalf("condition = %v", p.Condition)
	case p.ConditionVersion == nil || *p.ConditionVersion != "2.0":
		t.Fatalf("conditionVersion = %v, want 2.0 default", p.ConditionVersion)
	case p.PrincipalType == nil || *p.PrincipalType != armauthorization.PrincipalTypeUser:
		t.Fatalf("principalType = %v, want User default", p.PrincipalType)
	case p.DelegatedManagedIdentityResourceID == nil:
		t.Fatal("delegatedManagedIdentityResourceId dropped")
	}
}

func TestSDKAzureIAMAssignmentIsScopeAddressed(t *testing.T) {
	_, roleAssigns := newSDKClients(t)
	ctx := context.Background()

	const id = "c0c0c0c0-0000-0000-0000-000000000002"

	otherScope := "/subscriptions/22222222-2222-2222-2222-222222222222"

	if _, err := roleAssigns.Create(ctx, testScope, id,
		assignmentParams(builtInReaderRoleDefinitionID(), semPrincipalA), nil); err != nil {
		t.Fatalf("Create: %v", err)
	}

	_, err := roleAssigns.Get(ctx, otherScope, id, nil)
	if got := statusCode(t, err); got != 404 {
		t.Fatalf("Get at other scope: status %d, want 404", got)
	}

	// DELETE of something that is not there is 204, and leaves the real one.
	if _, err := roleAssigns.Delete(ctx, otherScope, id, nil); err != nil {
		t.Fatalf("Delete at other scope: %v", err)
	}

	if _, err := roleAssigns.Get(ctx, testScope, id, nil); err != nil {
		t.Fatalf("assignment gone after a delete at another scope: %v", err)
	}

	if _, err := roleAssigns.Delete(ctx, testScope, id, nil); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	if _, err := roleAssigns.Delete(ctx, testScope, id, nil); err != nil {
		t.Fatalf("second Delete (204): %v", err)
	}
}

func TestSDKAzureIAMAssignmentListFilters(t *testing.T) {
	cf, ts := newClientFactoryFor(t, azureserver.NewFromProvider(cloudemu.NewAzure(config.WithAzureSubscriptions(testSubscription, "22222222-2222-2222-2222-222222222222"))))
	roleAssigns := cf.NewRoleAssignmentsClient()
	ctx := context.Background()

	ensureRG(t, ts, testSubscription, scopeRG)

	rgScope := testScope + "/resourceGroups/" + scopeRG
	vaultScope := rgScope + "/providers/Microsoft.KeyVault/vaults/kvlist"
	putRaw(t, ts, ts.URL+vaultScope+"?api-version=2022-07-01", scopeVaultBody)

	seed := []struct{ id, scope, principal string }{
		{"10000000-0000-0000-0000-000000000001", testScope, semPrincipalA},
		{"10000000-0000-0000-0000-000000000002", rgScope, semPrincipalA},
		{"10000000-0000-0000-0000-000000000003", vaultScope, semPrincipalB},
	}

	for _, s := range seed {
		if _, err := roleAssigns.Create(ctx, s.scope, s.id,
			assignmentParams(builtInReaderRoleDefinitionID(), s.principal), nil); err != nil {
			t.Fatalf("Create %s: %v", s.id, err)
		}
	}

	tests := []struct {
		name, scope, filter string
		want                []string
	}{
		{"subscription, no filter: at and below", testScope, "", []string{"1", "2", "3"}},
		{"rg, no filter: above, at and below", rgScope, "", []string{"1", "2", "3"}},
		{"rg, atScope: at and above", rgScope, "atScope()", []string{"1", "2"}},
		{"vault, atScope", vaultScope, "atScope()", []string{"1", "2", "3"}},
		{"subscription, principalId", testScope, "principalId eq '" + semPrincipalB + "'", []string{"3"}},
		{"rg, assignedTo", rgScope, "assignedTo('" + semPrincipalA + "')", []string{"1", "2"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			opts := &armauthorization.RoleAssignmentsClientListForScopeOptions{}
			if tc.filter != "" {
				opts.Filter = to.Ptr(tc.filter)
			}

			var got []string

			pager := roleAssigns.NewListForScopePager(tc.scope, opts)
			for pager.More() {
				page, err := pager.NextPage(ctx)
				if err != nil {
					t.Fatalf("list: %v", err)
				}

				for _, ra := range page.Value {
					name := *ra.Name
					got = append(got, name[len(name)-1:])
				}
			}

			slices.Sort(got)

			if !slices.Equal(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSDKAzureIAMCustomRoleAssignableScopes(t *testing.T) {
	cf, ts := newClientFactoryFor(t, azureserver.NewFromProvider(cloudemu.NewAzure(config.WithAzureSubscriptions(testSubscription, "22222222-2222-2222-2222-222222222222"))))
	roleDefs, roleAssigns := cf.NewRoleDefinitionsClient(), cf.NewRoleAssignmentsClient()
	ctx := context.Background()

	ensureRG(t, ts, testSubscription, "only-here")

	rgScope := testScope + "/resourceGroups/only-here"

	put := func(id, name string, scopes ...string) error {
		ptrs := make([]*string, 0, len(scopes))
		for _, s := range scopes {
			ptrs = append(ptrs, to.Ptr(s))
		}

		_, err := roleDefs.CreateOrUpdate(ctx, testScope, id, armauthorization.RoleDefinition{
			Properties: &armauthorization.RoleDefinitionProperties{
				RoleName:         to.Ptr(name),
				Permissions:      []*armauthorization.Permission{{Actions: []*string{to.Ptr("*/read")}}},
				AssignableScopes: ptrs,
			},
		}, nil)

		return err
	}

	for _, bad := range []string{"/", testScope + "/resourceGroups/*", "not-a-scope"} {
		err := put("d0d0d0d0-0000-0000-0000-000000000009", "bad scope", bad)
		if got := statusCode(t, err); got != 403 {
			t.Fatalf("assignable scope %q: status %d, want 403", bad, got)
		}

		if code := errorCode(t, err); code != "LinkedAuthorizationFailed" {
			t.Fatalf("assignable scope %q: code %q", bad, code)
		}
	}

	const roleID = "d0d0d0d0-0000-0000-0000-000000000001"

	if err := put(roleID, "rg only", rgScope); err != nil {
		t.Fatalf("create rg-scoped role: %v", err)
	}

	roleRef := testScope + "/providers/Microsoft.Authorization/roleDefinitions/" + roleID

	_, err := roleAssigns.Create(ctx, testScope, "d1d1d1d1-0000-0000-0000-000000000001",
		assignmentParams(roleRef, semPrincipalA), nil)
	if code := errorCode(t, err); code != "RoleAssignmentScopeNotAssignableToRoleDefinition" {
		t.Fatalf("assign above the assignable scope: code %q", code)
	}

	if _, err := roleAssigns.Create(ctx, rgScope, "d1d1d1d1-0000-0000-0000-000000000002",
		assignmentParams(roleRef, semPrincipalA), nil); err != nil {
		t.Fatalf("assign at the assignable scope: %v", err)
	}

	_, err = roleDefs.Delete(ctx, testScope, roleID, nil)
	if code := errorCode(t, err); code != "RoleDefinitionHasAssignments" {
		t.Fatalf("delete while assigned: code %q", code)
	}

	if _, err := roleDefs.Delete(ctx, testScope, "d0d0d0d0-0000-0000-0000-00000000dead", nil); err != nil {
		t.Fatalf("delete of a missing definition should be 204: %v", err)
	}
}

func TestSDKAzureIAMPermissionsAndClassicAdministrators(t *testing.T) {
	cf, ts := newClientFactoryFor(t, azureserver.NewFromProvider(cloudemu.NewAzure(config.WithAzureSubscriptions(testSubscription, "22222222-2222-2222-2222-222222222222"))))
	ctx := context.Background()

	ensureRG(t, ts, testSubscription, scopeRG)

	pager := cf.NewPermissionsClient().NewListForResourceGroupPager(scopeRG, nil)

	page, err := pager.NextPage(ctx)
	if err != nil {
		t.Fatalf("permissions: %v", err)
	}

	if len(page.Value) != 1 || len(page.Value[0].Actions) != 1 || *page.Value[0].Actions[0] != "*" {
		t.Fatalf("permissions = %+v, want one entry with actions [*]", page.Value)
	}

	classic := cf.NewClassicAdministratorsClient().NewListPager(nil)

	cpage, err := classic.NextPage(ctx)
	if err != nil {
		t.Fatalf("classicAdministrators: %v", err)
	}

	if len(cpage.Value) != 0 {
		t.Fatalf("classicAdministrators = %d entries, want none (retired)", len(cpage.Value))
	}
}

func TestSDKAzureIAMMoreBuiltIns(t *testing.T) {
	roleDefs, _ := newSDKClients(t)

	got, err := roleDefs.Get(context.Background(), testScope, "9980e02c-c2be-4d73-94e8-173b1dc7cf3c", nil)
	if err != nil {
		t.Fatalf("Get Virtual Machine Contributor: %v", err)
	}

	if *got.Properties.RoleName != "Virtual Machine Contributor" || *got.Properties.RoleType != "BuiltInRole" {
		t.Fatalf("got %s / %s", *got.Properties.RoleName, *got.Properties.RoleType)
	}
}

// TestAssignmentScopeWithExtraLeadingSlashes covers azurerm, which sends
// "//subscriptions/..." on PUT and "///subscriptions/..." on its follow-up GET:
// both must address the same assignment, stored under the canonical scope.
func TestAssignmentScopeWithExtraLeadingSlashes(t *testing.T) {
	_, ts := newClientFactoryFor(t, azureserver.NewFromProvider(cloudemu.NewAzure(config.WithAzureSubscriptions(testSubscription, "22222222-2222-2222-2222-222222222222"))))

	const path = "/providers/Microsoft.Authorization/roleAssignments/e0e0e0e0-0000-0000-0000-000000000001?api-version=2022-04-01"

	putRaw(t, ts, ts.URL+"/"+testScope+path,
		`{"properties":{"roleDefinitionId":"`+builtInReaderRoleDefinitionID()+`","principalId":"`+semPrincipalA+`"}}`)

	resp, err := ts.Client().Get(ts.URL + "//" + testScope + path)
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = resp.Body.Close() }()

	var got struct {
		ID         string `json:"id"`
		Properties struct {
			Scope string `json:"scope"`
		} `json:"properties"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}

	if resp.StatusCode != http.StatusOK || got.Properties.Scope != testScope {
		t.Fatalf("status %d, scope %q, want 200 and %q", resp.StatusCode, got.Properties.Scope, testScope)
	}
}
