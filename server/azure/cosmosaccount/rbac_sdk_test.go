package cosmosaccount_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/cosmos/armcosmos/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

const (
	rbacRoleID     = "11111111-1111-1111-1111-111111111111"
	rbacAssignID   = "33333333-3333-3333-3333-333333333333"
	rbacPrincipal  = "22222222-2222-2222-2222-222222222222"
	rbacAccountURI = "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.DocumentDB/databaseAccounts/cosmos-rbac"
)

func armClientOptions(ts *httptest.Server) *arm.ClientOptions {
	return &arm.ClientOptions{
		ClientOptions: azcore.ClientOptions{
			Cloud: cloud.Configuration{
				ActiveDirectoryAuthorityHost: "https://login.microsoftonline.com/",
				Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
					cloud.ResourceManager: {Endpoint: ts.URL, Audience: "https://management.azure.com"},
				},
			},
			Transport: ts.Client(),
			Retry:     policy.RetryOptions{MaxRetries: -1},
		},
	}
}

func newSQLResourcesClient(t *testing.T, ts *httptest.Server, sub string) *armcosmos.SQLResourcesClient {
	t.Helper()

	c, err := armcosmos.NewSQLResourcesClient(sub, sdkconfig.AzureCredential(), armClientOptions(ts))
	require.NoError(t, err)

	return c
}

func putRoleDefinition(
	ctx context.Context, sql *armcosmos.SQLResourcesClient, name string, scopes []*string,
) (armcosmos.SQLResourcesClientCreateUpdateSQLRoleDefinitionResponse, error) {
	poller, err := sql.BeginCreateUpdateSQLRoleDefinition(ctx, rbacRoleID, "rg-1", "cosmos-rbac",
		armcosmos.SQLRoleDefinitionCreateUpdateParameters{Properties: &armcosmos.SQLRoleDefinitionResource{
			RoleName:         to.Ptr(name),
			Type:             to.Ptr(armcosmos.RoleDefinitionTypeCustomRole),
			AssignableScopes: scopes,
			Permissions: []*armcosmos.Permission{{
				DataActions: []*string{to.Ptr("Microsoft.DocumentDB/databaseAccounts/sqlDatabases/containers/items/read")},
			}},
		}}, nil)
	if err != nil {
		return armcosmos.SQLResourcesClientCreateUpdateSQLRoleDefinitionResponse{}, err
	}

	return poller.PollUntilDone(ctx, nil)
}

func TestSDKSQLRoleDefinitionLifecycle(t *testing.T) {
	ctx := context.Background()
	accounts, ts := newDatabaseAccountsClientServer(t)
	createAccount(t, accounts, "rg-1", "cosmos-rbac", "eastus")
	sql := newSQLResourcesClient(t, ts, "sub-1")

	created, err := putRoleDefinition(ctx, sql, "reader", []*string{to.Ptr(rbacAccountURI)})
	require.NoError(t, err)
	assert.Equal(t, rbacAccountURI+"/sqlRoleDefinitions/"+rbacRoleID, *created.ID)
	assert.Equal(t, armcosmos.RoleDefinitionTypeCustomRole, *created.Properties.Type)

	_, err = putRoleDefinition(ctx, sql, "reader-2", []*string{to.Ptr(rbacAccountURI + "/dbs/db1")})
	require.NoError(t, err)

	got, err := sql.GetSQLRoleDefinition(ctx, rbacRoleID, "rg-1", "cosmos-rbac", nil)
	require.NoError(t, err)
	assert.Equal(t, "reader-2", *got.Properties.RoleName)

	builtIn, err := sql.GetSQLRoleDefinition(ctx, "00000000-0000-0000-0000-000000000002", "rg-1", "cosmos-rbac", nil)
	require.NoError(t, err)
	assert.Equal(t, armcosmos.RoleDefinitionTypeBuiltInRole, *builtIn.Properties.Type)

	names := map[string]bool{}
	pager := sql.NewListSQLRoleDefinitionsPager("rg-1", "cosmos-rbac", nil)

	for pager.More() {
		page, perr := pager.NextPage(ctx)
		require.NoError(t, perr)

		for _, d := range page.Value {
			names[*d.Properties.RoleName] = true
		}
	}

	assert.Len(t, names, 3)
	assert.True(t, names["Cosmos DB Built-in Data Reader"])

	del, err := sql.BeginDeleteSQLRoleDefinition(ctx, rbacRoleID, "rg-1", "cosmos-rbac", nil)
	require.NoError(t, err)
	_, err = del.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	_, err = sql.GetSQLRoleDefinition(ctx, rbacRoleID, "rg-1", "cosmos-rbac", nil)
	wantStatus(t, err, 404, "get deleted role definition")
}

