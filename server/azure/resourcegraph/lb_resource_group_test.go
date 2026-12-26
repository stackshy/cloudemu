package resourcegraph_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// Regression for stackshy/cloudemu#1995: an ARM-created load balancer must be
// listed under the resource group it was created in, not under cloud-mock.

const lbRGSub = "123456789012"

func lbRGClient(t *testing.T) (*http.Client, string) {
	t.Helper()

	srv := azureserver.NewFromProvider(cloudemu.NewAzure())
	ts := httptest.NewTLSServer(srv)
	t.Cleanup(ts.Close)

	return ts.Client(), ts.URL
}

func lbRGDo(t *testing.T, client *http.Client, method, url, body string) (int, string) {
	t.Helper()

	req, err := http.NewRequest(method, url, strings.NewReader(body))
	require.NoError(t, err)

	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	require.NoError(t, err)

	defer func() { _ = resp.Body.Close() }()

	b, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	return resp.StatusCode, string(b)
}

func lbRGIDs(t *testing.T, body string) []string {
	t.Helper()

	var out struct {
		Value []struct {
			ID string `json:"id"`
		} `json:"value"`
	}

	require.NoError(t, json.Unmarshal([]byte(body), &out), body)

	ids := make([]string, 0, len(out.Value))
	for _, v := range out.Value {
		ids = append(ids, v.ID)
	}

	return ids
}

func lbRGHas(ids []string, want string) bool {
	for _, id := range ids {
		if strings.EqualFold(id, want) {
			return true
		}
	}

	return false
}

func createLBRG(t *testing.T, client *http.Client, base, rg string) {
	t.Helper()

	status, body := lbRGDo(t, client, http.MethodPut,
		base+"/subscriptions/"+lbRGSub+"/resourceGroups/"+rg+"?api-version=2021-04-01",
		`{"location":"eastus"}`)
	require.Less(t, status, http.StatusMultipleChoices, body)
}

func putLB(t *testing.T, client *http.Client, base, rg, name string) {
	t.Helper()

	status, body := lbRGDo(t, client, http.MethodPut,
		base+"/subscriptions/"+lbRGSub+"/resourceGroups/"+rg+
			"/providers/Microsoft.Network/loadBalancers/"+name+"?api-version=2023-09-01",
		`{"location":"eastus","sku":{"name":"Standard"},"properties":{}}`)
	require.Contains(t, []int{http.StatusOK, http.StatusCreated}, status, body)
}

func listGroupResources(t *testing.T, client *http.Client, base, rg string) []string {
	t.Helper()

	status, body := lbRGDo(t, client, http.MethodGet,
		base+"/subscriptions/"+lbRGSub+"/resourceGroups/"+rg+"/resources?api-version=2021-04-01", "")
	require.Equal(t, http.StatusOK, status, body)

	return lbRGIDs(t, body)
}

func listSubscriptionResources(t *testing.T, client *http.Client, base string) []string {
	t.Helper()

	status, body := lbRGDo(t, client, http.MethodGet,
		base+"/subscriptions/"+lbRGSub+"/resources?api-version=2021-04-01", "")
	require.Equal(t, http.StatusOK, status, body)

	return lbRGIDs(t, body)
}

func lbARMID(rg, name string) string {
	return "/subscriptions/" + lbRGSub + "/resourceGroups/" + rg +
		"/providers/Microsoft.Network/loadBalancers/" + name
}

func TestARMLoadBalancerListedUnderItsResourceGroup(t *testing.T) {
	client, base := lbRGClient(t)
	createLBRG(t, client, base, "lbrg")
	putLB(t, client, base, "lbrg", "lb1")

	groupIDs := listGroupResources(t, client, base, "lbrg")
	assert.True(t, lbRGHas(groupIDs, lbARMID("lbrg", "lb1")),
		"GET resourceGroups/lbrg/resources = %v, want lb1 under lbrg", groupIDs)

	subIDs := listSubscriptionResources(t, client, base)
	assert.True(t, lbRGHas(subIDs, lbARMID("lbrg", "lb1")),
		"GET subscription resources = %v, want lb1 under lbrg", subIDs)
	assert.False(t, lbRGHas(subIDs, lbARMID("cloud-mock", "lb1")),
		"GET subscription resources = %v, lb1 must not be listed under cloud-mock", subIDs)
}

func TestARMLoadBalancerRePutKeepsResourceGroup(t *testing.T) {
	client, base := lbRGClient(t)
	createLBRG(t, client, base, "lbrg")
	putLB(t, client, base, "lbrg", "lb1")
	putLB(t, client, base, "lbrg", "lb1")

	groupIDs := listGroupResources(t, client, base, "lbrg")
	assert.True(t, lbRGHas(groupIDs, lbARMID("lbrg", "lb1")),
		"after re-PUT, resourceGroups/lbrg/resources = %v, want lb1 under lbrg", groupIDs)

	count := 0
	for _, id := range listSubscriptionResources(t, client, base) {
		if strings.EqualFold(id, lbARMID("lbrg", "lb1")) {
			count++
		}
	}

	assert.Equal(t, 1, count, "re-PUT should not duplicate the discovery record")
}

func TestARMLoadBalancerDeleteRemovesDiscoveryRecord(t *testing.T) {
	client, base := lbRGClient(t)
	createLBRG(t, client, base, "lbrg")
	putLB(t, client, base, "lbrg", "lb1")

	status, body := lbRGDo(t, client, http.MethodDelete,
		base+"/subscriptions/"+lbRGSub+"/resourceGroups/lbrg/providers/Microsoft.Network/loadBalancers/lb1?api-version=2023-09-01",
		"")
	require.Contains(t, []int{http.StatusOK, http.StatusNoContent, http.StatusAccepted}, status, body)

	groupIDs := listGroupResources(t, client, base, "lbrg")
	assert.False(t, lbRGHas(groupIDs, lbARMID("lbrg", "lb1")),
		"after delete, resourceGroups/lbrg/resources = %v, lb1 should be gone", groupIDs)

	subIDs := listSubscriptionResources(t, client, base)
	assert.False(t, lbRGHas(subIDs, lbARMID("lbrg", "lb1")),
		"after delete, subscription resources = %v, lb1 should be gone", subIDs)
	assert.False(t, lbRGHas(subIDs, lbARMID("cloud-mock", "lb1")),
		"after delete, subscription resources = %v, lb1 should be gone", subIDs)
}
