// Wire tests for the Azure subscriptions endpoints. They assert the ARM JSON
// shape a real client (az account show / az account list-locations) expects:
// a single-subscription Get, a non-empty List, and a locations list.

package subscriptions_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/azure/subscriptions"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

const (
	subID    = "abc12345-0000-0000-0000-000000000000"
	otherSub = "00000000-0000-0000-0000-000000000009"
)

func newServer(t *testing.T) *httptest.Server {
	t.Helper()

	ts := httptest.NewServer(azureserver.NewFromProvider(cloudemu.NewAzure(
		config.WithAccountID(subID), config.WithAzureSubscriptions(otherSub))))
	t.Cleanup(ts.Close)

	return ts
}

func getJSON(t *testing.T, ts *httptest.Server, path string, out any) int {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, ts.URL+path, nil)
	require.NoError(t, err)

	resp, err := ts.Client().Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	if len(body) > 0 && out != nil {
		require.NoError(t, json.Unmarshal(body, out), "body: %s", body)
	}

	return resp.StatusCode
}

func TestSubscriptionGet(t *testing.T) {
	ts := newServer(t)

	var sub struct {
		ID             string `json:"id"`
		SubscriptionID string `json:"subscriptionId"`
		State          string `json:"state"`
		TenantID       string `json:"tenantId"`
		DisplayName    string `json:"displayName"`
	}

	status := getJSON(t, ts, "/subscriptions/"+subID+"?api-version=2022-12-01", &sub)
	assert.Equal(t, http.StatusOK, status)
	assert.Equal(t, "/subscriptions/"+subID, sub.ID)
	assert.Equal(t, subID, sub.SubscriptionID)
	assert.Equal(t, "Enabled", sub.State)
	assert.Equal(t, subscriptions.TenantID, sub.TenantID)
	assert.NotEmpty(t, sub.DisplayName)
}

func TestSubscriptionList(t *testing.T) {
	ts := newServer(t)

	var out struct {
		Value []struct {
			SubscriptionID string `json:"subscriptionId"`
		} `json:"value"`
	}

	status := getJSON(t, ts, "/subscriptions?api-version=2022-12-01", &out)
	assert.Equal(t, http.StatusOK, status)
	require.Len(t, out.Value, 2)
	assert.Equal(t, subID, out.Value[0].SubscriptionID, "the provider's own subscription is first")
	assert.Equal(t, otherSub, out.Value[1].SubscriptionID)
}

// A path below a subscription that does not exist answers the same as the
// subscription, whatever the path names.
func TestUnknownSubscriptionPaths(t *testing.T) {
	ts := newServer(t)

	for _, path := range []string{
		"/subscriptions/nope?api-version=2022-12-01",
		"/subscriptions/nope/locations?api-version=2022-12-01",
		"/subscriptions/nope/resourcegroups?api-version=2021-04-01",
		"/subscriptions/nope/providers/Microsoft.Compute/virtualMachines?api-version=2024-07-01",
		"/subscriptions/nope/resourceGroups/rg/providers/Microsoft.Network/virtualNetworks/v?api-version=2024-05-01",
	} {
		var env struct {
			Error struct{ Code, Message string } `json:"error"`
		}

		assert.Equal(t, http.StatusNotFound, getJSON(t, ts, path, &env), path)
		assert.Equal(t, "SubscriptionNotFound", env.Error.Code, path)
		assert.Equal(t, "The subscription 'nope' could not be found.", env.Error.Message, path)
	}

	assert.Equal(t, http.StatusOK, getJSON(t, ts, "/subscriptions/ABC12345-0000-0000-0000-000000000000/resourcegroups?api-version=2021-04-01", nil),
		"ids match in any casing")
}

func TestSubscriptionListLocations(t *testing.T) {
	ts := newServer(t)

	var out struct {
		Value []struct {
			Name        string `json:"name"`
			DisplayName string `json:"displayName"`
			ID          string `json:"id"`
			Type        string `json:"type"`
			Metadata    struct {
				RegionType string `json:"regionType"`
			} `json:"metadata"`
		} `json:"value"`
	}

	status := getJSON(t, ts, "/subscriptions/"+subID+"/locations?api-version=2022-12-01", &out)
	assert.Equal(t, http.StatusOK, status)
	require.NotEmpty(t, out.Value)

	var found bool
	for _, loc := range out.Value {
		assert.Equal(t, "Region", loc.Type)
		assert.Equal(t, "/subscriptions/"+subID+"/locations/"+loc.Name, loc.ID)
		assert.Equal(t, "Physical", loc.Metadata.RegionType)

		if loc.Name == "eastus" {
			found = true

			assert.Equal(t, "East US", loc.DisplayName)
		}
	}

	assert.True(t, found, "eastus must be present")
}

// TestSubscriptionsDoNotShadowResourceGroups guards the routing boundary: a
// resource-group path under a subscription must not be claimed by this handler.
func TestSubscriptionsDoNotShadowResourceGroups(t *testing.T) {
	ts := newServer(t)

	// An unknown resource-group path under a subscription must reach the
	// resource-group handler (404 ResourceGroupNotFound), not be echoed back as
	// a subscription by this handler.
	var env struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	status := getJSON(t, ts, "/subscriptions/"+subID+"/resourcegroups/rg1?api-version=2021-04-01", &env)
	assert.Equal(t, http.StatusNotFound, status)
	assert.Equal(t, "ResourceGroupNotFound", env.Error.Code)
}

// Tags set on a subscription through tags/default show on the subscription
// itself, in Get and in the list.
func TestSubscriptionTagsShowOnGetAndList(t *testing.T) {
	ts := newServer(t)

	put, err := http.NewRequestWithContext(context.Background(), http.MethodPut,
		ts.URL+"/subscriptions/"+subID+"/providers/Microsoft.Resources/tags/default?api-version=2021-04-01",
		strings.NewReader(`{"properties":{"tags":{"s":"1"}}}`))
	require.NoError(t, err)
	put.Header.Set("Content-Type", "application/json")

	resp, err := ts.Client().Do(put)
	require.NoError(t, err)
	resp.Body.Close()
	require.Contains(t, []int{http.StatusOK, http.StatusCreated}, resp.StatusCode)

	var got struct {
		Tags map[string]string `json:"tags"`
	}
	require.Equal(t, http.StatusOK, getJSON(t, ts, "/subscriptions/"+subID+"?api-version=2022-12-01", &got))
	assert.Equal(t, map[string]string{"s": "1"}, got.Tags)

	var list struct {
		Value []struct {
			SubscriptionID string            `json:"subscriptionId"`
			Tags           map[string]string `json:"tags"`
		} `json:"value"`
	}
	require.Equal(t, http.StatusOK, getJSON(t, ts, "/subscriptions?api-version=2022-12-01", &list))

	found := false
	for _, v := range list.Value {
		if v.SubscriptionID == subID {
			found = true
			assert.Equal(t, map[string]string{"s": "1"}, v.Tags)
		}
	}
	assert.True(t, found, "subscription %s in list", subID)
}