func TestSDKSQLRoleDefinitionErrors(t *testing.T) {
	ctx := context.Background()
	accounts, ts := newDatabaseAccountsClientServer(t)
	createAccount(t, accounts, "rg-1", "cosmos-rbac", "eastus")
	sql := newSQLResourcesClient(t, ts, "sub-1")

	_, err := putRoleDefinition(ctx, sql, "", []*string{to.Ptr(rbacAccountURI)})
	wantStatus(t, err, 400, "role definition without a name")

	_, err = putRoleDefinition(ctx, sql, "r", []*string{to.Ptr("/subscriptions/sub-1/resourceGroups/rg-1")})
	wantStatus(t, err, 400, "scope outside the account")

	_, err = sql.BeginDeleteSQLRoleDefinition(ctx, "00000000-0000-0000-0000-000000000001", "rg-1", "cosmos-rbac", nil)
	wantStatus(t, err, 400, "delete a built-in role")

	_, err = sql.GetSQLRoleDefinition(ctx, rbacRoleID, "rg-1", "no-such-account", nil)
	wantStatus(t, err, 404, "role definition on a missing account")
}

func putRoleAssignment(
	ctx context.Context, sql *armcosmos.SQLResourcesClient, roleDefID, scope string,
) (armcosmos.SQLResourcesClientCreateUpdateSQLRoleAssignmentResponse, error) {
	poller, err := sql.BeginCreateUpdateSQLRoleAssignment(ctx, rbacAssignID, "rg-1", "cosmos-rbac",
		armcosmos.SQLRoleAssignmentCreateUpdateParameters{Properties: &armcosmos.SQLRoleAssignmentResource{
			RoleDefinitionID: to.Ptr(roleDefID),
			Scope:            to.Ptr(scope),
			PrincipalID:      to.Ptr(rbacPrincipal),
		}}, nil)
	if err != nil {
		return armcosmos.SQLResourcesClientCreateUpdateSQLRoleAssignmentResponse{}, err
	}

	return poller.PollUntilDone(ctx, nil)
}

func TestSDKSQLRoleAssignmentLifecycle(t *testing.T) {
	ctx := context.Background()
	accounts, ts := newDatabaseAccountsClientServer(t)
	createAccount(t, accounts, "rg-1", "cosmos-rbac", "eastus")
	sql := newSQLResourcesClient(t, ts, "sub-1")

	contributor := rbacAccountURI + "/sqlRoleDefinitions/00000000-0000-0000-0000-000000000002"

	created, err := putRoleAssignment(ctx, sql, contributor, rbacAccountURI)
	require.NoError(t, err)
	assert.Equal(t, rbacPrincipal, *created.Properties.PrincipalID)

	_, err = putRoleAssignment(ctx, sql, rbacAccountURI+"/sqlRoleDefinitions/"+rbacRoleID, rbacAccountURI)
	wantStatus(t, err, 400, "assignment to a missing role definition")

	_, err = putRoleAssignment(ctx, sql, contributor, "/subscriptions/sub-1")
	wantStatus(t, err, 400, "assignment scope outside the account")

	got, err := sql.GetSQLRoleAssignment(ctx, rbacAssignID, "rg-1", "cosmos-rbac", nil)
	require.NoError(t, err)
	assert.Equal(t, contributor, *got.Properties.RoleDefinitionID)

	count := 0
	pager := sql.NewListSQLRoleAssignmentsPager("rg-1", "cosmos-rbac", nil)

	for pager.More() {
		page, perr := pager.NextPage(ctx)
		require.NoError(t, perr)

		count += len(page.Value)
	}

	assert.Equal(t, 1, count)

	del, err := sql.BeginDeleteSQLRoleAssignment(ctx, rbacAssignID, "rg-1", "cosmos-rbac", nil)
	require.NoError(t, err)
	_, err = del.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	_, err = sql.GetSQLRoleAssignment(ctx, rbacAssignID, "rg-1", "cosmos-rbac", nil)
	wantStatus(t, err, 404, "get deleted role assignment")
}

