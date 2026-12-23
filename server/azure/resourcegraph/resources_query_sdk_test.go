package resourcegraph_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sort"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
	dbxdriver "github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

// newQueryServer seeds three workspaces in rg-a and one in rg-b.
func newQueryServer(t *testing.T) (*armresources.Client, *httptest.Server) {
	t.Helper()

	ctx := context.Background()
	cloudP := cloudemu.NewAzure()

	seed := []struct {
		name, rg string
		tags     map[string]string
	}{
		{"ws-one", "rg-a", map[string]string{"env": "prod"}},
		{"ws-two", "rg-a", map[string]string{"env": "dev", "team": "x", "owner": "o'brien"}},
		{"other", "rg-a", nil},
		{"ws-b", "rg-b", map[string]string{"environment": "prod"}},
	}

	for _, s := range seed {
		_, err := cloudP.Databricks.CreateWorkspace(ctx, dbxdriver.WorkspaceConfig{
			Name: s.name, ResourceGroup: s.rg, Location: "eastus", SKUName: "premium",
			ManagedResourceGroupID: "/subscriptions/123456789012/resourceGroups/managed-" + s.name,
			Tags:                   s.tags,
		})
		require.NoError(t, err)
	}

	srv := azureserver.New(azureserver.Drivers{
		Databricks:        cloudP.Databricks,
		ResourceDiscovery: cloudP.ResourceDiscovery,
		SubscriptionID:    "123456789012",
	})
	ts := httptest.NewTLSServer(srv)
	t.Cleanup(ts.Close)

	rgClient := newResourceGroupsClient(t, ts)
	require.NoError(t, createResourceGroup(ctx, rgClient, "rg-a"))
	require.NoError(t, createResourceGroup(ctx, rgClient, "rg-b"))

	return newGenericResourcesClient(t, ts), ts
}

func listSub(t *testing.T, c *armresources.Client, opts *armresources.ClientListOptions) []*armresources.GenericResourceExpanded {
	t.Helper()

	var out []*armresources.GenericResourceExpanded

	pager := c.NewListPager(opts)
	for pager.More() {
		page, err := pager.NextPage(context.Background())
		require.NoError(t, err)

		out = append(out, page.Value...)
	}

	return out
}

func names(rs []*armresources.GenericResourceExpanded) []string {
	out := make([]string, 0, len(rs))
	for _, r := range rs {
		out = append(out, *r.Name)
	}

	sort.Strings(out)

	return out
}

func TestSDKGenericResourcesFilter(t *testing.T) {
	c, _ := newQueryServer(t)

	cases := map[string][]string{
		"resourceGroup eq 'rg-b'":                           {"ws-b"},
		"resourceGroup eq 'rg-a' and name ne 'other'":       {"ws-one", "ws-two"},
		"substringof('ws-', name)":                          {"ws-b", "ws-one", "ws-two"},
		"substringof('RG-B', resourceGroup)":                {"ws-b"},
		"tagName eq 'env'":                                  {"ws-one", "ws-two"},
		"tagName eq 'env' and tagValue eq 'prod'":           {"ws-one"},
		"startswith(tagName, 'env')":                        {"ws-b", "ws-one", "ws-two"},
		"name eq 'other' or name eq 'ws-b'":                 {"other", "ws-b"},
		"tagName eq 'owner' and tagValue eq 'o''brien'":     {"ws-two"},
		"resourceType eq 'Microsoft.Databricks/workspaces'": {"other", "ws-b", "ws-one", "ws-two"},
	}

	for filter, want := range cases {
		got := listSub(t, c, &armresources.ClientListOptions{Filter: to.Ptr(filter)})
		assert.Equal(t, want, names(got), filter)
	}

	byValue := listSub(t, c, &armresources.ClientListOptions{Filter: to.Ptr("tagName eq 'env' and tagValue eq 'prod'")})
	require.Len(t, byValue, 1)
	assert.Nil(t, byValue[0].Tags, "a tag name and value filter leaves the tags out")

	pager := c.NewListPager(&armresources.ClientListOptions{Filter: to.Ptr("name gt 'a'")})
	_, err := pager.NextPage(context.Background())

	var re *azcore.ResponseError
	require.True(t, errors.As(err, &re), "err = %v", err)
	assert.Equal(t, http.StatusBadRequest, re.StatusCode)
	assert.Equal(t, "InvalidFilterInQueryString", re.ErrorCode)
}

func TestSDKGenericResourcesTopAndExpand(t *testing.T) {
	c, _ := newQueryServer(t)
	ctx := context.Background()

	pager := c.NewListByResourceGroupPager("rg-a", &armresources.ClientListByResourceGroupOptions{
		Top: to.Ptr[int32](2), Expand: to.Ptr("createdTime,changedTime,provisioningState"),
	})

	first, err := pager.NextPage(ctx)
	require.NoError(t, err)
	require.Len(t, first.Value, 2, "$top caps the page")
	require.NotNil(t, first.NextLink, "the rest is behind nextLink")

	for _, r := range first.Value {
		require.NotNil(t, r.ProvisioningState)
		assert.Equal(t, "Succeeded", *r.ProvisioningState)
	}

	second, err := pager.NextPage(ctx)
	require.NoError(t, err)
	require.Len(t, second.Value, 1)
	assert.False(t, pager.More())

	plain := listSub(t, c, nil)
	require.Len(t, plain, 4)
	assert.Nil(t, plain[0].ProvisioningState, "provisioningState only with $expand")
}
