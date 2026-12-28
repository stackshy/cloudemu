package iam_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/authorization/armauthorization/v3"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

const (
	scopeRG        = "rg-scope"
	scopeVaultBody = `{"location":"eastus","properties":{"tenantId":"11111111-1111-1111-1111-111111111111",` +
		`"sku":{"family":"A","name":"standard"}}}`
	scopePrincipal = "dddddddd-4444-4444-4444-444444444444"
)

func putRaw(t *testing.T, ts interface {
	Client() *http.Client
}, url, body string,
) {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPut, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}

	_ = resp.Body.Close()

	if resp.StatusCode/100 != 2 {
		t.Fatalf("PUT %s: status %d", url, resp.StatusCode)
	}
}

// TestSDKAzureIAMAssignmentScopeMustExist covers a role assignment at a
// resource scope: missing resources fail 404 ResourceNotFound, existing ones
// (and their child scopes) work.
func TestSDKAzureIAMAssignmentScopeMustExist(t *testing.T) {
	cf, ts := newClientFactoryFor(t, azureserver.NewFromProvider(cloudemu.NewAzure(config.WithAzureSubscriptions(testSubscription))))
	roleAssigns := cf.NewRoleAssignmentsClient()
	ctx := context.Background()

	ensureRG(t, ts, testSubscription, scopeRG)

	rgScope := testScope + "/resourceGroups/" + scopeRG
	vaultScope := rgScope + "/providers/Microsoft.KeyVault/vaults/kv1"
	putRaw(t, ts, ts.URL+vaultScope+"?api-version=2022-07-01", scopeVaultBody)

	params := assignmentParams(builtInReaderRoleDefinitionID(), scopePrincipal)

	tests := []struct {
		name       string
		scope      string
		guid       string
		wantStatus int
		wantCode   string
		wantMsg    string
	}{
		{"subscription", testScope, "00000000-0000-0000-0000-000000000001", 0, "", ""},
		{"resource group", rgScope, "00000000-0000-0000-0000-000000000002", 0, "", ""},
		{"existing resource", vaultScope, "00000000-0000-0000-0000-000000000003", 0, "", ""},
		{"child of existing resource", vaultScope + "/secrets/s1", "00000000-0000-0000-0000-000000000004", 0, "", ""},
		{
			"missing resource", rgScope + "/providers/Microsoft.KeyVault/vaults/ghost", "00000000-0000-0000-0000-000000000005",
			http.StatusNotFound, "ResourceNotFound", "Microsoft.KeyVault/vaults/ghost' under resource group '" + scopeRG,
		},
		{
			"child of missing resource", rgScope + "/providers/Microsoft.KeyVault/vaults/ghost/secrets/s1",
			"00000000-0000-0000-0000-000000000006", http.StatusNotFound, "ResourceNotFound", "vaults/ghost",
		},
		{
			"missing resource group", testScope + "/resourceGroups/no-such-rg/providers/Microsoft.KeyVault/vaults/kv1",
			"00000000-0000-0000-0000-000000000007", http.StatusNotFound, "ResourceGroupNotFound", "no-such-rg",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := roleAssigns.Create(ctx, tc.scope, tc.guid, params, nil)
			if tc.wantStatus == 0 {
				if err != nil {
					t.Fatalf("Create at %s: %v", tc.scope, err)
				}

				return
			}

			if err == nil {
				t.Fatalf("Create at %s: expected error", tc.scope)
			}

			var respErr *azcore.ResponseError
			if !errors.As(err, &respErr) {
				t.Fatalf("got %T, want *azcore.ResponseError", err)
			}

			if respErr.StatusCode != tc.wantStatus || respErr.ErrorCode != tc.wantCode || !strings.Contains(err.Error(), tc.wantMsg) {
				t.Fatalf("got %d %s %q, want %d %s containing %q",
					respErr.StatusCode, respErr.ErrorCode, err.Error(), tc.wantStatus, tc.wantCode, tc.wantMsg)
			}

			// A failed create leaves nothing behind.
			if _, gerr := roleAssigns.Get(ctx, tc.scope, tc.guid, nil); gerr == nil {
				t.Fatalf("assignment %s exists after the failed create", tc.guid)
			}
		})
	}
}

func customRole(name string) armauthorization.RoleDefinition {
	return armauthorization.RoleDefinition{
		Properties: &armauthorization.RoleDefinitionProperties{
			RoleName:         to.Ptr(name),
			RoleType:         to.Ptr("CustomRole"),
			Description:      to.Ptr("desc"),
			AssignableScopes: []*string{to.Ptr(testScope)},
			Permissions:      []*armauthorization.Permission{{Actions: []*string{to.Ptr("*/read")}}},
		},
	}
}

// TestSDKAzureIAMRoleNameMustBeUnique covers the tenant-wide roleName rule:
// another definition under the same name, custom or built-in, is a 409
// RoleDefinitionWithSameNameExists; a role may keep its own name on update.
func TestSDKAzureIAMRoleNameMustBeUnique(t *testing.T) {
	roleDefs, _ := newSDKClients(t)
	ctx := context.Background()

	const (
		first  = "bbbbbbbb-0000-0000-0000-000000000001"
		second = "bbbbbbbb-0000-0000-0000-000000000002"
	)

	if _, err := roleDefs.CreateOrUpdate(ctx, testScope, first, customRole("Team Role"), nil); err != nil {
		t.Fatalf("create first: %v", err)
	}

	if _, err := roleDefs.CreateOrUpdate(ctx, testScope, first, customRole("Team Role"), nil); err != nil {
		t.Fatalf("update keeping own name: %v", err)
	}

	for _, name := range []string{"Team Role", "team role", "Reader"} {
		_, err := roleDefs.CreateOrUpdate(ctx, testScope, second, customRole(name), nil)
		if err == nil {
			t.Fatalf("name %q: expected conflict", name)
		}

		var respErr *azcore.ResponseError
		if !errors.As(err, &respErr) || respErr.StatusCode != http.StatusConflict ||
			respErr.ErrorCode != "RoleDefinitionWithSameNameExists" {
			t.Fatalf("name %q: got %v, want 409 RoleDefinitionWithSameNameExists", name, err)
		}
	}

	if _, err := roleDefs.Get(ctx, testScope, second, nil); err == nil {
		t.Fatal("rejected role definition was stored")
	}

	if _, err := roleDefs.CreateOrUpdate(ctx, testScope, first, customRole("Renamed Role"), nil); err != nil {
		t.Fatalf("rename: %v", err)
	}

	if _, err := roleDefs.CreateOrUpdate(ctx, testScope, second, customRole("Team Role"), nil); err != nil {
		t.Fatalf("freed name should be reusable: %v", err)
	}
}

// TestSDKAzureIAMScheduleResourcesNotClaimed confirms resource types that only
// share a prefix with roleAssignments/roleDefinitions are not served here.
func TestSDKAzureIAMScheduleResourcesNotClaimed(t *testing.T) {
	_, ts := newClientFactory(t)

	for _, kind := range []string{
		"roleAssignmentSchedules", "roleAssignmentScheduleInstances", "roleAssignmentScheduleRequests",
		"roleEligibilitySchedules", "roleDefinitionsExtra", "roleAssignmentsExtra",
	} {
		url := ts.URL + testScope + "/providers/Microsoft.Authorization/" + kind + "?api-version=2020-10-01"

		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url, http.NoBody)
		if err != nil {
			t.Fatal(err)
		}

		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}

		_ = resp.Body.Close()

		if resp.StatusCode != http.StatusNotImplemented {
			t.Errorf("%s: status %d, want 501", kind, resp.StatusCode)
		}
	}
}