// TestSDKReadOnlyKeysAndRegenerate covers GET and POST readonlykeys and that
// regenerating a key replaces it while the others stay.
func TestSDKReadOnlyKeysAndRegenerate(t *testing.T) {
	ctx := context.Background()
	client := newDatabaseAccountsClient(t)
	createAccount(t, client, "rg-1", "cosmos-keys", "eastus")

	before, err := client.ListKeys(ctx, "rg-1", "cosmos-keys", nil)
	require.NoError(t, err)

	getRO, err := client.GetReadOnlyKeys(ctx, "rg-1", "cosmos-keys", nil)
	require.NoError(t, err)
	assert.Equal(t, *before.PrimaryReadonlyMasterKey, *getRO.PrimaryReadonlyMasterKey)

	listRO, err := client.ListReadOnlyKeys(ctx, "rg-1", "cosmos-keys", nil)
	require.NoError(t, err)
	assert.Equal(t, *getRO.SecondaryReadonlyMasterKey, *listRO.SecondaryReadonlyMasterKey)

	poller, err := client.BeginRegenerateKey(ctx, "rg-1", "cosmos-keys", armcosmos.DatabaseAccountRegenerateKeyParameters{
		KeyKind: to.Ptr(armcosmos.KeyKindPrimary),
	}, nil)
	require.NoError(t, err)
	_, err = poller.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	after, err := client.ListKeys(ctx, "rg-1", "cosmos-keys", nil)
	require.NoError(t, err)
	assert.NotEqual(t, *before.PrimaryMasterKey, *after.PrimaryMasterKey)
	assert.Equal(t, *before.SecondaryMasterKey, *after.SecondaryMasterKey)

	_, err = client.BeginRegenerateKey(ctx, "rg-1", "cosmos-keys", armcosmos.DatabaseAccountRegenerateKeyParameters{
		KeyKind: to.Ptr(armcosmos.KeyKind("tertiary")),
	}, nil)
	wantStatus(t, err, 400, "regenerate an unknown key kind")
}

// TestSDKAccountNameIsGlobalAcrossSubscriptions checks that an account name
// taken in one subscription is not visible or reusable from another.
func TestSDKAccountNameIsGlobalAcrossSubscriptions(t *testing.T) {
	ctx := context.Background()
	subA, ts := newDatabaseAccountsClientServer(t)
	createAccount(t, subA, "rg-1", "cosmos-global", "eastus")

	ensureRG(t, ts, "sub-2", "rg-1")

	subB, err := armcosmos.NewDatabaseAccountsClient("sub-2", sdkconfig.AzureCredential(), armClientOptions(ts))
	require.NoError(t, err)

	_, err = subB.Get(ctx, "rg-1", "cosmos-global", nil)
	wantStatus(t, err, 404, "get from another subscription")

	_, err = subB.BeginCreateOrUpdate(ctx, "rg-1", "cosmos-global", armcosmos.DatabaseAccountCreateUpdateParameters{
		Location:   to.Ptr("westus"),
		Properties: &armcosmos.DatabaseAccountCreateUpdateProperties{DatabaseAccountOfferType: to.Ptr("Standard")},
	}, nil)
	wantStatus(t, err, 400, "create the same name in another subscription")

	pager := subB.NewListPager(nil)
	page, err := pager.NextPage(ctx)
	require.NoError(t, err)
	assert.Empty(t, page.Value)

	got, err := subA.Get(ctx, "rg-1", "cosmos-global", nil)
	require.NoError(t, err)
	assert.Equal(t, "eastus", *got.Location)
}
